package github

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"gitafix/config"
	"gitafix/database"
	"gitafix/sources"
)

var githubClient *sources.Client

// SetClient runs once before starting the server. A nil client disables all
// external GitHub calls without changing cached issues or saved links.
func SetClient(client *sources.Client) { githubClient = client }

func request(ctx context.Context, client *sources.Client, raw string) (*http.Response, error) {
	resp, err := client.Get(ctx, raw)
	if err == sources.ErrBudget {
		return nil, ErrRateLimited
	}
	return resp, err
}

// RateLimitInfo holds GitHub API rate limit data from response headers
type RateLimitInfo struct {
	Limit     int
	Remaining int
	Reset     time.Time
	Resource  string // "core", "search", etc.
}

// lastRateLimit stores the most recent rate limit info for logging after bulk ops
var lastCoreRateLimit atomic.Pointer[RateLimitInfo]
var lastSearchRateLimit atomic.Pointer[RateLimitInfo]

// extractRateLimit parses rate limit headers from a GitHub API response
func extractRateLimit(resp *http.Response, resource string) *RateLimitInfo {
	if resp == nil {
		return nil
	}

	limitStr := resp.Header.Get("X-Ratelimit-Limit")
	remainingStr := resp.Header.Get("X-Ratelimit-Remaining")
	resetStr := resp.Header.Get("X-Ratelimit-Reset")

	limit, _ := strconv.Atoi(limitStr)
	remaining, _ := strconv.Atoi(remainingStr)
	resetUnix, _ := strconv.ParseInt(resetStr, 10, 64)

	if limit == 0 && remaining == 0 {
		// Headers might not be present (e.g., cached response or error)
		return nil
	}

	return &RateLimitInfo{
		Limit:     limit,
		Remaining: remaining,
		Reset:     time.Unix(resetUnix, 0),
		Resource:  resource,
	}
}

// updateRateLimit extracts and stores rate limit info from response
func updateRateLimit(resp *http.Response, resource string) {
	info := extractRateLimit(resp, resource)
	if info == nil {
		return
	}

	if resource == "search" {
		lastSearchRateLimit.Store(info)
	} else {
		lastCoreRateLimit.Store(info)
	}
}

// LogRateLimits logs the current rate limit status for both core and search APIs
func LogRateLimits(context string) {
	core, search := lastCoreRateLimit.Load(), lastSearchRateLimit.Load()
	if core == nil && search == nil {
		log.Printf("[%s] GitHub API: No rate limit info captured (missing headers or no API calls made)", context)
		return
	}
	if core != nil {
		resetIn := time.Until(core.Reset).Round(time.Second)
		log.Printf("[%s] GitHub Core API: %d/%d remaining (resets in %v)",
			context, core.Remaining, core.Limit, resetIn)
	}
	if search != nil {
		resetIn := time.Until(search.Reset).Round(time.Second)
		log.Printf("[%s] GitHub Search API: %d/%d remaining (resets in %v)",
			context, search.Remaining, search.Limit, resetIn)
	}
}

// --- GitHub User Profile API ---

// GitHubUser represents basic user info from GitHub API
type GitHubUser struct {
	Login     string `json:"login"`
	ID        int64  `json:"id"`
	AvatarURL string `json:"avatar_url"`
}

// GitHubRepo represents a user's repository
type GitHubRepo struct {
	Owner      repoOwner `json:"owner"`
	ID         int64     `json:"id"`
	Visibility string    `json:"visibility"`
	Private    bool      `json:"private"`
	Name       string    `json:"name"`
	FullName   string    `json:"full_name"`
	Language   string    `json:"language"`
	Fork       bool      `json:"fork"`
	Archived   bool      `json:"archived"`
}

func (repo GitHubRepo) public(client *sources.Client) bool {
	return !repo.Private && (repo.Visibility == "public" || (!client.Authenticated() && repo.Visibility == ""))
}

// GitHubEvent represents a public event
type GitHubEvent struct {
	Public  *bool           `json:"public"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// PushEventPayload for analyzing commits
type PushEventPayload struct {
	Commits []PushCommit `json:"commits"`
}

type PushCommit struct {
	Message string `json:"message"`
}

// UserProfileResult contains detected languages and skills
type UserProfileResult struct {
	Username      string
	AvatarURL     string
	Languages     []string
	Skills        []string
	ReposAnalyzed int
	PRsFound      int
	ReviewsFound  int
	CachedAt      *time.Time
}

var avatar = regexp.MustCompile(`^https://avatars\.githubusercontent\.com/u/[0-9]+(\?v=[0-9]+)?$`)

// Keep list fields as JSON arrays, including for empty profiles and older cache entries.
func (r *UserProfileResult) normalize() {
	if !avatar.MatchString(r.AvatarURL) {
		r.AvatarURL = ""
	}
	if r.Languages == nil {
		r.Languages = []string{}
	}
	if r.Skills == nil {
		r.Skills = []string{}
	}
}

// ErrUserNotFound indicates the GitHub user doesn't exist
var ErrUserNotFound = fmt.Errorf("github user not found")

// ErrRateLimited indicates GitHub API rate limit exceeded
var ErrRateLimited = fmt.Errorf("github api rate limited: %w", sources.ErrBudget)

// languageMap maps GitHub language names to gitafix IDs
var languageMap map[string]string

// InitLanguageMap builds the reverse lookup from config
func InitLanguageMap(languages []config.Language) {
	languageMap = make(map[string]string)

	for _, lang := range languages {
		// Handle single github_name
		if lang.GitHubName != "" {
			languageMap[strings.ToLower(lang.GitHubName)] = lang.ID
		}
		// Handle github_names array (e.g., C, C++ -> cpp)
		for _, ghName := range lang.GitHubNames {
			languageMap[strings.ToLower(ghName)] = lang.ID
		}
	}

	log.Printf("Initialized language map with %d GitHub languages", len(languageMap))
}

// mapGitHubLanguageTogitafixID converts a GitHub language to gitafix ID
func mapGitHubLanguageTogitafixID(githubLang string) string {
	if languageMap == nil {
		InitLanguageMap(config.Get().Languages)
	}
	return languageMap[strings.ToLower(githubLang)]
}

// FetchUserProfile gets a GitHub user's profile, repos, and activity
func FetchUserProfile(ctx context.Context, username string) (*UserProfileResult, error) {
	client := githubClient

	// 1. Fetch user info
	user, err := fetchUser(ctx, client, username)
	if err != nil {
		return nil, err
	}

	result := &UserProfileResult{
		Username:  user.Login,
		AvatarURL: user.AvatarURL,
	}

	// 2. Fetch repos to detect languages
	if err := waitForDiscovery(ctx, 100*time.Millisecond); err != nil {
		return nil, err
	}
	repos, err := fetchUserRepos(ctx, client, username)
	if err == ErrRateLimited {
		return nil, err
	}
	if err != nil {
		log.Println("Error fetching repos")
	} else {
		result.ReposAnalyzed = len(repos)
		result.Languages = detectLanguagesFromRepos(repos)
	}

	// 3. Fetch events to detect skills
	if err := waitForDiscovery(ctx, 100*time.Millisecond); err != nil {
		return nil, err
	}
	events, err := fetchUserEvents(ctx, client, username)
	if err == ErrRateLimited {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		log.Println("Error fetching events")
	} else {
		skills, prs, reviews := detectSkillsFromEvents(events)
		result.Skills = skills
		result.PRsFound = prs
		result.ReviewsFound = reviews
	}

	// Log rate limit status after profile fetch
	LogRateLimits("User Profile")
	result.normalize()
	return result, nil
}

// fetchUser gets basic user info
func fetchUser(ctx context.Context, client *sources.Client, username string) (*GitHubUser, error) {
	userURL := fmt.Sprintf("https://api.github.com/users/%s", username)

	resp, err := request(ctx, client, userURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Track core API rate limit
	updateRateLimit(resp, "core")

	if resp.StatusCode == 404 {
		return nil, ErrUserNotFound
	}
	if resp.StatusCode == 403 || resp.StatusCode == 429 {
		return nil, ErrRateLimited
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("github api error: status %d", resp.StatusCode)
	}

	var user GitHubUser
	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil {
		return nil, err
	}

	if !strings.EqualFold(user.Login, username) {
		return nil, fmt.Errorf("unexpected GitHub user response")
	}
	return &user, nil
}

// fetchUserRepos gets user's public repositories
func fetchUserRepos(ctx context.Context, client *sources.Client, username string) ([]GitHubRepo, error) {
	reposURL := fmt.Sprintf("https://api.github.com/users/%s/repos?per_page=100&sort=pushed", username)

	resp, err := request(ctx, client, reposURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Track core API rate limit
	updateRateLimit(resp, "core")

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("repos api error: status %d", resp.StatusCode)
	}

	var repos []GitHubRepo
	if err := json.NewDecoder(resp.Body).Decode(&repos); err != nil {
		return nil, err
	}

	if client.Authenticated() {
		repos = slices.DeleteFunc(repos, func(repo GitHubRepo) bool { return !repo.public(client) })
	}
	return repos, nil
}

// fetchUserEvents gets user's recent public activity
func fetchUserEvents(ctx context.Context, client *sources.Client, username string) ([]GitHubEvent, error) {
	eventsURL := fmt.Sprintf("https://api.github.com/users/%s/events/public?per_page=100", username)

	resp, err := request(ctx, client, eventsURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Track core API rate limit
	updateRateLimit(resp, "core")

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("events api error: status %d", resp.StatusCode)
	}

	var events []GitHubEvent
	if err := json.NewDecoder(resp.Body).Decode(&events); err != nil {
		return nil, err
	}

	events = slices.DeleteFunc(events, func(event GitHubEvent) bool {
		if event.Public == nil {
			return client.Authenticated()
		}
		return !*event.Public
	})
	return events, nil
}

// detectLanguagesFromRepos extracts unique gitafix language IDs from repos
func detectLanguagesFromRepos(repos []GitHubRepo) []string {
	// Count language occurrences
	langCount := make(map[string]int)
	for _, repo := range repos {
		if repo.Private || (repo.Visibility != "" && repo.Visibility != "public") || repo.Language == "" {
			continue
		}
		gitafixID := mapGitHubLanguageTogitafixID(repo.Language)
		if gitafixID != "" {
			langCount[gitafixID]++
		}
	}

	// Only return languages used in 2+ repos (filter noise)
	var languages []string
	for lang, count := range langCount {
		if count >= 2 {
			languages = append(languages, lang)
		}
	}

	// If no languages meet threshold, return top ones anyway
	if len(languages) == 0 {
		for lang := range langCount {
			languages = append(languages, lang)
			if len(languages) >= 3 {
				break
			}
		}
	}

	return languages
}

// detectSkillsFromEvents analyzes events to detect user skills
func detectSkillsFromEvents(events []GitHubEvent) (skills []string, prs int, reviews int) {
	skillSet := make(map[string]bool)
	hasDocs := false
	hasTesting := false

	for _, event := range events {
		switch event.Type {
		case "PullRequestEvent":
			skillSet["code"] = true
			prs++

		case "PullRequestReviewEvent":
			skillSet["review"] = true
			reviews++

		case "PushEvent":
			// Check commits for docs/testing patterns
			var payload PushEventPayload
			if err := json.Unmarshal(event.Payload, &payload); err == nil {
				for _, commit := range payload.Commits {
					msg := strings.ToLower(commit.Message)
					// Check for docs commits
					if strings.Contains(msg, "readme") || strings.Contains(msg, "docs") ||
						strings.Contains(msg, "documentation") || strings.Contains(msg, ".md") {
						hasDocs = true
					}
					// Check for test commits
					if strings.Contains(msg, "test") || strings.Contains(msg, "spec") {
						hasTesting = true
					}
				}
			}

		case "IssueCommentEvent":
			// Could indicate triage activity but not adding for now
		}
	}

	if hasDocs {
		skillSet["docs"] = true
	}
	if hasTesting {
		skillSet["testing"] = true
	}

	// Convert set to slice
	for skill := range skillSet {
		skills = append(skills, skill)
	}

	return skills, prs, reviews
}

// --- Profile Caching ---

// GetCachedProfile retrieves a profile from the cache
func GetCachedProfile(username string) (*UserProfileResult, bool, error) {
	var avatarURL, languagesJSON, skillsJSON string
	var reposAnalyzed, prsFound, reviewsFound int
	var fetchedAt time.Time

	err := database.DB.QueryRow(`
		SELECT avatar_url, languages_json, skills_json, repos_analyzed, prs_found, reviews_found, fetched_at
		FROM github_profile_cache WHERE username = ?
	`, strings.ToLower(username)).Scan(&avatarURL, &languagesJSON, &skillsJSON, &reposAnalyzed, &prsFound, &reviewsFound, &fetchedAt)

	if err != nil {
		return nil, false, nil // Not found is not an error
	}

	// Check if cache is expired (>24 hours)
	if time.Since(fetchedAt) > 24*time.Hour {
		return nil, false, nil // Treat expired as not found
	}

	var languages, skills []string
	json.Unmarshal([]byte(languagesJSON), &languages)
	json.Unmarshal([]byte(skillsJSON), &skills)

	result := &UserProfileResult{
		Username:      username,
		AvatarURL:     avatarURL,
		Languages:     languages,
		Skills:        skills,
		ReposAnalyzed: reposAnalyzed,
		PRsFound:      prsFound,
		ReviewsFound:  reviewsFound,
		CachedAt:      &fetchedAt,
	}
	result.normalize()

	// Check if we should refresh in background (>12 hours old)
	shouldRefresh := githubClient != nil && time.Since(fetchedAt) > 12*time.Hour

	return result, shouldRefresh, nil
}

// CacheProfile stores a profile in the cache
func CacheProfile(result *UserProfileResult) error {
	languagesJSON, _ := json.Marshal(result.Languages)
	skillsJSON, _ := json.Marshal(result.Skills)

	_, err := database.DB.Exec(`
		INSERT INTO github_profile_cache (username, avatar_url, languages_json, skills_json, repos_analyzed, prs_found, reviews_found, fetched_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(username) DO UPDATE SET
			avatar_url = excluded.avatar_url,
			languages_json = excluded.languages_json,
			skills_json = excluded.skills_json,
			repos_analyzed = excluded.repos_analyzed,
			prs_found = excluded.prs_found,
			reviews_found = excluded.reviews_found,
			fetched_at = excluded.fetched_at
	`, strings.ToLower(result.Username), result.AvatarURL, string(languagesJSON), string(skillsJSON),
		result.ReposAnalyzed, result.PRsFound, result.ReviewsFound, time.Now())

	return err
}
