package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gitafix/database"
	"gitafix/models"
	"gitafix/reports"
)

type testAccount struct {
	cookie *http.Cookie
	id     string
}

func sharedIssues(t *testing.T) (http.Handler, testAccount, testAccount) {
	t.Helper()
	h := testAPI(t)
	_, err := database.DB.Exec(`INSERT INTO issues
		(id, github_id, title, repo, url, language, repo_stars, description, tags, created_at) VALUES
		(1, 101, 'Shared', 'sample/one', 'https://example.org/1', 'Go', 5, 'A long enough description', '[]', CURRENT_TIMESTAMP),
		(2, 102, 'Sibling', 'sample/two', 'https://example.org/2', 'Go', 5, 'A long enough description', '[]', CURRENT_TIMESTAMP),
		(3, 103, 'Other', 'other/three', 'https://example.org/3', 'Go', 5, 'A long enough description', '["help wanted"]', CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}

	start := func(previousID string) testAccount {
		t.Helper()
		c := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
		var id string
		if err := database.DB.QueryRow("SELECT id FROM users WHERE id <> ?", previousID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return testAccount{c, id}
	}
	a := start("")
	return h, a, start(a.id)
}

func decodeResponse[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSavedIssueIsolation(t *testing.T) {
	h, a, b := sharedIssues(t)
	const shared = `{"issue_id":1}`
	for _, user := range []testAccount{a, b} {
		call(t, h, user.cookie, "POST", "saved", shared, 200)
	}
	call(t, h, a.cookie, "POST", "saved", `{"issue_id":2}`, 200)
	call(t, h, a.cookie, "POST", "saved", `{"issue_id":3}`, 200)

	// Make score order differ from both insertion order and recency.
	_, err := database.DB.Exec(`
		UPDATE issues SET state='closed' WHERE id=2;
		UPDATE issues SET state='unavailable' WHERE id=3;
		UPDATE saved_issues SET preference_score=CASE issue_id WHEN 1 THEN 2 WHEN 2 THEN 5 ELSE 1 END,
			timestamp=datetime('2026-01-01', '+' || issue_id || ' days') WHERE user_id=?`, a.id)
	if err != nil {
		t.Fatal(err)
	}

	type saved struct {
		id    int64
		state string
		score float64
	}
	check := func(user testAccount, path string, want ...saved) {
		t.Helper()
		resp := decodeResponse[models.SavedIssuesResponse](t, call(t, h, user.cookie, "GET", path, "", 200))
		var got []saved
		for _, s := range resp.SavedIssues {
			got = append(got, saved{s.Issue.ID, s.Issue.State, s.PreferenceScore})
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v", path, got, want)
		}
	}
	check(a, "saved", saved{3, "unavailable", 0}, saved{2, "closed", 0}, saved{1, "open", 0})
	check(a, "saved/ranked", saved{2, "closed", 5}, saved{1, "open", 2}, saved{3, "unavailable", 1})
	for _, want := range []bool{true, false} {
		result := decodeResponse[map[string]bool](t, call(t, h, a.cookie, "DELETE", "saved", shared, 200))
		if deleted, ok := result["deleted"]; !result["success"] || !ok || deleted != want {
			t.Fatalf("delete saved: got %v, want deleted=%v", result, want)
		}
	}
	check(a, "saved/ranked", saved{2, "closed", 5}, saved{3, "unavailable", 1})
	check(b, "saved", saved{1, "open", 0})
	check(b, "saved/ranked", saved{1, "open", 0})
}

func TestPreferenceRemovalIsolation(t *testing.T) {
	for _, path := range []string{"favorites", "blocks"} {
		t.Run(path, func(t *testing.T) {
			h, a, b := sharedIssues(t)
			const repo = `{"item_type":"repo","item_name":"sample/one"}`
			const org = `{"item_type":"org","item_name":"sample"}`
			checkList := func(user testAccount, want ...string) {
				t.Helper()
				type item struct {
					Type string `json:"item_type"`
					Name string `json:"item_name"`
				}
				list := decodeResponse[map[string][]item](t, call(t, h, user.cookie, "GET", path, "", 200))
				var got []string
				for _, entry := range list[path] {
					got = append(got, entry.Type+":"+entry.Name)
				}
				slices.Sort(got)
				if list[path] == nil || !slices.Equal(got, want) {
					t.Fatalf("%s: got %v, want %v", path, list, want)
				}
			}
			checkFeed := func(user testAccount, want ...int64) {
				t.Helper()
				feed := decodeResponse[models.IssuesResponse](t, call(t, h, user.cookie, "GET", "issues", "", 200))
				var ids []int64
				for _, issue := range feed.Issues {
					ids = append(ids, issue.ID)
				}
				// Without boosts, the two unlabelled issues tie behind "help wanted".
				if len(ids) == 3 && ids[0] == 3 {
					slices.Sort(ids[1:])
				}
				if !slices.Equal(ids, want) {
					t.Fatalf("feed: got %v, want %v", ids, want)
				}
			}

			for _, user := range []testAccount{a, b} {
				call(t, h, user.cookie, "POST", path, repo, 200)
				call(t, h, user.cookie, "POST", path, org, 200)
				checkList(user, "org:sample", "repo:sample/one")
			}
			// A matching name alone must not remove an item of another type.
			call(t, h, a.cookie, "DELETE", path, `{"item_type":"repo","item_name":"sample"}`, 200)
			checkList(a, "org:sample", "repo:sample/one")

			call(t, h, a.cookie, "DELETE", path, org, 200)
			checkList(a, "repo:sample/one")
			if path == "blocks" {
				checkFeed(a, 3, 2)
			} else {
				// The remaining repo boost beats the "help wanted" label.
				checkFeed(a, 1, 3, 2)
			}
			call(t, h, a.cookie, "DELETE", path, repo, 200)
			checkList(a)
			checkFeed(a, 3, 1, 2)
			checkList(b, "org:sample", "repo:sample/one")
			if path == "blocks" {
				checkFeed(b, 3)
			} else {
				checkFeed(b, 1, 2, 3)
			}
		})
	}
}

func TestIssueFlagIsolation(t *testing.T) {
	h, a, b := sharedIssues(t)
	const path = "issues/1/flag"
	siteStats := func() map[string]any {
		t.Helper()
		w := call(t, h, b.cookie, "GET", "site-stats", "", 200)
		stats := decodeResponse[map[string]any](t, w)
		body := strings.ToLower(w.Body.String())
		if stats["total_issues"] != float64(3) || strings.Contains(body, "flag") || strings.Contains(body, "reasons") {
			t.Fatal("expected public issue statistics without private flag fields")
		}
		return stats
	}
	before := siteStats()

	checkFlag := func(user testAccount, want string) {
		t.Helper()
		var reasons string
		err := database.DB.QueryRow("SELECT reasons FROM issue_flags WHERE user_id=? AND issue_id=1", user.id).Scan(&reasons)
		if err != nil || reasons != want {
			t.Fatalf("flag reasons: got %q (%v), want %q", reasons, err, want)
		}
	}
	checkReport := func(want int) {
		t.Helper()
		report, err := reports.GenerateReport()
		if err != nil {
			t.Fatal(err)
		}
		flags := report.FlaggedIssues
		if len(flags) != 1 || flags[0].Title != "Shared" || flags[0].FlagCount != want {
			t.Fatalf("private report: got %v, want %d flags on Shared", flags, want)
		}
	}

	call(t, h, a.cookie, "POST", path, `{"reasons":["wrong_language","wrong_framework"]}`, 200)
	checkFlag(a, `["wrong_language","wrong_framework"]`)
	checkReport(1)
	call(t, h, a.cookie, "POST", path, `{"reasons":["not_beginner","unknown","stale"]}`, 200)
	checkFlag(a, `["not_beginner","stale"]`)
	checkReport(1)
	call(t, h, b.cookie, "POST", path, `{"reasons":["not_open_source"]}`, 200)
	call(t, h, a.cookie, "POST", path, `{"reasons":[]}`, 400)
	call(t, h, a.cookie, "POST", path, `{"reasons":["unknown"]}`, 400)
	checkFlag(a, `["not_beginner","stale"]`)
	checkFlag(b, `["not_open_source"]`)
	checkReport(2)

	if !reflect.DeepEqual(siteStats(), before) {
		t.Fatal("flagging changed the public site statistics")
	}
}

func TestAccountResetIsolation(t *testing.T) {
	h, a, b := sharedIssues(t)
	for _, user := range []testAccount{a, b} {
		call(t, h, user.cookie, "POST", "preferences", `{"languages":["Go"]}`, 200)
		call(t, h, user.cookie, "POST", "swipe", `{"issue_id":1,"direction":"right"}`, 200)
		call(t, h, user.cookie, "POST", "issues/1/flag", `{"reasons":["stale"]}`, 200)
		call(t, h, user.cookie, "POST", "favorites", `{"item_type":"repo","item_name":"sample/one"}`, 200)
		call(t, h, user.cookie, "POST", "blocks", `{"item_type":"org","item_name":"other"}`, 200)
		// Populate activity without contacting GitHub.
		if _, err := database.DB.Exec(`INSERT INTO user_known_repos(user_id,repo_full_name,relationship)
			VALUES (?, 'sample/one', 'starred')`, user.id); err != nil {
			t.Fatal(err)
		}
	}

	checkRows := func(user testAccount, want int) {
		t.Helper()
		for _, table := range []string{"users", "user_preferences", "swipe_history", "saved_issues", "issue_flags", "user_favorites", "user_blocks", "user_known_repos"} {
			key := "user_id"
			if table == "users" {
				key = "id"
			}
			var n int
			err := database.DB.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE "+key+"=?", user.id).Scan(&n)
			if err != nil || n != want {
				t.Fatalf("%s: got %d rows (%v), want %d", table, n, err, want)
			}
		}
	}
	checkRows(a, 1)
	checkRows(b, 1)
	call(t, h, a.cookie, "POST", "user/delete", "{}", 204)
	call(t, h, a.cookie, "GET", "session", "", 401)
	checkRows(a, 0)
	checkRows(b, 1)
	saved := decodeResponse[models.SavedIssuesResponse](t, call(t, h, b.cookie, "GET", "saved", "", 200))
	if len(saved.SavedIssues) != 1 || saved.SavedIssues[0].Issue.ID != 1 {
		t.Fatal("second account lost its shared save")
	}
	var count int
	if err := database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE id IN (1,2,3)").Scan(&count); err != nil || count != 3 {
		t.Fatalf("shared catalogue: got %d issues (%v), want 3", count, err)
	}
}
