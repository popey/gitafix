package handlers

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"gitafix/database"
	"gitafix/github"
	"gitafix/models"
)

// UUID validation pattern
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func isValidUserID(userID string) bool {
	return uuidPattern.MatchString(userID)
}

func GetIssues(w http.ResponseWriter, r *http.Request) {
	limitStr := r.URL.Query().Get("limit")
	userID := r.URL.Query().Get("user_id")

	// Validate user ID format to prevent malformed requests
	if userID != "" && !isValidUserID(userID) {
		log.Printf("Invalid user_id format rejected: %s", userID)
		http.Error(w, "Invalid user_id format", http.StatusBadRequest)
		return
	}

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

	// Check if we should refresh the user's GitHub activity in the background
	// This runs asynchronously so it doesn't slow down the response
	go maybeRefreshGitHubActivity(userID)

	// Get user's preferences including filter settings
	var languagesJSON, humanLanguagesJSON string
	var issueAgePreference, minRepoStars int
	err := database.DB.QueryRow(`
		SELECT languages, COALESCE(human_languages, '["en"]'), COALESCE(issue_age_preference, 0), COALESCE(min_repo_stars, 0)
		FROM user_preferences WHERE user_id = ?
	`, userID).Scan(&languagesJSON, &humanLanguagesJSON, &issueAgePreference, &minRepoStars)
	if err != nil {
		log.Printf("No preferences found for user %s: %v", userID, err)
		humanLanguagesJSON = `["en"]` // Default to English
		issueAgePreference = 0        // 0 = no filter
		minRepoStars = 0              // 0 = no filter (but still exclude zero-star)
	}

	var userLanguages []string
	if languagesJSON != "" {
		json.Unmarshal([]byte(languagesJSON), &userLanguages)
	}

	var humanLanguages []string
	json.Unmarshal([]byte(humanLanguagesJSON), &humanLanguages)
	if len(humanLanguages) == 0 {
		humanLanguages = []string{"en"} // Default to English
	}

	// Expand "C / C++" to both C and C++ for matching
	expandedLanguages := expandLanguages(userLanguages)
	log.Printf("User %s programming languages: %v (expanded: %v), human languages: %v, minStars: %d, maxAgeDays: %d", userID, userLanguages, expandedLanguages, humanLanguages, minRepoStars, issueAgePreference)

	// Build vibrancy filter (minimum stars)
	// Always filter out zero-star repos (personal projects), unless user explicitly chose 0
	effectiveMinStars := minRepoStars
	if effectiveMinStars == 0 {
		effectiveMinStars = 1 // Default: exclude zero-star repos
	}
	starsFilter := fmt.Sprintf("AND COALESCE(i.repo_stars, 0) >= %d", effectiveMinStars)

	// Build age filter (issue freshness)
	ageFilter := ""
	if issueAgePreference > 0 {
		ageFilter = fmt.Sprintf("AND i.created_at >= datetime('now', '-%d days')", issueAgePreference)
	}

	// Build block filter (exclude blocked repos and orgs)
	// Blocked repos are matched exactly, blocked orgs are matched by prefix (org/)
	blockFilter := `
		AND i.repo NOT IN (SELECT item_name FROM user_blocks WHERE user_id = ? AND item_type = 'repo')
		AND NOT EXISTS (
			SELECT 1 FROM user_blocks ub
			WHERE ub.user_id = ? AND ub.item_type = 'org'
			AND i.repo LIKE (ub.item_name || '/%')
		)
	`

	// Build query with optional language filter
	// Prioritize by beginner-friendliness of labels:
	// - "good first issue", "first-timers-only" = highest priority (score 3)
	// - "beginner", "easy", "starter" = medium priority (score 2)
	// - "help wanted" = lower priority (score 1)
	// - no matching labels = lowest (score 0)
	var query string
	var args []interface{}

	// Build human language filter placeholders (args added later, after prog langs)
	humanLangPlaceholders := ""
	for i := range humanLanguages {
		if i > 0 {
			humanLangPlaceholders += ", "
		}
		humanLangPlaceholders += "?"
	}

	// Human language filter: pass if matches user preference, OR no detection, OR very low confidence
	// Lowered threshold from 0.5 to 0.1 - at 10% confidence detector is truly uncertain
	// At higher confidence (even 16%), detection is likely correct so should be filtered
	humanLangFilter := `
		AND (
			i.detected_language IN (` + humanLangPlaceholders + `)
			OR i.detected_language IS NULL
			OR i.detected_language = ''
			OR COALESCE(i.language_confidence, 0) < 0.1
		)
	`

	if len(expandedLanguages) > 0 {
		// Args order must match placeholder order in query:
		// 1. userID for known_repos (in SELECT CASE)
		// 2. userID for favorite repos boost (in SELECT CASE)
		// 3. userID for favorite orgs boost (in SELECT CASE)
		// 4. programming languages (in WHERE IN clause)
		// 5. human languages (in humanLangFilter)
		// 6. userID for block repos filter
		// 7. userID for block orgs filter
		// 8. userID for swipe_history
		// 9. limit
		args = append(args, userID) // known_repos
		args = append(args, userID) // favorite repos
		args = append(args, userID) // favorite orgs

		// Build placeholders for IN clause (case-insensitive)
		progLangPlaceholders := ""
		for i, lang := range expandedLanguages {
			if i > 0 {
				progLangPlaceholders += ", "
			}
			progLangPlaceholders += "LOWER(?)"
			args = append(args, lang)
		}

		// Human language args
		for _, lang := range humanLanguages {
			args = append(args, lang)
		}

		// Block filter args
		args = append(args, userID) // block repos
		args = append(args, userID) // block orgs

		query = `
			SELECT i.id, i.github_id, i.title, i.description, i.repo, i.language, i.tags, i.url, i.created_at,
				COALESCE(i.comment_count, 0), COALESCE(i.repo_stars, 0), COALESCE(i.repo_description, ''),
				COALESCE(i.repo_contributors, 0), COALESCE(i.repo_forks, 0),
				COALESCE(i.detected_language, ''), COALESCE(i.language_confidence, 0),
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
					WHEN EXISTS (SELECT 1 FROM user_favorites uf WHERE uf.user_id = ? AND uf.item_type = 'org' AND i.repo LIKE (uf.item_name || '/%')) THEN 2
					ELSE 0
				END +
				CASE
					-- Penalize issues with low save rate (5+ swipes, <15% saves)
					WHEN (SELECT COUNT(*) FROM swipe_history sh WHERE sh.issue_id = i.id) >= 5
						AND (SELECT COUNT(*) FROM swipe_history sh WHERE sh.issue_id = i.id AND sh.direction = 'right') * 1.0
							/ (SELECT COUNT(*) FROM swipe_history sh WHERE sh.issue_id = i.id) < 0.15
					THEN -1
					ELSE 0
				END) as priority_score
			FROM issues i
			WHERE LOWER(i.language) IN (` + progLangPlaceholders + `)
			AND COALESCE(i.state, 'open') = 'open'
			` + humanLangFilter + `
			AND LENGTH(COALESCE(i.description, '')) > 20
			` + starsFilter + `
			` + ageFilter + `
			` + blockFilter + `
			AND i.id NOT IN (
				SELECT issue_id FROM swipe_history WHERE user_id = ?
			)
			ORDER BY priority_score DESC, RANDOM()
			LIMIT ?
		`
		// Fetch more to allow for diversity filtering
		fetchLimit := limit * 3
		args = append(args, userID, fetchLimit)
	} else {
		// No programming language preference - return all issues (still filter by human language)
		// Args order must match placeholder order in query:
		// 1. userID for known_repos (in SELECT CASE)
		// 2. userID for favorite repos boost (in SELECT CASE)
		// 3. userID for favorite orgs boost (in SELECT CASE)
		// 4. human languages (in humanLangFilter)
		// 5. userID for block repos filter
		// 6. userID for block orgs filter
		// 7. userID for swipe_history
		// 8. limit
		args = append(args, userID) // known_repos
		args = append(args, userID) // favorite repos
		args = append(args, userID) // favorite orgs

		for _, lang := range humanLanguages {
			args = append(args, lang)
		}

		// Block filter args
		args = append(args, userID) // block repos
		args = append(args, userID) // block orgs

		query = `
			SELECT i.id, i.github_id, i.title, i.description, i.repo, i.language, i.tags, i.url, i.created_at,
				COALESCE(i.comment_count, 0), COALESCE(i.repo_stars, 0), COALESCE(i.repo_description, ''),
				COALESCE(i.repo_contributors, 0), COALESCE(i.repo_forks, 0),
				COALESCE(i.detected_language, ''), COALESCE(i.language_confidence, 0),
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
					WHEN EXISTS (SELECT 1 FROM user_favorites uf WHERE uf.user_id = ? AND uf.item_type = 'org' AND i.repo LIKE (uf.item_name || '/%')) THEN 2
					ELSE 0
				END +
				CASE
					-- Penalize issues with low save rate (5+ swipes, <15% saves)
					WHEN (SELECT COUNT(*) FROM swipe_history sh WHERE sh.issue_id = i.id) >= 5
						AND (SELECT COUNT(*) FROM swipe_history sh WHERE sh.issue_id = i.id AND sh.direction = 'right') * 1.0
							/ (SELECT COUNT(*) FROM swipe_history sh WHERE sh.issue_id = i.id) < 0.15
					THEN -1
					ELSE 0
				END) as priority_score
			FROM issues i
			WHERE COALESCE(i.state, 'open') = 'open'
			` + humanLangFilter + `
			AND LENGTH(COALESCE(i.description, '')) > 20
			` + starsFilter + `
			` + ageFilter + `
			` + blockFilter + `
			AND i.id NOT IN (
				SELECT issue_id FROM swipe_history WHERE user_id = ?
			)
			ORDER BY priority_score DESC, RANDOM()
			LIMIT ?
		`
		// Fetch more to allow for diversity filtering
		fetchLimit := limit * 3
		args = append(args, userID, fetchLimit)
	}

	rows, err := database.DB.Query(query, args...)
	if err != nil {
		http.Error(w, "Failed to fetch issues", http.StatusInternalServerError)
		log.Printf("Error fetching issues: %v", err)
		return
	}
	defer rows.Close()

	var issues []models.Issue
	for rows.Next() {
		var issue models.Issue
		var tagsJSON string
		var priorityScore int // Used for ordering, not returned to client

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
			&priorityScore,
		)
		if err != nil {
			log.Printf("Error scanning issue: %v", err)
			continue
		}

		// Parse tags JSON
		if tagsJSON != "" {
			json.Unmarshal([]byte(tagsJSON), &issue.Tags)
		}

		issues = append(issues, issue)
	}

	// Apply diversity filter to avoid consecutive issues from the same repo
	issues = diversifyIssues(issues, limit)

	// Get total count
	var total int
	database.DB.QueryRow("SELECT COUNT(*) FROM issues").Scan(&total)

	// Check if there are more issues
	var swipedCount int
	database.DB.QueryRow("SELECT COUNT(*) FROM swipe_history WHERE user_id = ?", userID).Scan(&swipedCount)
	hasMore := (total - swipedCount) > len(issues)

	response := models.IssuesResponse{
		Issues:  issues,
		Total:   total,
		HasMore: hasMore,
	}

	if response.Issues == nil {
		response.Issues = []models.Issue{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// GetAllIssues returns all issues in the database (admin endpoint)
func GetAllIssues(w http.ResponseWriter, r *http.Request) {
	rows, err := database.DB.Query(`
		SELECT id, github_id, title, description, repo, language, tags, url, created_at,
			COALESCE(comment_count, 0), COALESCE(repo_stars, 0), COALESCE(repo_description, ''),
			COALESCE(repo_contributors, 0), COALESCE(repo_forks, 0)
		FROM issues
		ORDER BY created_at DESC
	`)
	if err != nil {
		http.Error(w, "Failed to fetch issues", http.StatusInternalServerError)
		log.Printf("Error fetching all issues: %v", err)
		return
	}
	defer rows.Close()

	var issues []models.Issue
	for rows.Next() {
		var issue models.Issue
		var tagsJSON string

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
		)
		if err != nil {
			log.Printf("Error scanning issue: %v", err)
			continue
		}

		if tagsJSON != "" {
			json.Unmarshal([]byte(tagsJSON), &issue.Tags)
		}

		issues = append(issues, issue)
	}

	if issues == nil {
		issues = []models.Issue{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"issues": issues,
		"count":  len(issues),
	})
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

// diversifyIssues reorders issues to maximize diversity:
// - Avoids consecutive issues from the same repo
// - Limits each repo to maxPerRepo issues in the result
// It returns at most `limit` issues.
func diversifyIssues(issues []models.Issue, limit int) []models.Issue {
	if len(issues) == 0 {
		return issues
	}

	const maxPerRepo = 2 // Maximum issues from same repo in one batch

	result := make([]models.Issue, 0, limit)
	used := make([]bool, len(issues))
	repoCount := make(map[string]int) // Track how many issues we've taken from each repo
	lastRepo := ""

	// Greedily select issues:
	// - Different from last repo (avoid consecutive)
	// - Under maxPerRepo limit for that repo
	for len(result) < limit {
		found := false
		for i, issue := range issues {
			if used[i] {
				continue
			}
			// Skip if same repo as last selected
			if issue.Repo == lastRepo {
				continue
			}
			// Skip if we've already taken maxPerRepo from this repo
			if repoCount[issue.Repo] >= maxPerRepo {
				continue
			}
			result = append(result, issue)
			used[i] = true
			repoCount[issue.Repo]++
			lastRepo = issue.Repo
			found = true
			break
		}
		if !found {
			// Relaxed pass: allow same repo as last, but still respect maxPerRepo
			for i, issue := range issues {
				if used[i] {
					continue
				}
				if repoCount[issue.Repo] >= maxPerRepo {
					continue
				}
				result = append(result, issue)
				used[i] = true
				repoCount[issue.Repo]++
				lastRepo = issue.Repo
				found = true
				break
			}
		}
		if !found {
			// Final pass: take anything available (when all repos hit maxPerRepo)
			for i, issue := range issues {
				if !used[i] {
					result = append(result, issue)
					used[i] = true
					repoCount[issue.Repo]++
					lastRepo = issue.Repo
					break
				}
			}
		}
		// Check if we've exhausted all issues
		allUsed := true
		for _, u := range used {
			if !u {
				allUsed = false
				break
			}
		}
		if allUsed {
			break
		}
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

// GetSkippedIssues returns issues the user has swiped left on
func GetSkippedIssues(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	rows, err := database.DB.Query(`
		SELECT i.id, i.github_id, i.title, i.description, i.repo, i.language, i.tags, i.url, i.created_at,
			COALESCE(i.comment_count, 0), COALESCE(i.repo_stars, 0), COALESCE(i.repo_description, ''),
			COALESCE(i.repo_contributors, 0), COALESCE(i.repo_forks, 0)
		FROM issues i
		INNER JOIN swipe_history sh ON i.id = sh.issue_id
		WHERE sh.user_id = ? AND sh.direction = 'left'
		ORDER BY sh.timestamp DESC
	`, userID)
	if err != nil {
		http.Error(w, "Failed to fetch issues", http.StatusInternalServerError)
		log.Printf("Error fetching skipped issues: %v", err)
		return
	}
	defer rows.Close()

	issues := scanIssueRows(rows)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"issues": issues,
		"count":  len(issues),
	})
}

// GetSavedIssuesDump returns saved issues for dump view (admin style)
func GetSavedIssuesDump(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	rows, err := database.DB.Query(`
		SELECT i.id, i.github_id, i.title, i.description, i.repo, i.language, i.tags, i.url, i.created_at,
			COALESCE(i.comment_count, 0), COALESCE(i.repo_stars, 0), COALESCE(i.repo_description, ''),
			COALESCE(i.repo_contributors, 0), COALESCE(i.repo_forks, 0)
		FROM issues i
		INNER JOIN saved_issues si ON i.id = si.issue_id
		WHERE si.user_id = ?
		ORDER BY si.timestamp DESC
	`, userID)
	if err != nil {
		http.Error(w, "Failed to fetch issues", http.StatusInternalServerError)
		log.Printf("Error fetching saved issues dump: %v", err)
		return
	}
	defer rows.Close()

	issues := scanIssueRows(rows)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"issues": issues,
		"count":  len(issues),
	})
}

// GetAvailableIssues returns issues the user hasn't swiped on yet
func GetAvailableIssues(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	rows, err := database.DB.Query(`
		SELECT i.id, i.github_id, i.title, i.description, i.repo, i.language, i.tags, i.url, i.created_at,
			COALESCE(i.comment_count, 0), COALESCE(i.repo_stars, 0), COALESCE(i.repo_description, ''),
			COALESCE(i.repo_contributors, 0), COALESCE(i.repo_forks, 0)
		FROM issues i
		WHERE COALESCE(i.state, 'open') = 'open'
			AND i.id NOT IN (SELECT issue_id FROM swipe_history WHERE user_id = ?)
			AND i.id NOT IN (SELECT issue_id FROM saved_issues WHERE user_id = ?)
		ORDER BY i.created_at DESC
	`, userID, userID)
	if err != nil {
		http.Error(w, "Failed to fetch issues", http.StatusInternalServerError)
		log.Printf("Error fetching available issues: %v", err)
		return
	}
	defer rows.Close()

	issues := scanIssueRows(rows)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"issues": issues,
		"count":  len(issues),
	})
}

// GetFilteredIssues returns issues that match the user's language preferences
func GetFilteredIssues(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	// Get user's language preferences
	var languagesJSON string
	err := database.DB.QueryRow(`SELECT languages FROM user_preferences WHERE user_id = ?`, userID).Scan(&languagesJSON)

	var userLanguages []string
	if err == nil && languagesJSON != "" {
		json.Unmarshal([]byte(languagesJSON), &userLanguages)
	}

	var rows *sql.Rows
	if len(userLanguages) == 0 {
		// No language filter - return all open issues not swiped
		rows, err = database.DB.Query(`
			SELECT i.id, i.github_id, i.title, i.description, i.repo, i.language, i.tags, i.url, i.created_at,
				COALESCE(i.comment_count, 0), COALESCE(i.repo_stars, 0), COALESCE(i.repo_description, ''),
				COALESCE(i.repo_contributors, 0), COALESCE(i.repo_forks, 0)
			FROM issues i
			WHERE COALESCE(i.state, 'open') = 'open'
				AND i.id NOT IN (SELECT issue_id FROM swipe_history WHERE user_id = ?)
				AND i.id NOT IN (SELECT issue_id FROM saved_issues WHERE user_id = ?)
			ORDER BY i.created_at DESC
		`, userID, userID)
	} else {
		// Apply language filter (case-insensitive)
		expanded := expandLanguages(userLanguages)
		placeholders := make([]string, len(expanded))
		args := make([]interface{}, 0, len(expanded)+2)
		args = append(args, userID, userID)
		for i, lang := range expanded {
			placeholders[i] = "LOWER(?)"
			args = append(args, lang)
		}

		query := fmt.Sprintf(`
			SELECT i.id, i.github_id, i.title, i.description, i.repo, i.language, i.tags, i.url, i.created_at,
				COALESCE(i.comment_count, 0), COALESCE(i.repo_stars, 0), COALESCE(i.repo_description, ''),
				COALESCE(i.repo_contributors, 0), COALESCE(i.repo_forks, 0)
			FROM issues i
			WHERE COALESCE(i.state, 'open') = 'open'
				AND i.id NOT IN (SELECT issue_id FROM swipe_history WHERE user_id = ?)
				AND i.id NOT IN (SELECT issue_id FROM saved_issues WHERE user_id = ?)
				AND LOWER(i.language) IN (%s)
			ORDER BY i.created_at DESC
		`, strings.Join(placeholders, ","))

		rows, err = database.DB.Query(query, args...)
	}

	if err != nil {
		http.Error(w, "Failed to fetch issues", http.StatusInternalServerError)
		log.Printf("Error fetching filtered issues: %v", err)
		return
	}
	defer rows.Close()

	issues := scanIssueRows(rows)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"issues": issues,
		"count":  len(issues),
	})
}

// maybeRefreshGitHubActivity checks if a user's GitHub activity should be refreshed
// and triggers a background refresh if needed. This is called asynchronously from GetIssues.
func maybeRefreshGitHubActivity(userID string) {
	// Get user's GitHub username
	var githubUsername *string
	err := database.DB.QueryRow(
		`SELECT github_username FROM user_preferences WHERE user_id = ?`,
		userID,
	).Scan(&githubUsername)

	if err != nil || githubUsername == nil || *githubUsername == "" {
		return // No GitHub username, nothing to refresh
	}

	// Check if refresh is needed (stale data AND user is still active)
	if !github.ShouldRefreshUserActivity(userID) {
		return
	}

	log.Printf("Triggering background GitHub activity refresh for user %s (username: %s)", userID, *githubUsername)

	// Refresh in this goroutine (we're already running async)
	if err := github.FetchUserActivity(userID, *githubUsername); err != nil {
		log.Printf("Background GitHub refresh failed for user %s: %v", userID, err)
	}
}

// scanIssueRows is a helper to scan issue rows into a slice
func scanIssueRows(rows *sql.Rows) []models.Issue {
	var issues []models.Issue
	for rows.Next() {
		var issue models.Issue
		var tagsJSON string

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
		)
		if err != nil {
			log.Printf("Error scanning issue: %v", err)
			continue
		}

		if tagsJSON != "" {
			json.Unmarshal([]byte(tagsJSON), &issue.Tags)
		}

		issues = append(issues, issue)
	}

	if issues == nil {
		issues = []models.Issue{}
	}
	return issues
}
