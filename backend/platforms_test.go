package main

import (
	"net/http"
	"net/netip"
	"slices"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/handlers"
	"gitafix/models"
	"gitafix/sources"
)

func TestPlatformSelection(t *testing.T) {
	h, reader := mixedProjects(t)
	other := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	// Upgrade a pre-selection account and repeat the migration.
	call(t, h, reader, "POST", "preferences", `{"languages":["Go"]}`, 200)
	if _, err := database.DB.Exec("ALTER TABLE user_preferences DROP COLUMN platforms; UPDATE user_preferences SET frameworks=NULL, organizations=NULL, tag_weights=NULL, issue_age_preference=NULL"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := database.RunMigrations(); err != nil {
			t.Fatal(err)
		}
	}
	prefs := func(c *http.Cookie) models.UserPreferences {
		return decodeResponse[models.UserPreferences](t, call(t, h, c, "GET", "preferences", "", 200))
	}
	if p := prefs(reader); p.Platforms != nil || !slices.Equal(p.Languages, []string{"Go"}) {
		t.Fatal(p)
	}
	call(t, h, reader, "POST", "preferences", "{}", 200)
	check := func(c *http.Cookie, filtered int, want ...int64) {
		t.Helper()
		for _, path := range []string{"issues", "library/available", "library/filtered", "library/all"} {
			rows := decodeResponse[models.IssuesResponse](t, call(t, h, c, "GET", path, "", 200)).Issues
			var ids []int64
			for _, i := range rows {
				ids = append(ids, i.ID)
			}
			slices.Sort(ids)
			switch path {
			case "library/all":
				if len(ids) != 7 {
					t.Fatal(ids)
				}
			case "library/filtered":
				if len(ids) != filtered {
					t.Fatal(ids)
				}
			default:
				if !slices.Equal(ids, want) {
					t.Fatalf("%s got %v want %v", path, ids, want)
				}
			}
		}
		counts := decodeResponse[handlers.StatsResponse](t, call(t, h, c, "GET", "stats", "", 200)).Remaining
		if counts.Filtered != filtered || counts.Available != len(want) || counts.Total != 7 {
			t.Fatal(counts)
		}
	}
	check(reader, 7, 1, 2, 3, 4, 5, 6, 7)
	call(t, h, reader, "POST", "swipe", `{"issue_id":1,"direction":"right"}`, 200)
	call(t, h, reader, "POST", "swipe", `{"issue_id":7,"direction":"left"}`, 200)
	call(t, h, reader, "POST", "preferences", `{"platforms":["gitlab"]}`, 200)
	for _, invalid := range []string{`[]`, `"gitlab"`, `["unknown"]`, `["github","github"]`, `[1]`, `[""]`} {
		call(t, h, reader, "POST", "preferences", `{"platforms":`+invalid+`}`, 400)
	}
	call(t, h, reader, "POST", "preferences", `{"min_repo_stars":1}`, 200)
	check(reader, 5, 2, 3, 4, 5, 6)
	check(other, 7, 1, 2, 3, 4, 5, 6, 7)
	if prefs(other).Platforms != nil {
		t.Fatal("shared preferences")
	}

	mixed := h
	clients, err := sources.Load(func(string) string { return "" }, unavailableSource{})
	if err != nil {
		t.Fatal(err)
	}
	h = newRouter(time.Time{}, netip.Addr{}, nil, sources.Platforms(clients))
	cfg := decodeResponse[struct{ Platforms []sources.Platform }](t, call(t, h, nil, "GET", "config", "", 200))
	if !slices.Equal(cfg.Platforms, []sources.Platform{{ID: "github", Label: "GitHub"}}) {
		t.Fatal(cfg)
	}
	check(other, 1, 1)
	call(t, h, reader, "POST", "preferences", `{"platforms":["gitlab"]}`, 400)
	call(t, h, reader, "POST", "preferences", "{}", 200)
	check(reader, 0)
	if !slices.Equal(prefs(reader).Platforms, []string{"gitlab"}) {
		t.Fatal("lost disabled selection")
	}
	for path, id := range map[string]int64{"saved": 1, "skipped": 7} {
		rows := decodeResponse[models.IssuesResponse](t, call(t, h, reader, "GET", "library/"+path, "", 200)).Issues
		if len(rows) != 1 || rows[0].ID != id {
			t.Fatal(path, rows)
		}
	}
	h = mixed
	check(reader, 5, 2, 3, 4, 5, 6)
	call(t, h, reader, "POST", "preferences", `{"platforms":["github","tracker"]}`, 200)
	check(reader, 2)
	call(t, h, reader, "POST", "preferences", `{"platforms":null}`, 200)
	check(reader, 7, 2, 3, 4, 5, 6)
	h = newRouter(time.Time{}, netip.Addr{}, nil, sources.Platforms(nil))
	check(other, 0)
}

// A read failure must not present a restricted account as following all.
func TestUnreadablePlatformSelection(t *testing.T) {
	h := testAPI(t)
	c := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	call(t, h, c, "POST", "preferences", `{"platforms":["gitlab"]}`, 200)
	for _, stmt := range []string{
		"UPDATE user_preferences SET platforms='broken'",
		"ALTER TABLE user_preferences DROP COLUMN platforms",
	} {
		if _, err := database.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"preferences", "issues", "library/available", "library/filtered", "stats"} {
			call(t, h, c, "GET", path, "", 500)
		}
	}
}
