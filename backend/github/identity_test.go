package github

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/models"
)

func readCachedIssue(t *testing.T, githubID int64) issues.Cached {
	t.Helper()
	var item issues.Cached
	err := database.DB.QueryRow("SELECT "+issues.CachedColumns+" FROM issues WHERE github_id=?", githubID).Scan(item.Dest()...)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestGitHubRenameAndTransfer(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		// Same upstream ID and display path, independent tracker.
		if _, err := database.DB.Exec(`INSERT INTO issues(platform,host,external_id,project_id,repo,title,url,created_at)
            VALUES('gitlab','gitlab.com','42','101','sample/old','Untouched','https://gitlab.com/sample/old/-/issues/1',CURRENT_TIMESTAMP)`); err != nil {
			t.Fatal(err)
		}
		const repo = `{"visibility":"public","id":101,"owner":{"id":8},"language":"Go","stargazers_count":100,"forks_count":24,"description":"old project"}`
		issue := SearchIssue{ID: 42, State: "open", Title: "Update examples", Number: 1, CreatedAt: time.Now()}
		search := func(path, metadata string, added int) {
			t.Helper()
			issue.RepositoryURL = "https://api.github.com/repos/" + path
			issue.HTMLURL = "https://github.com/" + path + "/issues/1"
			body, err := json.Marshal(SearchResult{Items: []SearchIssue{issue}})
			if err != nil {
				t.Fatal(err)
			}
			replies := []discoveryReply{{target: searchTarget("Go", "good first issue", 1), body: string(body)}}
			if metadata != "" {
				replies = append(replies, discoveryReply{target: "/repos/" + path, body: metadata})
				if metadata == repo {
					replies = append(replies, discoveryReply{target: "/repos/" + path + "/contributors?anon=true&per_page=1", body: "[]"})
				}
			}
			adapter := provider{client: discoveryClient(t, replies...), language: "Go", label: "good first issue"}
			if got, err := issues.Import(t.Context(), adapter, 1); err != nil || got != added {
				t.Fatalf("%s: added %d, want %d, err %v", path, got, added, err)
			}
		}
		search("sample/old", repo, 1)
		id := readCachedIssue(t, 42).ID
		search("sample/old", "", 0)
		_, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader');
            INSERT INTO saved_issues(user_id,issue_id) VALUES('reader',?);
            INSERT INTO swipe_history(user_id,issue_id,direction) VALUES('reader',?,'right');
            INSERT INTO issue_flags(user_id,issue_id,reasons) VALUES('reader',?,'[]');
            UPDATE issues SET state='closed',closed_at=CURRENT_TIMESTAMP,last_checked_at=NULL WHERE id=?`, id, id, id, id)
		if err != nil {
			t.Fatal(err)
		}
		// Do not reopen or guess a new identity on an incomplete response.
		search("sample/new", `{"visibility":"public","id":101}`, 0)
		var unchanged int
		err = database.DB.QueryRow(`SELECT count(*) FROM issues WHERE github_id=42 AND state='closed'
            AND repo='sample/old' AND project_id='101' AND last_checked_at IS NULL`).Scan(&unchanged)
		if err != nil || unchanged != 1 {
			t.Fatalf("partial lookup changed issue: unchanged=%d, err %v", unchanged, err)
		}
		search("sample/new", repo, 0)
		search("sample/new", "", 0)

		check := func(path, project, owner, ownerID, number string) {
			t.Helper()
			var count int
			err := database.DB.QueryRow(`SELECT count(*) FROM issues i
                JOIN saved_issues s ON s.issue_id=i.id
                JOIN swipe_history h ON h.issue_id=i.id
                JOIN issue_flags f ON f.issue_id=i.id
                WHERE i.id=? AND i.platform='github' AND i.host='github.com' AND i.external_id='42'
                AND i.github_id=42 AND i.state='open' AND i.closed_at IS NULL AND i.last_checked_at IS NOT NULL
                AND i.repo=? AND i.project_id=? AND i.namespace=? AND i.namespace_id=? AND i.lookup_key=?
                AND i.project_url='https://github.com/'||i.repo AND i.url=i.project_url||'/issues/'||i.lookup_key
                AND EXISTS(SELECT 1 FROM issues WHERE platform='gitlab' AND external_id='42' AND title='Untouched'
                    AND repo='sample/old' AND last_checked_at IS NULL)`, id, path, project, owner, ownerID, number).Scan(&count)
			if err != nil || count != 1 {
				t.Fatalf("%s: found %d linked issues, err %v", path, count, err)
			}
		}
		check("sample/new", "101", "sample", "8", "1")

		if _, err := database.DB.Exec(`UPDATE issues SET repo_contributors=12 WHERE github_id=42;
            INSERT INTO issues(github_id,external_id,project_id,repo,title,url,created_at)
            VALUES(43,'43','101','sample/new','Sibling','https://github.com/sample/new/issues/2',CURRENT_TIMESTAMP)`); err != nil {
			t.Fatal(err)
		}
		// The rename kept Go. A transfer to another native project cannot
		// inherit that classification without evidence from the issue itself.
		checkLanguage := func(want string, wantStars int) {
			t.Helper()
			var language, projectLanguage string
			var stars int
			err := database.DB.QueryRow("SELECT language,repo_language,repo_stars FROM issues WHERE id=?", id).Scan(&language, &projectLanguage, &stars)
			if err != nil || language != want || projectLanguage != want || stars != wantStars {
				t.Fatalf("language %q, project language %q, stars %d, want %q and %d stars, err %v", language, projectLanguage, stars, want, wantStars, err)
			}
		}
		checkLanguage("Go", 100)
		client := discoveryClient(t,
			discoveryReply{target: "/repos/sample/new/issues/1", body: `{"id":42,"title":"Transferred","state":"open","body":null,"html_url":"https://github.com/other/unclassified/issues/55"}`},
			discoveryReply{target: "/repos/other/unclassified", body: `{"visibility":"public","id":201,"owner":{"id":9},"language":null,"stargazers_count":7}`},
			discoveryReply{target: "/repos/other/unclassified/issues/55", body: `{"id":42,"title":"Transferred","state":"open","body":null,"html_url":"https://github.com/other/destination/issues/77"}`},
			discoveryReply{target: "/repos/other/destination", body: `{"visibility":"public","id":202,"owner":{"id":9},"language":"Python","stargazers_count":0,"forks_count":2,"description":"new project"}`},
		)
		changed, err := issues.Refresh(t.Context(), provider{client: client}, readCachedIssue(t, 42))
		if err != nil || !changed {
			t.Fatalf("transfer changed=%t, err %v", changed, err)
		}
		check("other/unclassified", "201", "other", "9", "55")
		checkLanguage("", 7)
		changed, err = issues.Refresh(t.Context(), provider{client: client}, readCachedIssue(t, 42))
		if err != nil || !changed {
			t.Fatalf("second transfer changed=%t, err %v", changed, err)
		}
		check("other/destination", "202", "other", "9", "77")
		var moved int
		err = database.DB.QueryRow(`SELECT count(*) FROM issues WHERE id=? AND language='Python'
            AND repo_language='Python' AND repo_stars=0 AND repo_forks=2
            AND repo_description='new project' AND COALESCE(repo_contributors,0)=0`, id).Scan(&moved)
		if err != nil || moved != 1 {
			t.Fatalf("transfer did not replace project metadata: count %d, err %v", moved, err)
		}
		if sibling := readCachedIssue(t, 43); sibling.Project.Name != "sample/new" || sibling.Project.ID != "101" {
			t.Fatalf("transferred sibling: %+v", sibling)
		}
	})
}

func TestGitHubProjectScope(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		_, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,created_at) VALUES
            (1,'example/demo','Reported','https://github.com/example/demo/issues/1',CURRENT_TIMESTAMP),
            (2,'Example/Demo','Sibling','https://github.com/Example/Demo/issues/2',CURRENT_TIMESTAMP),
            (3,'example/other','Same owner','https://github.com/example/other/issues/1',CURRENT_TIMESTAMP),
            (4,'example/demo','Other native project','https://github.com/example/demo/issues/3',CURRENT_TIMESTAMP);
            UPDATE issues SET project_id='99',namespace_id='19' WHERE github_id=4;
            INSERT INTO issues(platform,host,external_id,project_id,namespace_id,namespace,repo,title,url,created_at)
            VALUES('gitlab','gitlab.com','1','42','8','example','example/demo','Other source','https://gitlab.com/example/demo/-/issues/1',CURRENT_TIMESTAMP)`)
		if err != nil {
			t.Fatal(err)
		}
		stale := readCachedIssue(t, 1)
		client := discoveryClient(t,
			discoveryReply{target: "/repos/example/demo/issues/1", body: `{"id":1,"title":"Reported","state":"open","body":null,"html_url":"https://github.com/example/demo/issues/1"}`},
			discoveryReply{target: "/repos/example/demo", body: `{"visibility":"public","id":42,"owner":{"id":8}}`},
		)
		if changed, err := issues.Refresh(t.Context(), provider{client: client}, stale); err != nil || !changed {
			t.Fatalf("promotion changed=%t, err %v", changed, err)
		}

		check := func(unavailable bool) {
			t.Helper()
			for n, keys := range []string{"42:8", "42:8", "path:example/other:8", "99:19", "42:8"} {
				var got, state string
				var checked bool
				err := database.DB.QueryRow(`SELECT project_id||':'||namespace_id,state,last_checked_at IS NOT NULL
                    FROM issues WHERE id=?`, n+1).Scan(&got, &state, &checked)
				wantState := "open"
				if unavailable && n < 2 {
					wantState = "unavailable"
				}
				if err != nil || got != keys || state != wantState || checked != (n == 0 || wantState == "unavailable") {
					t.Fatalf("row %d: keys %q, state %q, checked %t, err %v", n+1, got, state, checked, err)
				}
			}
		}
		check(false)
		// A queued check from before the promotion must not hide the
		// newly identified project, even though its URL stayed the same.
		for n, item := range []issues.Cached{stale, readCachedIssue(t, 1)} {
			client := discoveryClient(t,
				discoveryReply{target: "/repos/example/demo/issues/1", status: 404},
				discoveryReply{target: "/repos/example/demo", status: 404},
			)
			if changed, err := issues.Refresh(t.Context(), provider{client: client}, item); err != nil || !changed {
				t.Fatalf("unavailable changed=%t, err %v", changed, err)
			}
			check(n == 1)
		}
	})
}

func enableFeedChecks(t *testing.T) {
	t.Helper()
	enabled, reset, used := feedChecks.enabled, feedChecks.reset, feedChecks.used
	t.Cleanup(func() { feedChecks.enabled, feedChecks.reset, feedChecks.used = enabled, reset, used })
	feedChecks.enabled, feedChecks.reset, feedChecks.used = true, time.Now().Add(time.Minute), 0
}

func TestRefreshStaleSkipsOtherSources(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		// No outbound request is expected, even for a lookalike URL.
		scriptActivity(t)
		enableFeedChecks(t)
		id := int64(1)
		const link = "https://github.com/example/demo/issues/1"
		batch := []models.Issue{
			{ID: 1, Platform: "gitlab", Host: "gitlab.com", Repo: "example/demo", URL: link, LookupKey: "1"},
			{ID: 2, Platform: "github", Host: "mirror.example.org", GitHubID: &id, Repo: "example/demo", URL: link, LookupKey: "1"},
			{ID: 3, Platform: "other", Host: "github.com", GitHubID: &id, Repo: "example/demo", URL: link, LookupKey: "1"},
		}
		if RefreshStale(t.Context(), batch, map[int64]bool{1: true, 2: true, 3: true}) || feedChecks.used != 0 {
			t.Fatalf("GitHub tried to validate another source, used %d checks", feedChecks.used)
		}
	})
}

func TestActivityBeforeNamespaceLookup(t *testing.T) {
	for _, via := range []string{"search", "validation"} {
		t.Run(via, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				const repo = "example/project"
				const link = "https://github.com/example/project/issues/7"
				_, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader');
      INSERT INTO issues(github_id,repo,title,url,created_at) VALUES(42,'example/project','Legacy',?,CURRENT_TIMESTAMP);
      INSERT INTO user_blocks(user_id,item_type,item_name) VALUES('reader','org','example')`, link)
				if err != nil {
					t.Fatal(err)
				}
				// Activity sometimes lacks owner metadata. A native project ID alone
				// must not suppress the next repository lookup.
				if err := storeKnownRepo("reader", repo, 101, 0, RelationshipStarred); err != nil {
					t.Fatal(err)
				}
				item := readCachedIssue(t, 42)
				if item.Project.ID != "101" || item.Project.NamespaceID != "path:example" {
					t.Fatalf("unexpected activity keys %s, %s", item.Project.ID, item.Project.NamespaceID)
				}
				metadata := discoveryReply{target: "/repos/" + repo, body: `{"id":101,"owner":{"id":8},"visibility":"public","full_name":"example/project"}`}
				if via == "search" {
					client := discoveryClient(t, discoveryReply{target: searchTarget("Go", "good first issue", 1), body: results(hit(42, "project", "New", ""))}, metadata, discoveryReply{target: "/repos/" + repo + "/contributors?anon=true&per_page=1", body: "[]"})
					if _, err := issues.Import(t.Context(), provider{client: client, language: "Go", label: "good first issue"}, 1); err != nil {
						t.Fatal(err)
					}
				} else {
					client := discoveryClient(t, discoveryReply{target: "/repos/" + repo + "/issues/7", body: `{"id":42,"title":"New","state":"open","body":null,"html_url":"https://github.com/example/project/issues/7"}`}, metadata)
					if changed, err := issues.Refresh(t.Context(), provider{client: client}, item); err != nil || !changed {
						t.Fatalf("namespace update: changed %t, err %v", changed, err)
					}
				}
				var key string
				if err := database.DB.QueryRow(`SELECT b.target_id FROM user_blocks b JOIN issues i ON b.target_id=i.namespace_id WHERE i.github_id=42`).Scan(&key); err != nil || key != "8" {
					t.Fatalf("block key %q, err %v", key, err)
				}
			})
		})
	}
}

func TestDiscoveryPromotesLegacySiblingsAfterRefreshingBatch(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		_, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,created_at) VALUES
            (1,'example/demo','First','https://github.com/example/demo/issues/7',CURRENT_TIMESTAMP),
            (2,'example/demo','Closed sibling','https://github.com/example/demo/issues/8',CURRENT_TIMESTAMP),
            (3,'example/other','Unavailable','https://github.com/example/other/issues/7',CURRENT_TIMESTAMP),
            (4,'example/other','Not in batch','https://github.com/example/other/issues/8',CURRENT_TIMESTAMP);
            UPDATE issues SET state='closed',closed_at=CURRENT_TIMESTAMP WHERE github_id=2;
            UPDATE issues SET state='unavailable' WHERE github_id=3`)
		if err != nil {
			t.Fatal(err)
		}
		text, err := json.Marshal(webTask)
		if err != nil {
			t.Fatal(err)
		}
		sibling := SearchIssue{ID: 2, Number: 8, State: "open", Title: "Updated sibling", Body: text, CreatedAt: time.Now(),
			HTMLURL: "https://github.com/example/demo/issues/8", RepositoryURL: "https://api.github.com/repos/example/demo"}
		encoded, err := json.Marshal(sibling)
		if err != nil {
			t.Fatal(err)
		}
		contributors := func(repo string) discoveryReply {
			return discoveryReply{target: "/repos/example/" + repo + "/contributors?anon=true&per_page=1", body: "[]"}
		}
		client := discoveryClient(t,
			discoveryReply{target: searchTarget("Go", "good first issue", 3), body: results(
				hit(1, "demo", "Updated first", webTask), string(encoded), hit(3, "other", "Updated other", webTask))},
			discoveryReply{target: "/repos/example/demo", body: `{"id":101,"owner":{"id":8},"visibility":"public"}`},
			contributors("demo"),
			discoveryReply{target: "/repos/example/other", body: `{"id":102,"owner":{"id":8},"visibility":"public"}`},
			contributors("other"),
		)
		if n, err := issues.Import(t.Context(), provider{client: client, language: "Go", label: "good first issue"}, 3); n != 0 || err != nil {
			t.Fatalf("inserted %d rows, error %v", n, err)
		}
		for i, want := range []struct {
			title, project string
			checked        bool
		}{
			{"Updated first", "101", true},
			{"Updated sibling", "101", true},
			{"Updated other", "102", true},
			{"Not in batch", "102", false},
		} {
			var title, project, owner, state string
			var checked, closed, inferred bool
			err := database.DB.QueryRow(`SELECT title,project_id,namespace_id,state,last_checked_at IS NOT NULL,
                closed_at IS NOT NULL,COALESCE(language='TypeScript',0) FROM issues WHERE github_id=?`, i+1).
				Scan(&title, &project, &owner, &state, &checked, &closed, &inferred)
			if err != nil || title != want.title || project != want.project || owner != "8" || state != "open" || closed || checked != want.checked || inferred != want.checked {
				t.Errorf("issue %d: title %q, project %s, owner %s, state %s, checked %t, closed %t, inferred %t, err %v",
					i+1, title, project, owner, state, checked, closed, inferred, err)
			}
		}
	})
}

func feedCard(t *testing.T, id int64) models.Issue {
	t.Helper()
	c := readCachedIssue(t, id)
	return models.Issue{ID: c.ID, GitHubID: &id, Platform: c.Platform, Host: c.Host, ExternalID: c.ExternalID,
		Repo: c.Project.Name, ProjectID: c.Project.ID, ProjectURL: c.Project.URL,
		Namespace: c.Project.Namespace, NamespaceID: c.Project.NamespaceID,
		URL: c.URL, LookupKey: c.LookupKey, State: string(c.State), Title: "Original"}
}

func TestRefreshStaleChecksPromotedSiblings(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		_, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,created_at) VALUES
            (1,'example/demo','Original','https://github.com/example/demo/issues/1',CURRENT_TIMESTAMP),
            (2,'example/demo','Original','https://github.com/example/demo/issues/2',CURRENT_TIMESTAMP),
            (3,'example/other','Original','https://github.com/example/other/issues/1',CURRENT_TIMESTAMP),
            (4,'example/demo','Original','https://github.com/example/demo/issues/3',CURRENT_TIMESTAMP);
            UPDATE issues SET project_id='24' WHERE github_id=3`)
		if err != nil {
			t.Fatal(err)
		}
		batch := []models.Issue{feedCard(t, 1), feedCard(t, 2), feedCard(t, 3), feedCard(t, 4)}
		// The first lookup promotes the project and owner of issue 2 and
		// just the owner of issue 3, after both cards have been selected.
		useAuthenticatedGitHub(t, func(r *http.Request) string {
			switch r.URL.Path {
			case "/repos/example/demo/issues/1":
				return `{"id":1,"title":"Original","state":"open","body":null,"html_url":"https://github.com/example/demo/issues/1"}`
			case "/repos/example/demo/issues/2":
				return `{"id":2,"title":"Closed","state":"closed","closed_at":"2026-01-01T00:00:00Z","body":null,"html_url":"https://github.com/example/demo/issues/2"}`
			case "/repos/example/other/issues/1":
				return `{"id":3,"title":"Closed","state":"closed","closed_at":"2026-01-01T00:00:00Z","body":null,"html_url":"https://github.com/example/other/issues/1"}`
			case "/repos/example/demo/issues/3":
				// A newer check finishes before this stale closure arrives.
				if _, err := database.DB.Exec("UPDATE issues SET title='Newer',last_checked_at=CURRENT_TIMESTAMP WHERE github_id=4"); err != nil {
					t.Fatal(err)
				}
				return `{"id":4,"title":"Stale","state":"closed","closed_at":"2026-01-01T00:00:00Z","body":null,"html_url":"https://github.com/example/demo/issues/3"}`
			case "/repos/example/demo":
				return `{"visibility":"public","id":23,"owner":{"id":8}}`
			case "/repos/example/other":
				return `{"visibility":"public","id":24,"owner":{"id":8}}`
			default:
				t.Fatalf("unexpected lookup %s", r.URL.Path)
				return ""
			}
		})
		enableFeedChecks(t)
		if !RefreshStale(t.Context(), batch, map[int64]bool{1: true, 2: true, 3: true, 4: true}) {
			t.Fatal("feed was not reselected")
		}
		var checked, closed, kept int
		err = database.DB.QueryRow(`SELECT count(last_checked_at),count(*) FILTER (WHERE state='closed' AND github_id IN (2,3)),
            count(*) FILTER (WHERE github_id=4 AND state='open' AND title='Newer')
            FROM issues WHERE namespace_id='8'`).Scan(&checked, &closed, &kept)
		if err != nil || checked != 4 || closed != 2 || kept != 1 {
			t.Fatalf("checked %d, closed %d, preserved %d newer checks: %v", checked, closed, kept, err)
		}
	})
}

func TestRefreshCardOnlyRetriesMatchingPromotions(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		_, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,created_at)
            VALUES(1,'example/demo','Original','https://github.com/example/demo/issues/1',CURRENT_TIMESTAMP)`)
		if err != nil {
			t.Fatal(err)
		}
		old := feedCard(t, 1)
		noRequests := provider{client: discoveryClient(t)}
		for _, ids := range [][2]string{{"0", "8"}, {"-1", "8"}, {"023", "8"}, {"23", "owner"}, {"23", "path:other"}} {
			if _, err := database.DB.Exec("UPDATE issues SET project_id=?,namespace_id=?", ids[0], ids[1]); err != nil {
				t.Fatal(err)
			}
			if changed, err := issues.RefreshCard(t.Context(), noRequests, &old); !changed || err != nil {
				t.Errorf("invalid promotion %v: reselect %t, err %v", ids, changed, err)
			}
		}
		if _, err := database.DB.Exec("UPDATE issues SET project_id='23',namespace_id='8'"); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name   string
			change func(*models.Issue)
		}{
			{"local ID", func(c *models.Issue) { c.ID = 2 }},
			{"external ID", func(c *models.Issue) { c.ExternalID = "2" }},
			{"different project", func(c *models.Issue) { c.ProjectID = "77" }},
			{"different owner", func(c *models.Issue) { c.NamespaceID = "55" }},
			{"different path", func(c *models.Issue) { c.ProjectID = "path:example/other" }},
			{"moved", func(c *models.Issue) { c.URL = "https://github.com/example/other/issues/1" }},
			{"lookup key", func(c *models.Issue) { c.LookupKey = "2" }},
			{"repository", func(c *models.Issue) { c.Repo = "example/other" }},
			{"project URL", func(c *models.Issue) { c.ProjectURL = "https://github.com/example/other" }},
			{"namespace", func(c *models.Issue) { c.Namespace = "other" }},
		} {
			card := old
			tc.change(&card)
			if changed, err := issues.RefreshCard(t.Context(), noRequests, &card); !changed || err != nil {
				t.Errorf("%s: reselect %t, err %v", tc.name, changed, err)
			}
		}
		// Filters must see the new IDs even when the check fails.
		enableFeedChecks(t)
		scriptActivity(t, discoveryReply{target: "/repos/example/demo/issues/1", status: http.StatusServiceUnavailable})
		if !RefreshStale(t.Context(), []models.Issue{old}, map[int64]bool{old.ID: true}) {
			t.Fatal("transient error hid a promotion")
		}
		// A promoted card needs reselecting even when the upstream content is unchanged.
		client := discoveryClient(t, discoveryReply{target: "/repos/example/demo/issues/1",
			body: `{"id":1,"title":"Original","body":null,"state":"open","html_url":"https://github.com/example/demo/issues/1"}`})
		if changed, err := issues.RefreshCard(t.Context(), provider{client: client}, &old); !changed || err != nil {
			t.Fatalf("reselect %t, err %v", changed, err)
		}
		var checked bool
		if err := database.DB.QueryRow("SELECT last_checked_at IS NOT NULL FROM issues").Scan(&checked); err != nil || !checked {
			t.Fatalf("promoted card checked %t, err %v", checked, err)
		}
	})
}
