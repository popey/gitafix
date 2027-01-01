package handlers

import (
	"encoding/json"
	"net/http"

	"gitafix/config"
	"gitafix/sources"
)

// GetConfig returns the application configuration for the frontend
func (feed Feed) GetConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		*config.AppConfig
		Platforms []sources.Platform `json:"platforms"`
	}{config.Get(), feed.Platforms})
}
