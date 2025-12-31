package handlers

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"time"

	"bugswipe/github"
	"bugswipe/models"

	"github.com/go-chi/chi/v5"
)

// validUsername matches valid GitHub usernames (alphanumeric + hyphens, max 39 chars)
var validUsername = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,37}[a-zA-Z0-9])?$`)

// GetGitHubUserProfile fetches a GitHub user's profile with detected languages and skills
func GetGitHubUserProfile(w http.ResponseWriter, r *http.Request) {
	username := chi.URLParam(r, "username")

	// Validate username format
	if !validUsername.MatchString(username) {
		respondError(w, http.StatusBadRequest, "invalid_username", "Invalid GitHub username format")
		return
	}

	// Check cache first
	cached, shouldRefresh, _ := github.GetCachedProfile(username)
	if cached != nil {
		// Return cached result
		profile := toProfileResponse(cached, true)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(profile)

		// Refresh in background if stale
		if shouldRefresh {
			go refreshProfile(username)
		}
		return
	}

	// Fetch fresh profile
	result, err := github.FetchUserProfile(username)
	if err != nil {
		handleGitHubError(w, err)
		return
	}

	// Cache the result
	if err := github.CacheProfile(result); err != nil {
		log.Printf("Failed to cache profile for %s: %v", username, err)
	}

	// Return response
	profile := toProfileResponse(result, false)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(profile)
}

// refreshProfile fetches and caches a fresh profile in the background
func refreshProfile(username string) {
	result, err := github.FetchUserProfile(username)
	if err != nil {
		log.Printf("Background refresh failed for %s: %v", username, err)
		return
	}
	github.CacheProfile(result)
	log.Printf("Background refreshed profile for %s", username)
}

// toProfileResponse converts a UserProfileResult to the API response format
func toProfileResponse(result *github.UserProfileResult, cached bool) *models.GitHubProfile {
	var cachedAt *time.Time
	if cached {
		now := time.Now()
		cachedAt = &now
	}

	return &models.GitHubProfile{
		Username:  result.Username,
		AvatarURL: result.AvatarURL,
		Languages: result.Languages,
		Skills:    result.Skills,
		Stats: models.GitHubStats{
			ReposAnalyzed: result.ReposAnalyzed,
			PRsFound:      result.PRsFound,
			ReviewsFound:  result.ReviewsFound,
		},
		Cached:   cached,
		CachedAt: cachedAt,
	}
}

// handleGitHubError sends appropriate error response for GitHub API errors
func handleGitHubError(w http.ResponseWriter, err error) {
	if errors.Is(err, github.ErrUserNotFound) {
		respondError(w, http.StatusNotFound, "user_not_found", "GitHub user not found")
		return
	}
	if errors.Is(err, github.ErrRateLimited) {
		w.Header().Set("Retry-After", "60")
		respondError(w, http.StatusTooManyRequests, "rate_limited", "GitHub API rate limit exceeded. Try again in a minute.")
		return
	}
	respondError(w, http.StatusBadGateway, "github_error", "Unable to reach GitHub. Please try again.")
}

// respondError sends a JSON error response
func respondError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{
		"error":   code,
		"message": message,
	})
}
