package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"gitafix/config"
	"gitafix/database"
)

type HealthResponse struct {
	Status    string    `json:"status"`
	Timestamp time.Time `json:"timestamp"`
}

func HealthCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	var ok int
	if len(config.Get().Languages) == 0 || database.DB.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('issues','users','user_preferences')").Scan(&ok) != nil || ok != 3 {
		http.Error(w, "Not ready", 503)
		return
	}
	response := HealthResponse{
		Status:    "ok",
		Timestamp: time.Now().UTC(),
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}
