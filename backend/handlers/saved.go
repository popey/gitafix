package handlers

import (
	"encoding/json"
	"log"
	"net/http"

	"bugswipe/database"
	"bugswipe/models"
)

type SaveRequest struct {
	UserID  string `json:"user_id"`
	IssueID int64  `json:"issue_id"`
}

func SaveIssue(w http.ResponseWriter, r *http.Request) {
	var req SaveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Ensure user exists (for anonymous device IDs)
	database.DB.Exec(`INSERT OR IGNORE INTO users (id) VALUES (?)`, req.UserID)

	_, err := database.DB.Exec(
		`INSERT OR IGNORE INTO saved_issues (user_id, issue_id) VALUES (?, ?)`,
		req.UserID, req.IssueID,
	)
	if err != nil {
		http.Error(w, "Failed to save issue", http.StatusInternalServerError)
		log.Printf("Error saving issue: %v", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func GetSavedIssues(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	if userID == "" {
		http.Error(w, "Missing user_id parameter", http.StatusBadRequest)
		return
	}

	query := `
		SELECT s.id, s.timestamp, i.id, i.github_id, i.title, i.description, i.repo, i.language, i.tags, i.url, i.created_at,
			COALESCE(i.comment_count, 0), COALESCE(i.repo_stars, 0), COALESCE(i.repo_description, ''),
			COALESCE(i.repo_contributors, 0), COALESCE(i.repo_forks, 0), COALESCE(i.state, 'open')
		FROM saved_issues s
		JOIN issues i ON s.issue_id = i.id
		WHERE s.user_id = ?
		ORDER BY s.timestamp DESC
	`

	rows, err := database.DB.Query(query, userID)
	if err != nil {
		http.Error(w, "Failed to fetch saved issues", http.StatusInternalServerError)
		log.Printf("Error fetching saved issues: %v", err)
		return
	}
	defer rows.Close()

	var savedIssues []models.SavedIssue
	for rows.Next() {
		var si models.SavedIssue
		var tagsJSON string

		err := rows.Scan(
			&si.ID,
			&si.SavedAt,
			&si.Issue.ID,
			&si.Issue.GitHubID,
			&si.Issue.Title,
			&si.Issue.Description,
			&si.Issue.Repo,
			&si.Issue.Language,
			&tagsJSON,
			&si.Issue.URL,
			&si.Issue.CreatedAt,
			&si.Issue.CommentCount,
			&si.Issue.RepoStars,
			&si.Issue.RepoDescription,
			&si.Issue.RepoContributors,
			&si.Issue.RepoForks,
			&si.Issue.State,
		)
		if err != nil {
			log.Printf("Error scanning saved issue: %v", err)
			continue
		}

		if tagsJSON != "" {
			json.Unmarshal([]byte(tagsJSON), &si.Issue.Tags)
		}

		savedIssues = append(savedIssues, si)
	}

	response := models.SavedIssuesResponse{SavedIssues: savedIssues}
	if response.SavedIssues == nil {
		response.SavedIssues = []models.SavedIssue{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func DeleteSavedIssue(w http.ResponseWriter, r *http.Request) {
	var req SaveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	result, err := database.DB.Exec(
		`DELETE FROM saved_issues WHERE user_id = ? AND issue_id = ?`,
		req.UserID, req.IssueID,
	)
	if err != nil {
		http.Error(w, "Failed to delete saved issue", http.StatusInternalServerError)
		log.Printf("Error deleting saved issue: %v", err)
		return
	}

	rowsAffected, _ := result.RowsAffected()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"deleted": rowsAffected > 0,
	})
}

func GetRankedSavedIssues(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	if userID == "" {
		http.Error(w, "Missing user_id parameter", http.StatusBadRequest)
		return
	}

	query := `
		SELECT s.id, s.preference_score, s.timestamp, i.id, i.github_id, i.title, i.description, i.repo, i.language, i.tags, i.url, i.created_at,
			COALESCE(i.comment_count, 0), COALESCE(i.repo_stars, 0), COALESCE(i.repo_description, ''),
			COALESCE(i.repo_contributors, 0), COALESCE(i.repo_forks, 0), COALESCE(i.state, 'open')
		FROM saved_issues s
		JOIN issues i ON s.issue_id = i.id
		WHERE s.user_id = ?
		ORDER BY s.preference_score DESC, s.timestamp DESC
	`

	rows, err := database.DB.Query(query, userID)
	if err != nil {
		http.Error(w, "Failed to fetch ranked saved issues", http.StatusInternalServerError)
		log.Printf("Error fetching ranked saved issues: %v", err)
		return
	}
	defer rows.Close()

	var savedIssues []models.SavedIssue
	for rows.Next() {
		var si models.SavedIssue
		var tagsJSON string

		err := rows.Scan(
			&si.ID,
			&si.PreferenceScore,
			&si.SavedAt,
			&si.Issue.ID,
			&si.Issue.GitHubID,
			&si.Issue.Title,
			&si.Issue.Description,
			&si.Issue.Repo,
			&si.Issue.Language,
			&tagsJSON,
			&si.Issue.URL,
			&si.Issue.CreatedAt,
			&si.Issue.CommentCount,
			&si.Issue.RepoStars,
			&si.Issue.RepoDescription,
			&si.Issue.RepoContributors,
			&si.Issue.RepoForks,
			&si.Issue.State,
		)
		if err != nil {
			log.Printf("Error scanning ranked saved issue: %v", err)
			continue
		}

		if tagsJSON != "" {
			json.Unmarshal([]byte(tagsJSON), &si.Issue.Tags)
		}

		savedIssues = append(savedIssues, si)
	}

	response := models.SavedIssuesResponse{SavedIssues: savedIssues}
	if response.SavedIssues == nil {
		response.SavedIssues = []models.SavedIssue{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}
