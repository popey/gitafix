package handlers

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	"bugswipe/database"
	"bugswipe/github"
	"bugswipe/models"
)

func GetPreferences(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	if userID == "" {
		http.Error(w, "Missing user_id parameter", http.StatusBadRequest)
		return
	}
	if !isValidUserID(userID) {
		http.Error(w, "Invalid user_id format", http.StatusBadRequest)
		return
	}

	var prefs models.UserPreferences
	var languagesJSON, humanLanguagesJSON, frameworksJSON, orgsJSON, tagWeightsJSON string
	var githubUsername *string // Still read from DB but don't expose in response

	err := database.DB.QueryRow(`
		SELECT user_id, COALESCE(github_username, ''), languages, COALESCE(human_languages, '["en"]'), frameworks, organizations, issue_age_preference, COALESCE(min_repo_stars, 0), tag_weights
		FROM user_preferences WHERE user_id = ?
	`, userID).Scan(
		&prefs.UserID,
		&githubUsername, // Read but don't use in response
		&languagesJSON,
		&humanLanguagesJSON,
		&frameworksJSON,
		&orgsJSON,
		&prefs.IssueAgePreference,
		&prefs.MinRepoStars,
		&tagWeightsJSON,
	)

	if err != nil {
		// Return default preferences if not found
		prefs = models.UserPreferences{
			UserID:             userID,
			GitHubUsername:     "", // Never expose in response
			Languages:          []string{},
			HumanLanguages:     []string{"en"}, // Default to English
			Frameworks:         []string{},
			Organizations:      []string{},
			IssueAgePreference: 0,  // 0 = no age filter
			MinRepoStars:       0,  // 0 = no stars filter
			TagWeights:         map[string]float64{},
		}
	} else {
		prefs.UserID = userID
		// Note: We intentionally don't set prefs.GitHubUsername here
		// to avoid exposing PII via the API. GitHub username is stored
		// client-side in localStorage and only sent TO the server, never FROM.
		json.Unmarshal([]byte(languagesJSON), &prefs.Languages)
		json.Unmarshal([]byte(humanLanguagesJSON), &prefs.HumanLanguages)
		json.Unmarshal([]byte(frameworksJSON), &prefs.Frameworks)
		json.Unmarshal([]byte(orgsJSON), &prefs.Organizations)
		json.Unmarshal([]byte(tagWeightsJSON), &prefs.TagWeights)

		if prefs.Languages == nil {
			prefs.Languages = []string{}
		}
		if prefs.HumanLanguages == nil || len(prefs.HumanLanguages) == 0 {
			prefs.HumanLanguages = []string{"en"} // Default to English
		}
		if prefs.Frameworks == nil {
			prefs.Frameworks = []string{}
		}
		if prefs.Organizations == nil {
			prefs.Organizations = []string{}
		}
		if prefs.TagWeights == nil {
			prefs.TagWeights = map[string]float64{}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(prefs)
}

// Valid values for bounded integer preferences
var validMinRepoStars = map[int]bool{0: true, 1: true, 10: true, 100: true, 1000: true, 10000: true}
var validIssueAgePreference = map[int]bool{0: true, 7: true, 30: true, 90: true, 365: true}

func UpdatePreferences(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID             string             `json:"user_id"`
		GitHubUsername     string             `json:"github_username"`
		Languages          []string           `json:"languages"`
		HumanLanguages     []string           `json:"human_languages"`
		Frameworks         []string           `json:"frameworks"`
		Organizations      []string           `json:"organizations"`
		IssueAgePreference int                `json:"issue_age_preference"`
		MinRepoStars       int                `json:"min_repo_stars"`
		TagWeights         map[string]float64 `json:"tag_weights"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Validate user_id
	if req.UserID == "" {
		http.Error(w, "Missing user_id", http.StatusBadRequest)
		return
	}
	if !isValidUserID(req.UserID) {
		http.Error(w, "Invalid user_id format", http.StatusBadRequest)
		return
	}
	userID := req.UserID

	// Validate min_repo_stars (must be one of the valid options)
	if !validMinRepoStars[req.MinRepoStars] {
		http.Error(w, "Invalid min_repo_stars value", http.StatusBadRequest)
		return
	}

	// Validate issue_age_preference (must be one of the valid options)
	if !validIssueAgePreference[req.IssueAgePreference] {
		http.Error(w, "Invalid issue_age_preference value", http.StatusBadRequest)
		return
	}

	// Validate github_username length (GitHub max is 39)
	if len(req.GitHubUsername) > 39 {
		http.Error(w, "GitHub username too long", http.StatusBadRequest)
		return
	}

	// Validate array lengths and item lengths
	if len(req.Languages) > 50 {
		http.Error(w, "Too many languages (max 50)", http.StatusBadRequest)
		return
	}
	for _, lang := range req.Languages {
		if len(lang) > 50 {
			http.Error(w, "Language name too long (max 50 chars)", http.StatusBadRequest)
			return
		}
	}

	if len(req.HumanLanguages) > 20 {
		http.Error(w, "Too many human languages (max 20)", http.StatusBadRequest)
		return
	}
	for _, lang := range req.HumanLanguages {
		if len(lang) > 10 {
			http.Error(w, "Human language code too long (max 10 chars)", http.StatusBadRequest)
			return
		}
	}

	if len(req.Frameworks) > 50 {
		http.Error(w, "Too many frameworks (max 50)", http.StatusBadRequest)
		return
	}
	for _, fw := range req.Frameworks {
		if len(fw) > 100 {
			http.Error(w, "Framework name too long (max 100 chars)", http.StatusBadRequest)
			return
		}
	}

	if len(req.Organizations) > 50 {
		http.Error(w, "Too many organizations (max 50)", http.StatusBadRequest)
		return
	}
	for _, org := range req.Organizations {
		if len(org) > 100 {
			http.Error(w, "Organization name too long (max 100 chars)", http.StatusBadRequest)
			return
		}
	}

	// Validate tag_weights
	if len(req.TagWeights) > 100 {
		http.Error(w, "Too many tag weights (max 100)", http.StatusBadRequest)
		return
	}
	for tag, weight := range req.TagWeights {
		if len(tag) > 100 {
			http.Error(w, "Tag name too long (max 100 chars)", http.StatusBadRequest)
			return
		}
		if weight < -10 || weight > 10 {
			http.Error(w, "Tag weight out of range (-10 to 10)", http.StatusBadRequest)
			return
		}
	}

	// Ensure user exists (for anonymous device IDs)
	database.DB.Exec(`INSERT OR IGNORE INTO users (id) VALUES (?)`, userID)

	// Default human languages to English if not provided
	if len(req.HumanLanguages) == 0 {
		req.HumanLanguages = []string{"en"}
	}

	languagesJSON, _ := json.Marshal(req.Languages)
	humanLanguagesJSON, _ := json.Marshal(req.HumanLanguages)
	frameworksJSON, _ := json.Marshal(req.Frameworks)
	orgsJSON, _ := json.Marshal(req.Organizations)
	tagWeightsJSON, _ := json.Marshal(req.TagWeights)

	// Handle github_username - store NULL if empty string
	var githubUsername interface{}
	if req.GitHubUsername != "" {
		githubUsername = req.GitHubUsername
	}

	_, err := database.DB.Exec(`
		INSERT INTO user_preferences (user_id, github_username, languages, human_languages, frameworks, organizations, issue_age_preference, min_repo_stars, tag_weights, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			github_username = excluded.github_username,
			languages = excluded.languages,
			human_languages = excluded.human_languages,
			frameworks = excluded.frameworks,
			organizations = excluded.organizations,
			issue_age_preference = excluded.issue_age_preference,
			min_repo_stars = excluded.min_repo_stars,
			tag_weights = excluded.tag_weights,
			updated_at = excluded.updated_at
	`, userID, githubUsername, languagesJSON, humanLanguagesJSON, frameworksJSON, orgsJSON, req.IssueAgePreference, req.MinRepoStars, tagWeightsJSON, time.Now())

	if err != nil {
		http.Error(w, "Failed to update preferences", http.StatusInternalServerError)
		log.Printf("Error updating preferences: %v", err)
		return
	}

	// If GitHub username was provided, trigger activity fetch in background
	if req.GitHubUsername != "" && github.ShouldRefreshUserActivity(userID) {
		go func() {
			log.Printf("Starting background GitHub activity fetch for user %s", userID)
			if err := github.FetchUserActivity(userID, req.GitHubUsername); err != nil {
				log.Printf("Warning: Failed to fetch GitHub activity for user %s: %v", userID, err)
				return
			}
			// After fetching activity, fetch issues from known repos
			if err := github.FetchIssuesFromKnownRepos(userID); err != nil {
				log.Printf("Warning: Failed to fetch issues from known repos for user %s: %v", userID, err)
			}
		}()
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func DeleteUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string `json:"user_id"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	// Delete user (cascades to preferences, swipes, saved issues)
	result, err := database.DB.Exec("DELETE FROM users WHERE id = ?", req.UserID)
	if err != nil {
		http.Error(w, "Failed to delete user", http.StatusInternalServerError)
		log.Printf("Error deleting user: %v", err)
		return
	}

	rowsAffected, _ := result.RowsAffected()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"deleted": rowsAffected > 0,
	})
}
