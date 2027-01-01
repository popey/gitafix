package main

import (
	"fmt"
	"net"
	"net/http"
	"slices"
	"testing"

	"gitafix/database"
	"gitafix/handlers"
	"gitafix/models"
	"gitafix/sources"
)

func TestPreferredPlatform(t *testing.T) {
	h, reader := mixedProjects(t)
	other := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	check := func(c *http.Cookie, want string) {
		t.Helper()
		p := decodeResponse[models.UserPreferences](t, call(t, h, c, "GET", "preferences", "", 200))
		if p.PreferredPlatform != want {
			t.Fatalf("got %q, want %q", p.PreferredPlatform, want)
		}
	}
	check(reader, "")
	call(t, h, reader, "POST", "preferences", `{"platforms":["gitlab","github"]}`, 200)
	if _, err := database.DB.Exec("ALTER TABLE user_preferences DROP COLUMN preferred_platform"); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	check(reader, "")
	call(t, h, reader, "POST", "swipe", `{"issue_id":2,"direction":"right"}`, 200)
	call(t, h, reader, "POST", "swipe", `{"issue_id":3,"direction":"left"}`, 200)
	snapshot := func() string {
		var out string
		for _, path := range []string{"stats", "library/filtered", "library/available", "library/saved", "library/skipped", "saved"} {
			out += call(t, h, reader, "GET", path, "", 200).Body.String()
		}
		return out
	}
	call(t, h, reader, "POST", "preferences", `{"min_repo_stars":10,"languages":["Go"],"issue_age_preference":7,"human_languages":["es"]}`, 200)
	before := snapshot()
	call(t, h, reader, "POST", "preferences", `{"preferred_platform":"gitlab"}`, 200)
	check(reader, "gitlab")
	check(other, "")
	for _, body := range []string{
		`{"clear_preferred_if":"gitlab"}`,
		`{"platforms":null,"clear_preferred_if":null}`,
		`{"platforms":null,"clear_preferred_if":"gitlab","preferred_platform":"github"}`,
	} {
		call(t, h, reader, "POST", "preferences", body, 400)
	}
	call(t, h, reader, "POST", "preferences", `{"platforms":null,"clear_preferred_if":"github"}`, 200)
	check(reader, "gitlab")
	call(t, h, reader, "POST", "preferences", `{"platforms":["gitlab","github"],"clear_preferred_if":"gitlab"}`, 200)
	check(reader, "")
	call(t, h, reader, "POST", "preferences", `{"preferred_platform":"gitlab"}`, 200)
	for _, v := range []string{`null`, `2`, `"unknown"`, `"tracker"`, `["github"]`} {
		call(t, h, reader, "POST", "preferences", `{"preferred_platform":`+v+`,"min_repo_stars":100}`, 400)
	}
	call(t, h, reader, "POST", "preferences", `{"platforms":["github"],"preferred_platform":"gitlab"}`, 400)
	check(reader, "gitlab")
	if snapshot() != before {
		t.Fatal("ranking or rejected writes changed lists, counts or history")
	}
	p := decodeResponse[models.UserPreferences](t, call(t, h, reader, "GET", "preferences", "", 200))
	if p.MinRepoStars != 10 || p.IssueAgePreference != 7 || !slices.Equal(p.Languages, []string{"Go"}) || !slices.Equal(p.HumanLanguages, []string{"es"}) {
		t.Fatal(p)
	}
	call(t, h, reader, "POST", "preferences", "{}", 200)
	check(reader, "gitlab")
	call(t, h, reader, "POST", "preferences", `{"platforms":["github"]}`, 200)
	check(reader, "")
	call(t, h, reader, "POST", "preferences", `{"platforms":null,"preferred_platform":"github"}`, 200)
	call(t, h, other, "POST", "preferences", `{"preferred_platform":"gitlab"}`, 200)
	for _, enabled := range [][]sources.Platform{{{ID: "github"}}, {{ID: "github"}, {ID: "gitlab"}}} {
		if err := handlers.ResetDisabledPreferences(enabled); err != nil {
			t.Fatal(err)
		}
		check(reader, "github")
		check(other, "")
	}
	call(t, h, reader, "POST", "preferences", `{"preferred_platform":""}`, 200)
	check(reader, "")
}

func seedPlatform(t *testing.T, platform string, count, score int) {
	t.Helper()
	// Each synthetic project has one issue. Project IDs collide across platforms.
	if _, err := database.DB.Exec(`WITH RECURSIVE nums(n) AS (
 VALUES(1) UNION ALL SELECT n+1 FROM nums WHERE n<?)
 INSERT INTO issues (platform,host,github_id,external_id,project_id,repo,title,description,url,language,repo_stars,created_at,beginner_score)
 SELECT ?,?||'.com',CASE WHEN ?='github' THEN n END,n,n,'demo/'||n,'Example','Please update this example in the documentation.',
 'https://'||?||'.com/demo/'||n||'/issues/1','Go',20,CURRENT_TIMESTAMP,? FROM nums`,
		count, platform, platform, platform, platform, score); err != nil {
		t.Fatal(err)
	}
}

func TestUnevenPlatformRanking(t *testing.T) {
	for _, small := range []string{"gitlab", "github"} {
		t.Run(small, func(t *testing.T) {
			h := testAPI(t)
			c := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
			large := "github"
			if small == large {
				large = "gitlab"
			}
			seedPlatform(t, small, 1, 0)
			seedPlatform(t, large, 400, 3)
			batch := func(first string) []models.Issue {
				t.Helper()
				r := decodeResponse[models.IssuesResponse](t, call(t, h, c, "GET", "issues", "", 200))
				if len(r.Issues) != 16 || !r.HasMore {
					t.Fatal(len(r.Issues), r.HasMore)
				}
				for n, i := range r.Issues {
					want := large
					if n == 0 {
						want = first
					}
					if i.Platform != want {
						t.Fatalf("slot %d: got %s want %s", n, i.Platform, want)
					}
				}
				return r.Issues
			}
			batch(large)
			prefer := fmt.Sprintf(`{"preferred_platform":%q}`, small)
			call(t, h, c, "POST", "preferences", prefer, 200)
			first := batch(small)[0]
			call(t, h, c, "POST", "preferences", `{"preferred_platform":""}`, 200)
			batch(large)
			call(t, h, c, "POST", "preferences", prefer, 200)
			batch(small)
			for _, stmt := range []string{"language='Java'", "repo_stars=1", "created_at=datetime('now','-90 days')"} {
				if _, err := database.DB.Exec("UPDATE issues SET "+stmt+" WHERE id=?", first.ID); err != nil {
					t.Fatal(err)
				}
				call(t, h, c, "POST", "preferences", `{"languages":["Go"],"min_repo_stars":10,"issue_age_preference":7}`, 200)
				batch(large)
				if _, err := database.DB.Exec("UPDATE issues SET language='Go',repo_stars=20,created_at=CURRENT_TIMESTAMP WHERE id=?", first.ID); err != nil {
					t.Fatal(err)
				}
			}
			target := fmt.Sprintf(`{"platform":%q,"host":%q,"item_type":"repo","target_id":"1"}`, small, small+".com")
			call(t, h, c, "POST", "blocks", target, 200)
			batch(large)
			call(t, h, c, "DELETE", "blocks", target, 200)
			batch(small)
			call(t, h, c, "POST", "swipe", fmt.Sprintf(`{"issue_id":%d,"direction":"right"}`, first.ID), 200)
			batch(large)
			call(t, h, c, "POST", "preferences", fmt.Sprintf(`{"platforms":[%q]}`, small), 200)
			if r := decodeResponse[models.IssuesResponse](t, call(t, h, c, "GET", "issues", "", 200)); len(r.Issues) != 0 || r.HasMore {
				t.Fatal(r)
			}
		})
	}
}

func TestPreferredMixedBatches(t *testing.T) {
	h := testAPI(t)
	c := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	for i, p := range []string{"github", "gitlab", "tracker"} {
		seedPlatform(t, p, 30, i)
	}
	if _, err := database.DB.Exec(`UPDATE issues SET project_id='1' WHERE platform='github' AND external_id='2';
 UPDATE issues SET beginner_score=3 WHERE platform='github' AND project_id='1';
 UPDATE issues SET last_checked_at=datetime('now','-7 days') WHERE platform='github' AND external_id='1'`); err != nil {
		t.Fatal(err)
	}
	call(t, h, c, "POST", "preferences", `{"preferred_platform":"github"}`, 200)
	seen := map[string]bool{}
	for turn, limit := range []int{9, 9, 9, 1, 1, 1, 1, 1} {
		batch := decodeResponse[models.IssuesResponse](t, call(t, h, c, "GET", fmt.Sprintf("issues?limit=%d", limit), "", 200))
		if len(batch.Issues) != limit {
			t.Fatal(batch)
		}
		if turn == 0 && batch.Issues[0].ExternalID != "2" {
			t.Fatal("lost score or freshness ordering")
		}
		if limit == 1 {
			seen[batch.Issues[0].Platform] = true
		}
		var ids []string
		projects := map[string]bool{}
		for _, i := range batch.Issues {
			ids = append(ids, i.Platform)
			key := i.Platform + "/" + i.ProjectID
			if projects[key] {
				t.Fatal("avoidable repeat", key)
			}
			projects[key] = true
			call(t, h, c, "POST", "swipe", fmt.Sprintf(`{"issue_id":%d,"direction":"left"}`, i.ID), 200)
		}
		if limit == 9 {
			if ids[0] != "github" || !slices.Contains(ids, "gitlab") || !slices.Contains(ids, "tracker") {
				t.Fatal(ids)
			}
		}
	}
	if len(seen) != 3 {
		t.Fatal("starved platform", seen)
	}
}

func TestPlatformResetRequiresListener(t *testing.T) {
	h := testAPI(t)
	reader := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	call(t, h, reader, "POST", "preferences", `{"preferred_platform":"gitlab"}`, 200)
	check := func(want string) {
		t.Helper()
		p := decodeResponse[models.UserPreferences](t, call(t, h, reader, "GET", "preferences", "", 200))
		if p.PreferredPlatform != want {
			t.Fatalf("got %q, want %q", p.PreferredPlatform, want)
		}
	}
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	githubOnly := []sources.Platform{{ID: "github"}}
	if l, err := listenAPI(busy.Addr().String(), githubOnly); err == nil {
		l.Close()
		t.Fatal("second listener bound the occupied port")
	}
	check("gitlab")
	// The reset itself can fail after binding. Do not serve or leave the
	// port occupied if the preference write could not be committed.
	if _, err := database.DB.Exec(`CREATE TRIGGER reject_reset BEFORE UPDATE OF preferred_platform ON user_preferences
		BEGIN SELECT RAISE(ABORT,'reset failed'); END`); err != nil {
		t.Fatal(err)
	}
	addr := busy.Addr().String()
	if err := busy.Close(); err != nil {
		t.Fatal(err)
	}
	if l, err := listenAPI(addr, githubOnly); err == nil {
		l.Close()
		t.Fatal("started despite failed preference reset")
	}
	check("gitlab")
	if _, err := database.DB.Exec("DROP TRIGGER reject_reset"); err != nil {
		t.Fatal(err)
	}
	listener, err := listenAPI(addr, githubOnly)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	check("")
}
