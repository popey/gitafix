package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"time"

	"gitafix/database"
	"gitafix/github"
	"gitafix/models"
	"gitafix/sources"
)

// ResetDisabledPreferences runs before serving, even for readers who never
// visit while the source is off. A later re-enable must not restore the bias.
func ResetDisabledPreferences(platforms []sources.Platform) error {
	ids := make([]string, 0, len(platforms))
	for _, p := range platforms {
		ids = append(ids, p.ID)
	}
	enabled, _ := json.Marshal(ids)
	_, err := database.DB.Exec(`UPDATE user_preferences SET preferred_platform=''
    WHERE preferred_platform<>'' AND preferred_platform NOT IN (SELECT value FROM json_each(?))`, string(enabled))
	return err
}

func GetPreferences(w http.ResponseWriter, r *http.Request) {
	userID := accountID(r)
	var prefs models.UserPreferences
	var selection sql.NullString
	var languagesJSON, humanLanguagesJSON, frameworksJSON, orgsJSON, tagWeightsJSON string

	err := database.DB.QueryRow(`
		SELECT COALESCE(languages, '[]'), COALESCE(human_languages, '["en"]'),
			COALESCE(frameworks, '[]'), COALESCE(organizations, '[]'),
			COALESCE(issue_age_preference, 0), COALESCE(min_repo_stars, 0),
			COALESCE(tag_weights, '{}'), platforms, preferred_platform
		FROM user_preferences WHERE user_id = ?
	`, userID).Scan(
		&languagesJSON,
		&humanLanguagesJSON,
		&frameworksJSON,
		&orgsJSON,
		&prefs.IssueAgePreference,
		&prefs.MinRepoStars,
		&tagWeightsJSON, &selection, &prefs.PreferredPlatform,
	)

	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "Preferences unavailable", 500)
		return
	}
	if selection.Valid && json.Unmarshal([]byte(selection.String), &prefs.Platforms) != nil {
		http.Error(w, "Preferences unavailable", 500)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		// Return default preferences if not found
		prefs = models.UserPreferences{
			GitHubUsername:     "", // Never expose in response
			Languages:          []string{},
			HumanLanguages:     []string{"en"}, // Default to English
			Frameworks:         []string{},
			Organizations:      []string{},
			IssueAgePreference: 0, // 0 = no age filter
			MinRepoStars:       0, // 0 = no stars filter
			TagWeights:         map[string]float64{},
		}
	} else {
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

func (feed Feed) UpdatePreferences(w http.ResponseWriter, r *http.Request) {
	type Filters struct {
		GitHubUsername     string             `json:"github_username"`
		Languages          []string           `json:"languages"`
		HumanLanguages     []string           `json:"human_languages"`
		Frameworks         []string           `json:"frameworks"`
		Organizations      []string           `json:"organizations"`
		IssueAgePreference int                `json:"issue_age_preference"`
		MinRepoStars       int                `json:"min_repo_stars"`
		TagWeights         map[string]float64 `json:"tag_weights"`
	}
	var req struct {
		PreferredPlatform json.RawMessage `json:"preferred_platform"`
		ClearPreferredIf  json.RawMessage `json:"clear_preferred_if"`
		Platforms         json.RawMessage `json:"platforms"`
		*Filters
	}

	if !decodeBody(w, r, &req) {
		return
	}

	userID := accountID(r)

	// Omission preserves the saved choice for older clients. Only an
	// explicit null switches back to following all enabled platforms.
	var selection any
	if req.Platforms != nil && string(req.Platforms) != "null" {
		var ids []string
		if json.Unmarshal(req.Platforms, &ids) != nil || len(ids) == 0 || len(ids) > len(feed.Platforms) {
			http.Error(w, "Invalid platforms", http.StatusBadRequest)
			return
		}
		available := make(map[string]bool)
		for _, p := range feed.Platforms {
			available[p.ID] = true
		}
		for _, id := range ids {
			if !available[id] {
				http.Error(w, "Unknown or duplicate platform", http.StatusBadRequest)
				return
			}
			delete(available, id)
		}
		data, _ := json.Marshal(ids)
		selection = string(data)
	}

	var preferred string
	if req.PreferredPlatform != nil {
		if string(req.PreferredPlatform) == "null" || json.Unmarshal(req.PreferredPlatform, &preferred) != nil ||
			(preferred != "" && !slices.ContainsFunc(feed.Platforms, func(p sources.Platform) bool { return p.ID == preferred })) {
			http.Error(w, "Invalid preferred platform", http.StatusBadRequest)
			return
		}
	}

	// A failed deselection followed by reselecting the same platform must
	// not clear a different preference saved by another tab.
	var clearIf string
	if req.ClearPreferredIf != nil && (req.Platforms == nil || req.PreferredPlatform != nil ||
		json.Unmarshal(req.ClearPreferredIf, &clearIf) != nil || clearIf == "") {
		http.Error(w, "Invalid conditional preference reset", http.StatusBadRequest)
		return
	}

	// A platforms-only request must not replace eligibility settings or
	// GitHub enrichment. Older clients keep their full-form semantics.
	platformsOnly := req.Filters == nil && (req.Platforms != nil || req.PreferredPlatform != nil)
	if req.Filters == nil {
		req.Filters = &Filters{}
	}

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
	if req.GitHubUsername != "" && !validUsername.MatchString(req.GitHubUsername) {
		http.Error(w, "Invalid GitHub username", http.StatusBadRequest)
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

	// Validate against the resulting selection in the same write transaction.
	// Either field may be omitted, including by older clients.
	tx, err := database.DB.BeginTx(r.Context(), nil)
	if err != nil {
		http.Error(w, "Failed to update preferences", 500)
		return
	}
	defer tx.Rollback()
	filterUpdates := `
			github_username = excluded.github_username,
			languages = excluded.languages,
			human_languages = excluded.human_languages,
			frameworks = excluded.frameworks,
			organizations = excluded.organizations,
			issue_age_preference = excluded.issue_age_preference,
			min_repo_stars = excluded.min_repo_stars,
			tag_weights = excluded.tag_weights,
`
	if platformsOnly {
		filterUpdates = ""
	}
	var stored sql.NullString
	var bias string
	err = tx.QueryRowContext(r.Context(), `
		INSERT INTO user_preferences (user_id, github_username, languages, human_languages, frameworks, organizations, issue_age_preference, min_repo_stars, tag_weights, updated_at, platforms, preferred_platform)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			`+filterUpdates+`
			platforms = CASE WHEN ? THEN excluded.platforms ELSE user_preferences.platforms END,
			preferred_platform = CASE
				WHEN ? THEN excluded.preferred_platform
				WHEN user_preferences.preferred_platform = ? THEN ''
				ELSE user_preferences.preferred_platform END,
			updated_at = excluded.updated_at
		RETURNING platforms, preferred_platform
	`, userID, githubUsername, languagesJSON, humanLanguagesJSON, frameworksJSON, orgsJSON, req.IssueAgePreference, req.MinRepoStars, tagWeightsJSON, time.Now(),
		selection, preferred, req.Platforms != nil, req.PreferredPlatform != nil, clearIf).Scan(&stored, &bias)
	if err == nil && stored.Valid && bias != "" {
		var ids []string
		err = json.Unmarshal([]byte(stored.String), &ids)
		if err == nil && !slices.Contains(ids, bias) {
			if req.PreferredPlatform != nil {
				http.Error(w, "Preferred platform must be selected", http.StatusBadRequest)
				return
			}
			_, err = tx.ExecContext(r.Context(), "UPDATE user_preferences SET preferred_platform='' WHERE user_id=?", userID)
			bias = ""
		}
	}
	if err == nil {
		err = tx.Commit()
	}

	if err != nil {
		http.Error(w, "Failed to update preferences", http.StatusInternalServerError)
		log.Printf("Error updating preferences: %v", err)
		return
	}

	// If GitHub username was provided, trigger activity fetch in background
	if req.GitHubUsername != "" && github.ShouldRefreshUserActivity(userID) {
		go func() {
			if err := github.FetchUserActivity(userID, req.GitHubUsername); err != nil {
				log.Println("Warning: Failed to fetch GitHub activity")
				return
			}
			// After fetching activity, fetch issues from known repos
			if err := github.FetchIssuesFromKnownRepos(userID); err != nil {
				log.Println("Warning: Failed to fetch issues from known repos")
			}
		}()
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true, "preferred_platform": bias})
}
