package handlers

import (
	"encoding/json"
	"log"
	"net/http"

	"bugswipe/database"
)

// Item types for favorites and blocks
const (
	ItemTypeRepo = "repo"
	ItemTypeOrg  = "org"
)

// FavoriteItem represents a favorited repo or org
type FavoriteItem struct {
	ID        int    `json:"id"`
	ItemType  string `json:"item_type"`
	ItemName  string `json:"item_name"`
	CreatedAt string `json:"created_at"`
}

// FavoriteRequest is the request body for adding a favorite
type FavoriteRequest struct {
	ItemType string `json:"item_type"`
	ItemName string `json:"item_name"`
}

// GetFavorites returns all favorites for a user
func GetFavorites(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	rows, err := database.DB.Query(`
		SELECT id, item_type, item_name, created_at
		FROM user_favorites
		WHERE user_id = ?
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		http.Error(w, "Failed to fetch favorites", http.StatusInternalServerError)
		log.Printf("Error fetching favorites: %v", err)
		return
	}
	defer rows.Close()

	var favorites []FavoriteItem
	for rows.Next() {
		var item FavoriteItem
		if err := rows.Scan(&item.ID, &item.ItemType, &item.ItemName, &item.CreatedAt); err != nil {
			log.Printf("Error scanning favorite: %v", err)
			continue
		}
		favorites = append(favorites, item)
	}

	if favorites == nil {
		favorites = []FavoriteItem{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"favorites": favorites,
	})
}

// AddFavorite adds a repo or org to favorites
func AddFavorite(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	var req FavoriteRequest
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
		INSERT OR IGNORE INTO user_favorites (user_id, item_type, item_name)
		VALUES (?, ?, ?)
	`, userID, req.ItemType, req.ItemName)

	if err != nil {
		http.Error(w, "Failed to add favorite", http.StatusInternalServerError)
		log.Printf("Error adding favorite: %v", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// RemoveFavorite removes a repo or org from favorites
func RemoveFavorite(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	var req FavoriteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	_, err := database.DB.Exec(`
		DELETE FROM user_favorites
		WHERE user_id = ? AND item_type = ? AND item_name = ?
	`, userID, req.ItemType, req.ItemName)

	if err != nil {
		http.Error(w, "Failed to remove favorite", http.StatusInternalServerError)
		log.Printf("Error removing favorite: %v", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// GetUserFavoriteRepos returns just the repo names for use in issue filtering
func GetUserFavoriteRepos(userID string) ([]string, error) {
	rows, err := database.DB.Query(`
		SELECT item_name FROM user_favorites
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

// GetUserFavoriteOrgs returns just the org names for use in issue filtering
func GetUserFavoriteOrgs(userID string) ([]string, error) {
	rows, err := database.DB.Query(`
		SELECT item_name FROM user_favorites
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
