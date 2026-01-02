package handlers

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"

	"gitafix/database"

	"github.com/go-chi/chi/v5"
)

// Valid flag reasons - only these are accepted
var validFlagReasons = map[string]bool{
	"wrong_language":   true,
	"wrong_framework":  true,
	"not_beginner":     true,
	"stale":            true,
	"not_open_source":  true,
}

// FlagRequest is the request body for flagging an issue
type FlagRequest struct {
	Reasons []string `json:"reasons"`
}

// FlagIssue flags an issue with given reasons
func FlagIssue(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	if userID == "" {
		http.Error(w, "user_id is required", http.StatusBadRequest)
		return
	}

	issueIDStr := chi.URLParam(r, "issueID")
	issueID, err := strconv.Atoi(issueIDStr)
	if err != nil {
		http.Error(w, "Invalid issue ID", http.StatusBadRequest)
		return
	}

	var req FlagRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Validate reasons - only accept known reason codes
	if len(req.Reasons) == 0 {
		http.Error(w, "At least one reason is required", http.StatusBadRequest)
		return
	}

	validReasons := []string{}
	for _, reason := range req.Reasons {
		if validFlagReasons[reason] {
			validReasons = append(validReasons, reason)
		}
	}

	if len(validReasons) == 0 {
		http.Error(w, "No valid reasons provided", http.StatusBadRequest)
		return
	}

	// Store as JSON array
	reasonsJSON, err := json.Marshal(validReasons)
	if err != nil {
		http.Error(w, "Failed to encode reasons", http.StatusInternalServerError)
		return
	}

	// Insert or update the flag
	_, err = database.DB.Exec(`
		INSERT INTO issue_flags (user_id, issue_id, reasons)
		VALUES (?, ?, ?)
		ON CONFLICT(user_id, issue_id) DO UPDATE SET reasons = excluded.reasons, created_at = CURRENT_TIMESTAMP
	`, userID, issueID, string(reasonsJSON))

	if err != nil {
		http.Error(w, "Failed to flag issue", http.StatusInternalServerError)
		log.Printf("Error flagging issue: %v", err)
		return
	}

	log.Printf("Issue %d flagged by user %s with reasons: %v", issueID, userID[:8], validReasons)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}
