package handlers

import (
	"encoding/json"
	"log"
	"net/http"

	"bugswipe/database"
)

// BlockItem represents a blocked repo or org
type BlockItem struct {
	ID        int    `json:"id"`
	ItemType  string `json:"item_type"`
	ItemName  string `json:"item_name"`
	CreatedAt string `json:"created_at"`
}

// BlockRequest is the request body for adding a block
type BlockRequest struct {
	ItemType string `json:"item_type"`
	ItemName string `json:"item_name"`
}

// GetBlocks returns all blocks for a user
func GetBlocks(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	rows, err := database.DB.Query(`
		SELECT id, item_type, item_name, created_at
		FROM user_blocks
		WHERE user_id = ?
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		http.Error(w, "Failed to fetch blocks", http.StatusInternalServerError)
		log.Printf("Error fetching blocks: %v", err)
		return
	}
	defer rows.Close()

	var blocks []BlockItem
	for rows.Next() {
		var item BlockItem
		if err := rows.Scan(&item.ID, &item.ItemType, &item.ItemName, &item.CreatedAt); err != nil {
			log.Printf("Error scanning block: %v", err)
			continue
		}
		blocks = append(blocks, item)
	}

	if blocks == nil {
		blocks = []BlockItem{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"blocks": blocks,
	})
}

// AddBlock adds a repo or org to blocks
func AddBlock(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	var req BlockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.ItemType != ItemTypeRepo && req.ItemType != ItemTypeOrg {
		http.Error(w, "Invalid item_type (must be 'repo' or 'org')", http.StatusBadRequest)
		return
	}

	if req.ItemName == "" {
		http.Error(w, "item_name is required", http.StatusBadRequest)
		return
	}

	_, err := database.DB.Exec(`
		INSERT OR IGNORE INTO user_blocks (user_id, item_type, item_name)
		VALUES (?, ?, ?)
	`, userID, req.ItemType, req.ItemName)

	if err != nil {
		http.Error(w, "Failed to add block", http.StatusInternalServerError)
		log.Printf("Error adding block: %v", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// RemoveBlock removes a repo or org from blocks
func RemoveBlock(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	var req BlockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	_, err := database.DB.Exec(`
		DELETE FROM user_blocks
		WHERE user_id = ? AND item_type = ? AND item_name = ?
	`, userID, req.ItemType, req.ItemName)

	if err != nil {
		http.Error(w, "Failed to remove block", http.StatusInternalServerError)
		log.Printf("Error removing block: %v", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// GetUserBlockedRepos returns blocked repo names for filtering
func GetUserBlockedRepos(userID string) ([]string, error) {
	rows, err := database.DB.Query(`
		SELECT item_name FROM user_blocks
		WHERE user_id = ? AND item_type = 'repo'
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var repos []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		repos = append(repos, name)
	}
	return repos, nil
}

// GetUserBlockedOrgs returns blocked org names for filtering
func GetUserBlockedOrgs(userID string) ([]string, error) {
	rows, err := database.DB.Query(`
		SELECT item_name FROM user_blocks
		WHERE user_id = ? AND item_type = 'org'
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var orgs []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		orgs = append(orgs, name)
	}
	return orgs, nil
}
