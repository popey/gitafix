package handlers

import (
	"encoding/json"
	"net/http"

	"bugswipe/config"
)

// GetConfig returns the application configuration for the frontend
func GetConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(config.Get())
}
