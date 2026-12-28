package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"gitafix/database"
	"gitafix/handlers"
	"gitafix/models"
)

// Reuse display paths and native IDs across sources. Distinct parent groups
// and an ownerless tracker make accidental slash-based matching visible.
func mixedProjects(t *testing.T) (http.Handler, *http.Cookie) {
	t.Helper()
	t.Setenv("GITHUB_TOKEN", "")
	h := testAPI(t)
	_, err := database.DB.Exec(`INSERT INTO issues
		(id,platform,host,github_id,external_id,project_id,namespace_id,namespace,repo,
		 title,description,repo_stars,tags,url,created_at) VALUES
		(1,'github','github.com',1,'1','77','9','team','team/demo','GitHub','A long enough description',5,'[]','url',CURRENT_TIMESTAMP),
		(2,'gitlab','gitlab.com',NULL,'1','77','9','team','team/demo','GitLab','A long enough description',5,'[]','url',CURRENT_TIMESTAMP),
		(3,'gitlab','other.test',NULL,'1','77','9','team','team/demo','Second host','A long enough description',5,'[]','url',CURRENT_TIMESTAMP),
		(4,'gitlab','gitlab.com',NULL,'2','78','10','team/sub','team/sub/api','Nested','A long enough description',5,'[]','url',CURRENT_TIMESTAMP),
		(5,'gitlab','gitlab.com',NULL,'3','79','10','team/sub','team/sub/web','Sibling','A long enough description',5,'[]','url',CURRENT_TIMESTAMP),
		(6,'gitlab','gitlab.com',NULL,'4','80','11','team/sub/kid','team/sub/kid/demo','Child','A long enough description',5,'[]','url',CURRENT_TIMESTAMP),
		(7,'tracker','tracker.test',NULL,'1','77','','','team/demo','No owner','A long enough description',5,'[]','url',CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}
	return h, call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
}

const (
	legacyRepo = `{"item_type":"repo","item_name":"TEAM/demo"}`
	gitlabRepo = `{"platform":"gitlab","host":"gitlab.com","item_type":"repo","target_id":"77","item_name":"team/demo"}`
	otherRepo  = `{"platform":"gitlab","host":"other.test","item_type":"repo","target_id":"77","item_name":"team/demo"}`
)

func TestSourceScopedRelationships(t *testing.T) {
	for _, path := range []string{"favorites", "blocks"} {
		t.Run(path, func(t *testing.T) {
			h, user := mixedProjects(t)
			other := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
			checkList := func(c *http.Cookie, want ...string) {
				t.Helper()
				list := decodeResponse[map[string][]struct {
					Host   string `json:"host"`
					Target string `json:"target_id"`
					Name   string `json:"item_name"`
				}](t, call(t, h, c, "GET", path, "", 200))
				var got []string
				for _, item := range list[path] {
					got = append(got, item.Host+" "+item.Target+" "+item.Name)
				}
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Fatalf("got %v, want %v", got, want)
				}
			}
			for _, req := range []string{legacyRepo, gitlabRepo, otherRepo, gitlabRepo} {
				call(t, h, user, "POST", path, req, 200)
			}
			call(t, h, other, "POST", path, gitlabRepo, 200)
			checkList(user, "github.com 77 TEAM/demo", "gitlab.com 77 team/demo", "other.test 77 team/demo")
			call(t, h, user, "DELETE", path, legacyRepo, 200)
			checkList(user, "gitlab.com 77 team/demo", "other.test 77 team/demo")

			// A stale client can still remove a renamed project by its key.
			renamed := "team/" + strings.Repeat("sub/", 40) + "demo"
			if _, err := database.DB.Exec("UPDATE issues SET repo=? WHERE id=2", renamed); err != nil {
				t.Fatal(err)
			}
			checkList(user, "gitlab.com 77 "+renamed, "other.test 77 team/demo")
			call(t, h, user, "POST", path, strings.Replace(gitlabRepo, "team/demo", renamed, 1), 200)
			call(t, h, user, "DELETE", path, gitlabRepo, 200)
			checkList(user, "other.test 77 team/demo")
			checkList(other, "gitlab.com 77 "+renamed)
			for _, invalid := range []string{
				`{"platform":"gitlab","item_type":"repo","item_name":"team/demo"}`,
				`{"host":"gitlab.com","target_id":"77","item_type":"repo"}`,
				`{"platform":"tracker","host":"tracker.test","item_type":"org","target_id":"9","item_name":"team"}`,
			} {
				call(t, h, user, "POST", path, invalid, 400)
			}
		})
	}
}

func TestSourceScopedBlocksAcrossViews(t *testing.T) {
	h, user := mixedProjects(t)
	check := func(want ...int64) {
		t.Helper()
		for _, path := range []string{"issues", "library/filtered", "library/available"} {
			response := decodeResponse[models.IssuesResponse](t, call(t, h, user, "GET", path, "", 200))
			var got []int64
			for _, issue := range response.Issues {
				got = append(got, issue.ID)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("%s: got %v, want %v", path, got, want)
			}
		}
		stats := decodeResponse[handlers.StatsResponse](t, call(t, h, user, "GET", "stats", "", 200))
		if stats.Remaining.Total != 7 || stats.Remaining.Filtered != len(want) || stats.Remaining.Available != len(want) {
			t.Fatalf("unexpected counters: %+v", stats.Remaining)
		}
	}
	call(t, h, user, "POST", "blocks", gitlabRepo, 200)
	check(1, 3, 4, 5, 6, 7)
	if _, err := database.DB.Exec("UPDATE issues SET repo='team/renamed' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	call(t, h, user, "POST", "blocks", `{"platform":"gitlab","host":"gitlab.com","item_type":"org","target_id":"10"}`, 200)
	check(1, 3, 6, 7)
	call(t, h, user, "DELETE", "blocks", gitlabRepo, 200)
	check(1, 2, 3, 6, 7)
	call(t, h, user, "POST", "blocks", `{"platform":"gitlab","host":"gitlab.com","item_type":"org","target_id":"9"}`, 200)
	check(1, 3, 6, 7)
	call(t, h, user, "POST", "blocks", legacyRepo, 200)
	check(3, 6, 7)
}

func TestSourceScopedRanking(t *testing.T) {
	h, user := mixedProjects(t)
	exec := func(query string) {
		t.Helper()
		if _, err := database.DB.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	first := func(want int64) {
		t.Helper()
		res := decodeResponse[models.IssuesResponse](t, call(t, h, user, "GET", "issues?limit=1", "", 200))
		if len(res.Issues) != 1 || res.Issues[0].ID != want || !res.HasMore {
			t.Fatalf("got %v, want %d first with more results", res, want)
		}
	}

	// The favoured project is stale. If a boost leaks to another source,
	// that source will win the freshness tie break.
	exec(`UPDATE issues SET fetched_at='2020-01-01' WHERE id=1;
		INSERT INTO user_known_repos(user_id,repo_full_name,relationship)
		SELECT id,'team/demo','starred' FROM users`)
	first(1)
	exec(`UPDATE issues SET fetched_at='2020-01-01' WHERE id=2`)
	call(t, h, user, "POST", "favorites", gitlabRepo, 200)
	first(2)
	exec(`UPDATE issues SET repo='team/renamed' WHERE id=2`)
	first(2)
	call(t, h, user, "DELETE", "favorites", gitlabRepo, 200)
	exec(`UPDATE issues SET fetched_at='2020-01-01' WHERE id=3`)
	call(t, h, user, "POST", "favorites", `{"platform":"gitlab","host":"other.test","item_type":"org","target_id":"9"}`, 200)
	first(3)
}

func TestSourceScopedPartition(t *testing.T) {
	h, user := mixedProjects(t)
	// Two paths of one project have the strongest labels. They share one
	// position, while three other sources with the same name get one each.
	_, err := database.DB.Exec(`UPDATE issues SET tags='["good first issue"]' WHERE id=2;
		UPDATE issues SET project_id='77',repo='team/old',tags='["beginner"]' WHERE id=4;
		UPDATE issues SET tags='["help wanted"]' WHERE id IN (1,3,7)`)
	if err != nil {
		t.Fatal(err)
	}
	res := decodeResponse[models.IssuesResponse](t, call(t, h, user, "GET", "issues?limit=4", "", 200))
	var ids []int64
	for _, issue := range res.Issues {
		ids = append(ids, issue.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []int64{1, 2, 3, 7}) || !res.HasMore {
		t.Fatalf("got %v, want all four sources first", res)
	}
}

func TestPendingGitHubActionsSurvivePromotion(t *testing.T) {
	h, a, _ := sharedIssues(t)
	const project = `{"platform":"github","host":"github.com","item_type":"repo","target_id":"path:sample/one"}`
	const owner = `{"platform":"github","host":"github.com","item_type":"org","target_id":"path:sample"}`
	call(t, h, a.cookie, "POST", "favorites", project, 200)
	if _, err := database.DB.Exec(`UPDATE issues SET project_id='77' WHERE id=1;
		UPDATE issues SET namespace_id='8' WHERE namespace='sample'`); err != nil {
		t.Fatal(err)
	}
	call(t, h, a.cookie, "DELETE", "favorites", project, 200)
	if got := decodeResponse[map[string][]any](t, call(t, h, a.cookie, "GET", "favorites", "", 200)); len(got["favorites"]) != 0 {
		t.Fatalf("favourite survived removal: %v", got)
	}
	call(t, h, a.cookie, "POST", "blocks", owner, 200)
	got := decodeResponse[models.IssuesResponse](t, call(t, h, a.cookie, "GET", "issues", "", 200))
	if len(got.Issues) != 1 || got.Issues[0].ID != 3 {
		t.Fatalf("unexpected feed: %v", got)
	}
}
