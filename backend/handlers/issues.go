package handlers

import (
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"strconv"

	"gitafix/database"
	"gitafix/github"
	"gitafix/models"
	"gitafix/sources"
	"gitafix/workers"
)

type Feed struct {
	Workers   *workers.Workers
	Platforms []sources.Platform
}

func (feed Feed) GetIssues(w http.ResponseWriter, r *http.Request) {
	limitStr := r.URL.Query().Get("limit")
	userID := accountID(r)

	limit := 16
	if limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 && l <= 100 {
			limit = l
		}
		// Reject absurd limits that could cause OOM
		if l, err := strconv.Atoi(limitStr); err == nil && l > 100 {
			log.Printf("Rejected excessive limit: %d", l)
			http.Error(w, "Limit cannot exceed 100", http.StatusBadRequest)
			return
		}
	}

	// Update user's last active timestamp
	github.UpdateUserLastActive(userID)

	filter, params, ranking, err := feed.issueFilter(r.Context(), userID)
	if err != nil {
		http.Error(w, "Preferences unavailable", 500)
		return
	}
	if ranking.username != "" {
		go maybeRefreshGitHubActivity(userID, ranking.username)
	}
	args := append([]any{userID, userID, userID}, params...)
	args = append(args, userID, userID)

	// Rank narrow rows before applying LIMIT. Fetch full descriptions only
	// for the winners, with one extra match for the pagination flag.
	query := `
        WITH matches AS MATERIALIZED (
            SELECT i.id, i.platform, i.host, i.project_id, RANDOM() AS shuffle,
                COALESCE(i.last_checked_at,i.fetched_at,'') >= datetime('now','-24 hours') AS fresh,
                (COALESCE(i.beginner_score, CASE
                    WHEN i.tags LIKE '%good first issue%' OR i.tags LIKE '%first-timers-only%' OR i.tags LIKE '%good-first-issue%' THEN 3
                    WHEN i.tags LIKE '%beginner%' OR i.tags LIKE '%easy%' OR i.tags LIKE '%starter%' THEN 2
                    WHEN i.tags LIKE '%help wanted%' THEN 1
                    ELSE 0
                END) +
                CASE
                    -- Boost known repos by +1
                    WHEN EXISTS (SELECT 1 FROM user_known_repos k WHERE k.user_id=?
                        AND k.platform=i.platform AND k.host=i.host AND k.target_id=i.project_id) THEN 1
                    ELSE 0
                END +
                CASE
                    -- Boost favorite repos by +2
                    WHEN EXISTS (SELECT 1 FROM user_favorites f WHERE f.user_id=? AND f.item_type='repo'
                        AND f.platform=i.platform AND f.host=i.host AND f.target_id=i.project_id) THEN 2
                    ELSE 0
                END +
                CASE
                    -- Boost favorite orgs by +2
                    WHEN EXISTS (SELECT 1 FROM user_favorites f WHERE f.user_id=? AND f.item_type='org'
                        AND f.platform=i.platform AND f.host=i.host AND f.target_id=i.namespace_id) THEN 2
                    ELSE 0
                END +
                CASE
                    -- Penalize issues with low save rate (5+ swipes, <15% saves)
                    WHEN (SELECT COUNT(*) FROM swipe_history sh WHERE sh.issue_id = i.id) >= 5
                        AND (SELECT COUNT(*) FROM swipe_history sh WHERE sh.issue_id = i.id AND sh.direction = 'right') * 1.0
                            / (SELECT COUNT(*) FROM swipe_history sh WHERE sh.issue_id = i.id) < 0.15
                    THEN -1
                    ELSE 0
                END) AS score
            FROM issues i
            ` + filter + unswiped + `
        ), ranked AS (
            SELECT id,platform,score,fresh,shuffle,ROW_NUMBER() OVER (
                PARTITION BY platform,host,project_id ORDER BY score DESC, fresh DESC, shuffle
            ) AS position FROM matches
        )`
	order := "position, score DESC, fresh DESC, shuffle"
	if len(ranking.platforms) > 1 && slices.Contains(ranking.platforms, ranking.preferred) {
		// First take one issue per project. Within each round, interleave
		// platforms in their normal rank order. The preferred queue starts
		// first and advances twice as fast, with no reserved empty slots.
		lead := ranking.preferred
		if limit < len(ranking.platforms) {
			// Very small clients cannot fit every platform. Rotate the lead
			// after swipes, giving the preferred source one extra turn.
			var swipes int
			if err := database.DB.QueryRowContext(r.Context(),
				"SELECT COUNT(*) FROM swipe_history WHERE user_id=?", userID).Scan(&swipes); err != nil {
				http.Error(w, "Swipe history unavailable", 500)
				return
			}
			turns := append(ranking.platforms, lead)
			lead = turns[(swipes/limit+len(turns)-1)%len(turns)]
		}
		query += `, mixed AS (
            SELECT *, platform=? AS preferred, platform=? AS leads,
                ROW_NUMBER() OVER (
                    PARTITION BY platform,position ORDER BY score DESC,fresh DESC,shuffle
                ) - 1 AS source_rank
            FROM ranked
        )`
		args = append(args, ranking.preferred, lead)
		order = "position, source_rank*(2-preferred), leads DESC, preferred DESC, score DESC, fresh DESC, shuffle"
		query += `, batch AS (SELECT * FROM mixed ORDER BY ` + order + ` LIMIT ?)`
	} else {
		query += `, batch AS (SELECT * FROM ranked ORDER BY ` + order + ` LIMIT ?)`
	}
	args = append(args, limit+1)
	query += `
        SELECT ` + issueColumns + `, b.fresh
        FROM batch b JOIN issues i ON i.id=b.id
        ORDER BY ` + order

	issues, stale, err := selectIssues(r, query, args)
	if err == nil && feed.Workers.RefreshStale(r.Context(), issues[:min(limit, len(issues))], stale) {
		// Reapply all filters after moves and removals, including the block list.
		issues, _, err = selectIssues(r, query, args)
	}
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		http.Error(w, "Failed to fetch issues", http.StatusInternalServerError)
		log.Printf("Error fetching issues: %v", err)
		return
	}
	more := len(issues) > limit
	issues = diversifyIssues(issues, limit)
	var total int
	database.DB.QueryRow("SELECT COUNT(*) FROM issues").Scan(&total)
	if issues == nil {
		issues = []models.Issue{}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(models.IssuesResponse{Issues: issues, Total: total, HasMore: more})
}

func selectIssues(r *http.Request, query string, args []any) ([]models.Issue, map[int64]bool, error) {
	rows, err := database.DB.QueryContext(r.Context(), query, args...)
	if err != nil {
		return nil, nil, err
	}
	stale := make(map[int64]bool)
	defer rows.Close()

	var issues []models.Issue
	for rows.Next() {
		var issue models.Issue
		var fresh bool
		if err := scanIssue(rows, &issue, &fresh); err != nil {
			return nil, nil, err
		}

		stale[issue.ID] = !fresh
		issues = append(issues, issue)
	}

	return issues, stale, rows.Err()
}

// diversifyIssues prefers two issues per repo, then fills any remaining
// slots in rank order. Space out repeats without changing the input slice.
func diversifyIssues(issues []models.Issue, limit int) []models.Issue {
	limit = min(limit, len(issues))
	if limit <= 0 {
		return nil
	}

	const maxPerRepo = 2
	type project struct{ platform, host, id string }
	key := func(i models.Issue) project { return project{i.Platform, i.Host, i.ProjectID} }
	counts := make(map[project]int)
	batch := make([]models.Issue, 0, limit)
	var overflow []models.Issue
	for _, issue := range issues {
		if counts[key(issue)] >= maxPerRepo {
			overflow = append(overflow, issue)
			continue
		}
		batch = append(batch, issue)
		counts[key(issue)]++
		if len(batch) == limit {
			break
		}
	}
	for _, issue := range overflow[:limit-len(batch)] {
		batch = append(batch, issue)
		counts[key(issue)]++
	}

	result := make([]models.Issue, 0, limit)
	for len(batch) > 0 {
		// Prefer the highest ranked different repo. If one repo accounts for
		// over half the remaining slots, it must go next to avoid a repeat
		// at the end (e.g. B,C,A,A,A needs to start with A).
		pick := -1
		for i := range batch {
			repo := key(batch[i])
			if len(result) > 0 && repo == key(result[len(result)-1]) {
				continue
			}
			if pick == -1 {
				pick = i
			}
			if counts[repo] > len(batch)/2 {
				pick = i
				break
			}
		}
		if pick == -1 {
			pick = 0 // Only one repo remains.
		}
		result = append(result, batch[pick])
		counts[key(batch[pick])]--
		batch = slices.Delete(batch, pick, pick+1)
	}
	return result
}

// maybeRefreshGitHubActivity checks if a user's GitHub activity should be refreshed
// and triggers a background refresh if needed. This is called asynchronously from GetIssues.
func maybeRefreshGitHubActivity(userID, githubUsername string) {
	if !github.ShouldRefreshUserActivity(userID) {
		return
	}
	if err := github.FetchUserActivity(userID, githubUsername); err != nil {
		log.Printf("Background GitHub refresh failed: %v", err)
	}
}
