package handlers

import (
	"encoding/json"
	"log"
	"net/http"

	"gitafix/database"
	"gitafix/models"
)

type SaveRequest struct {
	IssueID int64 `json:"issue_id"`
}

func SaveIssue(w http.ResponseWriter, r *http.Request) {
	var req SaveRequest
	if !decodeBody(w, r, &req) {
		return
	}

	_, err := database.DB.Exec(
		`INSERT OR IGNORE INTO saved_issues (user_id, issue_id) VALUES (?, ?)`,
		accountID(r), req.IssueID,
	)
	if err != nil {
		http.Error(w, "Failed to save issue", http.StatusInternalServerError)
		log.Printf("Error saving issue: %v", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func GetSavedIssues(w http.ResponseWriter, r *http.Request) {
	getSavedIssues(w, r, false)
}

func GetRankedSavedIssues(w http.ResponseWriter, r *http.Request) {
	getSavedIssues(w, r, true)
}

func getSavedIssues(w http.ResponseWriter, r *http.Request, ranked bool) {
	score, order := "0", "s.timestamp DESC"
	if ranked {
		score, order = "COALESCE(s.preference_score,0)", "s.preference_score DESC, s.timestamp DESC"
	}
	rows, err := database.DB.QueryContext(r.Context(), `
        SELECT `+issueColumns+`, s.id, s.timestamp, `+score+`
        FROM saved_issues s
        JOIN issues i ON s.issue_id = i.id
        WHERE s.user_id = ?
        ORDER BY `+order, accountID(r))
	if err != nil {
		http.Error(w, "Failed to fetch saved issues", http.StatusInternalServerError)
		log.Printf("Error fetching saved issues: %v", err)
		return
	}
	defer rows.Close()

	savedIssues := []models.SavedIssue{}
	for rows.Next() {
		var si models.SavedIssue
		if err := scanIssue(rows, &si.Issue, &si.ID, &si.SavedAt, &si.PreferenceScore); err != nil {
			http.Error(w, "Failed to fetch saved issues", http.StatusInternalServerError)
			log.Printf("Error scanning saved issue: %v", err)
			return
		}
		savedIssues = append(savedIssues, si)
	}
	if rows.Err() != nil {
		http.Error(w, "Failed to fetch saved issues", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(models.SavedIssuesResponse{SavedIssues: savedIssues})
}

func DeleteSavedIssue(w http.ResponseWriter, r *http.Request) {
	var req SaveRequest
	if !decodeBody(w, r, &req) {
		return
	}

	result, err := database.DB.Exec(
		`DELETE FROM saved_issues WHERE user_id = ? AND issue_id = ?`,
		accountID(r), req.IssueID,
	)
	if err != nil {
		http.Error(w, "Failed to delete saved issue", http.StatusInternalServerError)
		log.Printf("Error deleting saved issue: %v", err)
		return
	}

	rowsAffected, _ := result.RowsAffected()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"deleted": rowsAffected > 0,
	})
}
