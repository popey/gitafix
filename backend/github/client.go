package github

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"gitafix/config"
	"gitafix/database"
	"gitafix/sources"

	"github.com/abadojack/whatlanggo"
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

// Languages to search for when seeding
// These match the onboarding options in the frontend
var defaultLanguages = []string{
	"Python",
	"JavaScript",
	"TypeScript",
	"Rust",
	"Go",
	"Java",
	"Ruby",
	"C",   // "C / C++" in onboarding
	"C++", // "C / C++" in onboarding
	"C#",
	"PHP",
	"Swift",
	"Kotlin",
}

// Beginner-friendly labels to search for (in priority order)
var beginnerLabels = []string{
	"good first issue",
	"good-first-issue",
	"first-timers-only",
	"beginner-friendly",
	"beginner",
	"easy",
	"starter",
	"help wanted",
}

// SearchResult from GitHub search API
type SearchResult struct {
	TotalCount int           `json:"total_count"`
	Items      []SearchIssue `json:"items"`
}

// SearchIssue represents an issue from search results
type SearchIssue struct {
	ID            int64     `json:"id"`
	Number        int       `json:"number"`
	Title         string    `json:"title"`
	Body          string    `json:"body"`
	HTMLURL       string    `json:"html_url"`
	Labels        []Label   `json:"labels"`
	Comments      int       `json:"comments"`
	CreatedAt     time.Time `json:"created_at"`
	RepositoryURL string    `json:"repository_url"`
}

type Label struct {
	Name string `json:"name"`
}

type repoOwner struct {
	ID int64 `json:"id"`
}

type RepoInfo struct {
	ID              int64     `json:"id"`
	Owner           repoOwner `json:"owner"`
	Private         bool      `json:"private"`
	Visibility      string    `json:"visibility"`
	FullName        string    `json:"full_name"`
	Language        string    `json:"language"`
	StargazersCount int       `json:"stargazers_count"`
	ForksCount      int       `json:"forks_count"`
	Description     string    `json:"description"`
	Fork            bool      `json:"fork"`
	Archived        bool      `json:"archived"`
	Contributors    *int      `json:"-"` // Fetched separately
}

// FetchAndStoreIssues searches GitHub for beginner-friendly issues across all languages
func FetchAndStoreIssues() error {
	// Use config if available, fall back to hardcoded defaults
	languages := config.GetGitHubLanguages()
	if len(languages) == 0 {
		languages = defaultLanguages
	}
	return FetchIssuesForLanguages(languages)
}

// FetchIssuesForLanguages searches GitHub for beginner-friendly issues in specific languages
func FetchIssuesForLanguages(languages []string) error {
	return fetchIssuesForLanguages(context.Background(), githubClient, languages)
}

func fetchIssuesForLanguages(ctx context.Context, client *sources.Client, languages []string) error {
	if client == nil {
		return sources.ErrDisabled
	}
	totalStored := 0
	for _, lang := range languages {
		log.Printf("Searching for %s issues with beginner-friendly labels...", lang)
		for _, query := range []struct {
			label string
			limit int
		}{{"good first issue", 30}, {"help wanted", 20}} {
			if err := ctx.Err(); err != nil {
				return err
			}
			if lowBudget(lastSearchRateLimit.Load()) || lowBudget(lastCoreRateLimit.Load()) {
				return fmt.Errorf("pausing issue fetch to preserve GitHub API quota: %w", ErrRateLimited)
			}
			issues, err := searchIssues(ctx, client, lang, query.label, query.limit)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err == ErrRateLimited || lowBudget(lastSearchRateLimit.Load()) {
					return ErrRateLimited
				}
				log.Printf("Error searching %s issues with label %q: %v", lang, query.label, err)
				break
			}
			totalStored += storeSearchResults(ctx, client, issues, lang)
		}

		if search := lastSearchRateLimit.Load(); search != nil {
			log.Printf("  Search API: %d/%d remaining", search.Remaining, search.Limit)
		}

		// Rate limit protection (search API: 30 req/min authenticated, 10 unauthenticated)
		if err := waitForDiscovery(ctx, 2*time.Second); err != nil {
			return err
		}
	}

	var count int
	database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE " + githubSource).Scan(&count)
	log.Printf("Stored %d new issues. Database now contains %d GitHub issues", totalStored, count)

	// Log rate limit status after bulk fetch
	LogRateLimits("Issue Fetch")

	return nil
}

func waitForDiscovery(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

// searchIssues queries GitHub search API for issues
func searchIssues(ctx context.Context, client *sources.Client, language, label string, limit int) ([]SearchIssue, error) {
	// Build search query: language + label + open issues only
	query := fmt.Sprintf("language:%s label:\"%s\" state:open is:public is:issue", language, label)

	searchURL := fmt.Sprintf(
		"https://api.github.com/search/issues?q=%s&sort=created&order=desc&per_page=%d",
		url.QueryEscape(query),
		limit,
	)

	resp, err := request(ctx, client, searchURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Track search API rate limit
	updateRateLimit(resp, "search")

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("search API returned status %d", resp.StatusCode)
	}

	var result SearchResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	log.Printf("  Found %d issues for %s + '%s'", len(result.Items), language, label)
	return result.Items, nil
}

// storeSearchResults saves search results to database, fetching repo info as needed
func storeSearchResults(ctx context.Context, client *sources.Client, issues []SearchIssue, fallbackLang string) int {
	stored := 0
	skippedForks := 0
	skippedArchived := 0
	metadata := make(map[string]RepoInfo)

	for _, issue := range issues {
		if ctx.Err() != nil || lowBudget(lastCoreRateLimit.Load()) {
			break
		}
		location := parseIssueURL(issue.HTMLURL)
		if issue.ID <= 0 || location == nil || location[1] != extractRepoName(issue.RepositoryURL) {
			continue
		}
		repo, number := location[1], location[2]
		// A token can see non-public issues. Confirm the project's visibility
		// and identity before updating a cached hit, once per project per page.
		var checked project
		repoInfo, known := metadata[repo]
		if client.Authenticated() {
			if !known {
				repoInfo = fetchRepoInfo(ctx, client, repo)
				metadata[repo] = repoInfo
			}
			var ok bool
			checked, ok = repoInfo.project(repo)
			if !repoInfo.public(repo) || !ok {
				continue
			}
		}
		taskLanguage := issueLanguage(issue.Body)
		detectedLang, langConfidence := detectHumanLanguage(issue.Title, issue.Body)
		// Anonymous repeat hits need no extra API calls. A changed project
		// or legacy key falls through to the full metadata update.
		result, err := database.DB.ExecContext(ctx, `UPDATE issues SET last_checked_at=CURRENT_TIMESTAMP,
            `+refreshContent+`,url=?,lookup_key=?,state='open',closed_at=NULL
            WHERE `+githubSource+` AND external_id=? AND repo=? AND project_id NOT LIKE 'path:%'
            AND namespace_id<>'' AND namespace_id NOT LIKE 'path:%'
            AND (?='' OR (project_id=? AND namespace_id=?))`,
			issue.Title, issue.Body, detectedLang, langConfidence, taskLanguage, issue.HTMLURL,
			number, strconv.FormatInt(issue.ID, 10), repo, checked.id, checked.id, checked.namespaceID)
		if err != nil {
			log.Printf("Could not refresh issue: %v", err)
			continue
		}
		if n, _ := result.RowsAffected(); n > 0 {
			continue
		}

		if !client.Authenticated() {
			repoInfo = fetchRepoInfo(ctx, client, repo)
			if !repoInfo.public(repo) {
				continue
			}
		}

		// Skip forked repositories - they often have stale issues from parent
		if repoInfo.Fork {
			skippedForks++
			continue
		}

		// Skip archived repositories - no longer accepting contributions
		if repoInfo.Archived {
			skippedArchived++
			continue
		}

		project, ok := repoInfo.project(repo)
		if !ok {
			continue
		}

		// Only spend a second core request on an eligible repository.
		if ctx.Err() == nil && !lowBudget(lastCoreRateLimit.Load()) {
			repoInfo.Contributors = fetchContributorCount(ctx, client, repo)
		}

		added, err := storeIssue(ctx, issue, repoInfo, project, repo, number, taskLanguage, fallbackLang, detectedLang, langConfidence)
		if err != nil {
			log.Printf("Error storing issue %d: %v", issue.ID, err)
			continue
		}
		if added {
			stored++
		}

		// Small delay to avoid rate limits when fetching repo info
		if waitForDiscovery(ctx, 100*time.Millisecond) != nil {
			break
		}
	}

	if skippedForks > 0 || skippedArchived > 0 {
		log.Printf("  Skipped %d forked repos, %d archived repos", skippedForks, skippedArchived)
	}

	return stored
}

// Refresh the local row in place. REPLACE would break references from
// saves, swipes and flags. Only a new row starts with no last_checked_at.
func storeIssue(ctx context.Context, issue SearchIssue, info RepoInfo, p project, repo, number, taskLanguage, fallbackLang, human string, confidence float64) (bool, error) {
	tags := make([]string, len(issue.Labels))
	for i, label := range issue.Labels {
		tags[i] = label.Name
	}
	tagsJSON, _ := json.Marshal(tags)
	tx, err := database.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// A path alone cannot distinguish a rename from a transfer. Only
	// discard a known project metric when the native IDs disagree.
	const sameProject = "(project_id=excluded.project_id OR project_id='path:'||lower(repo))"
	// The search language is a hint for new issues. Never let it
	// overwrite a known language if the repository lookup omits one.
	info.Language = strings.TrimSpace(info.Language)
	language := cmp.Or(taskLanguage, info.Language)
	var inserted bool
	err = tx.QueryRowContext(ctx, `
        INSERT INTO issues (platform,host,external_id,github_id,project_id,namespace_id,namespace,project_url,
            repo,lookup_key,url,title,description,repo_language,language,tags,created_at,comment_count,repo_stars,
            repo_description,detected_language,language_confidence,repo_contributors,repo_forks)
        VALUES ('github','github.com',?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
        ON CONFLICT(platform,host,external_id) DO UPDATE SET
            project_id=excluded.project_id,namespace_id=excluded.namespace_id,namespace=excluded.namespace,
            project_url=excluded.project_url,repo=excluded.repo,lookup_key=excluded.lookup_key,url=excluded.url,
            title=excluded.title,description=excluded.description,
            repo_language=COALESCE(NULLIF(?,''),CASE WHEN `+sameProject+` THEN COALESCE(repo_language,language) END,''),
            language=COALESCE(NULLIF(?,''),CASE WHEN `+sameProject+` THEN NULLIF(repo_language,'') END,language,''),
            tags=excluded.tags,comment_count=excluded.comment_count,
            repo_stars=excluded.repo_stars,repo_description=excluded.repo_description,
            detected_language=excluded.detected_language,language_confidence=excluded.language_confidence,
            repo_contributors=COALESCE(excluded.repo_contributors,CASE WHEN `+sameProject+` THEN repo_contributors END),
            repo_forks=excluded.repo_forks,
            last_checked_at=CURRENT_TIMESTAMP,state='open',closed_at=NULL
        RETURNING last_checked_at IS NULL`,
		strconv.FormatInt(issue.ID, 10), issue.ID, p.id, p.namespaceID, p.namespace, p.url,
		repo, number, issue.HTMLURL, issue.Title, issue.Body,
		cmp.Or(info.Language, fallbackLang), cmp.Or(language, fallbackLang), string(tagsJSON),
		issue.CreatedAt, issue.Comments, info.StargazersCount, info.Description, human, confidence,
		info.Contributors, info.ForksCount, info.Language, language).Scan(&inserted)
	if err != nil {
		return false, err
	}
	if err := promoteProject(ctx, tx, repo, p.id, p.namespaceID); err != nil {
		return false, err
	}
	return inserted, tx.Commit()
}

// detectHumanLanguage detects the written language of issue text
// Returns ISO 639-1 code (e.g., "en", "fr", "de") and confidence (0.0-1.0)
func detectHumanLanguage(title, body string) (lang string, confidence float64) {
	// Combine title and body for better detection
	text := title + " " + body

	// Skip if too short (likely code-only)
	if len(strings.TrimSpace(text)) < 50 {
		return "en", 0.0 // Default to English with 0 confidence
	}

	info := whatlanggo.Detect(text)

	// Get ISO 639-1 code
	langCode := info.Lang.Iso6391()
	if langCode == "" {
		return "en", 0.0 // Unknown language defaults to English
	}

	return langCode, info.Confidence
}

func (repo RepoInfo) public(expected string) bool {
	return repo.Visibility == "public" && !repo.Private &&
		(repo.FullName == "" || strings.EqualFold(repo.FullName, expected))
}

var repoNamePattern = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)

// extractRepoName gets "owner/repo" from repository_url
func extractRepoName(repoURL string) string {
	// Format: https://api.github.com/repos/owner/repo
	repo, ok := strings.CutPrefix(repoURL, "https://api.github.com/repos/")
	if ok && repoNamePattern.MatchString(repo) && sources.ValidAPIURL("github", repoURL) {
		return repo
	}
	return ""
}

// fetchRepoInfo gets repository metadata
func fetchRepoInfo(ctx context.Context, client *sources.Client, repo string) RepoInfo {
	repoURL := fmt.Sprintf("https://api.github.com/repos/%s", repo)

	resp, err := request(ctx, client, repoURL)
	if err != nil {
		return RepoInfo{}
	}
	defer resp.Body.Close()

	// Track core API rate limit
	updateRateLimit(resp, "core")

	if resp.StatusCode != http.StatusOK {
		log.Printf("Skipping %s: repository metadata returned HTTP %d", repo, resp.StatusCode)
		return RepoInfo{}
	}
	var info RepoInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		if ctx.Err() == nil {
			log.Printf("Skipping %s: could not decode repository metadata: %v", repo, err)
		}
		return RepoInfo{}
	}

	return info
}

// A failed or skipped lookup must not overwrite a known count. The
// contributors endpoint uses one item per page, so the last page is the
// count. Without pagination only an actual empty list confirms zero.
func fetchContributorCount(ctx context.Context, client *sources.Client, repo string) *int {
	// Use per_page=1 and parse Link header to get total count
	contributorsURL := fmt.Sprintf("https://api.github.com/repos/%s/contributors?per_page=1&anon=true", repo)

	resp, err := request(ctx, client, contributorsURL)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	updateRateLimit(resp, "core")
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var contributors []*struct{}
	d := json.NewDecoder(resp.Body)
	if d.Decode(&contributors) != nil || d.Decode(new(any)) != io.EOF ||
		contributors == nil || len(contributors) > 1 ||
		(len(contributors) == 1 && contributors[0] == nil) {
		return nil
	}
	links := resp.Header.Get("Link")
	if links == "" {
		return new(len(contributors))
	}
	if len(contributors) == 0 {
		return nil
	}
	for _, link := range strings.Split(links, ",") {
		raw, relation, ok := strings.Cut(link, ";")
		if !ok || strings.TrimSpace(relation) != `rel="last"` {
			continue
		}
		raw = strings.TrimSpace(raw)
		if !strings.HasPrefix(raw, "<") || !strings.HasSuffix(raw, ">") {
			return nil
		}
		raw = raw[1 : len(raw)-1]
		if !sources.ValidAPIURL("github", raw) {
			return nil
		}
		last, _ := url.Parse(raw)
		q := last.Query()
		count, err := strconv.Atoi(q.Get("page"))
		if err != nil || count < 1 || q.Get("per_page") != "1" || !strings.HasSuffix(last.Path, "/contributors") {
			return nil
		}
		return &count
	}
	return nil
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
var ErrRateLimited = fmt.Errorf("github api rate limited")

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
