// Package gitlab imports anonymous public issues from configured GitLab.com projects.
package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gitafix/issues"
	"gitafix/sources"
)

const projects = "https://gitlab.com/api/v4/projects"

var errMissing = errors.New("GitLab resource unavailable")

// Wait for local capacity between requests, including on a one-request
// budget. Never wait out an upstream throttle or extend a caller's deadline.
func (p provider) get(ctx context.Context, url string, dst any) (http.Header, error) {
	if delay := p.client.BudgetDelay(); delay > 0 && !p.client.Paused() {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return nil, sources.ErrBudget
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	resp, err := p.client.GetAnonymous(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		return nil, errMissing
	case http.StatusForbidden, http.StatusServiceUnavailable:
		if resp.Header.Get("Retry-After") != "" {
			p.client.Pause(resp.Header)
			return nil, sources.ErrBudget
		}
		fallthrough
	default:
		return nil, fmt.Errorf("GitLab API status %d", resp.StatusCode)
	}

	// Bound decompressed data and reject truncated or concatenated JSON.
	const maxSize = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil || len(body) > maxSize || json.Unmarshal(body, dst) != nil {
		return nil, issues.ErrIncomplete
	}
	return resp.Header, nil
}

type project struct {
	ID        int64
	Path      string `json:"path_with_namespace"`
	URL       string `json:"web_url"`
	Namespace struct {
		ID   int64
		Path string `json:"full_path"`
	}
	Visibility  string
	Archived    bool
	Fork        *struct{} `json:"forked_from_project"`
	Stars       *int      `json:"star_count"`
	Forks       *int      `json:"forks_count"`
	Description *string
}

func decimal(id int64) string { return strconv.FormatInt(id, 10) }

func (m project) identity() issues.Project {
	return issues.Project{ID: decimal(m.ID), Name: m.Path, URL: m.URL,
		NamespaceID: decimal(m.Namespace.ID), Namespace: m.Namespace.Path}
}

var adjacentPage = regexp.MustCompile(`(?i);\s*rel\s*=\s*"?(next|prev)\b`)

// The exact ID range fits on one page. GitLab may omit pagination
// headers, but a conflicting header makes even an empty result unsafe.
func singleProjectPage(h http.Header, count int) bool {
	for name, want := range map[string]string{
		"X-Page": "1", "X-Per-Page": "1", "X-Total": strconv.Itoa(count),
		"X-Next-Page": "", "X-Prev-Page": "",
	} {
		for _, value := range h.Values(name) {
			if value != want {
				return false
			}
		}
	}
	for _, pages := range h.Values("X-Total-Pages") {
		if pages != "1" && !(count == 0 && pages == "0") {
			return false
		}
	}
	for _, links := range h.Values("Link") {
		for link := range strings.SplitSeq(links, ",") {
			raw, params, ok := strings.Cut(strings.TrimSpace(link), ">")
			if !ok || !strings.HasPrefix(raw, "<") || adjacentPage.MatchString(params) {
				return false
			}
			// Inspect first/last page numbers without following the link.
			u, err := url.Parse(raw[1:])
			if err != nil {
				return false
			}
			query, err := url.ParseQuery(u.RawQuery)
			if err != nil {
				return false
			}
			for _, page := range query["page"] {
				if page != "1" && !(count == 0 && page == "0") {
					return false
				}
			}
		}
	}
	return true
}

// GitLab.com omits archived in anonymous project details. Ask the projects
// endpoint to enforce it, using exclusive bounds that admit only this seed.
func (p provider) metadata(ctx context.Context, id string) (project, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 || decimal(n) != id {
		return project{}, issues.ErrIncomplete
	}
	url := fmt.Sprintf("%s?visibility=public&archived=false&id_after=%d&id_before=%d&per_page=1", projects, n-1, uint64(n)+1)
	var rows []project
	headers, err := p.get(ctx, url, &rows)
	if err != nil {
		// An error on the collection says nothing about an individual seed.
		if err == errMissing {
			return project{}, issues.ErrIncomplete
		}
		return project{}, err
	}
	if rows == nil || len(rows) > 1 || !singleProjectPage(headers, len(rows)) {
		return project{}, issues.ErrIncomplete
	}
	if len(rows) == 0 {
		return project{}, errMissing
	}
	m := rows[0]
	if m.ID != n {
		return project{}, issues.ErrIncomplete
	}
	if m.Visibility == "private" || m.Visibility == "internal" || m.Archived || m.Fork != nil {
		return project{}, errMissing
	}
	slash := strings.LastIndexByte(m.Path, '/')
	if m.Visibility != "public" || slash <= 0 || m.Namespace.ID <= 0 || m.Namespace.Path != m.Path[:slash] ||
		m.URL != "https://gitlab.com/"+m.Path || !sources.ValidWebURL("gitlab", m.URL) ||
		(m.Stars != nil && *m.Stars < 0) || (m.Forks != nil && *m.Forks < 0) {
		return project{}, issues.ErrIncomplete
	}
	return m, nil
}

func (p provider) language(ctx context.Context) (*string, error) {
	var shares map[string]*float64
	_, err := p.get(ctx, projects+"/"+p.seed.ID+"/languages", &shares)
	if err == errMissing {
		// A public issue tracker can have a restricted repository.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if shares == nil {
		return nil, issues.ErrIncomplete
	}
	best := ""
	var largest float64
	for name, percent := range shares {
		if strings.TrimSpace(name) == "" || percent == nil || *percent < 0 || *percent > 100 {
			return nil, issues.ErrIncomplete
		}
		if *percent > largest || (*percent == largest && name < best) {
			best, largest = name, *percent
		}
	}
	return &best, nil
}
