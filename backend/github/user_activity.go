package github

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitafix/database"
	"gitafix/sources"
)

// Relationship types for user_known_repos
const (
	RelationshipStarred     = "starred"
	RelationshipForked      = "forked"
	RelationshipOwned       = "owned"
	RelationshipContributed = "contributed" // PRs merged/opened
)

// PRSearchResult represents search results for PRs
type PRSearchResult struct {
	Items []struct {
		RepositoryURL string `json:"repository_url"`
		State         string `json:"state"`
		CreatedAt     string `json:"created_at"`
	} `json:"items"`
	TotalCount int `json:"total_count"`
}

// All activity refreshes finish with the same anonymous search quota.
// Defer the whole refresh so feed requests don't repeat the two core reads.
// Authenticated searches and issue validation have independent quotas.
var activityPause struct {
	sync.Mutex
	until time.Time
}

func activityPaused() bool {
	activityPause.Lock()
	defer activityPause.Unlock()
	return time.Now().Before(activityPause.until)
}

func pauseActivity(header http.Header) error {
	now := time.Now()
	seconds, err := strconv.ParseUint(header.Get("Retry-After"), 10, 64)
	if err != nil {
		seconds = 0
	}
	if header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil && reset > now.Unix() {
			seconds = max(seconds, uint64(reset-now.Unix()))
		}
	}
	if seconds == 0 {
		seconds = 60
	}
	// Cap the pause at one hour before converting to a duration.
	delay := time.Hour
	if seconds < 3600 {
		delay = time.Duration(seconds) * time.Second
	}
	until := now.Add(delay)
	activityPause.Lock()
	if until.After(activityPause.until) {
		activityPause.until = until
	}
	activityPause.Unlock()
	return ErrRateLimited
}

// FetchUserActivity fetches all GitHub activity for a user and stores known repos
func FetchUserActivity(userID string, username string) error {
	if githubClient == nil {
		return sources.ErrDisabled
	}
	if username == "" {
		return fmt.Errorf("username is empty")
	}
	if activityPaused() {
		return ErrRateLimited
	}

	client := githubClient

	// 1. Fetch starred repos
	starred, err := fetchStarredRepos(client, username)
	if err == ErrRateLimited {
		return err
	}
	if err != nil {
		log.Println("Warning: Failed to fetch starred repos")
	} else {
		for _, repo := range starred {
			if repo.public(client) && !repo.Archived && repoNamePattern.MatchString(repo.FullName) {
				if err := storeKnownRepo(userID, repo.FullName, repo.ID, repo.Owner.ID, RelationshipStarred); err != nil {
					log.Printf("Warning: Failed to store starred repo %s: %v", repo.FullName, err)
				}
			}
		}
	}

	// 2. Fetch user's own repos (to find forks)
	userRepos, err := fetchUserOwnRepos(client, username)
	if err == ErrRateLimited {
		return err
	}
	if err != nil {
		log.Println("Warning: Failed to fetch user repos")
	} else {
		for _, repo := range userRepos {
			if !repo.public(client) || repo.Archived || !repoNamePattern.MatchString(repo.FullName) {
				continue
			}
			rel := RelationshipOwned
			if repo.Fork {
				rel = RelationshipForked
			}
			if err := storeKnownRepo(userID, repo.FullName, repo.ID, repo.Owner.ID, rel); err != nil {
				log.Printf("Warning: Failed to store user repo %s: %v", repo.FullName, err)
			}
		}
	}

	// 3. Fetch PRs the user has authored (last 2 years, including closed)
	contributedRepos, err := fetchContributedRepos(client, username)
	if err == ErrRateLimited {
		return err
	}
	if err != nil {
		log.Println("Warning: Failed to fetch contributed repos")
	} else {
		for _, repoName := range contributedRepos {
			if err := storeKnownRepo(userID, repoName, 0, 0, RelationshipContributed); err != nil {
				log.Printf("Warning: Failed to store contributed repo %s: %v", repoName, err)
			}
		}
	}

	// Update the fetch timestamp
	_, err = database.DB.Exec(
		`UPDATE user_preferences SET github_activity_fetched_at = ? WHERE user_id = ?`,
		time.Now(), userID,
	)
	if err != nil {
		log.Printf("Warning: Failed to update github_activity_fetched_at: %v", err)
	}

	LogRateLimits("User Activity Fetch")

	return nil
}

// fetchStarredRepos fetches repos starred by the user (up to 100)
func fetchStarredRepos(client *sources.Client, username string) ([]GitHubRepo, error) {
	apiURL := fmt.Sprintf("https://api.github.com/users/%s/starred?per_page=100", username)

	resp, err := request(context.Background(), client, apiURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	updateRateLimit(resp, "core")

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("user %s not found", username)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned status %d", resp.StatusCode)
	}

	var repos []GitHubRepo
	if err := json.NewDecoder(resp.Body).Decode(&repos); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return repos, nil
}

// fetchUserOwnRepos fetches repos owned by the user (up to 100)
func fetchUserOwnRepos(client *sources.Client, username string) ([]GitHubRepo, error) {
	apiURL := fmt.Sprintf("https://api.github.com/users/%s/repos?per_page=100&sort=updated", username)

	resp, err := request(context.Background(), client, apiURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	updateRateLimit(resp, "core")

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("user %s not found", username)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned status %d", resp.StatusCode)
	}

	var repos []GitHubRepo
	if err := json.NewDecoder(resp.Body).Decode(&repos); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return repos, nil
}

// fetchContributedRepos finds repos where user has opened PRs (last 2 years, including closed)
func fetchContributedRepos(client *sources.Client, username string) ([]string, error) {
	// Search for PRs authored by user in the last 2 years
	// Include both open and closed/merged PRs
	twoYearsAgo := time.Now().AddDate(-2, 0, 0).Format("2006-01-02")
	query := fmt.Sprintf("author:%s is:public type:pr created:>%s", username, twoYearsAgo)

	searchURL := fmt.Sprintf("https://api.github.com/search/issues?q=%s&per_page=100", url.QueryEscape(query))

	// PR search returns a repository URL without visibility metadata.
	// Anonymous search avoids one extra lookup per distinct repository.
	resp, err := client.GetAnonymous(context.Background(), searchURL)
	if err == sources.ErrBudget {
		return nil, pauseActivity(nil)
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Do not replace the token's quota observation with the anonymous one.
	if !client.Authenticated() {
		updateRateLimit(resp, "search")
	}
	limited := resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""
	if resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusForbidden && limited) {
		return nil, pauseActivity(resp.Header)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub search API returned status %d", resp.StatusCode)
	}

	var result PRSearchResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode search response: %w", err)
	}

	// Extract unique repo names from repository URLs
	// repository_url looks like: https://api.github.com/repos/owner/repo
	repoSet := make(map[string]bool)
	for _, item := range result.Items {
		repoName := extractRepoName(item.RepositoryURL)
		if repoName != "" {
			repoSet[repoName] = true
		}
	}

	repos := make([]string, 0, len(repoSet))
	for repo := range repoSet {
		repos = append(repos, repo)
	}

	return repos, nil
}

// Starred and owned repository responses carry native IDs. PR search only
// supplies a path, so reuse a known ID before falling back to a provisional key.
func storeKnownRepo(userID, repo string, id, ownerID int64, relationship string) error {
	tx, err := database.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var targetID string
	if id > 0 {
		targetID = strconv.FormatInt(id, 10)
		var namespaceID string
		if ownerID > 0 {
			namespaceID = strconv.FormatInt(ownerID, 10)
		}
		if err := promoteProject(context.Background(), tx, repo, targetID, namespaceID); err != nil {
			return err
		}
		// Even a project without any cached issues can be renamed or gain
		// an ID after a previous activity refresh.
		if _, err := tx.Exec(`UPDATE OR REPLACE user_known_repos SET target_id=?, repo_full_name=?
			WHERE user_id=? AND platform='github' AND host='github.com'
			AND target_id IN (?, 'path:' || lower(?)) AND (target_id<>? OR repo_full_name<>?)`,
			targetID, repo, userID, targetID, repo, targetID, repo); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO user_known_repos (user_id,repo_full_name,relationship,platform,host,target_id)
		VALUES (:user,:name,:relationship,'github','github.com',
		COALESCE(NULLIF(:id,''), (SELECT target_id FROM user_known_repos
			WHERE user_id=:user AND platform='github' AND host='github.com'
			AND repo_full_name=:name COLLATE NOCASE AND target_id NOT GLOB 'path:*'
			ORDER BY id DESC LIMIT 1), `+database.GitHubProjectTarget+`))
		ON CONFLICT DO UPDATE SET repo_full_name=excluded.repo_full_name`,
		sql.Named("user", userID), sql.Named("name", repo), sql.Named("relationship", relationship), sql.Named("id", targetID))
	if err != nil {
		return err
	}
	return tx.Commit()
}

// GetUserKnownRepos returns all repos a user knows about
func GetUserKnownRepos(userID string) ([]string, error) {
	rows, err := database.DB.Query(
		`SELECT DISTINCT repo_full_name COLLATE NOCASE FROM user_known_repos
		 WHERE user_id=? AND platform='github' AND host='github.com'`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var repos []string
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			continue
		}
		repos = append(repos, repo)
	}

	return repos, nil
}

// GetUserKnownReposForIssueFetch returns repos to fetch issues from, excluding user's own repos
// We exclude "owned" repos since users don't need to "discover" their own issues
func GetUserKnownReposForIssueFetch(userID string) ([]string, error) {
	rows, err := database.DB.Query(
		`SELECT DISTINCT k.repo_full_name COLLATE NOCASE FROM user_known_repos k
		 WHERE k.user_id=? AND k.platform='github' AND k.host='github.com'
		 AND NOT EXISTS (SELECT 1 FROM user_known_repos own WHERE own.user_id=k.user_id
			AND own.platform=k.platform AND own.host=k.host AND own.target_id=k.target_id AND own.relationship=?)`,
		userID, RelationshipOwned,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var repos []string
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			continue
		}
		repos = append(repos, repo)
	}

	return repos, nil
}

// FetchIssuesFromKnownRepos fetches "good first issue" labeled issues from user's known repos
// Uses GetUserKnownReposForIssueFetch to exclude user's own repos
func FetchIssuesFromKnownRepos(userID string) error {
	if githubClient == nil {
		return sources.ErrDisabled
	}
	repos, err := GetUserKnownReposForIssueFetch(userID)
	if err != nil {
		return fmt.Errorf("failed to get known repos: %w", err)
	}

	if len(repos) == 0 {
		return nil
	}

	client := githubClient

	var totalIssues int
	var requestCount int
	for _, repoName := range repos {
		// Check search rate limit before each request
		// Search API: 30 requests/minute - need ~2 seconds between requests
		if search := lastSearchRateLimit.Load(); search != nil && search.Remaining <= 1 && search.Reset.After(time.Now()) {
			waitTime := time.Until(search.Reset) + time.Second
			log.Printf("Search API rate limit nearly exhausted, waiting %v", waitTime)
			time.Sleep(waitTime)
		}

		issues, err := fetchRepoGoodFirstIssues(client, repoName)
		if err != nil {
			if err == ErrRateLimited {
				return err
			}
			// If we hit 403, wait for rate limit reset
			if search := lastSearchRateLimit.Load(); strings.Contains(err.Error(), "403") && search != nil {
				waitTime := time.Until(search.Reset) + time.Second
				if waitTime > 0 {
					log.Printf("Search API rate limited, waiting %v before retry", waitTime)
					time.Sleep(waitTime)
					// Retry this repo
					issues, err = fetchRepoGoodFirstIssues(client, repoName)
					if err != nil {
						log.Printf("Warning: Failed to fetch issues from %s after retry: %v", repoName, err)
						continue
					}
				} else {
					log.Printf("Warning: Failed to fetch issues from %s: %v", repoName, err)
					continue
				}
			} else {
				log.Printf("Warning: Failed to fetch issues from %s: %v", repoName, err)
				continue
			}
		}

		// Store using existing function pattern
		stored := storeSearchResults(context.Background(), client, issues, "")
		totalIssues += stored

		requestCount++
		// Log progress every 50 repos
		if requestCount%50 == 0 {
			log.Printf("Progress: fetched from %d/%d repos, %d issues so far", requestCount, len(repos), totalIssues)
		}

		// Respect rate limit: 30 requests/minute = 1 request per 2 seconds
		time.Sleep(2 * time.Second)
	}

	LogRateLimits("Known Repos Issue Fetch")

	return nil
}

// fetchRepoGoodFirstIssues fetches beginner-friendly labeled issues from a specific repo
// Makes two queries: one for dash-style labels (good-first-issue) and one for space-style labels (good first issue)
// GitHub Search API doesn't support OR syntax with parentheses, so we query separately and merge
func fetchRepoGoodFirstIssues(client *sources.Client, repoName string) ([]SearchIssue, error) {
	// Label styles to search for - GitHub repos use different conventions
	// Style 1: dashes (good-first-issue, help-wanted)
	// Style 2: spaces (good first issue, help wanted)
	labelQueries := []string{
		fmt.Sprintf("repo:%s is:public is:issue is:open label:good-first-issue", repoName),
		fmt.Sprintf("repo:%s is:public is:issue is:open label:\"good first issue\"", repoName),
	}

	seenIDs := make(map[int64]bool)
	var allIssues []SearchIssue

	for i, query := range labelQueries {
		// Respect rate limit between queries (30 req/min = 2 seconds per request)
		if i > 0 {
			time.Sleep(2 * time.Second)
		}

		// Check rate limit before request
		if search := lastSearchRateLimit.Load(); search != nil && search.Remaining <= 1 && search.Reset.After(time.Now()) {
			waitTime := time.Until(search.Reset) + time.Second
			log.Printf("Search API rate limit nearly exhausted, waiting %v", waitTime)
			time.Sleep(waitTime)
		}

		searchURL := fmt.Sprintf("https://api.github.com/search/issues?q=%s&per_page=10", url.QueryEscape(query))

		resp, err := request(context.Background(), client, searchURL)
		if err == ErrRateLimited {
			return nil, err
		}
		if err != nil {
			continue // Try next label style
		}

		updateRateLimit(resp, "search")

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue // Try next label style
		}

		var result SearchResult
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			resp.Body.Close()
			continue
		}
		resp.Body.Close()

		// Dedupe by issue ID
		for _, issue := range result.Items {
			if !seenIDs[issue.ID] {
				seenIDs[issue.ID] = true
				allIssues = append(allIssues, issue)
			}
		}
	}

	return allIssues, nil
}

// Activity refresh thresholds
const (
	// How often to refresh GitHub activity for active users
	ActivityRefreshInterval = 7 * 24 * time.Hour // 7 days
	// Don't refresh GitHub data for users inactive longer than this
	UserInactiveThreshold = 30 * 24 * time.Hour // 30 days
)

// ShouldRefreshUserActivity checks if we should refresh a user's GitHub activity
// Returns true only if:
// 1. User has never had their activity fetched, OR activity is stale (>7 days)
// 2. AND user has been active recently (within 30 days)
func ShouldRefreshUserActivity(userID string) bool {
	if githubClient == nil || activityPaused() {
		return false
	}
	var fetchedAt, lastActiveAt *time.Time
	err := database.DB.QueryRow(
		`SELECT github_activity_fetched_at, last_active_at FROM user_preferences WHERE user_id = ?`,
		userID,
	).Scan(&fetchedAt, &lastActiveAt)

	if err != nil {
		return false // No preferences record, can't refresh
	}

	// Check if user is still active (visited within threshold)
	// If we've never recorded activity, assume they're active (new user)
	if lastActiveAt != nil && time.Since(*lastActiveAt) > UserInactiveThreshold {
		return false // User hasn't visited in a while, don't refresh
	}

	// Check if activity data is stale
	if fetchedAt == nil {
		return true // Never fetched
	}

	return time.Since(*fetchedAt) > ActivityRefreshInterval
}

// UpdateUserLastActive updates the last_active_at timestamp for a user
func UpdateUserLastActive(userID string) {
	_, err := database.DB.Exec(
		`UPDATE user_preferences SET last_active_at = ? WHERE user_id = ?`,
		time.Now(), userID,
	)
	if err != nil {
		log.Println("Warning: Failed to update last_active_at")
	}
}
