package handlers

import (
	"encoding/json"
	"log"
	"net/http"

	"gitafix/database"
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
	Total     int `json:"total"`     // All open issues in database
	Filtered  int `json:"filtered"`  // Open issues matching user's language filters
	Available int `json:"available"` // Filtered issues user hasn't swiped yet
	Saved     int `json:"saved"`     // Issues user has saved (right swipes)
}

// GetStats returns user statistics and remaining issue counts
func (feed Feed) GetStats(w http.ResponseWriter, r *http.Request) {
	userID := accountID(r)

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

	filter, args, _, err := feed.issueFilter(r.Context(), userID)
	if err != nil {
		http.Error(w, "Preferences unavailable", 500)
		return
	}
	query := `SELECT COUNT(*), COUNT(*) FILTER (WHERE 1 ` + unswiped + `) FROM issues i ` + filter
	args = append([]any{userID, userID}, args...)
	err = database.DB.QueryRowContext(r.Context(), query, args...).Scan(&stats.Remaining.Filtered, &stats.Remaining.Available)
	if err != nil {
		http.Error(w, "Issue counts unavailable", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stats)
}
