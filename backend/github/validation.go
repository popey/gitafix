package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/models"
	"gitafix/sources"
)

var issuePath = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9-]+/[A-Za-z0-9_.-]+)/issues/([1-9][0-9]*)$`)

func parseIssueURL(raw string) []string {
	if !sources.ValidWebURL("github", raw) {
		return nil
	}
	return issuePath.FindStringSubmatch(raw)
}

// A 403 can describe a single blocked repository even with ample quota.
// Respect rate-limit responses across both scheduled and interactive checks.
var validationPause struct {
	sync.Mutex
	until time.Time
}

func throttle(resp *http.Response) error {
	until := time.Now().Add(time.Minute)
	if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds > 0 {
		until = time.Now().Add(time.Duration(seconds) * time.Second)
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(reset, 0).After(until) {
			until = time.Unix(reset, 0)
		}
	}
	validationPause.Lock()
	if until.After(validationPause.until) {
		validationPause.until = until
	}
	validationPause.Unlock()
	return ErrRateLimited
}

func fetchStatus(ctx context.Context, client *sources.Client, path string, result any) (missing bool, err error) {
	validationPause.Lock()
	paused := time.Now().Before(validationPause.until)
	validationPause.Unlock()
	if paused {
		return false, ErrRateLimited
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := request(ctx, client, "https://api.github.com/repos/"+path)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	updateRateLimit(resp, "core")
	switch resp.StatusCode {
	case 404, 410:
		return true, nil
	case 429:
		return false, throttle(resp)
	case 403:
		if resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return false, throttle(resp)
		}
		var response struct {
			Message string `json:"message"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&response); err != nil {
			return false, throttle(resp)
		}
		msg := strings.ToLower(response.Message)
		if strings.Contains(msg, "rate limit") || strings.Contains(msg, "abuse detection") {
			return false, throttle(resp)
		}
		if strings.Contains(msg, "repository access blocked") {
			return true, nil
		}
		// A permission error for this token cannot establish public availability.
		return false, fmt.Errorf("GitHub denied access to this resource")
	case 200:
		return false, json.NewDecoder(resp.Body).Decode(result)
	default:
		return false, fmt.Errorf("GitHub API status %d", resp.StatusCode)
	}
}

// Lookup uses the saved lookup key for the request, and the upstream ID
// for identity. A repository can be renamed, or a single issue transferred.
func (p provider) Lookup(ctx context.Context, ref issues.Reference) (issues.Issue, error) {
	parts := parseIssueURL(ref.URL)
	id, err := strconv.ParseInt(ref.ExternalID, 10, 64)
	if ref.Source != p.Source() || parts == nil || parts[1] != ref.Project.Name || parts[2] != ref.LookupKey ||
		err != nil || id <= 0 || strconv.FormatInt(id, 10) != ref.ExternalID {
		return issues.Issue{}, fmt.Errorf("invalid cached issue location")
	}
	var hit struct {
		ID       int64        `json:"id"`
		URL      string       `json:"html_url"`
		State    issues.State `json:"state"`
		Title    string       `json:"title"`
		Body     string       `json:"body"`
		ClosedAt *time.Time   `json:"closed_at"`
		Comments *int         `json:"comments"`
		Labels   []Label      `json:"labels"`
	}
	missing, err := fetchStatus(ctx, p.client, ref.Project.Name+"/issues/"+ref.LookupKey, &hit)
	if err != nil {
		return issues.Issue{}, err
	}
	unavailable := issues.Issue{Reference: ref, State: issues.Unavailable}
	if missing {
		// An inaccessible issue alone says nothing about the other issues.
		var repo RepoInfo
		gone, err := fetchStatus(ctx, p.client, ref.Project.Name, &repo)
		if err != nil {
			return issues.Issue{}, err
		}
		if gone || repo.Private || repo.Visibility == "private" || repo.Visibility == "internal" {
			unavailable.State = issues.ProjectUnavailable
			return unavailable, nil
		}
		if !repo.public(ref.Project.Name) {
			return issues.Issue{}, issues.ErrIncomplete
		}
		return unavailable, nil
	}
	canonical := parseIssueURL(hit.URL)
	if canonical == nil || hit.ID <= 0 || (hit.State != issues.Open && hit.State != issues.Closed) {
		return issues.Issue{}, issues.ErrIncomplete
	}
	// A reused owner/repo and issue number may identify an unrelated issue.
	if hit.ID != id {
		return unavailable, nil
	}
	if strings.TrimSpace(hit.Title) == "" || (hit.State == issues.Closed) != (hit.ClosedAt != nil) {
		return issues.Issue{}, issues.ErrIncomplete
	}
	item := issues.Issue{
		Reference: ref, GitHubID: &hit.ID, Title: hit.Title, Body: hit.Body, State: hit.State, ClosedAt: hit.ClosedAt, Comments: hit.Comments,
	}
	item.URL, item.LookupKey = hit.URL, canonical[2]
	if hit.Labels != nil {
		item.Tags = make([]string, len(hit.Labels))
		for n, label := range hit.Labels {
			item.Tags[n] = label.Name
		}
	}
	if p.client.Authenticated() || canonical[1] != ref.Project.Name || !native(ref.Project) {
		var target RepoInfo
		gone, err := fetchStatus(ctx, p.client, canonical[1], &target)
		if err != nil {
			return issues.Issue{}, err
		}
		if gone || target.Private || target.Visibility == "private" || target.Visibility == "internal" {
			return unavailable, nil
		}
		project, ok := target.project(canonical[1])
		if !target.public(canonical[1]) || !ok {
			return issues.Issue{}, issues.ErrIncomplete
		}
		item.Project = project
		if project.ID != ref.Project.ID {
			target.details(&item)
		}
	}
	return item, nil
}

// RecheckURL allows operators to investigate an exact cached link immediately.
func RecheckURL(url string) error {
	if githubClient == nil {
		return sources.ErrDisabled
	}
	var i issues.Cached
	err := database.DB.QueryRow("SELECT "+issues.CachedColumns+" FROM issues WHERE "+githubSource+" AND url=? AND state='open'", url).Scan(i.Dest()...)
	if err != nil {
		return err
	}
	_, err = issues.Refresh(context.Background(), provider{client: githubClient}, i)
	return err
}

// Only production workers enable opportunistic checks. Serialize them and
// bound both request latency and extra quota use across all visitors.
var feedChecks struct {
	sync.Mutex
	enabled bool
	reset   time.Time
	used    int
}

func RefreshStale(ctx context.Context, batch []models.Issue, stale map[int64]bool) bool {
	if !feedChecks.TryLock() {
		return false
	}
	defer feedChecks.Unlock()
	if !feedChecks.enabled {
		return false
	}
	if time.Now().After(feedChecks.reset) {
		feedChecks.reset = time.Now().Add(time.Minute)
		feedChecks.used = 0
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	changed := false
	for _, i := range batch {
		if i.Platform != "github" || i.Host != "github.com" || i.GitHubID == nil || !stale[i.ID] {
			continue
		}
		if ctx.Err() != nil || feedChecks.used >= 16 || lowBudget(lastCoreRateLimit.Load()) {
			break
		}
		feedChecks.used++
		refresh, err := issues.Refresh(ctx, provider{client: githubClient}, issues.Cached{
			ID: i.ID, State: issues.Open, Card: &i,
			Reference: issues.Reference{
				Source: issues.Source{Platform: i.Platform, Host: i.Host}, ExternalID: i.ExternalID, LookupKey: i.LookupKey, URL: i.URL,
				Project: issues.Project{ID: i.ProjectID, Name: i.Repo, URL: i.ProjectURL, Namespace: i.Namespace, NamespaceID: i.NamespaceID},
			},
		})
		if err != nil {
			if err == ErrRateLimited {
				feedChecks.used = 16
			}
			break
		}
		changed = changed || refresh
	}
	return changed
}
