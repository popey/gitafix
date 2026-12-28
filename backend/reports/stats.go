package reports

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// StatsReport extends the all-time site totals with private report sections.
type StatsReport struct {
	PublicStats
	GeneratedAt       time.Time           `json:"-"`
	UserLanguagePrefs map[string]int      `json:"-"`
	FlaggedIssues     []FlaggedIssueStats `json:"-"`
}

type FlaggedIssueStats struct {
	IssueStats
	Reasons   string
	FlagCount int
}

func GenerateReport() (*StatsReport, error) {
	ctx := context.Background()
	stats, err := SiteStats(ctx, "all")
	if err != nil {
		return nil, err
	}
	report := &StatsReport{
		PublicStats:       *stats,
		GeneratedAt:       time.Now(),
		UserLanguagePrefs: make(map[string]int),
	}

	// Count each selected language once per user, including non-ASCII names.
	err = readRows(ctx, `
		SELECT lang.value, COUNT(DISTINCT p.user_id)
		FROM user_preferences p, json_each(CASE WHEN json_valid(p.languages) THEN p.languages END) lang
		WHERE lang.type='text' AND lang.value<>'' GROUP BY lang.value`,
		func(rows *sql.Rows) error {
			var lang string
			var count int
			if err := rows.Scan(&lang, &count); err != nil {
				return err
			}
			report.UserLanguagePrefs[lang] = count
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = readRows(ctx, `
		WITH ranked AS (
			SELECT issue_id, GROUP_CONCAT(reasons, ', ' ORDER BY id) AS reasons,
				COUNT(*) AS flags, MAX(created_at) AS latest FROM issue_flags
			GROUP BY issue_id ORDER BY flags DESC, latest DESC, issue_id LIMIT 20
		)
		SELECT `+issueColumns+`, r.reasons, r.flags
		FROM ranked r JOIN issues i ON i.id=r.issue_id `+projectJoin+`
		ORDER BY r.flags DESC, r.latest DESC, i.id`,
		func(rows *sql.Rows) error {
			var issue FlaggedIssueStats
			if err := scanIssue(rows, &issue.IssueStats, &issue.Reasons, &issue.FlagCount); err != nil {
				return err
			}
			report.FlaggedIssues = append(report.FlaggedIssues, issue)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return report, nil
}

// Escape table separators, inline Markdown and HTML in all external text.
// Break GFM autolinks so URL-shaped labels cannot supply their own links.
var wwwPrefix = regexp.MustCompile(`(?i)\b(www)\.`)
var escapeCell = strings.NewReplacer(
	"://", "&#58;//", "@", "&#64;",
	"&", "&amp;", "<", "&lt;", ">", "&gt;", "\\", "\\\\", "|", "\\|",
	"[", "\\[", "]", "\\]", "*", "\\*", "_", "\\_", "`", "\\`", "~", "\\~",
)

func cell(text string) string {
	escaped := escapeCell.Replace(strings.Join(strings.Fields(text), " "))
	return wwwPrefix.ReplaceAllString(escaped, "$1&#46;")
}

func truncate(text string, maxLen int) string {
	runes := []rune(text)
	if len(runes) <= maxLen {
		return text
	}
	return string(runes[:maxLen-3]) + "..."
}

// Links have already been checked against the source by the shared queries.
func link(label, url string) string {
	if url == "" {
		return cell(label)
	}
	return fmt.Sprintf("[%s](%s)", cell(label), url)
}

func sortedLanguages(counts map[string]int) []string {
	return slices.SortedFunc(maps.Keys(counts), func(a, b string) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]), strings.Compare(a, b))
	})
}

// ToMarkdown converts the private report to Markdown.
func (r *StatsReport) ToMarkdown() string {
	var sb strings.Builder

	sb.WriteString("# gitafix Stats Report\n\n")
	fmt.Fprintf(&sb, "**Generated:** %s\n\n", r.GeneratedAt.Format("2006-01-02 15:04:05 MST"))

	sb.WriteString("## Usage Overview\n\n")
	sb.WriteString("| Metric | Value |\n")
	sb.WriteString("|--------|-------|\n")
	fmt.Fprintf(&sb, "| Total Users | %d |\n", r.TotalUsers)
	fmt.Fprintf(&sb, "| Active Today | %d |\n", r.ActiveUsersToday)
	fmt.Fprintf(&sb, "| Active This Week | %d |\n", r.ActiveUsersWeek)
	fmt.Fprintf(&sb, "| Total Swipes | %d |\n", r.TotalSwipes)
	fmt.Fprintf(&sb, "| Swipes Today | %d |\n", r.SwipesToday)
	fmt.Fprintf(&sb, "| Total Saves | %d |\n", r.TotalSaves)
	fmt.Fprintf(&sb, "| Save Rate | %.1f%% |\n\n", r.SaveRate)

	sb.WriteString("## Content Overview\n\n")
	fmt.Fprintf(&sb, "- **Total Issues:** %d\n", r.TotalIssues)
	fmt.Fprintf(&sb, "- **Open Issues:** %d\n\n", r.OpenIssues)

	if len(r.IssuesByLanguage) > 0 {
		sb.WriteString("### Issues by Language\n\n")
		sb.WriteString("| Language | Count |\n")
		sb.WriteString("|----------|-------|\n")
		langs := sortedLanguages(r.IssuesByLanguage)
		for _, lang := range langs[:min(15, len(langs))] {
			fmt.Fprintf(&sb, "| %s | %d |\n", cell(lang), r.IssuesByLanguage[lang])
		}
		sb.WriteString("\n")
	}

	writeIssues := func(title, count string, issues []IssueStats) {
		if len(issues) == 0 {
			return
		}
		fmt.Fprintf(&sb, "## %s\n\n", title)
		fmt.Fprintf(&sb, "| Issue | Source | Project | Language | %s |\n", count)
		sb.WriteString("|-------|--------|---------|----------|-------|\n")
		for _, issue := range issues {
			fmt.Fprintf(&sb, "| %s | %s | %s | %s | %d |\n", link(truncate(issue.Title, 50), issue.URL),
				cell(issue.Host), link(issue.Repo, issue.RepoURL), cell(issue.Language), issue.Count)
		}
		sb.WriteString("\n")
	}
	writeIssues("Most Saved Issues", "Saves", r.MostSavedIssues)
	writeIssues("Most Skipped Issues", "Skips", r.MostSkippedIssues)

	writeTargets := func(title, count string, targets []RepoStats) {
		if len(targets) == 0 {
			return
		}
		fmt.Fprintf(&sb, "## %s\n\n", title)
		fmt.Fprintf(&sb, "| Source | Type | Name | %s |\n", count)
		sb.WriteString("|--------|------|------|-------|\n")
		for _, t := range targets {
			kind := "Project"
			if t.ItemType == "org" {
				kind = "Group"
			}
			fmt.Fprintf(&sb, "| %s | %s | %s | %d |\n", cell(t.Host), kind, link(t.Name, t.URL), t.Count)
		}
		sb.WriteString("\n")
	}
	writeTargets("Most Popular Repos (by saves)", "Saves", r.MostSavedRepos)
	writeTargets("Most Blocked Repos/Orgs", "Blocks", r.MostBlockedRepos)
	writeTargets("Most Favorited Repos/Orgs", "Favorites", r.MostFavoritedRepos)

	if len(r.LanguageSaveRates) > 0 {
		sb.WriteString("## Language Save Rates\n\n")
		sb.WriteString("| Language | Saves | Skips | Save Rate |\n")
		sb.WriteString("|----------|-------|-------|----------|\n")
		for _, lang := range r.LanguageSaveRates {
			fmt.Fprintf(&sb, "| %s | %d | %d | %.1f%% |\n", cell(lang.Language), lang.Saves, lang.Skips, lang.SaveRate)
		}
		sb.WriteString("\n")
	}

	if len(r.MostActiveUsers) > 0 {
		sb.WriteString("## Most Active Users\n\n")
		sb.WriteString("| Rank | Swipes | Saves |\n")
		sb.WriteString("|------|--------|-------|\n")
		for _, user := range r.MostActiveUsers {
			fmt.Fprintf(&sb, "| #%d | %d | %d |\n", user.Rank, user.SwipeCount, user.SaveCount)
		}
		sb.WriteString("\n")
	}

	if len(r.UserLanguagePrefs) > 0 {
		sb.WriteString("## User Language Preferences\n\n")
		sb.WriteString("| Language | Users |\n")
		sb.WriteString("|----------|-------|\n")
		for _, lang := range sortedLanguages(r.UserLanguagePrefs) {
			fmt.Fprintf(&sb, "| %s | %d |\n", cell(lang), r.UserLanguagePrefs[lang])
		}
		sb.WriteString("\n")
	}

	if len(r.FlaggedIssues) > 0 {
		sb.WriteString("## Flagged Issues (Admin Only)\n\n")
		sb.WriteString("Issues reported by users as inappropriate or incorrectly categorized.\n\n")
		sb.WriteString("| Issue | Source | Project | Flags | Reasons |\n")
		sb.WriteString("|-------|--------|---------|-------|---------|\n")
		for _, issue := range r.FlaggedIssues {
			fmt.Fprintf(&sb, "| %s | %s | %s | %d | %s |\n", link(truncate(issue.Title, 40), issue.URL),
				cell(issue.Host), link(issue.Repo, issue.RepoURL), issue.FlagCount, cell(truncate(issue.Reasons, 50)))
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
	if err := os.MkdirAll(reportsDir, 0700); err != nil {
		return fmt.Errorf("failed to create reports directory: %w", err)
	}

	// Refresh one private snapshot per day of the month (at most 31 files).
	timestamp := time.Now().UTC().Format("02")
	statsPath := filepath.Join(reportsDir, "day-"+timestamp+"-stats.md")
	if err := os.WriteFile(statsPath+".tmp", []byte(report.ToMarkdown()), 0600); err != nil {
		return fmt.Errorf("failed to write stats file: %w", err)
	}

	if err := os.Rename(statsPath+".tmp", statsPath); err != nil {
		return err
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
