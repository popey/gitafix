package handlers

import (
	"encoding/json"
	"log"
	"net/http"

	"bugswipe/database"
	"bugswipe/models"
)

func RecordSwipe(w http.ResponseWriter, r *http.Request) {
	var req models.SwipeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Validate direction
	if req.Direction != "left" && req.Direction != "right" && req.Direction != "up" {
		http.Error(w, "Invalid swipe direction", http.StatusBadRequest)
		return
	}

	// Ensure user exists (for anonymous device IDs)
	_, err := database.DB.Exec(
		`INSERT OR IGNORE INTO users (id) VALUES (?)`,
		req.UserID,
	)
	if err != nil {
		log.Printf("Warning: Failed to ensure user exists: %v", err)
	}

	// Insert swipe record
	result, err := database.DB.Exec(
		`INSERT INTO swipe_history (user_id, issue_id, direction, viewed_time, more_info)
		 VALUES (?, ?, ?, ?, ?)`,
		req.UserID, req.IssueID, req.Direction, req.ViewedTime, req.MoreInfo,
	)
	if err != nil {
		http.Error(w, "Failed to record swipe", http.StatusInternalServerError)
		log.Printf("Error recording swipe: %v", err)
		return
	}

	swipeID, _ := result.LastInsertId()

	// If right swipe, also save the issue
	if req.Direction == "right" {
		_, err := database.DB.Exec(
			`INSERT OR IGNORE INTO saved_issues (user_id, issue_id) VALUES (?, ?)`,
			req.UserID, req.IssueID,
		)
		if err != nil {
			log.Printf("Warning: Failed to save issue on right swipe: %v", err)
		}
	}

	response := models.SwipeResponse{
		Success: true,
		SwipeID: swipeID,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

type UndoSwipeRequest struct {
	UserID  string `json:"user_id"`
	SwipeID int64  `json:"swipe_id"`
}

func UndoSwipe(w http.ResponseWriter, r *http.Request) {
	var req UndoSwipeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Get the swipe direction and issue_id before deleting
	var direction string
	var issueID int64
	err := database.DB.QueryRow(
		`SELECT direction, issue_id FROM swipe_history WHERE id = ? AND user_id = ?`,
		req.SwipeID, req.UserID,
	).Scan(&direction, &issueID)
	if err != nil {
		http.Error(w, "Swipe not found", http.StatusNotFound)
		return
	}

	// Delete the swipe record
	_, err = database.DB.Exec(
		`DELETE FROM swipe_history WHERE id = ? AND user_id = ?`,
		req.SwipeID, req.UserID,
	)
	if err != nil {
		http.Error(w, "Failed to undo swipe", http.StatusInternalServerError)
		log.Printf("Error undoing swipe: %v", err)
		return
	}

	// If it was a right swipe, also remove from saved_issues
	if direction == "right" {
		database.DB.Exec(
			`DELETE FROM saved_issues WHERE user_id = ? AND issue_id = ?`,
			req.UserID, issueID,
		)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}
