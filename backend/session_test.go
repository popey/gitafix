package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/models"
	"gitafix/sources"
)

func testAPI(t *testing.T) http.Handler {
	t.Helper()
	if err := database.Initialize(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	for i := 0; i < 2; i++ {
		if err := database.RunMigrations(); err != nil {
			t.Fatal(err)
		}
	}
	return newRouter(time.Now().Add(time.Hour), netip.Addr{}, nil, []sources.Platform{{ID: "github"}, {ID: "gitlab"}, {ID: "sourcehut"}, {ID: "tracker"}})
}

func call(t *testing.T, h http.Handler, c *http.Cookie, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
	if c != nil {
		req.AddCookie(c)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gitafix", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d, %s", method, path, w.Code, status, w.Body)
	}
	return w
}

func TestSessionIsolation(t *testing.T) {
	h := testAPI(t)
	for _, path := range []string{"saved", "preferences", "issues", "stats", "favorites", "blocks", "library/all", "site-stats"} {
		call(t, h, nil, "GET", path, "", 401)
	}
	a := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	b := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	if a.Value == b.Value || !a.HttpOnly || !a.Secure || a.SameSite != http.SameSiteStrictMode || a.Path != "/" || a.Domain != "" {
		t.Fatal("unsafe cookies")
	}
	call(t, h, a, "GET", "session", "", 204)
	call(t, h, a, "GET", "admin/issues", "", 404)
	call(t, h, a, "POST", "preferences", `{"languages":["Go"]}`, 200)
	for _, kind := range []string{"blocks", "favorites"} {
		call(t, h, a, "POST", kind, `{"item_type":"repo","item_name":"sample/one"}`, 200)
		if strings.Contains(call(t, h, b, "GET", kind, "", 200).Body.String(), "sample/one") {
			t.Fatal(kind)
		}
	}
	if got := call(t, h, a, "GET", "preferences", "", 200).Body.String(); strings.Contains(got, "user_id") || !strings.Contains(got, "Go") {
		t.Fatal(got)
	}
	if strings.Contains(call(t, h, b, "GET", "preferences", "", 200).Body.String(), "Go") {
		t.Fatal("preferences shared")
	}
	call(t, h, b, "GET", "preferences?user_id=old", "", 400)
	for _, path := range []string{"swipe", "swipe/undo", "saved", "preferences", "user/delete"} {
		call(t, h, b, "POST", path, `{"user_id":"other"}`, 400)
	}
	call(t, h, a, "POST", "preferences", `{"languages":["`+strings.Repeat("a", 65536)+`"]}`, 413)
	call(t, h, a, "POST", "user/delete", "{}{}", 400)
	call(t, h, a, "POST", "user/delete", "{}", 204)
	call(t, h, a, "GET", "preferences", "", 401)
	call(t, h, b, "GET", "preferences", "", 200)
	for _, table := range []string{"user_preferences", "user_favorites", "user_blocks"} {
		var n int
		if err := database.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("orphan records in %s", table)
		}
	}
}

func TestLegacyMigration(t *testing.T) {
	h := testAPI(t)
	const id = "add9aeeb-f688-4b5c-aa3d-cb5aab783682"
	const body = `{"legacy_id":"` + id + `"}`
	if _, err := database.DB.Exec("INSERT INTO users(id) VALUES(?)", id); err != nil {
		t.Fatal(err)
	}
	if _, err := database.DB.Exec("INSERT INTO user_preferences(user_id,languages) VALUES(?,?)", id, `["Python"]`); err != nil {
		t.Fatal(err)
	}
	call(t, newRouter(time.Time{}, netip.Addr{}, nil, nil), nil, "POST", "session", body, 409)
	c := call(t, h, nil, "POST", "session", body, 204).Result().Cookies()[0]
	call(t, h, nil, "POST", "session", body, 409)
	if !strings.Contains(call(t, h, c, "GET", "preferences", "", 200).Body.String(), "Python") {
		t.Fatal("migration lost preferences")
	}
	if _, err := database.DB.Exec("UPDATE users SET session_expires=0"); err != nil {
		t.Fatal(err)
	}
	call(t, h, c, "GET", "preferences", "", 401)
	call(t, h, nil, "POST", "session", body, 409)
}

func TestOriginPolicy(t *testing.T) {
	h := testAPI(t)
	for _, site := range []string{"", "cross-site", "same-site"} {
		req := httptest.NewRequest("POST", "/api/session", strings.NewReader("{}"))
		if site != "" {
			req.Header.Set("X-Gitafix", "1")
			req.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("origin policy failed")
		}
	}
}

func TestLibraryAndSwipes(t *testing.T) {
	h := testAPI(t)
	for i := range 51 {
		if _, err := database.DB.Exec(`INSERT INTO issues(github_id,title,repo,language,url,created_at,repo_stars,description) VALUES(?,?,'org/example','Go','https://github.com',CURRENT_TIMESTAMP,10,'Description long enough for discovery')`, i, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	a := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	b := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	for path, want := range map[string]int{"all": 50, "all?page=1": 1, "available": 50, "filtered": 50, "skipped": 0, "saved": 0} {
		var result models.IssuesResponse
		err := json.Unmarshal(call(t, h, a, "GET", "library/"+path, "", 200).Body.Bytes(), &result)
		if err != nil || len(result.Issues) != want || result.HasMore != (want == 50) {
			t.Fatalf("wrong page for %s", path)
		}
	}
	call(t, h, a, "POST", "swipe", `{"issue_id":1,"direction":"right"}`, 200)
	call(t, h, b, "POST", "swipe/undo", `{"swipe_id":1}`, 404)
	if !strings.Contains(call(t, h, a, "GET", "saved", "", 200).Body.String(), "org/example") || strings.Contains(call(t, h, b, "GET", "saved", "", 200).Body.String(), "org/example") {
		t.Fatal("invalid saved issue ownership")
	}
	call(t, h, a, "POST", "swipe/undo", `{"swipe_id":1}`, 200)
	call(t, h, a, "GET", "site-stats", "", 200)
}

func TestBlockedRepoRemovedFromFeedAndProfile(t *testing.T) {
	h := testAPI(t)
	c := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	_, err := database.DB.Exec(`INSERT INTO issues(github_id,title,repo,url,language,repo_stars,description,created_at,state) VALUES
 (11,'Blocked','busy/repo','url','Go',5,'Long enough for the discovery feed',CURRENT_TIMESTAMP,'open'),
 (12,'Visible','other/repo','url','Go',5,'Long enough for the discovery feed',CURRENT_TIMESTAMP,'open'),
 (13,'Unavailable','dead/repo','url','Go',5,'Long enough for the discovery feed',CURRENT_TIMESTAMP,'unavailable')`)
	if err != nil {
		t.Fatal(err)
	}
	call(t, h, c, "POST", "blocks", `{"item_type":"repo","item_name":"busy/repo"}`, 200)
	for _, path := range []string{"issues", "library/available", "library/filtered"} {
		var list models.IssuesResponse
		err := json.Unmarshal(call(t, h, c, "GET", path, "", 200).Body.Bytes(), &list)
		if err != nil || len(list.Issues) != 1 || list.Issues[0].Title != "Visible" || list.HasMore {
			t.Fatalf("%s: %v %v", path, list, err)
		}
	}
	var stats struct {
		Remaining struct{ Available, Filtered int }
	}
	if err := json.Unmarshal(call(t, h, c, "GET", "stats", "", 200).Body.Bytes(), &stats); err != nil || stats.Remaining.Available != 1 || stats.Remaining.Filtered != 1 {
		t.Fatalf("stats: %v %v", stats, err)
	}
}
