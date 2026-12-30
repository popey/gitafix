package github

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"os"
	"time"

	"gitafix/database"
)

// StartWorkers starts background goroutines for issue validation and fetching
func StartWorkers(validateInterval, fetchInterval time.Duration) {
	feedChecks.Lock()
	feedChecks.token = os.Getenv("GITHUB_TOKEN")
	feedChecks.Unlock()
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
	database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE " + githubSource + " AND COALESCE(state, 'open') = 'open'").Scan(&before)

	// Fetch and refresh public GitHub issues.
	if err := FetchAndStoreIssues(); err != nil {
		log.Printf("Error fetching new issues: %v", err)
		return
	}

	var after int
	database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE " + githubSource + " AND COALESCE(state, 'open') = 'open'").Scan(&after)

	log.Printf("Issue fetch complete: %d open issues (added %d new)", after, after-before)
}

const dueForValidation = githubSource + ` AND state='open'
    AND COALESCE(last_checked_at,fetched_at)<datetime('now','-24 hours')`

// Queue local IDs only. Earlier lookups in this batch can resolve a
// project's legacy identity or mark all of its issues unavailable.
const validationQueue = `
 WITH recent AS (
   SELECT id FROM issues WHERE ` + dueForValidation + `
    AND created_at>=datetime('now','-30 days')
   ORDER BY COALESCE(last_checked_at,fetched_at), id LIMIT 50
 ), oldest AS (
   SELECT id FROM issues WHERE ` + dueForValidation + `
    AND id NOT IN (SELECT id FROM recent)
   ORDER BY COALESCE(last_checked_at,fetched_at), id LIMIT 100
 )
 SELECT id FROM recent
 UNION ALL
 SELECT id FROM oldest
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

	var queue []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			log.Printf("Error reading validation queue: %v", err)
			return
		}
		queue = append(queue, id)
	}
	if err := rows.Err(); err != nil {
		log.Printf("Error reading validation queue: %v", err)
		return
	}

	if len(queue) == 0 {
		log.Println("No issues to validate")
		return
	}

	log.Printf("Validating %d issues...", len(queue))

	client := &http.Client{Timeout: 10 * time.Second}
	token := os.Getenv("GITHUB_TOKEN")

	changedCount := 0
	checkedCount := 0
	rateLimitHits := 0

	for _, id := range queue {
		if lowBudget(lastCoreRateLimit.Load()) {
			log.Println("Pausing validation to preserve GitHub quota")
			break
		}
		var issue cachedIssue
		err := database.DB.QueryRow("SELECT "+cachedColumns+" FROM issues WHERE id=? AND "+dueForValidation, id).Scan(issue.dest()...)
		if err == sql.ErrNoRows {
			continue // Already checked, removed or no longer open.
		}
		if err != nil {
			log.Printf("Error loading issue %d for validation: %v", id, err)
			continue
		}
		changed, err := revalidate(context.Background(), client, token, issue)
		if err != nil {
			if err == ErrRateLimited {
				rateLimitHits++
				log.Println("GitHub rate limited validation, ending this batch")
				break
			}
			log.Printf("Error checking issue %d: %v", issue.id, err)
			// Avoid marking errors as fresh or spinning on a failed upstream.
			time.Sleep(time.Second)
			continue
		}

		checkedCount++

		if changed {
			changedCount++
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
	log.Printf("Validation complete: checked %d issues, %d changed, rate limit hits: %d", checkedCount, changedCount, rateLimitHits)

	// Log rate limit status after validation batch
	LogRateLimits("Issue Validation")
}

// deleteOldClosedIssues removes issues that have been closed for more than 24 hours
func deleteOldClosedIssues() {
	cutoff := time.Now().Add(-24 * time.Hour)

	// Keep user history, saved items and reports intact.
	result, err := database.DB.Exec(`
   DELETE FROM issues WHERE `+githubSource+` AND state='closed' AND closed_at < ?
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
