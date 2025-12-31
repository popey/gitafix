package handlers

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	"bugswipe/database"
)

// StatsResponse contains user statistics and issue counts
type StatsResponse struct {
	Swipes    SwipeCounts `json:"swipes"`
	Remaining IssueCounts `json:"remaining"`
}

// SwipeCounts tracks swipe totals by direction
type SwipeCounts struct {
	Left  int `json:"left"`
	Right int `json:"right"`
	Total int `json:"total"`
}

// IssueCounts tracks issue availability
type IssueCounts struct {
	Total       int `json:"total"`        // All open issues in database
	Filtered    int `json:"filtered"`     // Open issues matching user's language filters
	Available   int `json:"available"`    // Filtered issues user hasn't swiped yet
	Saved       int `json:"saved"`        // Issues user has saved (right swipes)
}

// GetStats returns user statistics and remaining issue counts
func GetStats(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	if userID == "" {
		http.Error(w, "Missing user_id parameter", http.StatusBadRequest)
		return
	}

	var stats StatsResponse

	// Count swipes by direction
	err := database.DB.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN direction = 'left' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN direction = 'right' THEN 1 ELSE 0 END), 0),
			COUNT(*)
		FROM swipe_history
		WHERE user_id = ?
	`, userID).Scan(&stats.Swipes.Left, &stats.Swipes.Right, &stats.Swipes.Total)
	if err != nil {
		log.Printf("Error counting swipes: %v", err)
	}

	// Count total open issues
	err = database.DB.QueryRow(`
		SELECT COUNT(*) FROM issues WHERE COALESCE(state, 'open') = 'open'
	`).Scan(&stats.Remaining.Total)
	if err != nil {
		log.Printf("Error counting total issues: %v", err)
	}

	// Count saved issues
	err = database.DB.QueryRow(`
		SELECT COUNT(*) FROM saved_issues WHERE user_id = ?
	`, userID).Scan(&stats.Remaining.Saved)
	if err != nil {
		log.Printf("Error counting saved issues: %v", err)
	}

	// Get user's preferences for filtered count
	var languagesJSON string
	var minRepoStars, issueAgePreference int
	err = database.DB.QueryRow(`
		SELECT COALESCE(languages, '[]'), COALESCE(min_repo_stars, 0), COALESCE(issue_age_preference, 0)
		FROM user_preferences WHERE user_id = ?
	`, userID).Scan(&languagesJSON, &minRepoStars, &issueAgePreference)
	if err != nil {
		// No preferences - use defaults
		languagesJSON = "[]"
		minRepoStars = 0
		issueAgePreference = 0
	}

	var userLanguages []string
	if languagesJSON != "" {
		json.Unmarshal([]byte(languagesJSON), &userLanguages)
	}

	// Expand languages (e.g., "C / C++" -> "C", "C++")
	expandedLanguages := expandLanguages(userLanguages)

	// Build vibrancy filter (minimum stars)
	effectiveMinStars := minRepoStars
	if effectiveMinStars == 0 {
		effectiveMinStars = 1 // Default: exclude zero-star repos
	}
	starsFilter := fmt.Sprintf("AND COALESCE(repo_stars, 0) >= %d", effectiveMinStars)

	// Build age filter (issue freshness)
	ageFilter := ""
	if issueAgePreference > 0 {
		ageFilter = fmt.Sprintf("AND created_at >= datetime('now', '-%d days')", issueAgePreference)
	}

	if len(expandedLanguages) > 0 {
		// Count filtered issues (matching user's languages + vibrancy + age)
		placeholders := ""
		args := make([]interface{}, len(expandedLanguages))
		for i, lang := range expandedLanguages {
			if i > 0 {
				placeholders += ", "
			}
			placeholders += "LOWER(?)"
			args[i] = lang
		}

		query := `
			SELECT COUNT(*) FROM issues
			WHERE COALESCE(state, 'open') = 'open'
			AND LOWER(language) IN (` + placeholders + `)
			` + starsFilter + `
			` + ageFilter + `
		`
		err = database.DB.QueryRow(query, args...).Scan(&stats.Remaining.Filtered)
		if err != nil {
			log.Printf("Error counting filtered issues: %v", err)
			stats.Remaining.Filtered = stats.Remaining.Total
		}

		// Count available (filtered and not yet swiped)
		args = append(args, userID)
		query = `
			SELECT COUNT(*) FROM issues
			WHERE COALESCE(state, 'open') = 'open'
			AND LOWER(language) IN (` + placeholders + `)
			` + starsFilter + `
			` + ageFilter + `
			AND id NOT IN (SELECT issue_id FROM swipe_history WHERE user_id = ?)
		`
		err = database.DB.QueryRow(query, args...).Scan(&stats.Remaining.Available)
		if err != nil {
			log.Printf("Error counting available issues: %v", err)
		}
	} else {
		// No language filter - apply only vibrancy and age filters
		query := `
			SELECT COUNT(*) FROM issues
			WHERE COALESCE(state, 'open') = 'open'
			` + starsFilter + `
			` + ageFilter + `
		`
		err = database.DB.QueryRow(query).Scan(&stats.Remaining.Filtered)
		if err != nil {
			log.Printf("Error counting filtered issues (no lang): %v", err)
			stats.Remaining.Filtered = stats.Remaining.Total
		}

		query = `
			SELECT COUNT(*) FROM issues
			WHERE COALESCE(state, 'open') = 'open'
			` + starsFilter + `
			` + ageFilter + `
			AND id NOT IN (SELECT issue_id FROM swipe_history WHERE user_id = ?)
		`
		err = database.DB.QueryRow(query, userID).Scan(&stats.Remaining.Available)
		if err != nil {
			log.Printf("Error counting available issues (no lang): %v", err)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stats)
}
