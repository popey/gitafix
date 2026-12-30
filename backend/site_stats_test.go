package main

import (
	"slices"
	"strings"
	"testing"

	"gitafix/database"
)

func TestEmptySiteStats(t *testing.T) {
	h := testAPI(t)
	user := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	w := call(t, h, user, "GET", "site-stats", "", 200)
	stats := decodeResponse[map[string]any](t, w)
	if w.Header().Get("Content-Type") != "application/json" || stats["period"] != "all" ||
		stats["total_users"] != float64(0) || stats["total_issues"] != float64(0) || stats["total_swipes"] != float64(0) || stats["save_rate"] != float64(0) {
		t.Fatalf("unexpected empty stats: %s", w.Body)
	}
	call(t, h, user, "GET", "site-stats?period=unknown", "", 400)
}

func TestSiteStatsJSON(t *testing.T) {
	h, user := mixedProjects(t)
	_, err := database.DB.Exec(`
		INSERT INTO users(id) VALUES ('test-reader');
		INSERT INTO user_preferences(user_id,languages) VALUES ('test-reader','["private-preference"]');
		UPDATE issues SET language='Go';
		UPDATE issues SET project_url='https://github.com/team/demo', url='https://github.com/team/demo/issues/5' WHERE id=1;
		UPDATE issues SET project_url='https://gitlab.com/team/sub/demo', url='https://gitlab.com/team/sub/demo/-/issues/1',
			title='修正 | café' WHERE id IN (2,3);
		UPDATE issues SET project_url='https://github.com/team/sub/api', url='javascript:alert(1)' WHERE id=4;
		INSERT INTO swipe_history(user_id,issue_id,direction,timestamp) VALUES
			('test-reader',1,'right',CURRENT_TIMESTAMP),
			('test-reader',2,'right',datetime('now','-3 days')),
			('test-reader',3,'right',datetime('now','-8 days')),
			('test-reader',7,'right',datetime('now','-60 days')),
			('test-reader',4,'left',datetime('now','-400 days'));
		INSERT INTO issue_flags(user_id,issue_id,reasons) VALUES ('test-reader',2,'["private-reason"]');`)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []string{"favorites", "blocks"} {
		for _, target := range []string{legacyRepo, gitlabRepo, otherRepo,
			`{"platform":"gitlab","host":"gitlab.com","item_type":"org","target_id":"9"}`} {
			call(t, h, user, "POST", list, target, 200)
		}
	}

	// Check the wire names and types independently of the report structs.
	type target struct {
		Platform string `json:"platform"`
		Host     string `json:"host"`
		Type     string `json:"item_type"`
		ID       string `json:"target_id"`
		Name     string `json:"name"`
		URL      string `json:"url"`
		Count    int    `json:"count"`
	}
	type issue struct {
		Platform   string `json:"platform"`
		Host       string `json:"host"`
		ExternalID string `json:"external_id"`
		ProjectID  string `json:"project_id"`
		Title      string `json:"title"`
		RepoURL    string `json:"repo_url"`
		URL        string `json:"url"`
	}
	type response struct {
		Swipes         int      `json:"total_swipes"`
		Saves          int      `json:"total_saves"`
		SwipesInPeriod int      `json:"swipes_in_period"`
		SavesInPeriod  int      `json:"saves_in_period"`
		Rate           float64  `json:"save_rate"`
		Projects       []target `json:"most_saved_repos"`
		Blocks         []target `json:"most_blocked_repos"`
		Favorites      []target `json:"most_favorited_repos"`
		Saved          []issue  `json:"most_saved_issues"`
		Skipped        []issue  `json:"most_skipped_issues"`
	}
	w := call(t, h, user, "GET", "site-stats", "", 200)
	for _, private := range []string{"flag", "reason", "private-preference", "test-reader", "user_id", "javascript:"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("unexpected %q in site stats", private)
		}
	}
	stats := decodeResponse[response](t, w)
	github := target{"github", "github.com", "repo", "77", "team/demo", "https://github.com/team/demo", 1}
	gitlab := target{"gitlab", "gitlab.com", "repo", "77", "team/demo", "https://gitlab.com/team/sub/demo", 1}
	mirror := target{"gitlab", "other.test", "repo", "77", "team/demo", "", 1}
	tracker := target{"tracker", "tracker.test", "repo", "77", "team/demo", "", 1}
	group := target{"gitlab", "gitlab.com", "org", "9", "team", "", 1}
	want := []target{github, group, gitlab, mirror}
	if !slices.Equal(stats.Projects, []target{github, gitlab, mirror, tracker}) ||
		!slices.Equal(stats.Blocks, want) || !slices.Equal(stats.Favorites, want) {
		t.Fatalf("unexpected targets: %+v", stats)
	}
	wantIssue := issue{"gitlab", "gitlab.com", "1", "77", "修正 | café", gitlab.URL, gitlab.URL + "/-/issues/1"}
	if len(stats.Saved) != 4 || stats.Saved[1] != wantIssue || stats.Saved[2].URL != "" || stats.Saved[2].RepoURL != "" ||
		len(stats.Skipped) != 1 || stats.Skipped[0].URL != "" || stats.Skipped[0].RepoURL != "" {
		t.Fatalf("unexpected issue links: %+v", stats)
	}
	if stats.Swipes != 5 || stats.Saves != 4 || stats.Rate != 80 {
		t.Fatalf("unexpected totals: %+v", stats)
	}

	// Removing the private table must have no effect on the dashboard.
	if _, err := database.DB.Exec("DROP TABLE issue_flags"); err != nil {
		t.Fatal(err)
	}
	for i, period := range []string{"today", "week", "month", "year"} {
		w := call(t, h, user, "GET", "site-stats?period="+period, "", 200)
		filtered := decodeResponse[response](t, w)
		if filtered.Swipes != 5 || filtered.Saves != 4 || filtered.SwipesInPeriod != i+1 ||
			filtered.SavesInPeriod != i+1 || filtered.Rate != 100 ||
			!slices.Equal(filtered.Projects, stats.Projects[:i+1]) || !slices.Equal(filtered.Saved, stats.Saved[:i+1]) ||
			len(filtered.Skipped) != 0 || !slices.Equal(filtered.Blocks, want) || !slices.Equal(filtered.Favorites, want) {
			t.Fatalf("unexpected %s stats: %+v", period, filtered)
		}
	}
	if _, err := database.DB.Exec("DROP TABLE user_blocks"); err != nil {
		t.Fatal(err)
	}
	call(t, h, user, "GET", "site-stats", "", 500)
}

func TestSiteStatsIncludesSwipesWithoutPreferences(t *testing.T) {
	h, user := mixedProjects(t)
	call(t, h, user, "POST", "swipe", `{"issue_id":1,"direction":"right"}`, 200)
	stats := decodeResponse[map[string]any](t, call(t, h, user, "GET", "site-stats", "", 200))
	if stats["total_users"] != float64(1) || stats["active_users_today"] != float64(1) {
		t.Fatalf("unexpected total and active users: %v, %v", stats["total_users"], stats["active_users_today"])
	}
}
