package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"

	"gitafix/database"
	"gitafix/models"

	"github.com/go-chi/chi/v5"
)

// Library returns only the metadata shown in the Profile browser.
func Library(w http.ResponseWriter, r *http.Request) {
	id := accountID(r)
	page := 0
	if raw := r.URL.Query().Get("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 10000 {
			http.Error(w, "Invalid page", 400)
			return
		}
		page = n
	}
	const size = 50
	query := `SELECT i.id,i.title,i.repo,COALESCE(i.language,''),i.url,i.created_at FROM issues i `
	order := "i.created_at"
	var args []any
	list := chi.URLParam(r, "list")
	switch list {
	case "all":
		query += "WHERE COALESCE(i.state,'open')='open' "
	case "skipped":
		query += `JOIN swipe_history sh ON sh.issue_id=i.id WHERE sh.user_id=? AND sh.direction='left' `
		args = append(args, id)
		order = "sh.timestamp"
	case "saved":
		query += `JOIN saved_issues s ON s.issue_id=i.id WHERE s.user_id=? `
		args = append(args, id)
		order = "s.timestamp"
	case "available", "filtered":
		filter, params, _, err := issueFilter(r.Context(), id)
		if err != nil {
			http.Error(w, "Preferences unavailable", 500)
			return
		}
		query += filter
		args = params
		if list == "available" {
			query += unswiped
			args = append(args, id, id)
		}
	default:
		http.NotFound(w, r)
		return
	}
	query += "ORDER BY " + order + " DESC, i.id DESC LIMIT ? OFFSET ?"
	rows, err := database.DB.QueryContext(r.Context(), query, append(args, size+1, page*size)...)
	if err != nil {
		http.Error(w, "Issues unavailable", 500)
		return
	}
	defer rows.Close()
	issues := make([]models.Issue, 0, size+1)
	for rows.Next() {
		var i models.Issue
		if err := rows.Scan(&i.ID, &i.Title, &i.Repo, &i.Language, &i.URL, &i.CreatedAt); err != nil {
			http.Error(w, "Issue unavailable", 500)
			return
		}
		issues = append(issues, i)
	}
	if rows.Err() != nil {
		http.Error(w, "Issues unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(models.IssuesResponse{Issues: issues[:min(len(issues), size)], HasMore: len(issues) > size})
}
