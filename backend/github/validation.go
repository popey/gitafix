package github

import (
	"context"
	"database/sql"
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

const cachedColumns = `id,github_id,repo,url,project_id,namespace_id,lookup_key`

type cachedIssue struct {
	id, githubID                                 int64
	repo, url, projectID, namespaceID, lookupKey string
	card                                         *models.Issue // Only set when checking a card about to be shown.
}

func (i *cachedIssue) dest() []any {
	return []any{&i.id, &i.githubID, &i.repo, &i.url, &i.projectID, &i.namespaceID, &i.lookupKey}
}

// Match the snapshot that was checked before going out to the network.
// A search or another validation may have moved this row in the meantime.
const checkedIssue = githubSource + ` AND id=? AND external_id=? AND project_id=? AND namespace_id=?
    AND repo=? AND lookup_key=? AND url=? AND state='open'`

func (i cachedIssue) args(values ...any) []any {
	return append(values, i.id, strconv.FormatInt(i.githubID, 10), i.projectID, i.namespaceID, i.repo, i.lookupKey, i.url)
}

func (i cachedIssue) unavailable(ctx context.Context, wholeProject bool) (bool, error) {
	const update = `UPDATE issues SET state='unavailable',last_checked_at=CURRENT_TIMESTAMP WHERE `
	if wholeProject {
		// Limit this to the verified project at the checked path. Another
		// row might already point to the project's new location.
		_, err := database.DB.ExecContext(ctx, update+githubSource+`
            AND state='open' AND repo=? COLLATE NOCASE
            AND project_id=(SELECT project_id FROM issues WHERE `+checkedIssue+`)`, i.args(i.repo)...)
		return true, err
	}
	_, err := database.DB.ExecContext(ctx, update+checkedIssue, i.args()...)
	return true, err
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

// Return true when the feed should be selected again. A repository can be
// renamed, or a single issue transferred. Only trust the original GitHub ID.
func revalidate(ctx context.Context, client *sources.Client, item cachedIssue) (bool, error) {
	parts := parseIssueURL(item.url)
	if parts == nil || parts[1] != item.repo || parts[2] != item.lookupKey {
		return false, fmt.Errorf("invalid cached issue location")
	}
	var issue struct {
		ID       int64      `json:"id"`
		URL      string     `json:"html_url"`
		State    string     `json:"state"`
		Title    string     `json:"title"`
		Body     string     `json:"body"`
		ClosedAt *time.Time `json:"closed_at"`
	}
	missing, err := fetchStatus(ctx, client, item.repo+"/issues/"+item.lookupKey, &issue)
	if err != nil {
		return false, err
	}
	if missing {
		// An inaccessible issue alone says nothing about the other issues.
		var repo RepoInfo
		gone, err := fetchStatus(ctx, client, item.repo, &repo)
		if err != nil {
			return false, err
		}
		if gone || repo.Private || repo.Visibility == "private" || repo.Visibility == "internal" {
			return item.unavailable(ctx, true)
		}
		// A redirect can identify a public repository by its new name.
		// The missing issue is the only row we can retire in that case.
		if repo.Visibility != "public" || repo.ID <= 0 {
			return false, fmt.Errorf("incomplete GitHub repository response")
		}
	}
	// A reused owner/repo and issue number may identify an unrelated issue.
	if missing || (issue.ID != 0 && issue.ID != item.githubID) {
		return item.unavailable(ctx, false)
	}
	canonical := parseIssueURL(issue.URL)
	if canonical == nil || issue.ID == 0 || issue.Title == "" || (issue.State != "open" && issue.State != "closed") {
		return false, fmt.Errorf("incomplete GitHub issue response")
	}
	var p project
	var target RepoInfo
	if client.Authenticated() || canonical[1] != item.repo || strings.HasPrefix(item.projectID, "path:") ||
		item.namespaceID == "" || strings.HasPrefix(item.namespaceID, "path:") {
		gone, err := fetchStatus(ctx, client, canonical[1], &target)
		if err != nil {
			return false, err
		}
		if gone || target.Private || target.Visibility == "private" || target.Visibility == "internal" {
			return item.unavailable(ctx, false)
		}
		var ok bool
		p, ok = target.project(canonical[1])
		if target.Visibility != "public" || !ok {
			return false, fmt.Errorf("incomplete GitHub repository response")
		}
	}
	human, confidence := detectHumanLanguage(issue.Title, issue.Body)
	tx, err := database.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// A transfer keeps the issue ID but changes the repository that
	// supplies language and ranking metadata. Set the new fallback before
	// inferring the task language. A legacy path can also be a rename,
	// so retain its known contributor count until a transfer is confirmed.
	if p.id != "" && p.id != item.projectID && (canonical[1] != item.repo || !strings.HasPrefix(item.projectID, "path:")) {
		_, err := tx.ExecContext(ctx, `UPDATE issues SET
            repo_language=COALESCE(NULLIF(?,''),CASE WHEN project_id='path:'||lower(repo) THEN COALESCE(repo_language,language) END,''),
            repo_stars=?,repo_forks=?,repo_description=?,
            repo_contributors=CASE WHEN project_id='path:'||lower(repo) THEN repo_contributors END WHERE `+checkedIssue,
			item.args(strings.TrimSpace(target.Language), target.StargazersCount, target.ForksCount, target.Description)...)
		if err != nil {
			return false, err
		}
	}
	var language string
	err = tx.QueryRowContext(ctx, `UPDATE issues SET state=?,closed_at=?,repo=?,url=?,lookup_key=?,
        project_id=COALESCE(NULLIF(?,''),project_id),namespace_id=COALESCE(NULLIF(?,''),namespace_id),
        namespace=COALESCE(NULLIF(?,''),namespace),project_url=COALESCE(NULLIF(?,''),project_url),
        last_checked_at=CURRENT_TIMESTAMP,`+refreshContent+` WHERE `+checkedIssue+` RETURNING language`,
		item.args(issue.State, issue.ClosedAt, canonical[1], issue.URL, canonical[2],
			p.id, p.namespaceID, p.namespace, p.url, issue.Title, issue.Body, human, confidence, issueLanguage(issue.Body))...).Scan(&language)
	if err == sql.ErrNoRows {
		// A concurrent refresh moved or closed this card.
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if p.id != "" {
		if err := promoteProject(ctx, tx, canonical[1], p.id, p.namespaceID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	card := item.card
	edited := card != nil && (card.Language != language || card.Title != issue.Title || card.Description != issue.Body)
	return issue.State != "open" || issue.URL != item.url || (p.id != "" && (p.id != item.projectID || p.namespaceID != item.namespaceID)) || edited, nil
}

// RecheckURL allows operators to investigate an exact cached link immediately.
func RecheckURL(url string) error {
	if githubClient == nil {
		return sources.ErrDisabled
	}
	var i cachedIssue
	err := database.DB.QueryRow("SELECT "+cachedColumns+" FROM issues WHERE "+githubSource+" AND url=? AND state='open'", url).Scan(i.dest()...)
	if err != nil {
		return err
	}
	_, err = revalidate(context.Background(), githubClient, i)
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

// Only a matching provisional path may become a native GitHub ID in place.
func unchangedOrPromoted(previous, current, name string) bool {
	if previous == current {
		return true
	}
	id, err := strconv.ParseInt(current, 10, 64)
	return name != "" && previous == "path:"+strings.ToLower(name) && err == nil && id > 0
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
		// An earlier check can promote every issue in this repository.
		// Use the resolved IDs only while the card still identifies the same
		// open issue at the original location.
		var projectID, namespaceID, namespace string
		err := database.DB.QueryRowContext(ctx, "SELECT project_id,namespace_id,namespace FROM issues WHERE "+githubSource+`
            AND id=? AND github_id=? AND repo=? AND lookup_key=? AND url=? AND state='open'`,
			i.ID, *i.GitHubID, i.Repo, i.LookupKey, i.URL).Scan(&projectID, &namespaceID, &namespace)
		if err == sql.ErrNoRows {
			changed = true
			continue
		}
		if err != nil {
			break
		}
		if projectID != i.ProjectID || namespaceID != i.NamespaceID {
			changed = true
			if !unchangedOrPromoted(i.ProjectID, projectID, i.Repo) || !unchangedOrPromoted(i.NamespaceID, namespaceID, namespace) {
				continue
			}
		}
		feedChecks.used++
		refresh, err := revalidate(ctx, githubClient, cachedIssue{
			id: i.ID, githubID: *i.GitHubID, repo: i.Repo, url: i.URL, projectID: projectID, namespaceID: namespaceID, lookupKey: i.LookupKey, card: &i,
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
