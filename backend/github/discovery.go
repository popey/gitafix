package github

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gitafix/issues"
	"gitafix/sources"
)

// Languages to search for when seeding
// These match the onboarding options in the frontend
var defaultLanguages = []string{
	"Python",
	"JavaScript",
	"TypeScript",
	"Rust",
	"Go",
	"Java",
	"Ruby",
	"C",   // "C / C++" in onboarding
	"C++", // "C / C++" in onboarding
	"C#",
	"PHP",
	"Swift",
	"Kotlin",
}

// SearchResult from GitHub search API
type SearchResult struct {
	Incomplete bool        `json:"incomplete_results"`
	Items      searchItems `json:"items"`
}

// A malformed issue must not discard other hits from a valid search page.
// publicHits checks the required fields and visibility of each decoded issue.
type searchItems []SearchIssue

func (items *searchItems) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return issues.ErrIncomplete
	}
	// Leave a zero value for malformed hits. publicHits reports the gap
	// without trusting a partially decoded record or losing valid siblings.
	*items = make(searchItems, len(raw))
	for i, entry := range raw {
		var hit SearchIssue
		if json.Unmarshal(entry, &hit) == nil {
			(*items)[i] = hit
		}
	}
	return nil
}

// SearchIssue is the GitHub issue payload shared by searches and lookups.
type SearchIssue struct {
	ID            int64           `json:"id"`
	Number        int             `json:"number"`
	State         issues.State    `json:"state"`
	Title         string          `json:"title"`
	Body          json.RawMessage `json:"body"`
	HTMLURL       string          `json:"html_url"`
	Labels        []Label         `json:"labels"`
	Comments      *int            `json:"comments"`
	ClosedAt      *time.Time      `json:"closed_at"`
	CreatedAt     time.Time       `json:"created_at"`
	RepositoryURL string          `json:"repository_url"`
}

// GitHub sends an explicit null for an issue without text. A missing
// field instead means we must not overwrite an existing description.
func (i SearchIssue) content() (string, bool) {
	var body string
	if strings.TrimSpace(i.Title) == "" || json.Unmarshal(i.Body, &body) != nil {
		return "", false
	}
	switch i.State {
	case issues.Open:
		return body, i.ClosedAt == nil
	case issues.Closed:
		return body, i.ClosedAt != nil && !i.ClosedAt.IsZero()
	}
	return "", false
}

type Label struct {
	Name string `json:"name"`
}

func tagNames(labels []Label) []string {
	if labels == nil {
		return nil
	}
	tags := make([]string, len(labels))
	for i, label := range labels {
		tags[i] = label.Name
	}
	return tags
}

type repoOwner struct {
	ID int64 `json:"id"`
}

type RepoInfo struct {
	ID              int64     `json:"id"`
	Owner           repoOwner `json:"owner"`
	Private         bool      `json:"private"`
	Visibility      string    `json:"visibility"`
	FullName        string    `json:"full_name"`
	Language        string    `json:"language"`
	StargazersCount *int      `json:"stargazers_count"`
	ForksCount      *int      `json:"forks_count"`
	Description     *string   `json:"description"`
	Fork            bool      `json:"fork"`
	Archived        bool      `json:"archived"`
}

// FetchIssuesForLanguages searches GitHub for beginner-friendly issues in specific languages
func FetchIssuesForLanguages(languages []string) error {
	return fetchIssuesForLanguages(context.Background(), githubClient, languages)
}

func fetchIssuesForLanguages(ctx context.Context, client *sources.Client, languages []string) error {
	if client == nil {
		return sources.ErrDisabled
	}
	return languageJob(client, languages).Discover(ctx).Err
}

func waitForDiscovery(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

// searchIssues queries GitHub search API for issues
func searchIssues(ctx context.Context, client *sources.Client, language, label string, limit int) (SearchResult, error) {
	// Build search query: language + label + open issues only
	query := fmt.Sprintf("language:%s label:\"%s\" state:open is:public is:issue", language, label)

	searchURL := fmt.Sprintf(
		"https://api.github.com/search/issues?q=%s&sort=created&order=desc&per_page=%d",
		url.QueryEscape(query),
		limit,
	)

	return searchPage(ctx, client, searchURL)
}

// Known repositories use both spellings, with at most ten results per label.
// publicHits deduplicates both pages before requesting project metadata.
func fetchRepoGoodFirstIssues(ctx context.Context, client *sources.Client, repo string, limit int) ([]SearchIssue, error) {
	if !repoNamePattern.MatchString(repo) {
		return nil, issues.ErrIncomplete
	}
	var hits []SearchIssue
	var failed error
	for n, label := range []string{"good-first-issue", `"good first issue"`} {
		if n > 0 {
			if err := waitForDiscovery(ctx, 2*time.Second); err != nil {
				return nil, err
			}
		}
		if search := lastSearchRateLimit.Load(); search != nil && search.Remaining <= 1 && search.Reset.After(time.Now()) {
			if err := waitForDiscovery(ctx, time.Until(search.Reset)+time.Second); err != nil {
				return nil, err
			}
		}
		query := fmt.Sprintf("repo:%s is:public is:issue is:open label:%s", repo, label)
		size := min(10, limit-len(hits))
		raw := fmt.Sprintf("https://api.github.com/search/issues?q=%s&per_page=%d", url.QueryEscape(query), size)
		page, err := searchPage(ctx, client, raw)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == ErrRateLimited || lowBudget(lastSearchRateLimit.Load()) {
				return nil, ErrRateLimited
			}
			// The two labels are independent. Keep results from either one.
			failed = err
			continue
		}
		hits = append(hits, page.Items[:min(len(page.Items), size)]...)
		if len(hits) >= limit {
			break
		}
	}
	if len(hits) == 0 {
		return nil, failed
	}
	return hits, nil
}

// Distinguish throttling from a denial for just one resource.
func rateLimited(resp *http.Response) bool {
	if resp.StatusCode == http.StatusForbidden {
		_, err := forbiddenReason(resp)
		return err == ErrRateLimited
	}
	return resp.StatusCode == http.StatusTooManyRequests
}

func searchPage(ctx context.Context, client *sources.Client, searchURL string) (SearchResult, error) {
	resp, err := request(ctx, client, searchURL)
	if err != nil {
		return SearchResult{}, err
	}
	defer resp.Body.Close()

	// Track search API rate limit
	updateRateLimit(resp, "search")

	if rateLimited(resp) {
		client.Pause(resp.Header)
		return SearchResult{}, ErrRateLimited
	}
	if resp.StatusCode != 200 {
		return SearchResult{}, fmt.Errorf("search API returned status %d", resp.StatusCode)
	}

	var result SearchResult
	if err := decodeResponse(resp.Body, &result); err != nil {
		return SearchResult{}, err
	}

	// incomplete_results describes search coverage. Returned hits still
	// carry the usual issue data and pass through the same checks.
	if result.Items == nil {
		return SearchResult{}, issues.ErrIncomplete
	}
	return result, nil
}

func (repo RepoInfo) public(expected string) bool {
	return repo.Visibility == "public" && !repo.Private &&
		(repo.FullName == "" || strings.EqualFold(repo.FullName, expected))
}

var repoNamePattern = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)

// extractRepoName gets "owner/repo" from repository_url
func extractRepoName(repoURL string) string {
	// Format: https://api.github.com/repos/owner/repo
	repo, ok := strings.CutPrefix(repoURL, "https://api.github.com/repos/")
	if ok && repoNamePattern.MatchString(repo) && sources.ValidAPIURL("github", repoURL) {
		return repo
	}
	return ""
}

// fetchRepoInfo gets repository metadata
func fetchRepoInfo(ctx context.Context, client *sources.Client, repo string) (RepoInfo, error) {
	repoURL := fmt.Sprintf("https://api.github.com/repos/%s", repo)

	resp, err := request(ctx, client, repoURL)
	if err != nil {
		return RepoInfo{}, err
	}
	defer resp.Body.Close()

	// Track core API rate limit
	updateRateLimit(resp, "core")

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone, http.StatusUnavailableForLegalReasons:
		return RepoInfo{}, nil
	case http.StatusForbidden:
		msg, err := forbiddenReason(resp)
		if err == ErrRateLimited {
			client.Pause(resp.Header)
			return RepoInfo{}, err
		}
		if strings.Contains(msg, "repository access blocked") {
			return RepoInfo{}, nil
		}
		return RepoInfo{}, issues.ErrIncomplete
	default:
		return RepoInfo{}, issues.ErrIncomplete
	}
	var info RepoInfo
	if err := decodeResponse(resp.Body, &info); err != nil {
		if ctx.Err() == nil {
			log.Printf("Skipping %s: could not decode repository metadata: %v", repo, err)
		}
		return RepoInfo{}, issues.ErrIncomplete
	}

	// Explicitly excluded projects need no further identity checks. A
	// successful but incomplete lookup is not an empty search result.
	if info.Private || info.Visibility == "private" || info.Visibility == "internal" || info.Fork || info.Archived {
		return RepoInfo{}, nil
	}
	if _, ok := info.project(repo); !ok || !info.public(repo) {
		return RepoInfo{}, issues.ErrIncomplete
	}
	return info, nil
}

// A failed or skipped lookup must not overwrite a known count. The
// contributors endpoint uses one item per page, so the last page is the
// count. Without pagination only an actual empty list confirms zero.
func fetchContributorCount(ctx context.Context, client *sources.Client, repo string) (*int, error) {
	raw := fmt.Sprintf("https://api.github.com/repos/%s/contributors?per_page=1&anon=true", repo)
	resp, err := request(ctx, client, raw)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	updateRateLimit(resp, "core")
	if rateLimited(resp) {
		client.Pause(resp.Header)
		return nil, ErrRateLimited
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil
	}
	return contributorCount(resp), nil
}

func contributorCount(resp *http.Response) *int {
	var contributors []*struct{}
	if decodeResponse(resp.Body, &contributors) != nil || contributors == nil || len(contributors) > 1 ||
		(len(contributors) == 1 && contributors[0] == nil) {
		return nil
	}
	links := resp.Header.Get("Link")
	if links == "" {
		return new(len(contributors))
	}
	if len(contributors) == 0 {
		return nil
	}
	for _, link := range strings.Split(links, ",") {
		raw, relation, ok := strings.Cut(link, ";")
		if !ok || strings.TrimSpace(relation) != `rel="last"` {
			continue
		}
		raw = strings.TrimSpace(raw)
		if !strings.HasPrefix(raw, "<") || !strings.HasSuffix(raw, ">") {
			return nil
		}
		raw = raw[1 : len(raw)-1]
		if !sources.ValidAPIURL("github", raw) {
			return nil
		}
		last, _ := url.Parse(raw)
		q := last.Query()
		count, err := strconv.Atoi(q.Get("page"))
		if err != nil || count < 1 || q.Get("per_page") != "1" || !strings.HasSuffix(last.Path, "/contributors") {
			return nil
		}
		return &count
	}
	return nil
}

// A provider is configured for a single bounded search. Both the ordinary
// language/label searches and the known-repository searches use this adapter.
type provider struct {
	client                *sources.Client
	language, label, repo string
}

func (provider) Source() issues.Source {
	return issues.Source{Platform: "github", Host: "github.com"}
}

func (p provider) Discover(ctx context.Context, q issues.Discovery) ([]issues.Issue, error) {
	var hits []SearchIssue
	var err error
	if p.repo != "" {
		hits, err = fetchRepoGoodFirstIssues(ctx, p.client, p.repo, q.Limit)
	} else {
		if lowBudget(lastSearchRateLimit.Load()) {
			return nil, ErrRateLimited
		}
		var result SearchResult
		result, err = searchIssues(ctx, p.client, p.language, p.label, q.Limit)
		if result.Incomplete {
			q.Partial(issues.ErrIncomplete)
		}
		hits = result.Items
	}
	if err != nil {
		return nil, err
	}
	return p.publicHits(ctx, q, hits)
}

// Pace only scheduled discovery. Every actual request still passes the
// rolling limiter, and upstream reserves may have changed during the wait.
func (p provider) waitForMetadata(ctx context.Context) error {
	if p.repo == "" {
		if delay := p.client.BudgetDelay(); delay > 0 {
			if err := waitForDiscovery(ctx, delay); err != nil {
				return err
			}
		}
	}
	if lowBudget(lastCoreRateLimit.Load()) || p.client.Paused() {
		return ErrRateLimited
	}
	return ctx.Err()
}

func (p provider) publicHits(ctx context.Context, q issues.Discovery, hits []SearchIssue) ([]issues.Issue, error) {
	var batch []issues.Issue
	metadata := make(map[string]RepoInfo)
	contributors := make(map[string]*int)
	seen := make(map[int64]bool)
	for _, hit := range hits[:min(len(hits), q.Limit)] {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if lowBudget(lastCoreRateLimit.Load()) || p.client.Paused() {
			q.Partial(ErrRateLimited)
			break
		}
		parts := parseIssueURL(hit.HTMLURL)
		body, complete := hit.content()
		if hit.ID <= 0 || parts == nil || parts[1] != extractRepoName(hit.RepositoryURL) ||
			strconv.Itoa(hit.Number) != parts[2] || hit.CreatedAt.IsZero() || hit.State != issues.Open ||
			!complete || (p.repo != "" && !strings.EqualFold(parts[1], p.repo)) {
			q.Partial(issues.ErrIncomplete)
			continue
		}
		if seen[hit.ID] {
			continue
		}
		seen[hit.ID] = true
		repo := parts[1]
		id := strconv.FormatInt(hit.ID, 10)
		cached, err := q.CachedProject(id)
		if err != nil {
			return nil, err
		}
		item := issues.Issue{
			Reference: issues.Reference{Source: p.Source(), ExternalID: id, LookupKey: parts[2], URL: hit.HTMLURL, Project: cached},
			State:     issues.Open, GitHubID: &hit.ID, Title: hit.Title, Body: body, CreatedAt: hit.CreatedAt,
			Tags: tagNames(hit.Labels), Comments: hit.Comments,
		}

		// Anonymous hits independently confirm public access. A token may
		// see private data, so check visibility even on known projects.
		known := cached.Name == repo && native(cached)
		if !known || p.client.Authenticated() {
			info, ok := metadata[repo]
			if !ok {
				if err = p.waitForMetadata(ctx); err == nil {
					info, err = fetchRepoInfo(ctx, p.client, repo)
				}
				if err != nil {
					q.Partial(err)
					if err == ErrRateLimited {
						break
					}
				}
				metadata[repo] = info
			}
			project, ok := info.project(repo)
			if !ok || !info.public(repo) || info.Fork || info.Archived {
				continue
			}
			item.Project = project
			known = known && cached == project
			if !known {
				// A search language is a hint for a new issue. Missing
				// metadata must not replace a known language on refresh.
				if cached.ID == "" && strings.TrimSpace(info.Language) == "" {
					info.Language = p.language
				}
				info.details(&item)
				// Share both successful and failed lookups across this batch.
				if _, tried := contributors[repo]; !tried && ctx.Err() == nil && !lowBudget(lastCoreRateLimit.Load()) {
					if err = p.waitForMetadata(ctx); err == nil {
						contributors[repo], err = fetchContributorCount(ctx, p.client, repo)
					}
					// Contributor data is optional. Even a throttle on the
					// last hit must defer this run and keep verified issues.
					if err == ErrRateLimited {
						q.Partial(err)
						return append(batch, item), nil
					}
					if err := waitForDiscovery(ctx, 100*time.Millisecond); err != nil {
						return nil, err
					}
				}
				item.Contributors = contributors[repo]
			}
		}
		batch = append(batch, item)
	}
	return batch, ctx.Err()
}
