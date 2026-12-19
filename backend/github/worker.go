package github

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"gitafix/database"
)

// IssueState represents the state of a GitHub issue
type IssueState struct {
	State    string    `json:"state"`
	ClosedAt time.Time `json:"closed_at"`
}

// StartWorkers starts background goroutines for issue validation and fetching
func StartWorkers(validateInterval, fetchInterval time.Duration) {
	// Validation worker - runs frequently to remove closed issues
	go func() {
		// Run immediately on startup
		validateIssues()

		ticker := time.NewTicker(validateInterval)
		defer ticker.Stop()

		for range ticker.C {
			validateIssues()
		}
	}()
	log.Printf("Issue validation worker started (interval: %v)", validateInterval)

	// Fetch worker - runs less frequently to add new issues
	go func() {
		// Don't run immediately - let the initial seed complete first
		// Wait for first interval before fetching
		ticker := time.NewTicker(fetchInterval)
		defer ticker.Stop()

		for range ticker.C {
			fetchNewIssues()
		}
	}()
	log.Printf("Issue fetch worker started (interval: %v)", fetchInterval)
}

// Keep a margin for interactive requests until GitHub resets the quota.
func lowBudget(limit *RateLimitInfo) bool {
	return limit != nil && limit.Reset.After(time.Now()) && limit.Remaining <= max(2, limit.Limit/10)
}

// fetchNewIssues fetches fresh issues from GitHub to replenish the pool
func fetchNewIssues() {
	log.Println("Starting issue fetch run...")

	// Get current count
	var before int
	database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE COALESCE(state, 'open') = 'open'").Scan(&before)

	// Fetch new issues (this will INSERT OR IGNORE, so duplicates are fine)
	if err := FetchAndStoreIssues(); err != nil {
		log.Printf("Error fetching new issues: %v", err)
		return
	}

	var after int
	database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE COALESCE(state, 'open') = 'open'").Scan(&after)

	log.Printf("Issue fetch complete: %d open issues (added %d new)", after, after-before)
}

const validationQueue = `
 WITH recent AS (
   SELECT id FROM issues
   WHERE state='open' AND created_at>=datetime('now','-30 days')
    AND COALESCE(last_checked_at,fetched_at)<datetime('now','-24 hours')
   ORDER BY COALESCE(last_checked_at,fetched_at) LIMIT 50
 ), oldest AS (
   SELECT id FROM issues WHERE state='open'
    AND COALESCE(last_checked_at,fetched_at)<datetime('now','-24 hours')
    AND id NOT IN (SELECT id FROM recent)
   ORDER BY COALESCE(last_checked_at,fetched_at) LIMIT 100
 )
 SELECT id,repo,url FROM issues WHERE id IN (SELECT id FROM recent)
 UNION ALL
 SELECT id,repo,url FROM issues WHERE id IN (SELECT id FROM oldest)
 LIMIT 100`

// validateIssues checks a batch of issues and updates their state
func validateIssues() {
	log.Println("Starting issue validation run...")

	// First, delete issues that have been closed for more than 24 hours
	deleteOldClosedIssues()

	// Split the quota between the default 30-day feed and older issues.
	// The oldest-check queue prevents popular languages starving the rest.
	rows, err := database.DB.Query(validationQueue)
	if err != nil {
		log.Printf("Error fetching issues to validate: %v", err)
		return
	}
	defer rows.Close()

	type issueToCheck struct {
		id   int64
		repo string
		url  string
	}

	var issues []issueToCheck
	for rows.Next() {
		var i issueToCheck
		if err := rows.Scan(&i.id, &i.repo, &i.url); err != nil {
			continue
		}
		issues = append(issues, i)
	}

	if len(issues) == 0 {
		log.Println("No issues to validate")
		return
	}

	log.Printf("Validating %d issues...", len(issues))

	client := &http.Client{Timeout: 10 * time.Second}
	token := os.Getenv("GITHUB_TOKEN")

	closedCount := 0
	checkedCount := 0
	rateLimitHits := 0
	backoffDelay := 1 * time.Second // Start with 1 second between requests

	for _, issue := range issues {
		if lowBudget(lastCoreRateLimit.Load()) {
			log.Println("Pausing validation to preserve GitHub quota")
			break
		}
		// Extract issue number from URL
		// Format: https://github.com/owner/repo/issues/123
		issueNumber := extractIssueNumber(issue.url)
		if issueNumber == "" {
			continue
		}

		// Check issue state via GitHub API
		state, err := checkIssueState(client, token, issue.repo, issueNumber)
		if err != nil {
			if err == ErrRateLimited {
				rateLimitHits++
				// Exponential backoff: double the delay on each rate limit hit
				backoffDelay = backoffDelay * 2
				if backoffDelay > 5*time.Minute {
					backoffDelay = 5 * time.Minute // Cap at 5 minutes
				}
				log.Printf("Rate limited! Backing off for %v (hit #%d)", backoffDelay, rateLimitHits)
				time.Sleep(backoffDelay)

				// If we've hit rate limits 3+ times, abort this validation run
				if rateLimitHits >= 3 {
					log.Printf("Too many rate limit hits (%d), aborting validation run", rateLimitHits)
					break
				}
				continue
			}
			log.Printf("Error checking issue %d: %v", issue.id, err)
			// Avoid marking errors as fresh or spinning on a failed upstream.
			time.Sleep(time.Second)
			continue
		}

		// Successful request - reset backoff to base rate
		backoffDelay = 1 * time.Second
		checkedCount++

		if state.State == "closed" {
			// Mark as closed
			_, err := database.DB.Exec(`
				UPDATE issues SET state = 'closed', closed_at = ?, last_checked_at = ? WHERE id = ?
			`, state.ClosedAt, time.Now(), issue.id)
			if err != nil {
				log.Printf("Error updating issue %d state: %v", issue.id, err)
			} else {
				closedCount++
			}
		} else {
			// Update last checked time
			database.DB.Exec(`UPDATE issues SET last_checked_at = ? WHERE id = ?`, time.Now(), issue.id)
		}

		// Rate limit: 1 second between requests to stay well under limits
		// GitHub allows 5000 requests/hour with token = ~1.4/sec
		// Being conservative to leave room for other API usage
		time.Sleep(1 * time.Second)
	}

	if checkedCount > 0 {
		if _, err := database.DB.Exec("INSERT OR REPLACE INTO worker_status(name,last_success) VALUES('validation',CURRENT_TIMESTAMP)"); err != nil {
			log.Printf("Could not record validation: %v", err)
		}
	}
	log.Printf("Validation complete: checked %d issues, found %d closed, rate limit hits: %d", checkedCount, closedCount, rateLimitHits)

	// Log rate limit status after validation batch
	LogRateLimits("Issue Validation")
}

// deleteOldClosedIssues removes issues that have been closed for more than 24 hours
func deleteOldClosedIssues() {
	cutoff := time.Now().Add(-24 * time.Hour)

	// Keep user history, saved items and reports intact.
	result, err := database.DB.Exec(`
   DELETE FROM issues WHERE state='closed' AND closed_at < ?
   AND NOT EXISTS (SELECT 1 FROM saved_issues WHERE issue_id=issues.id)
   AND NOT EXISTS (SELECT 1 FROM swipe_history WHERE issue_id=issues.id)
   AND NOT EXISTS (SELECT 1 FROM issue_flags WHERE issue_id=issues.id)
 `, cutoff)
	if err != nil {
		log.Printf("Error deleting old closed issues: %v", err)
		return
	}

	rowsAffected, _ := result.RowsAffected()
	if rowsAffected > 0 {
		log.Printf("Deleted %d issues closed for >24 hours", rowsAffected)
	}
}

// extractIssueNumber gets the issue number from a GitHub URL
func extractIssueNumber(url string) string {
	// Format: https://github.com/owner/repo/issues/123
	parts := strings.Split(url, "/")
	if len(parts) < 2 {
		return ""
	}
	return parts[len(parts)-1]
}

// checkIssueState fetches the current state of an issue from GitHub API
func checkIssueState(client *http.Client, token, repo, issueNumber string) (*IssueState, error) {
	issueURL := fmt.Sprintf("https://api.github.com/repos/%s/issues/%s", repo, issueNumber)

	req, err := http.NewRequest("GET", issueURL, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept", "application/vnd.github.v3+json")
	if token != "" {
		req.Header.Set("Authorization", "token "+token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Track core API rate limit
	updateRateLimit(resp, "core")

	if resp.StatusCode == 404 {
		// Issue was deleted or repo is private now
		return &IssueState{State: "closed", ClosedAt: time.Now().UTC()}, nil
	}

	if resp.StatusCode == 403 || resp.StatusCode == 429 {
		return nil, ErrRateLimited
	}

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub API returned status %d", resp.StatusCode)
	}

	var state IssueState
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		return nil, err
	}

	return &state, nil
}
