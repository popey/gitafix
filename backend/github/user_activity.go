package github

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"bugswipe/database"
)

// Relationship types for user_known_repos
const (
	RelationshipStarred     = "starred"
	RelationshipForked      = "forked"
	RelationshipOwned       = "owned"
	RelationshipContributed = "contributed" // PRs merged/opened
)

// StarredRepo represents a starred repository from GitHub API
type StarredRepo struct {
	FullName string `json:"full_name"`
	Fork     bool   `json:"fork"`
	Archived bool   `json:"archived"`
}


// PRSearchResult represents search results for PRs
type PRSearchResult struct {
	Items []struct {
		RepositoryURL string `json:"repository_url"`
		State         string `json:"state"`
		CreatedAt     string `json:"created_at"`
	} `json:"items"`
	TotalCount int `json:"total_count"`
}

// FetchUserActivity fetches all GitHub activity for a user and stores known repos
func FetchUserActivity(userID string, username string) error {
	if username == "" {
		return fmt.Errorf("username is empty")
	}

	log.Printf("Fetching GitHub activity for user %s (username: %s)", userID, username)

	client := &http.Client{Timeout: 30 * time.Second}
	token := os.Getenv("GITHUB_TOKEN")

	var totalRepos int

	// 1. Fetch starred repos
	starred, err := fetchStarredRepos(client, token, username)
	if err != nil {
		log.Printf("Warning: Failed to fetch starred repos for %s: %v", username, err)
	} else {
		for _, repo := range starred {
			if !repo.Archived {
				if err := storeKnownRepo(userID, repo.FullName, RelationshipStarred); err != nil {
					log.Printf("Warning: Failed to store starred repo %s: %v", repo.FullName, err)
				} else {
					totalRepos++
				}
			}
		}
		log.Printf("Found %d starred repos for %s", len(starred), username)
	}

	// 2. Fetch user's own repos (to find forks)
	userRepos, err := fetchUserOwnRepos(client, token, username)
	if err != nil {
		log.Printf("Warning: Failed to fetch user repos for %s: %v", username, err)
	} else {
		for _, repo := range userRepos {
			if repo.Archived {
				continue
			}
			rel := RelationshipOwned
			if repo.Fork {
				rel = RelationshipForked
			}
			if err := storeKnownRepo(userID, repo.FullName, rel); err != nil {
				log.Printf("Warning: Failed to store user repo %s: %v", repo.FullName, err)
			} else {
				totalRepos++
			}
		}
		log.Printf("Found %d user repos for %s", len(userRepos), username)
	}

	// 3. Fetch PRs the user has authored (last 2 years, including closed)
	contributedRepos, err := fetchContributedRepos(client, token, username)
	if err != nil {
		log.Printf("Warning: Failed to fetch contributed repos for %s: %v", username, err)
	} else {
		for _, repoName := range contributedRepos {
			if err := storeKnownRepo(userID, repoName, RelationshipContributed); err != nil {
				log.Printf("Warning: Failed to store contributed repo %s: %v", repoName, err)
			} else {
				totalRepos++
			}
		}
		log.Printf("Found %d repos with PRs from %s", len(contributedRepos), username)
	}

	// Update the fetch timestamp
	_, err = database.DB.Exec(
		`UPDATE user_preferences SET github_activity_fetched_at = ? WHERE user_id = ?`,
		time.Now(), userID,
	)
	if err != nil {
		log.Printf("Warning: Failed to update github_activity_fetched_at: %v", err)
	}

	log.Printf("Finished fetching GitHub activity for %s: %d total repo relationships stored", username, totalRepos)
	LogRateLimits("User Activity Fetch")

	return nil
}

// fetchStarredRepos fetches repos starred by the user (up to 100)
func fetchStarredRepos(client *http.Client, token, username string) ([]StarredRepo, error) {
	apiURL := fmt.Sprintf("https://api.github.com/users/%s/starred?per_page=100", username)

	req, _ := http.NewRequest("GET", apiURL, nil)
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	if token != "" {
		req.Header.Set("Authorization", "token "+token)
	}

	resp, err := client.Do(req)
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

	var repos []StarredRepo
	if err := json.NewDecoder(resp.Body).Decode(&repos); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	return repos, nil
}

// fetchUserOwnRepos fetches repos owned by the user (up to 100)
func fetchUserOwnRepos(client *http.Client, token, username string) ([]GitHubRepo, error) {
	apiURL := fmt.Sprintf("https://api.github.com/users/%s/repos?per_page=100&sort=updated", username)

	req, _ := http.NewRequest("GET", apiURL, nil)
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	if token != "" {
		req.Header.Set("Authorization", "token "+token)
	}

	resp, err := client.Do(req)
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
func fetchContributedRepos(client *http.Client, token, username string) ([]string, error) {
	// Search for PRs authored by user in the last 2 years
	// Include both open and closed/merged PRs
	twoYearsAgo := time.Now().AddDate(-2, 0, 0).Format("2006-01-02")
	query := fmt.Sprintf("author:%s type:pr created:>%s", username, twoYearsAgo)

	searchURL := fmt.Sprintf("https://api.github.com/search/issues?q=%s&per_page=100", url.QueryEscape(query))

	req, _ := http.NewRequest("GET", searchURL, nil)
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	if token != "" {
		req.Header.Set("Authorization", "token "+token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	updateRateLimit(resp, "search")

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

// storeKnownRepo stores a known repo relationship in the database
func storeKnownRepo(userID string, repoFullName, relationship string) error {
	_, err := database.DB.Exec(
		`INSERT OR IGNORE INTO user_known_repos (user_id, repo_full_name, relationship) VALUES (?, ?, ?)`,
		userID, repoFullName, relationship,
	)
	return err
}

// GetUserKnownRepos returns all repos a user knows about
func GetUserKnownRepos(userID string) ([]string, error) {
	rows, err := database.DB.Query(
		`SELECT DISTINCT repo_full_name FROM user_known_repos WHERE user_id = ?`,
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
		`SELECT DISTINCT repo_full_name FROM user_known_repos
		 WHERE user_id = ? AND relationship != ?`,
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
	repos, err := GetUserKnownReposForIssueFetch(userID)
	if err != nil {
		return fmt.Errorf("failed to get known repos: %w", err)
	}

	if len(repos) == 0 {
		log.Printf("No known repos for user %s, skipping issue fetch", userID)
		return nil
	}

	log.Printf("Fetching issues from %d known repos for user %s", len(repos), userID)

	client := &http.Client{Timeout: 30 * time.Second}
	token := os.Getenv("GITHUB_TOKEN")

	var totalIssues int
	var requestCount int
	for _, repoName := range repos {
		// Check search rate limit before each request
		// Search API: 30 requests/minute - need ~2 seconds between requests
		if lastSearchRateLimit != nil && lastSearchRateLimit.Remaining <= 1 && lastSearchRateLimit.Reset.After(time.Now()) {
			waitTime := time.Until(lastSearchRateLimit.Reset) + time.Second
			log.Printf("Search API rate limit nearly exhausted, waiting %v", waitTime)
			time.Sleep(waitTime)
		}

		issues, err := fetchRepoGoodFirstIssues(client, token, repoName)
		if err != nil {
			// If we hit 403, wait for rate limit reset
			if strings.Contains(err.Error(), "403") && lastSearchRateLimit != nil {
				waitTime := time.Until(lastSearchRateLimit.Reset) + time.Second
				if waitTime > 0 {
					log.Printf("Search API rate limited, waiting %v before retry", waitTime)
					time.Sleep(waitTime)
					// Retry this repo
					issues, err = fetchRepoGoodFirstIssues(client, token, repoName)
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
		stored := storeSearchResults(client, token, issues, "")
		totalIssues += stored

		requestCount++
		// Log progress every 50 repos
		if requestCount%50 == 0 {
			log.Printf("Progress: fetched from %d/%d repos, %d issues so far", requestCount, len(repos), totalIssues)
		}

		// Respect rate limit: 30 requests/minute = 1 request per 2 seconds
		time.Sleep(2 * time.Second)
	}

	log.Printf("Fetched %d issues from known repos for user %s", totalIssues, userID)
	LogRateLimits("Known Repos Issue Fetch")

	return nil
}

// fetchRepoGoodFirstIssues fetches beginner-friendly labeled issues from a specific repo
// Makes two queries: one for dash-style labels (good-first-issue) and one for space-style labels (good first issue)
// GitHub Search API doesn't support OR syntax with parentheses, so we query separately and merge
func fetchRepoGoodFirstIssues(client *http.Client, token, repoName string) ([]SearchIssue, error) {
	// Label styles to search for - GitHub repos use different conventions
	// Style 1: dashes (good-first-issue, help-wanted)
	// Style 2: spaces (good first issue, help wanted)
	labelQueries := []string{
		fmt.Sprintf("repo:%s is:issue is:open label:good-first-issue", repoName),
		fmt.Sprintf("repo:%s is:issue is:open label:\"good first issue\"", repoName),
	}

	seenIDs := make(map[int64]bool)
	var allIssues []SearchIssue

	for i, query := range labelQueries {
		// Respect rate limit between queries (30 req/min = 2 seconds per request)
		if i > 0 {
			time.Sleep(2 * time.Second)
		}

		// Check rate limit before request
		if lastSearchRateLimit != nil && lastSearchRateLimit.Remaining <= 1 && lastSearchRateLimit.Reset.After(time.Now()) {
			waitTime := time.Until(lastSearchRateLimit.Reset) + time.Second
			log.Printf("Search API rate limit nearly exhausted, waiting %v", waitTime)
			time.Sleep(waitTime)
		}

		searchURL := fmt.Sprintf("https://api.github.com/search/issues?q=%s&per_page=10", url.QueryEscape(query))

		req, _ := http.NewRequest("GET", searchURL, nil)
		req.Header.Set("Accept", "application/vnd.github.v3+json")
		if token != "" {
			req.Header.Set("Authorization", "token "+token)
		}

		resp, err := client.Do(req)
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
		log.Printf("Warning: Failed to update last_active_at for user %s: %v", userID, err)
	}
}
