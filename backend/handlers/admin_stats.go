package handlers

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"gitafix/database"
)

// AdminStatsResponse contains site-wide statistics
type AdminStatsResponse struct {
	Period string `json:"period"`

	// Usage metrics
	TotalUsers       int     `json:"total_users"`
	ActiveUsersToday int     `json:"active_users_today"`
	ActiveUsersWeek  int     `json:"active_users_week"`
	TotalSwipes      int     `json:"total_swipes"`
	SwipesInPeriod   int     `json:"swipes_in_period"`
	TotalSaves       int     `json:"total_saves"`
	SavesInPeriod    int     `json:"saves_in_period"`
	SaveRate         float64 `json:"save_rate"`

	// Content metrics
	TotalIssues      int            `json:"total_issues"`
	OpenIssues       int            `json:"open_issues"`
	IssuesByLanguage map[string]int `json:"issues_by_language"`

	// Top lists
	MostSavedIssues    []AdminIssueStats `json:"most_saved_issues"`
	MostSkippedIssues  []AdminIssueStats `json:"most_skipped_issues"`
	MostSavedRepos     []AdminRepoStats  `json:"most_saved_repos"`
	MostBlockedRepos   []AdminRepoStats  `json:"most_blocked_repos"`
	MostFavoritedRepos []AdminRepoStats  `json:"most_favorited_repos"`
	MostActiveUsers    []AdminUserStats  `json:"most_active_users"`

	// Language stats
	LanguageSaveRates []AdminLanguageStats `json:"language_save_rates"`
}

// AdminIssueStats contains stats for an issue with URL
type AdminIssueStats struct {
	Title    string `json:"title"`
	Repo     string `json:"repo"`
	RepoURL  string `json:"repo_url"`
	Language string `json:"language"`
	Count    int    `json:"count"`
	URL      string `json:"url"`
}

// AdminRepoStats contains stats for a repo with URL
type AdminRepoStats struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Count int    `json:"count"`
}

// AdminUserStats contains stats for a user (anonymized)
type AdminUserStats struct {
	UserID     string `json:"user_id"`
	SwipeCount int    `json:"swipe_count"`
	SaveCount  int    `json:"save_count"`
}

// AdminLanguageStats contains save rates by language
type AdminLanguageStats struct {
	Language string  `json:"language"`
	Saves    int     `json:"saves"`
	Skips    int     `json:"skips"`
	SaveRate float64 `json:"save_rate"`
}

// periodToSQL converts period parameter to SQL date filter
func periodToSQL(period string) string {
	switch period {
	case "today":
		return "datetime('now', '-1 day')"
	case "week":
		return "datetime('now', '-7 days')"
	case "month":
		return "datetime('now', '-30 days')"
	case "year":
		return "datetime('now', '-365 days')"
	default:
		return "" // all time - no filter
	}
}

// GetAdminStats returns site-wide statistics with optional time filtering
func GetAdminStats(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "all"
	}

	// Validate period
	validPeriods := map[string]bool{"today": true, "week": true, "month": true, "year": true, "all": true}
	if !validPeriods[period] {
		http.Error(w, "Invalid period. Use: today, week, month, year, or all", http.StatusBadRequest)
		return
	}

	stats := AdminStatsResponse{
		Period:           period,
		IssuesByLanguage: make(map[string]int),
	}

	dateFilter := periodToSQL(period)
	var dateClause string
	if dateFilter != "" {
		dateClause = "AND timestamp > " + dateFilter
	}

	// Total users (all time)
	database.DB.QueryRow(`SELECT COUNT(DISTINCT user_id) FROM user_preferences`).Scan(&stats.TotalUsers)

	// Active users today (always today, regardless of period)
	database.DB.QueryRow(`
		SELECT COUNT(DISTINCT user_id) FROM swipe_history
		WHERE timestamp > datetime('now', '-1 day')
	`).Scan(&stats.ActiveUsersToday)

	// Active users this week (always this week, regardless of period)
	database.DB.QueryRow(`
		SELECT COUNT(DISTINCT user_id) FROM swipe_history
		WHERE timestamp > datetime('now', '-7 days')
	`).Scan(&stats.ActiveUsersWeek)

	// Total swipes (all time)
	database.DB.QueryRow(`SELECT COUNT(*) FROM swipe_history`).Scan(&stats.TotalSwipes)

	// Swipes in period
	if dateFilter != "" {
		database.DB.QueryRow(`
			SELECT COUNT(*) FROM swipe_history WHERE timestamp > ` + dateFilter).Scan(&stats.SwipesInPeriod)
	} else {
		stats.SwipesInPeriod = stats.TotalSwipes
	}

	// Total saves (all time)
	database.DB.QueryRow(`
		SELECT COUNT(*) FROM swipe_history WHERE direction = 'right'
	`).Scan(&stats.TotalSaves)

	// Saves in period
	if dateFilter != "" {
		database.DB.QueryRow(`
			SELECT COUNT(*) FROM swipe_history
			WHERE direction = 'right' AND timestamp > ` + dateFilter).Scan(&stats.SavesInPeriod)
	} else {
		stats.SavesInPeriod = stats.TotalSaves
	}

	// Save rate (for period)
	if stats.SwipesInPeriod > 0 {
		stats.SaveRate = float64(stats.SavesInPeriod) / float64(stats.SwipesInPeriod) * 100
	}

	// Total issues (all time, not filtered by period)
	database.DB.QueryRow(`SELECT COUNT(*) FROM issues`).Scan(&stats.TotalIssues)

	// Open issues
	database.DB.QueryRow(`SELECT COUNT(*) FROM issues WHERE COALESCE(state, 'open') = 'open'`).Scan(&stats.OpenIssues)

	// Issues by language (all issues, not filtered by period)
	rows, err := database.DB.Query(`
		SELECT COALESCE(language, 'Unknown'), COUNT(*)
		FROM issues
		GROUP BY language
		ORDER BY COUNT(*) DESC
		LIMIT 20
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var lang string
			var count int
			rows.Scan(&lang, &count)
			stats.IssuesByLanguage[lang] = count
		}
	}

	// Most saved issues (filtered by period)
	rows, err = database.DB.Query(`
		SELECT i.title, i.repo, COALESCE(i.language, ''), COUNT(*) as saves, i.url
		FROM swipe_history sh
		JOIN issues i ON sh.issue_id = i.id
		WHERE sh.direction = 'right' ` + dateClause + `
		GROUP BY sh.issue_id
		ORDER BY saves DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat AdminIssueStats
			rows.Scan(&stat.Title, &stat.Repo, &stat.Language, &stat.Count, &stat.URL)
			stat.RepoURL = "https://github.com/" + stat.Repo
			stats.MostSavedIssues = append(stats.MostSavedIssues, stat)
		}
	} else {
		log.Printf("Error querying most saved issues: %v", err)
	}

	// Most skipped issues (filtered by period)
	rows, err = database.DB.Query(`
		SELECT i.title, i.repo, COALESCE(i.language, ''), COUNT(*) as skips, i.url
		FROM swipe_history sh
		JOIN issues i ON sh.issue_id = i.id
		WHERE sh.direction = 'left' ` + dateClause + `
		GROUP BY sh.issue_id
		ORDER BY skips DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat AdminIssueStats
			rows.Scan(&stat.Title, &stat.Repo, &stat.Language, &stat.Count, &stat.URL)
			stat.RepoURL = "https://github.com/" + stat.Repo
			stats.MostSkippedIssues = append(stats.MostSkippedIssues, stat)
		}
	} else {
		log.Printf("Error querying most skipped issues: %v", err)
	}

	// Most saved repos (filtered by period)
	rows, err = database.DB.Query(`
		SELECT i.repo, COUNT(*) as saves
		FROM swipe_history sh
		JOIN issues i ON sh.issue_id = i.id
		WHERE sh.direction = 'right' ` + dateClause + `
		GROUP BY i.repo
		ORDER BY saves DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat AdminRepoStats
			rows.Scan(&stat.Name, &stat.Count)
			stat.URL = "https://github.com/" + stat.Name
			stats.MostSavedRepos = append(stats.MostSavedRepos, stat)
		}
	} else {
		log.Printf("Error querying most saved repos: %v", err)
	}

	// Most blocked repos/orgs (all time - blocks don't have timestamps typically)
	rows, err = database.DB.Query(`
		SELECT item_name, COUNT(*) as blocks
		FROM user_blocks
		GROUP BY item_name
		ORDER BY blocks DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat AdminRepoStats
			rows.Scan(&stat.Name, &stat.Count)
			// Could be repo or org, construct URL accordingly
			if strings.Contains(stat.Name, "/") {
				stat.URL = "https://github.com/" + stat.Name
			} else {
				stat.URL = "https://github.com/" + stat.Name
			}
			stats.MostBlockedRepos = append(stats.MostBlockedRepos, stat)
		}
	}

	// Most favorited repos/orgs (all time)
	rows, err = database.DB.Query(`
		SELECT item_name, COUNT(*) as favs
		FROM user_favorites
		GROUP BY item_name
		ORDER BY favs DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat AdminRepoStats
			rows.Scan(&stat.Name, &stat.Count)
			if strings.Contains(stat.Name, "/") {
				stat.URL = "https://github.com/" + stat.Name
			} else {
				stat.URL = "https://github.com/" + stat.Name
			}
			stats.MostFavoritedRepos = append(stats.MostFavoritedRepos, stat)
		}
	}

	// Most active users (filtered by period, anonymized)
	rows, err = database.DB.Query(`
		SELECT
			sh.user_id,
			COUNT(*) as swipes,
			SUM(CASE WHEN sh.direction = 'right' THEN 1 ELSE 0 END) as saves
		FROM swipe_history sh
		WHERE 1=1 ` + dateClause + `
		GROUP BY sh.user_id
		ORDER BY swipes DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat AdminUserStats
			var fullUserID string
			rows.Scan(&fullUserID, &stat.SwipeCount, &stat.SaveCount)
			// Truncate user ID for privacy
			if len(fullUserID) > 12 {
				stat.UserID = fullUserID[:8] + "..."
			} else {
				stat.UserID = fullUserID
			}
			stats.MostActiveUsers = append(stats.MostActiveUsers, stat)
		}
	}

	// Language save rates (filtered by period)
	rows, err = database.DB.Query(`
		SELECT
			COALESCE(i.language, 'Unknown') as lang,
			SUM(CASE WHEN sh.direction = 'right' THEN 1 ELSE 0 END) as saves,
			SUM(CASE WHEN sh.direction = 'left' THEN 1 ELSE 0 END) as skips
		FROM swipe_history sh
		JOIN issues i ON sh.issue_id = i.id
		WHERE 1=1 ` + dateClause + `
		GROUP BY i.language
		HAVING (saves + skips) >= 5
		ORDER BY saves DESC
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat AdminLanguageStats
			rows.Scan(&stat.Language, &stat.Saves, &stat.Skips)
			total := stat.Saves + stat.Skips
			if total > 0 {
				stat.SaveRate = float64(stat.Saves) / float64(total) * 100
			}
			stats.LanguageSaveRates = append(stats.LanguageSaveRates, stat)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stats)
}
