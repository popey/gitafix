package handlers

import (
	"encoding/json"
	"log"
	"net/http"

	"gitafix/database"
	"gitafix/models"
)

func RecordSwipe(w http.ResponseWriter, r *http.Request) {
	var req models.SwipeRequest
	if !decodeBody(w, r, &req) {
		return
	}

	// Validate direction
	if req.Direction != "left" && req.Direction != "right" && req.Direction != "up" {
		http.Error(w, "Invalid swipe direction", http.StatusBadRequest)
		return
	}

	// Insert swipe record
	result, err := database.DB.Exec(
		`INSERT INTO swipe_history (user_id, issue_id, direction, viewed_time, more_info)
		 VALUES (?, ?, ?, ?, ?)`,
		accountID(r), req.IssueID, req.Direction, req.ViewedTime, req.MoreInfo,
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
			accountID(r), req.IssueID,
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
	SwipeID int64 `json:"swipe_id"`
}

func UndoSwipe(w http.ResponseWriter, r *http.Request) {
	var req UndoSwipeRequest
	if !decodeBody(w, r, &req) {
		return
	}

	// Get the swipe direction and issue_id before deleting
	var direction string
	var issueID int64
	err := database.DB.QueryRow(
		`SELECT direction, issue_id FROM swipe_history WHERE id = ? AND user_id = ?`,
		req.SwipeID, accountID(r),
	).Scan(&direction, &issueID)
	if err != nil {
		http.Error(w, "Swipe not found", http.StatusNotFound)
		return
	}

	// Delete the swipe record
	_, err = database.DB.Exec(
		`DELETE FROM swipe_history WHERE id = ? AND user_id = ?`,
		req.SwipeID, accountID(r),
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
			accountID(r), issueID,
		)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}
