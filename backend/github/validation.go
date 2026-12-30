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
	"time"

	"gitafix/issues"
	"gitafix/sources"
)

var issuePath = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9-]+/[A-Za-z0-9_.-]+)/issues/([1-9][0-9]*)$`)

func parseIssueURL(raw string) []string {
	if !sources.ValidWebURL("github", raw) {
		return nil
	}
	return issuePath.FindStringSubmatch(raw)
}

func decodeResponse(body io.Reader, result any) error {
	d := json.NewDecoder(body)
	if d.Decode(result) != nil || d.Decode(new(any)) != io.EOF {
		return issues.ErrIncomplete
	}
	return nil
}

// GitHub also reports secondary limits in a 403 body while the primary
// quota has requests left. Never log the upstream message.
func forbiddenReason(resp *http.Response) (string, error) {
	if resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0" {
		return "", ErrRateLimited
	}
	var response struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&response); err != nil {
		return "", err
	}
	msg := strings.ToLower(response.Message)
	if strings.Contains(msg, "rate limit") || strings.Contains(msg, "abuse detection") {
		return "", ErrRateLimited
	}
	return msg, nil
}

func fetchStatus(ctx context.Context, client *sources.Client, path string, result any) (missing bool, err error) {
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
	case 403:
		msg, err := forbiddenReason(resp)
		if err == ErrRateLimited {
			client.Pause(resp.Header)
			return false, err
		}
		if err != nil {
			return false, issues.ErrIncomplete
		}
		if strings.Contains(msg, "repository access blocked") {
			return true, nil
		}
		// A permission error for this token cannot establish public availability.
		return false, fmt.Errorf("GitHub denied access to this resource")
	case 200:
		return false, decodeResponse(resp.Body, result)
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
	var hit SearchIssue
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
		// A redirect can identify a public repository by its new name.
		// The missing issue is the only row we can retire in that case.
		if repo.Visibility != "public" || repo.ID <= 0 {
			return issues.Issue{}, issues.ErrIncomplete
		}
		return unavailable, nil
	}
	canonical := parseIssueURL(hit.HTMLURL)
	body, complete := hit.content()
	if canonical == nil || !complete || hit.ID <= 0 || (hit.Number != 0 && strconv.Itoa(hit.Number) != canonical[2]) {
		return issues.Issue{}, issues.ErrIncomplete
	}
	// A reused owner/repo and issue number may identify an unrelated issue.
	if hit.ID != id {
		return unavailable, nil
	}
	item := issues.Issue{
		Reference: ref, GitHubID: &hit.ID, Title: hit.Title, Body: body, State: hit.State, ClosedAt: hit.ClosedAt, Comments: hit.Comments,
	}
	item.URL, item.LookupKey = hit.HTMLURL, canonical[2]
	item.Tags = tagNames(hit.Labels)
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
		if project.ID != ref.Project.ID && (canonical[1] != ref.Project.Name || !strings.HasPrefix(ref.Project.ID, "path:")) {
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
	return issues.RecheckURL(context.Background(), provider{client: githubClient}, url)
}
