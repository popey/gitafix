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
)

func GetIssues(w http.ResponseWriter, r *http.Request) {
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

	filter, params, githubUsername, err := issueFilter(r.Context(), userID)
	if err != nil {
		http.Error(w, "Preferences unavailable", 500)
		return
	}
	if githubUsername != "" {
		go maybeRefreshGitHubActivity(userID, githubUsername)
	}
	args := append([]any{userID, userID, userID}, params...)
	args = append(args, userID, userID, limit+1)

	// Rank narrow rows before applying LIMIT. Fetch full descriptions only
	// for the winners, with one extra match for the pagination flag.
	query := `
        WITH matches AS MATERIALIZED (
            SELECT i.id, i.repo, RANDOM() AS shuffle,
                COALESCE(i.last_checked_at,i.fetched_at,'') >= datetime('now','-24 hours') AS fresh,
                (CASE
                    WHEN i.tags LIKE '%good first issue%' OR i.tags LIKE '%first-timers-only%' OR i.tags LIKE '%good-first-issue%' THEN 3
                    WHEN i.tags LIKE '%beginner%' OR i.tags LIKE '%easy%' OR i.tags LIKE '%starter%' THEN 2
                    WHEN i.tags LIKE '%help wanted%' THEN 1
                    ELSE 0
                END +
                CASE
                    -- Boost known repos by +1
                    WHEN EXISTS (SELECT 1 FROM user_known_repos ukr WHERE ukr.user_id = ? AND ukr.repo_full_name = i.repo) THEN 1
                    ELSE 0
                END +
                CASE
                    -- Boost favorite repos by +2
                    WHEN EXISTS (SELECT 1 FROM user_favorites uf WHERE uf.user_id = ? AND uf.item_type = 'repo' AND uf.item_name = i.repo) THEN 2
                    ELSE 0
                END +
                CASE
                    -- Boost favorite orgs by +2
                    WHEN EXISTS (SELECT 1 FROM user_favorites uf WHERE uf.user_id = ? AND uf.item_type = 'org' AND substr(i.repo,1,instr(i.repo,'/')-1) = uf.item_name COLLATE NOCASE) THEN 2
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
            SELECT *,ROW_NUMBER() OVER (
                PARTITION BY repo COLLATE NOCASE ORDER BY score DESC, fresh DESC, shuffle
            ) AS position FROM matches
        ), batch AS (
            SELECT * FROM ranked ORDER BY position, score DESC, fresh DESC, shuffle LIMIT ?
        )
        SELECT i.id,i.github_id,i.title,i.description,i.repo,COALESCE(i.language,''),COALESCE(i.tags,'[]'),i.url,i.created_at,
            COALESCE(i.comment_count,0),COALESCE(i.repo_stars,0),COALESCE(i.repo_description,''),
            COALESCE(i.repo_contributors,0),COALESCE(i.repo_forks,0),
            COALESCE(i.detected_language,''),COALESCE(i.language_confidence,0),b.fresh
        FROM batch b JOIN issues i ON i.id=b.id
        ORDER BY b.position,b.score DESC,b.fresh DESC,b.shuffle`

	issues, stale, err := selectIssues(r, query, args)
	if err == nil && github.RefreshStale(r.Context(), issues[:min(limit, len(issues))], stale) {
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
		var tagsJSON string
		var fresh bool

		err := rows.Scan(
			&issue.ID,
			&issue.GitHubID,
			&issue.Title,
			&issue.Description,
			&issue.Repo,
			&issue.Language,
			&tagsJSON,
			&issue.URL,
			&issue.CreatedAt,
			&issue.CommentCount,
			&issue.RepoStars,
			&issue.RepoDescription,
			&issue.RepoContributors,
			&issue.RepoForks,
			&issue.DetectedLanguage,
			&issue.LanguageConfidence,
			&fresh,
		)
		if err != nil {
			return nil, nil, err
		}

		// Parse tags JSON
		if tagsJSON != "" {
			json.Unmarshal([]byte(tagsJSON), &issue.Tags)
		}

		stale[issue.ID] = !fresh
		issues = append(issues, issue)
	}

	return issues, stale, rows.Err()
}

func SeedIssuesIfEmpty() error {
	var count int
	err := database.DB.QueryRow("SELECT COUNT(*) FROM issues").Scan(&count)
	if err != nil {
		return err
	}

	if count > 0 {
		log.Printf("Database already has %d issues, skipping seed", count)
		return nil
	}

	log.Println("Seeding database with GitHub issues...")
	return github.FetchAndStoreIssues()
}

// diversifyIssues prefers two issues per repo, then fills any remaining
// slots in rank order. Space out repeats without changing the input slice.
func diversifyIssues(issues []models.Issue, limit int) []models.Issue {
	limit = min(limit, len(issues))
	if limit <= 0 {
		return nil
	}

	const maxPerRepo = 2
	counts := make(map[string]int)
	batch := make([]models.Issue, 0, limit)
	var overflow []models.Issue
	for _, issue := range issues {
		if counts[issue.Repo] >= maxPerRepo {
			overflow = append(overflow, issue)
			continue
		}
		batch = append(batch, issue)
		counts[issue.Repo]++
		if len(batch) == limit {
			break
		}
	}
	for _, issue := range overflow[:limit-len(batch)] {
		batch = append(batch, issue)
		counts[issue.Repo]++
	}

	result := make([]models.Issue, 0, limit)
	for len(batch) > 0 {
		// Prefer the highest ranked different repo. If one repo accounts for
		// over half the remaining slots, it must go next to avoid a repeat
		// at the end (e.g. B,C,A,A,A needs to start with A).
		pick := -1
		for i := range batch {
			repo := batch[i].Repo
			if len(result) > 0 && repo == result[len(result)-1].Repo {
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
		counts[batch[pick].Repo]--
		batch = slices.Delete(batch, pick, pick+1)
	}
	return result
}

// languageIDToGitHub maps config IDs to GitHub language names
// This handles the mismatch between frontend IDs (cpp, csharp) and
// GitHub's language names (C++, C#) stored in the database
var languageIDToGitHub = map[string][]string{
	"c":          {"C"},
	"cpp":        {"C++"},
	"csharp":     {"C#"},
	"fsharp":     {"F#"},
	"shell":      {"Shell", "Bash"},
	"objectivec": {"Objective-C"},
	// Legacy label format (for existing users with old preferences)
	"C / C++":      {"C", "C++"},
	"Shell / Bash": {"Shell", "Bash"},
}

// expandLanguages expands language IDs to GitHub language names
// e.g., "cpp" becomes ["C", "C++"], "csharp" becomes ["C#"]
func expandLanguages(languages []string) []string {
	expanded := make([]string, 0, len(languages)*2)
	for _, lang := range languages {
		if githubNames, ok := languageIDToGitHub[lang]; ok {
			expanded = append(expanded, githubNames...)
		} else {
			// No mapping needed - use as-is (e.g., "Python", "JavaScript")
			expanded = append(expanded, lang)
		}
	}
	return expanded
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
