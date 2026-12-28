package github

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitafix/database"
	"gitafix/models"
)

var issuePath = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9-]+/[A-Za-z0-9_.-]+)/issues/([1-9][0-9]*)$`)

type cachedIssue struct {
	id, githubID int64
	repo, url    string
	card         *models.Issue // Only set when checking a card about to be shown.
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

func fetchStatus(ctx context.Context, client *http.Client, token, path string, result any) (missing bool, err error) {
	validationPause.Lock()
	paused := time.Now().Before(validationPause.until)
	validationPause.Unlock()
	if paused {
		return false, ErrRateLimited
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/"+path, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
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
func revalidate(ctx context.Context, client *http.Client, token string, item cachedIssue) (bool, error) {
	parts := issuePath.FindStringSubmatch(item.url)
	if parts == nil || parts[1] != item.repo {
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
	missing, err := fetchStatus(ctx, client, token, item.repo+"/issues/"+parts[2], &issue)
	if err != nil {
		return false, err
	}
	if missing {
		// An inaccessible issue alone says nothing about the other issues.
		var repo RepoInfo
		gone, err := fetchStatus(ctx, client, token, item.repo, &repo)
		if err != nil {
			return false, err
		}
		if gone || repo.Visibility == "private" || repo.Visibility == "internal" {
			_, err = database.DB.ExecContext(ctx, `UPDATE issues SET state='unavailable',last_checked_at=CURRENT_TIMESTAMP
    WHERE repo=? COLLATE NOCASE AND state='open'`, item.repo)
			return true, err
		}
	}
	// A reused owner/repo and issue number may identify an unrelated issue.
	if missing || (issue.ID != 0 && issue.ID != item.githubID) {
		_, err = database.DB.ExecContext(ctx, `UPDATE issues SET state='unavailable',last_checked_at=CURRENT_TIMESTAMP
   WHERE id=? AND url=? AND state='open'`, item.id, item.url)
		return true, err
	}
	canonical := issuePath.FindStringSubmatch(issue.URL)
	if canonical == nil || issue.ID == 0 || (issue.State != "open" && issue.State != "closed") {
		return false, fmt.Errorf("incomplete GitHub issue response")
	}
	if canonical[1] != item.repo {
		var target RepoInfo
		gone, err := fetchStatus(ctx, client, token, canonical[1], &target)
		if err != nil {
			return false, err
		}
		if gone || target.Visibility != "public" {
			_, err = database.DB.ExecContext(ctx, "UPDATE issues SET state='unavailable',last_checked_at=CURRENT_TIMESTAMP WHERE id=? AND url=? AND state='open'", item.id, item.url)
			return true, err
		}
	}
	if issue.Title == "" {
		return false, fmt.Errorf("missing GitHub issue title")
	}
	human, confidence := detectHumanLanguage(issue.Title, issue.Body)
	var language string
	err = database.DB.QueryRowContext(ctx, `UPDATE issues SET state=?,closed_at=?,repo=?,url=?,last_checked_at=CURRENT_TIMESTAMP,
  `+refreshContent+` WHERE id=? AND url=? AND state='open' RETURNING language`,
		issue.State, issue.ClosedAt, canonical[1], issue.URL,
		issue.Title, issue.Body, human, confidence, issueLanguage(issue.Body), item.id, item.url).Scan(&language)
	if err == sql.ErrNoRows {
		// A concurrent refresh moved or closed this card.
		return true, nil
	}
	card := item.card
	edited := card != nil && (card.Language != language || card.Title != issue.Title || card.Description != issue.Body)
	return issue.State != "open" || issue.URL != item.url || edited, err
}

// RecheckURL allows operators to investigate an exact cached link immediately.
func RecheckURL(url string) error {
	var i cachedIssue
	err := database.DB.QueryRow("SELECT id,github_id,repo,url FROM issues WHERE url=? AND state='open'", url).Scan(&i.id, &i.githubID, &i.repo, &i.url)
	if err != nil {
		return err
	}
	_, err = revalidate(context.Background(), &http.Client{Timeout: 10 * time.Second}, os.Getenv("GITHUB_TOKEN"), i)
	return err
}

// Only production workers enable opportunistic checks. Serialize them and
// bound both request latency and extra quota use across all visitors.
var feedChecks struct {
	sync.Mutex
	token string
	reset time.Time
	used  int
}

func RefreshStale(ctx context.Context, batch []models.Issue, stale map[int64]bool) bool {
	if !feedChecks.TryLock() {
		return false
	}
	defer feedChecks.Unlock()
	if feedChecks.token == "" {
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
		refresh, err := revalidate(ctx, http.DefaultClient, feedChecks.token, cachedIssue{i.ID, *i.GitHubID, i.Repo, i.URL, &i})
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
