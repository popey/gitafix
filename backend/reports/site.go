package reports

import (
	"context"
	"database/sql"
	"errors"

	"gitafix/database"
	"gitafix/sources"
)

// PublicStats is the part of a report available to site visitors. The public
// endpoint never queries private flags or individual preferences.
type PublicStats struct {
	Period           string         `json:"period"`
	TotalUsers       int            `json:"total_users"`
	ActiveUsersToday int            `json:"active_users_today"`
	ActiveUsersWeek  int            `json:"active_users_week"`
	TotalSwipes      int            `json:"total_swipes"`
	SwipesToday      int            `json:"-"`
	SwipesInPeriod   int            `json:"swipes_in_period"`
	TotalSaves       int            `json:"total_saves"`
	SavesInPeriod    int            `json:"saves_in_period"`
	SaveRate         float64        `json:"save_rate"`
	TotalIssues      int            `json:"total_issues"`
	OpenIssues       int            `json:"open_issues"`
	IssuesByLanguage map[string]int `json:"issues_by_language"`

	MostSavedIssues    []IssueStats    `json:"most_saved_issues"`
	MostSkippedIssues  []IssueStats    `json:"most_skipped_issues"`
	MostSavedRepos     []RepoStats     `json:"most_saved_repos"`
	MostBlockedRepos   []RepoStats     `json:"most_blocked_repos"`
	MostFavoritedRepos []RepoStats     `json:"most_favorited_repos"`
	MostActiveUsers    []UserStats     `json:"most_active_users"`
	LanguageSaveRates  []LanguageStats `json:"language_save_rates"`
}

type IssueStats struct {
	Platform   string `json:"platform"`
	Host       string `json:"host"`
	ExternalID string `json:"external_id"`
	ProjectID  string `json:"project_id"`
	Title      string `json:"title"`
	Repo       string `json:"repo"`
	RepoURL    string `json:"repo_url"`
	Language   string `json:"language"`
	Count      int    `json:"count"`
	URL        string `json:"url"`
}

type RepoStats struct {
	Platform string `json:"platform"`
	Host     string `json:"host"`
	ItemType string `json:"item_type"`
	TargetID string `json:"target_id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Count    int    `json:"count"`
}

type UserStats struct {
	Rank       int `json:"rank"`
	SwipeCount int `json:"swipe_count"`
	SaveCount  int `json:"save_count"`
}

type LanguageStats struct {
	Language string  `json:"language"`
	Saves    int     `json:"saves"`
	Skips    int     `json:"skips"`
	SaveRate float64 `json:"save_rate"`
}

var ErrInvalidPeriod = errors.New("invalid statistics period")

var periods = map[string]string{
	"today": "-1 day", "week": "-7 days", "month": "-30 days", "year": "-365 days", "all": "",
}

const inPeriod = `(?1 = '' OR sh.timestamp > datetime('now', ?1))`

// SiteStats filters swipe activity by period. Catalogue totals and current
// blocks and favourites are independent of the selected period.
func SiteStats(ctx context.Context, period string) (*PublicStats, error) {
	window, ok := periods[period]
	if !ok {
		return nil, ErrInvalidPeriod
	}
	stats := &PublicStats{Period: period, IssuesByLanguage: make(map[string]int)}
	err := database.DB.QueryRowContext(ctx, `
		-- A reader can swipe without first saving preferences. Keep unused
        -- sessions out of the total, but always include active readers.
        SELECT (SELECT COUNT(*) FROM (SELECT user_id FROM user_preferences
            UNION SELECT user_id FROM swipe_history)),
			COUNT(DISTINCT user_id) FILTER (WHERE timestamp > datetime('now', '-1 day')),
			COUNT(DISTINCT user_id) FILTER (WHERE timestamp > datetime('now', '-7 days')),
			COUNT(*), COUNT(*) FILTER (WHERE timestamp > datetime('now', '-1 day')),
			COUNT(*) FILTER (WHERE `+inPeriod+`),
			COUNT(*) FILTER (WHERE direction='right'),
			COUNT(*) FILTER (WHERE direction='right' AND `+inPeriod+`)
		FROM swipe_history sh`, window).Scan(&stats.TotalUsers, &stats.ActiveUsersToday,
		&stats.ActiveUsersWeek, &stats.TotalSwipes, &stats.SwipesToday,
		&stats.SwipesInPeriod, &stats.TotalSaves, &stats.SavesInPeriod)
	if err != nil {
		return nil, err
	}
	if stats.SwipesInPeriod > 0 {
		stats.SaveRate = float64(stats.SavesInPeriod) / float64(stats.SwipesInPeriod) * 100
	}
	err = database.DB.QueryRowContext(ctx, `
		SELECT COUNT(*), COUNT(*) FILTER (WHERE COALESCE(state, 'open')='open')
		FROM issues`).Scan(&stats.TotalIssues, &stats.OpenIssues)
	if err != nil {
		return nil, err
	}
	err = readRows(ctx, `
		SELECT COALESCE(language, 'Unknown') AS lang, COUNT(*)
		FROM issues GROUP BY lang ORDER BY COUNT(*) DESC, lang LIMIT 20`,
		func(rows *sql.Rows) error {
			var lang string
			var count int
			if err := rows.Scan(&lang, &count); err != nil {
				return err
			}
			stats.IssuesByLanguage[lang] = count
			return nil
		})
	if err != nil {
		return nil, err
	}

	if stats.MostSavedIssues, err = topIssues(ctx, window, "right"); err != nil {
		return nil, err
	}
	if stats.MostSkippedIssues, err = topIssues(ctx, window, "left"); err != nil {
		return nil, err
	}
	stats.MostSavedRepos, err = topTargets(ctx, `
		SELECT i.platform, i.host, 'repo' AS item_type, i.project_id AS target_id, MIN(i.repo), COUNT(*)
		FROM swipe_history sh JOIN issues i ON i.id=sh.issue_id
		WHERE sh.direction='right' AND `+inPeriod+`
		GROUP BY i.platform, i.host, i.project_id`, window)
	if err != nil {
		return nil, err
	}
	if stats.MostBlockedRepos, err = topTargets(ctx, `
		SELECT platform, host, item_type, target_id, MIN(item_name), COUNT(*) FROM user_blocks
		GROUP BY platform, host, item_type, target_id`); err != nil {
		return nil, err
	}
	if stats.MostFavoritedRepos, err = topTargets(ctx, `
		SELECT platform, host, item_type, target_id, MIN(item_name), COUNT(*) FROM user_favorites
		GROUP BY platform, host, item_type, target_id`); err != nil {
		return nil, err
	}

	err = readRows(ctx, `
		SELECT COUNT(*) AS swipes, COUNT(*) FILTER (WHERE sh.direction='right') AS saves
		FROM swipe_history sh WHERE `+inPeriod+`
		GROUP BY sh.user_id ORDER BY swipes DESC, saves DESC, sh.user_id LIMIT 10`,
		func(rows *sql.Rows) error {
			user := UserStats{Rank: len(stats.MostActiveUsers) + 1}
			if err := rows.Scan(&user.SwipeCount, &user.SaveCount); err != nil {
				return err
			}
			stats.MostActiveUsers = append(stats.MostActiveUsers, user)
			return nil
		}, window)
	if err != nil {
		return nil, err
	}
	err = readRows(ctx, `
		SELECT COALESCE(i.language, 'Unknown') AS lang,
			COUNT(*) FILTER (WHERE sh.direction='right') AS saves,
			COUNT(*) FILTER (WHERE sh.direction='left') AS skips
		FROM swipe_history sh JOIN issues i ON sh.issue_id=i.id
		WHERE `+inPeriod+`
		GROUP BY lang HAVING (saves + skips) >= 5 ORDER BY saves DESC, lang`,
		func(rows *sql.Rows) error {
			var stat LanguageStats
			if err := rows.Scan(&stat.Language, &stat.Saves, &stat.Skips); err != nil {
				return err
			}
			stat.SaveRate = float64(stat.Saves) / float64(stat.Saves+stat.Skips) * 100
			stats.LanguageSaveRates = append(stats.LanguageSaveRates, stat)
			return nil
		}, window)
	if err != nil {
		return nil, err
	}
	return stats, nil
}

// A failed check can be newer than a successful rename. Only use locations
// confirmed by available issues, and do this after ranking to bound the work.
const projectJoin = `
	LEFT JOIN issues p ON p.id=(
		SELECT id FROM issues WHERE platform=i.platform AND host=i.host AND project_id=i.project_id
			AND state IS NOT 'unavailable'
		ORDER BY COALESCE(last_checked_at,fetched_at) DESC, id DESC LIMIT 1
	)`

const issueColumns = `i.platform, i.host, i.external_id, i.project_id, i.title, COALESCE(p.repo,i.repo),
	COALESCE(p.project_url,''), COALESCE(i.language,''),
	CASE WHEN i.state='unavailable' THEN '' ELSE i.url END`

func scanIssue(rows *sql.Rows, issue *IssueStats, extra ...any) error {
	dest := []any{&issue.Platform, &issue.Host, &issue.ExternalID, &issue.ProjectID,
		&issue.Title, &issue.Repo, &issue.RepoURL, &issue.Language, &issue.URL}
	if err := rows.Scan(append(dest, extra...)...); err != nil {
		return err
	}
	issue.URL = sources.WebLink(issue.Platform, issue.Host, issue.URL)
	issue.RepoURL = sources.WebLink(issue.Platform, issue.Host, issue.RepoURL)
	return nil
}

func topIssues(ctx context.Context, window, direction string) ([]IssueStats, error) {
	var issues []IssueStats
	// The (issue_id, direction) index covers the all-time ranking. For
	// shorter windows it would require a table lookup per swipe to check
	// timestamps. Read those rows sequentially before grouping instead.
	from := "swipe_history sh"
	if window != "" {
		from += " NOT INDEXED"
	}
	err := readRows(ctx, `
		WITH ranked AS (
			SELECT sh.issue_id, COUNT(*) AS swipes FROM `+from+`
			WHERE `+inPeriod+` AND sh.direction=?2
			GROUP BY sh.issue_id ORDER BY swipes DESC, sh.issue_id LIMIT 10
		)
		SELECT `+issueColumns+`, r.swipes
		FROM ranked r JOIN issues i ON i.id=r.issue_id `+projectJoin+`
		ORDER BY r.swipes DESC, i.id`,
		func(rows *sql.Rows) error {
			var issue IssueStats
			if err := scanIssue(rows, &issue, &issue.Count); err != nil {
				return err
			}
			issues = append(issues, issue)
			return nil
		}, window, direction)
	return issues, err
}

// Resolve only the top ten targets, after counting. Joining every issue in
// a project to a relationship would multiply its count. Namespaces have no
// stored web URL, and a target may outlive its last catalogue entry.
func topTargets(ctx context.Context, counts string, args ...any) ([]RepoStats, error) {
	var targets []RepoStats
	err := readRows(ctx, `
		WITH ranked(platform, host, item_type, project_id, name, n) AS (
			`+counts+`
			ORDER BY COUNT(*) DESC, platform, host, item_type, target_id LIMIT 10
		)
		SELECT i.platform, i.host, i.item_type, i.project_id,
			COALESCE(p.repo, i.name), COALESCE(p.project_url, ''), i.n
		FROM ranked i `+projectJoin+` AND i.item_type='repo'
		ORDER BY i.n DESC, i.platform, i.host, i.item_type, i.project_id`,
		func(rows *sql.Rows) error {
			var t RepoStats
			if err := rows.Scan(&t.Platform, &t.Host, &t.ItemType, &t.TargetID, &t.Name, &t.URL, &t.Count); err != nil {
				return err
			}
			t.URL = sources.WebLink(t.Platform, t.Host, t.URL)
			targets = append(targets, t)
			return nil
		}, args...)
	return targets, err
}

func readRows(ctx context.Context, query string, scan func(*sql.Rows) error, args ...any) error {
	rows, err := database.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
