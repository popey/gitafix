package reports

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gitafix/database"
)

// StatsReport holds all the analytics data
type StatsReport struct {
	GeneratedAt time.Time

	// Usage metrics
	TotalUsers       int
	ActiveUsersToday int
	ActiveUsersWeek  int
	TotalSwipes      int
	SwipesToday      int
	TotalSaves       int
	SaveRate         float64

	// Content metrics
	TotalIssues      int
	OpenIssues       int
	IssuesByLanguage map[string]int

	// Top lists
	MostSavedIssues    []IssueStats
	MostSkippedIssues  []IssueStats
	MostSavedRepos     []RepoStats
	MostBlockedRepos   []RepoStats
	MostFavoritedRepos []RepoStats
	MostActiveUsers    []UserStats

	// Language popularity
	LanguageSaveRates []LanguageStats
	UserLanguagePrefs map[string]int

	// Admin-only: Flagged issues (not shown on public dashboard)
	FlaggedIssues []FlaggedIssueStats
}

type IssueStats struct {
	Title    string
	Repo     string
	Language string
	Count    int
	URL      string
}

type RepoStats struct {
	Name  string
	Count int
}

type UserStats struct {
	UserID     string
	SwipeCount int
	SaveCount  int
}

type LanguageStats struct {
	Language string
	Saves    int
	Skips    int
	SaveRate float64
}

// FlaggedIssueStats represents a flagged issue for admin reports
type FlaggedIssueStats struct {
	Title     string
	Repo      string
	URL       string
	Reasons   string
	FlagCount int
}

// GenerateReport creates a full stats report
func GenerateReport() (*StatsReport, error) {
	report := &StatsReport{
		GeneratedAt:       time.Now(),
		IssuesByLanguage:  make(map[string]int),
		UserLanguagePrefs: make(map[string]int),
	}

	// Total users
	database.DB.QueryRow(`SELECT COUNT(DISTINCT user_id) FROM user_preferences`).Scan(&report.TotalUsers)

	// Active users today
	database.DB.QueryRow(`
		SELECT COUNT(DISTINCT user_id) FROM swipe_history
		WHERE timestamp > datetime('now', '-1 day')
	`).Scan(&report.ActiveUsersToday)

	// Active users this week
	database.DB.QueryRow(`
		SELECT COUNT(DISTINCT user_id) FROM swipe_history
		WHERE timestamp > datetime('now', '-7 days')
	`).Scan(&report.ActiveUsersWeek)

	// Total swipes
	database.DB.QueryRow(`SELECT COUNT(*) FROM swipe_history`).Scan(&report.TotalSwipes)

	// Swipes today
	database.DB.QueryRow(`
		SELECT COUNT(*) FROM swipe_history
		WHERE timestamp > datetime('now', '-1 day')
	`).Scan(&report.SwipesToday)

	// Total saves (right swipes)
	database.DB.QueryRow(`
		SELECT COUNT(*) FROM swipe_history WHERE direction = 'right'
	`).Scan(&report.TotalSaves)

	// Save rate
	if report.TotalSwipes > 0 {
		report.SaveRate = float64(report.TotalSaves) / float64(report.TotalSwipes) * 100
	}

	// Total issues
	database.DB.QueryRow(`SELECT COUNT(*) FROM issues`).Scan(&report.TotalIssues)

	// Open issues
	database.DB.QueryRow(`SELECT COUNT(*) FROM issues WHERE COALESCE(state, 'open') = 'open'`).Scan(&report.OpenIssues)

	// Issues by language
	rows, err := database.DB.Query(`
		SELECT COALESCE(language, 'Unknown'), COUNT(*)
		FROM issues
		GROUP BY language
		ORDER BY COUNT(*) DESC
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var lang string
			var count int
			rows.Scan(&lang, &count)
			report.IssuesByLanguage[lang] = count
		}
	}

	// Most saved issues
	rows, err = database.DB.Query(`
		SELECT i.title, i.repo, COALESCE(i.language, ''), COUNT(*) as saves, i.url
		FROM swipe_history sh
		JOIN issues i ON sh.issue_id = i.id
		WHERE sh.direction = 'right'
		GROUP BY sh.issue_id
		ORDER BY saves DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat IssueStats
			rows.Scan(&stat.Title, &stat.Repo, &stat.Language, &stat.Count, &stat.URL)
			report.MostSavedIssues = append(report.MostSavedIssues, stat)
		}
	}

	// Most skipped issues
	rows, err = database.DB.Query(`
		SELECT i.title, i.repo, COALESCE(i.language, ''), COUNT(*) as skips, i.url
		FROM swipe_history sh
		JOIN issues i ON sh.issue_id = i.id
		WHERE sh.direction = 'left'
		GROUP BY sh.issue_id
		ORDER BY skips DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat IssueStats
			rows.Scan(&stat.Title, &stat.Repo, &stat.Language, &stat.Count, &stat.URL)
			report.MostSkippedIssues = append(report.MostSkippedIssues, stat)
		}
	}

	// Most saved repos
	rows, err = database.DB.Query(`
		SELECT i.repo, COUNT(*) as saves
		FROM swipe_history sh
		JOIN issues i ON sh.issue_id = i.id
		WHERE sh.direction = 'right'
		GROUP BY i.repo
		ORDER BY saves DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat RepoStats
			rows.Scan(&stat.Name, &stat.Count)
			report.MostSavedRepos = append(report.MostSavedRepos, stat)
		}
	}

	// Most blocked repos/orgs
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
			var stat RepoStats
			rows.Scan(&stat.Name, &stat.Count)
			report.MostBlockedRepos = append(report.MostBlockedRepos, stat)
		}
	}

	// Most favorited repos/orgs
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
			var stat RepoStats
			rows.Scan(&stat.Name, &stat.Count)
			report.MostFavoritedRepos = append(report.MostFavoritedRepos, stat)
		}
	}

	// Most active users
	rows, err = database.DB.Query(`
		SELECT
			sh.user_id,
			COUNT(*) as swipes,
			SUM(CASE WHEN sh.direction = 'right' THEN 1 ELSE 0 END) as saves
		FROM swipe_history sh
		GROUP BY sh.user_id
		ORDER BY swipes DESC
		LIMIT 10
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat UserStats
			rows.Scan(&stat.UserID, &stat.SwipeCount, &stat.SaveCount)
			report.MostActiveUsers = append(report.MostActiveUsers, stat)
		}
	}

	// Language save rates
	rows, err = database.DB.Query(`
		SELECT
			COALESCE(i.language, 'Unknown') as lang,
			SUM(CASE WHEN sh.direction = 'right' THEN 1 ELSE 0 END) as saves,
			SUM(CASE WHEN sh.direction = 'left' THEN 1 ELSE 0 END) as skips
		FROM swipe_history sh
		JOIN issues i ON sh.issue_id = i.id
		GROUP BY i.language
		HAVING (saves + skips) >= 5
		ORDER BY saves DESC
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat LanguageStats
			rows.Scan(&stat.Language, &stat.Saves, &stat.Skips)
			total := stat.Saves + stat.Skips
			if total > 0 {
				stat.SaveRate = float64(stat.Saves) / float64(total) * 100
			}
			report.LanguageSaveRates = append(report.LanguageSaveRates, stat)
		}
	}

	// User language preferences
	rows, err = database.DB.Query(`SELECT languages FROM user_preferences WHERE languages != '[]'`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var langsJSON string
			rows.Scan(&langsJSON)
			// Simple parsing - just count occurrences
			for _, lang := range []string{"Python", "JavaScript", "TypeScript", "Go", "Rust", "Java", "C#", "Ruby", "PHP", "Swift", "Kotlin"} {
				if strings.Contains(langsJSON, lang) {
					report.UserLanguagePrefs[lang]++
				}
			}
		}
	}

	// Flagged issues (admin-only, grouped by issue with aggregated reasons)
	rows, err = database.DB.Query(`
		SELECT
			i.title,
			i.repo,
			i.url,
			GROUP_CONCAT(f.reasons, ', ') as all_reasons,
			COUNT(*) as flag_count
		FROM issue_flags f
		JOIN issues i ON f.issue_id = i.id
		GROUP BY f.issue_id
		ORDER BY flag_count DESC, f.created_at DESC
		LIMIT 20
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var stat FlaggedIssueStats
			rows.Scan(&stat.Title, &stat.Repo, &stat.URL, &stat.Reasons, &stat.FlagCount)
			report.FlaggedIssues = append(report.FlaggedIssues, stat)
		}
	}

	return report, nil
}

// ToMarkdown converts the report to a markdown string
func (r *StatsReport) ToMarkdown() string {
	var sb strings.Builder

	sb.WriteString("# gitafix Stats Report\n\n")
	sb.WriteString(fmt.Sprintf("**Generated:** %s\n\n", r.GeneratedAt.Format("2006-01-02 15:04:05 MST")))

	// Usage Overview
	sb.WriteString("## Usage Overview\n\n")
	sb.WriteString("| Metric | Value |\n")
	sb.WriteString("|--------|-------|\n")
	sb.WriteString(fmt.Sprintf("| Total Users | %d |\n", r.TotalUsers))
	sb.WriteString(fmt.Sprintf("| Active Today | %d |\n", r.ActiveUsersToday))
	sb.WriteString(fmt.Sprintf("| Active This Week | %d |\n", r.ActiveUsersWeek))
	sb.WriteString(fmt.Sprintf("| Total Swipes | %d |\n", r.TotalSwipes))
	sb.WriteString(fmt.Sprintf("| Swipes Today | %d |\n", r.SwipesToday))
	sb.WriteString(fmt.Sprintf("| Total Saves | %d |\n", r.TotalSaves))
	sb.WriteString(fmt.Sprintf("| Save Rate | %.1f%% |\n", r.SaveRate))
	sb.WriteString("\n")

	// Content Overview
	sb.WriteString("## Content Overview\n\n")
	sb.WriteString(fmt.Sprintf("- **Total Issues:** %d\n", r.TotalIssues))
	sb.WriteString(fmt.Sprintf("- **Open Issues:** %d\n", r.OpenIssues))
	sb.WriteString("\n")

	// Issues by Language
	if len(r.IssuesByLanguage) > 0 {
		sb.WriteString("### Issues by Language\n\n")
		sb.WriteString("| Language | Count |\n")
		sb.WriteString("|----------|-------|\n")
		count := 0
		for lang, cnt := range r.IssuesByLanguage {
			if count >= 15 {
				break
			}
			sb.WriteString(fmt.Sprintf("| %s | %d |\n", lang, cnt))
			count++
		}
		sb.WriteString("\n")
	}

	// Most Saved Issues
	if len(r.MostSavedIssues) > 0 {
		sb.WriteString("## Most Saved Issues\n\n")
		sb.WriteString("| Issue | Repo | Language | Saves |\n")
		sb.WriteString("|-------|------|----------|-------|\n")
		for _, issue := range r.MostSavedIssues {
			title := truncate(issue.Title, 50)
			sb.WriteString(fmt.Sprintf("| %s | %s | %s | %d |\n", title, issue.Repo, issue.Language, issue.Count))
		}
		sb.WriteString("\n")
	}

	// Most Skipped Issues
	if len(r.MostSkippedIssues) > 0 {
		sb.WriteString("## Most Skipped Issues\n\n")
		sb.WriteString("| Issue | Repo | Language | Skips |\n")
		sb.WriteString("|-------|------|----------|-------|\n")
		for _, issue := range r.MostSkippedIssues {
			title := truncate(issue.Title, 50)
			sb.WriteString(fmt.Sprintf("| %s | %s | %s | %d |\n", title, issue.Repo, issue.Language, issue.Count))
		}
		sb.WriteString("\n")
	}

	// Most Saved Repos
	if len(r.MostSavedRepos) > 0 {
		sb.WriteString("## Most Popular Repos (by saves)\n\n")
		sb.WriteString("| Repository | Saves |\n")
		sb.WriteString("|------------|-------|\n")
		for _, repo := range r.MostSavedRepos {
			sb.WriteString(fmt.Sprintf("| %s | %d |\n", repo.Name, repo.Count))
		}
		sb.WriteString("\n")
	}

	// Most Blocked
	if len(r.MostBlockedRepos) > 0 {
		sb.WriteString("## Most Blocked Repos/Orgs\n\n")
		sb.WriteString("| Name | Blocks |\n")
		sb.WriteString("|------|--------|\n")
		for _, repo := range r.MostBlockedRepos {
			sb.WriteString(fmt.Sprintf("| %s | %d |\n", repo.Name, repo.Count))
		}
		sb.WriteString("\n")
	}

	// Most Favorited
	if len(r.MostFavoritedRepos) > 0 {
		sb.WriteString("## Most Favorited Repos/Orgs\n\n")
		sb.WriteString("| Name | Favorites |\n")
		sb.WriteString("|------|-----------|\n")
		for _, repo := range r.MostFavoritedRepos {
			sb.WriteString(fmt.Sprintf("| %s | %d |\n", repo.Name, repo.Count))
		}
		sb.WriteString("\n")
	}

	// Language Save Rates
	if len(r.LanguageSaveRates) > 0 {
		sb.WriteString("## Language Save Rates\n\n")
		sb.WriteString("| Language | Saves | Skips | Save Rate |\n")
		sb.WriteString("|----------|-------|-------|----------|\n")
		for _, lang := range r.LanguageSaveRates {
			sb.WriteString(fmt.Sprintf("| %s | %d | %d | %.1f%% |\n", lang.Language, lang.Saves, lang.Skips, lang.SaveRate))
		}
		sb.WriteString("\n")
	}

	// Most Active Users
	if len(r.MostActiveUsers) > 0 {
		sb.WriteString("## Most Active Users\n\n")
		sb.WriteString("| User ID | Swipes | Saves |\n")
		sb.WriteString("|---------|--------|-------|\n")
		for _, user := range r.MostActiveUsers {
			// Truncate user ID for privacy
			userID := user.UserID
			if len(userID) > 12 {
				userID = userID[:8] + "..."
			}
			sb.WriteString(fmt.Sprintf("| %s | %d | %d |\n", userID, user.SwipeCount, user.SaveCount))
		}
		sb.WriteString("\n")
	}

	// User Language Preferences
	if len(r.UserLanguagePrefs) > 0 {
		sb.WriteString("## User Language Preferences\n\n")
		sb.WriteString("| Language | Users |\n")
		sb.WriteString("|----------|-------|\n")
		for lang, count := range r.UserLanguagePrefs {
			sb.WriteString(fmt.Sprintf("| %s | %d |\n", lang, count))
		}
		sb.WriteString("\n")
	}

	// Flagged Issues (admin-only section)
	if len(r.FlaggedIssues) > 0 {
		sb.WriteString("## Flagged Issues (Admin Only)\n\n")
		sb.WriteString("Issues reported by users as inappropriate or incorrectly categorized.\n\n")
		sb.WriteString("| Issue | Repo | Flags | Reasons |\n")
		sb.WriteString("|-------|------|-------|--------|\n")
		for _, issue := range r.FlaggedIssues {
			title := truncate(issue.Title, 40)
			reasons := truncate(issue.Reasons, 50)
			sb.WriteString(fmt.Sprintf("| [%s](%s) | %s | %d | %s |\n", title, issue.URL, issue.Repo, issue.FlagCount, reasons))
		}
		sb.WriteString("\n")
	}

	sb.WriteString("---\n")
	sb.WriteString("*Report generated automatically by gitafix*\n")

	return sb.String()
}

// WriteReportToFile generates and writes the report to a file
func WriteReportToFile(dataDir string) error {
	report, err := GenerateReport()
	if err != nil {
		return fmt.Errorf("failed to generate report: %w", err)
	}

	// Ensure reports directory exists
	reportsDir := filepath.Join(dataDir, "reports")
	if err := os.MkdirAll(reportsDir, 0755); err != nil {
		return fmt.Errorf("failed to create reports directory: %w", err)
	}

	// Write timestamped stats file
	timestamp := time.Now().Format("2006-01-02-15-04")
	statsPath := filepath.Join(reportsDir, timestamp+"-stats.md")
	if err := os.WriteFile(statsPath, []byte(report.ToMarkdown()), 0644); err != nil {
		return fmt.Errorf("failed to write stats file: %w", err)
	}

	log.Printf("Stats report written to %s", statsPath)
	return nil
}

// StartReportScheduler starts a background goroutine that generates reports hourly
func StartReportScheduler(dataDir string) {
	go func() {
		// Generate initial report
		if err := WriteReportToFile(dataDir); err != nil {
			log.Printf("Error generating initial report: %v", err)
		}

		// Then run hourly
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()

		for range ticker.C {
			if err := WriteReportToFile(dataDir); err != nil {
				log.Printf("Error generating hourly report: %v", err)
			}
		}
	}()
	log.Println("Report scheduler started (hourly)")
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}
