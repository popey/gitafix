package handlers

import (
	"encoding/json"
	"net/http"

	"gitafix/reports"
)

// GetAdminStats returns site-wide statistics with optional time filtering.
func GetAdminStats(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "all"
	}
	stats, err := reports.SiteStats(r.Context(), period)
	if err == reports.ErrInvalidPeriod {
		http.Error(w, "Invalid period. Use: today, week, month, year, or all", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, "Site statistics unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stats)
}
