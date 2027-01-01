package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"gitafix/database"
	"gitafix/models"
	"gitafix/sources"

	"github.com/go-chi/chi/v5"
)

const testUserID = "28de8a62-3c74-4862-88e3-68c06c3ec9a4"

// setupTestDB creates an in-memory SQLite database for testing
func setupTestDB(t *testing.T) {
	t.Helper()

	err := database.Initialize(":memory:")
	if err != nil {
		t.Fatalf("Failed to initialize test database: %v", err)
	}

	// Each SQLite :memory: connection has its own database.
	database.DB.SetMaxOpenConns(1)
	t.Cleanup(func() { database.Close() })

	// Run migrations
	err = database.RunMigrations()
	if err != nil {
		t.Fatalf("Failed to run migrations: %v", err)
	}
}

// insertTestIssue inserts a test issue and returns its ID
// Note: RepoStars defaults to 0 in Go, but 0-star repos are now filtered.
// Use RepoStars: -1 to explicitly insert a 0-star repo for testing.
// Otherwise, set RepoStars >= 1 for issues that should pass filters.
func insertTestIssue(t *testing.T, issue testIssue) int64 {
	t.Helper()

	// Default to 1 star if not specified (0-star repos are filtered out)
	// Use -1 to explicitly insert 0 stars for testing the filter
	if issue.RepoStars == 0 {
		issue.RepoStars = 1
	} else if issue.RepoStars == -1 {
		issue.RepoStars = 0
	}

	result, err := database.DB.Exec(`
		INSERT INTO issues (github_id, title, description, repo, language, tags, url, created_at,
			comment_count, repo_stars, repo_description, repo_contributors, repo_forks,
			detected_language, language_confidence, state)
		VALUES (?, ?, ?, ?, ?, ?, ?, datetime('now'), ?, ?, ?, ?, ?, ?, ?, 'open')
	`, issue.GitHubID, issue.Title, issue.Description, issue.Repo, issue.Language, issue.Tags,
		issue.URL, issue.CommentCount, issue.RepoStars, issue.RepoDescription,
		issue.RepoContributors, issue.RepoForks, issue.DetectedLanguage, issue.LanguageConfidence)

	if err != nil {
		t.Fatalf("Failed to insert test issue: %v", err)
	}

	id, _ := result.LastInsertId()
	return id
}

// testIssue is a helper struct for creating test issues
type testIssue struct {
	GitHubID           int64
	Title              string
	Description        string
	Repo               string
	Language           string
	Tags               string // JSON array
	URL                string
	CommentCount       int
	RepoStars          int
	RepoDescription    string
	RepoContributors   int
	RepoForks          int
	DetectedLanguage   string
	LanguageConfidence float64
}

// setUserPreferences sets preferences for a test user
func setUserPreferences(t *testing.T, userID string, languages, humanLanguages []string) {
	t.Helper()

	// Ensure user exists
	database.DB.Exec(`INSERT OR IGNORE INTO users (id) VALUES (?)`, userID)

	languagesJSON, _ := json.Marshal(languages)
	humanLanguagesJSON, _ := json.Marshal(humanLanguages)

	_, err := database.DB.Exec(`
		INSERT INTO user_preferences (user_id, languages, human_languages)
		VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			languages = excluded.languages,
			human_languages = excluded.human_languages
	`, userID, string(languagesJSON), string(humanLanguagesJSON))

	if err != nil {
		t.Fatalf("Failed to set user preferences: %v", err)
	}
}

// addKnownRepo adds a repo to user's known repos
func addKnownRepo(t *testing.T, userID string, repoFullName, relationship string) {
	t.Helper()

	_, err := database.DB.Exec(`
		INSERT OR IGNORE INTO user_known_repos (user_id, repo_full_name, relationship)
		VALUES (?, ?, ?)
	`, userID, repoFullName, relationship)

	if err != nil {
		t.Fatalf("Failed to add known repo: %v", err)
	}
}

// recordSwipe records a swipe for a user
func recordSwipe(t *testing.T, userID string, issueID int64, direction string) {
	t.Helper()

	_, err := database.DB.Exec(`
		INSERT INTO swipe_history (user_id, issue_id, direction)
		VALUES (?, ?, ?)
	`, userID, issueID, direction)

	if err != nil {
		t.Fatalf("Failed to record swipe: %v", err)
	}
}

// callGetIssues makes a request to GetIssues and returns the response
func callGetIssues(t *testing.T, userID string, limit int) models.IssuesResponse {
	t.Helper()

	router := chi.NewRouter()
	router.Get("/api/issues", Feed{Platforms: []sources.Platform{{ID: "github"}}}.GetIssues)

	url := fmt.Sprintf("/api/issues?limit=%d", limit)
	req := httptest.NewRequest("GET", url, nil).WithContext(context.WithValue(context.Background(), accountKey{}, userID))
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("Expected status 200, got %d: %s", w.Code, w.Body.String())
	}

	var response models.IssuesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("Failed to parse response: %v", err)
	}

	return response
}

// ============================================================================
// Test: Repo Diversity
// ============================================================================

func TestRepoDiversity_NoConsecutiveSameRepo(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{}, []string{"en"})

	// Insert issues: A, A, A, B, C (all same priority via "good first issue" tag)
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "Issue 1", Description: "Description for issue 1 that is long enough",
		Repo: "org/repo-a", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "Issue 2", Description: "Description for issue 2 that is long enough",
		Repo: "org/repo-a", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})
	insertTestIssue(t, testIssue{
		GitHubID: 3, Title: "Issue 3", Description: "Description for issue 3 that is long enough",
		Repo: "org/repo-a", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/3",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})
	insertTestIssue(t, testIssue{
		GitHubID: 4, Title: "Issue 4", Description: "Description for issue 4 that is long enough",
		Repo: "org/repo-b", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/4",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})
	insertTestIssue(t, testIssue{
		GitHubID: 5, Title: "Issue 5", Description: "Description for issue 5 that is long enough",
		Repo: "org/repo-c", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/5",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	response := callGetIssues(t, userID, 5)

	if len(response.Issues) != 5 {
		t.Fatalf("Expected 5 issues, got %d", len(response.Issues))
	}

	// Check no consecutive issues are from the same repo
	for i := 1; i < len(response.Issues); i++ {
		if response.Issues[i].Repo == response.Issues[i-1].Repo {
			t.Errorf("Consecutive issues from same repo at positions %d and %d: %s",
				i-1, i, response.Issues[i].Repo)
		}
	}

	t.Logf("Issue order: %v", getRepoOrder(response.Issues))
}

func getRepoOrder(issues []models.Issue) []string {
	repos := make([]string, len(issues))
	for i, issue := range issues {
		repos[i] = issue.Repo
	}
	return repos
}

// ============================================================================
// Test: Known Repos Boost
// ============================================================================

func TestKnownReposBoost_StarredRepoFirst(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{}, []string{"en"})

	// Add known repo
	addKnownRepo(t, userID, "org/known-repo", "starred")

	// Insert issue from unknown repo (same label as known - good first issue)
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "Unknown Repo Issue", Description: "Description for unknown repo issue here",
		Repo: "org/unknown-repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert issue from known repo (same label - good first issue)
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "Known Repo Issue", Description: "Description for known repo issue here",
		Repo: "org/known-repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) < 2 {
		t.Fatalf("Expected at least 2 issues, got %d", len(response.Issues))
	}

	// Known repo should be first due to +1 boost (3 + 1 = 4) vs unknown (3 + 0 = 3)
	// when labels are equal
	if response.Issues[0].Repo != "org/known-repo" {
		t.Errorf("Expected known repo first when labels equal, got %s", response.Issues[0].Repo)
		t.Logf("Issue order: %v", getRepoOrder(response.Issues))
	}
}

// TestKnownReposMixing verifies that known repos don't completely dominate
// when unknown repos have better labels
func TestKnownReposMixing(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{}, []string{"en"})

	// Add known repo
	addKnownRepo(t, userID, "org/known-repo", "starred")

	// Insert issue from unknown repo with best label (good first issue = 3)
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "Unknown Good First Issue", Description: "Description for unknown repo with good label",
		Repo: "org/unknown-repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert issue from known repo with weak label (help wanted = 1)
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "Known Help Wanted", Description: "Description for known repo with weak label",
		Repo: "org/known-repo", Language: "Go", Tags: `["help wanted"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) < 2 {
		t.Fatalf("Expected at least 2 issues, got %d", len(response.Issues))
	}

	// Unknown repo with better label (3) should beat known repo with weak label (1+1=2)
	// This tests that we get mixing instead of all known repos first
	if response.Issues[0].Repo != "org/unknown-repo" {
		t.Errorf("Expected unknown repo with better label first (mixing), got %s", response.Issues[0].Repo)
		t.Logf("Issue order: %v", getRepoOrder(response.Issues))
	}
}

// ============================================================================
// Test: Empty Description Filtering
// ============================================================================

func TestEmptyDescriptionFiltering(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{}, []string{"en"})

	// Insert issue with empty description (should be filtered)
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "Empty Description", Description: "",
		Repo: "org/repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert issue with short description (should be filtered)
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "Short Description", Description: "Too short",
		Repo: "org/repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert issue with adequate description (should pass)
	insertTestIssue(t, testIssue{
		GitHubID: 3, Title: "Good Description", Description: "This is a sufficiently long description that should pass the filter",
		Repo: "org/repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/3",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) != 1 {
		t.Errorf("Expected 1 issue (with good description), got %d", len(response.Issues))
		for _, issue := range response.Issues {
			t.Logf("  - %s: %q", issue.Title, issue.Description)
		}
	}

	if len(response.Issues) > 0 && response.Issues[0].Title != "Good Description" {
		t.Errorf("Expected 'Good Description' issue, got %s", response.Issues[0].Title)
	}
}

// ============================================================================
// Test: Programming Language Filtering
// ============================================================================

func TestProgrammingLanguageFiltering(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{"Go", "Python"}, []string{"en"})

	// Insert Go issue
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "Go Issue", Description: "A Go issue with enough description text",
		Repo: "org/go-repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert Python issue
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "Python Issue", Description: "A Python issue with enough description text",
		Repo: "org/python-repo", Language: "Python", Tags: `["good first issue"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert JavaScript issue (should be filtered)
	insertTestIssue(t, testIssue{
		GitHubID: 3, Title: "JavaScript Issue", Description: "A JavaScript issue with enough description text",
		Repo: "org/js-repo", Language: "JavaScript", Tags: `["good first issue"]`, URL: "http://example.com/3",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert Rust issue (should be filtered)
	insertTestIssue(t, testIssue{
		GitHubID: 4, Title: "Rust Issue", Description: "A Rust issue with enough description text",
		Repo: "org/rust-repo", Language: "Rust", Tags: `["good first issue"]`, URL: "http://example.com/4",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) != 2 {
		t.Errorf("Expected 2 issues (Go and Python), got %d", len(response.Issues))
		for _, issue := range response.Issues {
			t.Logf("  - %s (%s)", issue.Title, issue.Language)
		}
	}

	for _, issue := range response.Issues {
		if issue.Language != "Go" && issue.Language != "Python" {
			t.Errorf("Unexpected language: %s", issue.Language)
		}
	}
}

func TestCppLanguageExpansion(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{"C / C++"}, []string{"en"})

	// Insert C issue
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "C Issue", Description: "A C issue with enough description text here",
		Repo: "org/c-repo", Language: "C", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert C++ issue
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "C++ Issue", Description: "A C++ issue with enough description text here",
		Repo: "org/cpp-repo", Language: "C++", Tags: `["good first issue"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert Go issue (should be filtered)
	insertTestIssue(t, testIssue{
		GitHubID: 3, Title: "Go Issue", Description: "A Go issue with enough description text here",
		Repo: "org/go-repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/3",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) != 2 {
		t.Errorf("Expected 2 issues (C and C++), got %d", len(response.Issues))
		for _, issue := range response.Issues {
			t.Logf("  - %s (%s)", issue.Title, issue.Language)
		}
	}

	for _, issue := range response.Issues {
		if issue.Language != "C" && issue.Language != "C++" {
			t.Errorf("Unexpected language: %s", issue.Language)
		}
	}
}

// ============================================================================
// Test: Human Language Filtering
// ============================================================================

func TestHumanLanguageFiltering(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{}, []string{"en"})

	// Insert English issue (should pass)
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "English Issue", Description: "An English issue with enough description text",
		Repo: "org/repo-en", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert Polish issue with high confidence (should be filtered)
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "Polish Issue", Description: "A Polish issue with enough description text here",
		Repo: "org/repo-pl", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/2",
		DetectedLanguage: "pl", LanguageConfidence: 0.9,
	})

	// Insert German issue with very low confidence (should pass - confidence < 0.1)
	insertTestIssue(t, testIssue{
		GitHubID: 3, Title: "Low Confidence", Description: "An issue with very low confidence language detection",
		Repo: "org/repo-de", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/3",
		DetectedLanguage: "de", LanguageConfidence: 0.05,
	})

	// Insert issue with null detected language (should pass)
	insertTestIssue(t, testIssue{
		GitHubID: 4, Title: "No Detection", Description: "An issue with no language detection performed",
		Repo: "org/repo-null", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/4",
		DetectedLanguage: "", LanguageConfidence: 0,
	})

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) != 3 {
		t.Errorf("Expected 3 issues (en, low-confidence de, null), got %d", len(response.Issues))
		for _, issue := range response.Issues {
			t.Logf("  - %s (detected: %s, confidence: %.2f)",
				issue.Title, issue.DetectedLanguage, issue.LanguageConfidence)
		}
	}

	// Verify Polish issue is not included
	for _, issue := range response.Issues {
		if issue.Title == "Polish Issue" {
			t.Errorf("Polish issue should have been filtered out")
		}
	}
}

// ============================================================================
// Test: Priority Scoring
// ============================================================================

func TestPriorityScoring_LabelOrdering(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{}, []string{"en"})

	// Insert "help wanted" issue (priority 1)
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "Help Wanted Issue", Description: "A help wanted issue with enough description",
		Repo: "org/repo-a", Language: "Go", Tags: `["help wanted"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert "beginner" issue (priority 2)
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "Beginner Issue", Description: "A beginner issue with enough description text",
		Repo: "org/repo-b", Language: "Go", Tags: `["beginner"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert "good first issue" (priority 3)
	insertTestIssue(t, testIssue{
		GitHubID: 3, Title: "Good First Issue", Description: "A good first issue with enough description",
		Repo: "org/repo-c", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/3",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Insert no special label (priority 0)
	insertTestIssue(t, testIssue{
		GitHubID: 4, Title: "No Label Issue", Description: "An issue with no special labels at all here",
		Repo: "org/repo-d", Language: "Go", Tags: `["bug"]`, URL: "http://example.com/4",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) != 4 {
		t.Fatalf("Expected 4 issues, got %d", len(response.Issues))
	}

	// Expected order: good first issue (3), beginner (2), help wanted (1), no label (0)
	expectedOrder := []string{"Good First Issue", "Beginner Issue", "Help Wanted Issue", "No Label Issue"}

	for i, expected := range expectedOrder {
		if response.Issues[i].Title != expected {
			t.Errorf("Position %d: expected %q, got %q", i, expected, response.Issues[i].Title)
		}
	}
}

// ============================================================================
// Test: Swipe History Exclusion
// ============================================================================

func TestSwipeHistoryExclusion(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{}, []string{"en"})

	// Insert three issues
	id1 := insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "Issue One", Description: "First issue with enough description text",
		Repo: "org/repo-a", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "Issue Two", Description: "Second issue with enough description text",
		Repo: "org/repo-b", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})
	id3 := insertTestIssue(t, testIssue{
		GitHubID: 3, Title: "Issue Three", Description: "Third issue with enough description text",
		Repo: "org/repo-c", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/3",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	// Record swipes for issues 1 and 3
	recordSwipe(t, userID, id1, "left")
	recordSwipe(t, userID, id3, "right")

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) != 1 {
		t.Errorf("Expected 1 issue (only Issue Two), got %d", len(response.Issues))
		for _, issue := range response.Issues {
			t.Logf("  - %s", issue.Title)
		}
	}

	if len(response.Issues) > 0 && response.Issues[0].Title != "Issue Two" {
		t.Errorf("Expected 'Issue Two', got %s", response.Issues[0].Title)
	}
}

// ============================================================================
// Test: Zero Star Repo Filtering
// ============================================================================

func TestZeroStarRepoFiltering(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{}, []string{"en"})

	// Insert issue from 0-star repo (should be filtered - learning project)
	// Use RepoStars: -1 to explicitly insert 0 stars (see insertTestIssue comment)
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "Zero Star Issue", Description: "An issue from a zero star learning project",
		Repo: "learner/my-first-repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9, RepoStars: -1,
	})

	// Insert issue from 1-star repo (should pass)
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "One Star Issue", Description: "An issue from a repo with one star",
		Repo: "dev/small-project", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9, RepoStars: 1,
	})

	// Insert issue from popular repo (should pass)
	insertTestIssue(t, testIssue{
		GitHubID: 3, Title: "Popular Repo Issue", Description: "An issue from a popular repository",
		Repo: "org/popular-project", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/3",
		DetectedLanguage: "en", LanguageConfidence: 0.9, RepoStars: 100,
	})

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) != 2 {
		t.Errorf("Expected 2 issues (1-star and 100-star), got %d", len(response.Issues))
		for _, issue := range response.Issues {
			t.Logf("  - %s", issue.Title)
		}
	}

	// Verify zero-star issue is not included
	for _, issue := range response.Issues {
		if issue.RepoStars == nil || *issue.RepoStars == 0 {
			t.Errorf("Zero-star issue should have been filtered out: %s", issue.Title)
		}
	}
}

// ============================================================================
// Test: No Language Preference (all issues)
// ============================================================================

func TestNoLanguagePreference_ReturnsAll(t *testing.T) {
	setupTestDB(t)

	userID := testUserID
	setUserPreferences(t, userID, []string{}, []string{"en"}) // Empty language array

	// Insert issues in different languages
	insertTestIssue(t, testIssue{
		GitHubID: 1, Title: "Go Issue", Description: "A Go issue with enough description text",
		Repo: "org/go-repo", Language: "Go", Tags: `["good first issue"]`, URL: "http://example.com/1",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})
	insertTestIssue(t, testIssue{
		GitHubID: 2, Title: "Python Issue", Description: "A Python issue with enough description text",
		Repo: "org/python-repo", Language: "Python", Tags: `["good first issue"]`, URL: "http://example.com/2",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})
	insertTestIssue(t, testIssue{
		GitHubID: 3, Title: "Rust Issue", Description: "A Rust issue with enough description text",
		Repo: "org/rust-repo", Language: "Rust", Tags: `["good first issue"]`, URL: "http://example.com/3",
		DetectedLanguage: "en", LanguageConfidence: 0.9,
	})

	response := callGetIssues(t, userID, 10)

	if len(response.Issues) != 3 {
		t.Errorf("Expected 3 issues (all languages), got %d", len(response.Issues))
	}
}

func TestGetIssuesRejectsInvalidUserID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/issues?user_id=test-user-100", nil)
	w := httptest.NewRecorder()
	req.Header.Set("X-Gitafix", "1")
	SameOrigin(http.HandlerFunc(Feed{Platforms: []sources.Platform{{ID: "github"}}}.GetIssues)).ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("Expected status 400, got %d", w.Code)
	}
}

func TestDiversifyIssues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		repos   string
		limit   int
		wantIDs []int64
	}{
		{"reserve separators for a majority repo", "BCAAA", 5, []int64{3, 1, 4, 2, 5}},
		{"prefer two per repo before backfilling", "AAABC", 4, []int64{1, 4, 2, 5}},
		{"preserve ranked order when diverse", "CABA", 4, []int64{1, 2, 3, 4}},
		{"unavoidable repeats", "AAA", 5, []int64{1, 2, 3}},
		{"zero limit", "AB", 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var issues []models.Issue
			for i, repo := range tc.repos {
				issues = append(issues, models.Issue{ID: int64(i + 1), ProjectID: string(repo), Repo: string(repo)})
			}
			var ids []int64
			for _, issue := range diversifyIssues(issues, tc.limit) {
				ids = append(ids, issue.ID)
			}
			if !slices.Equal(ids, tc.wantIDs) {
				t.Errorf("got IDs %v, want %v", ids, tc.wantIDs)
			}
		})
	}
}

func TestDominantRepoDoesNotCrowdOutAlternatives(t *testing.T) {
	setupTestDB(t)
	for n := 1; n <= 55; n++ {
		insertTestIssue(t, testIssue{GitHubID: int64(n), Repo: "busy/demo", Language: "Go", Title: "Top", Tags: `["good first issue"]`, Description: "A sufficiently long description"})
	}
	for n := 56; n <= 70; n++ {
		insertTestIssue(t, testIssue{GitHubID: int64(n), Repo: fmt.Sprintf("other/demo%d", n), Language: "Go", Title: "Other", Tags: `["help wanted"]`, Description: "A sufficiently long description"})
	}
	for _, langs := range [][]string{nil, {"Go"}} {
		setUserPreferences(t, testUserID, langs, []string{"en"})
		result := callGetIssues(t, testUserID, 16)
		repos := map[string]bool{}
		for _, issue := range result.Issues {
			repos[issue.Repo] = true
		}
		if len(repos) != 16 || !result.HasMore {
			t.Errorf("expected 16 distinct repos with more available, got %v", getRepoOrder(result.Issues))
		}
	}
	if _, err := database.DB.Exec("INSERT INTO user_blocks(user_id,item_type,item_name) VALUES(?,'repo','BUSY/demo')", testUserID); err != nil {
		t.Fatal(err)
	}
	result := callGetIssues(t, testUserID, 16)
	if len(result.Issues) != 15 || result.HasMore {
		t.Errorf("expected 15 after block, got %d more=%v", len(result.Issues), result.HasMore)
	}
	if _, err := database.DB.Exec("INSERT INTO user_blocks(user_id,item_type,item_name) VALUES(?,'org','other')", testUserID); err != nil {
		t.Fatal(err)
	}
	result = callGetIssues(t, testUserID, 16)
	if len(result.Issues) != 0 || result.HasMore {
		t.Error("all matches blocked, feed must be empty")
	}
}

func TestDiversifySourceIdentities(t *testing.T) {
	issues := []models.Issue{
		{ID: 1, Platform: "gitlab", Host: "gitlab.com", ProjectID: "7", Repo: "org/api"},
		{ID: 2, Platform: "gitlab", Host: "gitlab.com", ProjectID: "7", Repo: "org/old"},
		{ID: 3, Platform: "gitlab", Host: "other.test", ProjectID: "7", Repo: "org/api"},
	}
	var got []int64
	for _, issue := range diversifyIssues(issues, 3) {
		got = append(got, issue.ID)
	}
	if !slices.Equal(got, []int64{1, 3, 2}) {
		t.Fatalf("expected the second host between two paths for one project, got %v", got)
	}
}
