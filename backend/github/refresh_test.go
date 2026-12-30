package github

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/models"
)

func TestRefreshPromotedSiblings(t *testing.T) {
	for _, via := range []string{"worker", "feed"} {
		t.Run(via, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				_, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,created_at,fetched_at) VALUES
					(1,'example/demo','First','https://github.com/example/demo/issues/1',CURRENT_TIMESTAMP,datetime('now','-4 days')),
					(2,'example/demo','Second','https://github.com/example/demo/issues/2',CURRENT_TIMESTAMP,datetime('now','-3 days')),
					(3,'example/demo','Third','https://github.com/example/demo/issues/3',CURRENT_TIMESTAMP,datetime('now','-2 days'))`)
				if err != nil {
					t.Fatal(err)
				}
				old := githubClient
				defer SetClient(old)
				token, wantCalls := "", 5
				if via == "feed" {
					// Authenticated checks also verify the second issue's visibility.
					token, wantCalls = "example", 6
				}
				calls := 0
				SetClient(testClient(t, token, func(r *http.Request) (*http.Response, error) {
					calls++
					if (r.Header.Get("Authorization") != "") != (token != "") {
						t.Fatal("unexpected authorization on validation request")
					}
					status, body := 200, ""
					switch r.URL.Path {
					case "/repos/example/demo/issues/1":
						body = `{"id":1,"title":"First","state":"open","body":null,"html_url":"https://github.com/example/demo/issues/1"}`
					case "/repos/example/demo/issues/2":
						body = `{"id":2,"title":"Second","state":"closed","closed_at":"2026-01-01T00:00:00Z","body":null,"html_url":"https://github.com/example/demo/issues/2"}`
					case "/repos/example/demo/issues/3":
						status = 410
					case "/repos/example/demo":
						body = `{"id":101,"owner":{"id":8},"visibility":"public"}`
					default:
						t.Fatalf("unexpected request %s", r.URL.Path)
					}
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
				}))
				if via == "worker" {
					validateIssues()
				} else {
					enabled, reset, used := feedChecks.enabled, feedChecks.reset, feedChecks.used
					defer func() { feedChecks.enabled, feedChecks.reset, feedChecks.used = enabled, reset, used }()
					feedChecks.enabled, feedChecks.reset, feedChecks.used = true, time.Now().Add(time.Minute), 0
					var cards []models.Issue
					for id := int64(1); id <= 3; id++ {
						i := readCachedIssue(t, id)
						cards = append(cards, models.Issue{ID: i.id, Platform: "github", Host: "github.com",
							GitHubID: &i.githubID, Repo: i.repo, URL: i.url, LookupKey: i.lookupKey, ProjectID: i.projectID, NamespaceID: "path:example"})
					}
					if !RefreshStale(t.Context(), cards, map[int64]bool{1: true, 2: true, 3: true}) || feedChecks.used != 3 {
						t.Fatalf("expected three checks and a feed reload, got %d checks", feedChecks.used)
					}
				}
				for n, want := range []string{"open", "closed", "unavailable"} {
					var state, project string
					var checked bool
					err := database.DB.QueryRow("SELECT state,project_id,last_checked_at IS NOT NULL FROM issues WHERE github_id=?", n+1).
						Scan(&state, &project, &checked)
					if err != nil || state != want || project != "101" || !checked {
						t.Errorf("row %d: state %q, project %q, checked %t, err %v", n+1, state, project, checked, err)
					}
				}
				if calls != wantCalls {
					t.Errorf("got %d validation requests, want %d", calls, wantCalls)
				}
			})
		})
	}
}

func TestDiscoveryKeepsKnownMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, project, body, fallback, reply string
		status, count                        int
		language, repoLanguage               string
	}{
		{"failed lookup", "path:example/demo", "", "", "", 502, 250, "Go", "Go"},
		{"low quota", "path:example/demo", "", "", "", 0, 250, "Go", "Go"},
		{"invalid count", "path:example/demo", webTask, "", "null", 200, 250, "TypeScript", "Go"},
		{"language hint", "path:example/demo", "", "Python", "[{}]", 200, 1, "Go", "Go"},
		{"confirmed zero", "path:example/demo", "", "", "[]", 200, 0, "Go", "Go"},
		{"legacy rename", "path:example/old", "", "", "", 502, 250, "Go", "Go"},
		{"rename", "101", "", "", "", 502, 250, "Go", "Go"},
		{"transfer", "404", "", "", "", 502, -1, "Go", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				old := "example/demo"
				if tc.project != "path:example/demo" {
					old = "example/old"
				}
				_, err := database.DB.Exec(`INSERT INTO issues(github_id,project_id,repo,title,url,created_at,repo_contributors,language,repo_language)
					VALUES(1,?,?,'Old',?,CURRENT_TIMESTAMP,250,'Go','Go')`, tc.project, old, "https://github.com/"+old+"/issues/1")
				if err != nil {
					t.Fatal(err)
				}
				script := []discoveryReply{{target: "/repos/example/demo", body: `{"visibility":"public","id":101,"owner":{"id":8},"language":null}`}}
				if tc.fallback != "" {
					script[0].body = strings.Replace(script[0].body, "null", `"   "`, 1)
				}
				if tc.status == 0 {
					h := http.Header{}
					h.Set("X-RateLimit-Limit", "60")
					h.Set("X-RateLimit-Remaining", "0")
					h.Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
					script[0].header = h
				} else {
					script = append(script, discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", status: tc.status, body: tc.reply})
				}
				hit := SearchIssue{ID: 1, Title: "New", Body: tc.body, HTMLURL: "https://github.com/example/demo/issues/1", RepositoryURL: "https://api.github.com/repos/example/demo"}
				storeSearchResults(t.Context(), discoveryClient(t, script...), []SearchIssue{hit}, tc.fallback)
				var count int
				var language, repoLanguage string
				err = database.DB.QueryRow(`SELECT COALESCE(repo_contributors,-1),language,repo_language FROM issues
					WHERE github_id=1 AND project_id='101' AND title='New' AND last_checked_at IS NOT NULL`).Scan(&count, &language, &repoLanguage)
				if err != nil || count != tc.count || language != tc.language || repoLanguage != tc.repoLanguage {
					t.Fatalf("contributors %d, language %q, repo language %q, err %v", count, language, repoLanguage, err)
				}
			})
		})
	}
}

func TestLookupKeepsKnownMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, project, body    string
		count                  int
		language, repoLanguage string
	}{
		{"legacy rename", "path:example/old", "", 250, "Python", "Python"},
		{"transfer", "404", "", -1, "Python", ""},
		{"transfer with task language", "404", webTask, -1, "TypeScript", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				_, err := database.DB.Exec(`INSERT INTO issues(github_id,project_id,repo,title,url,created_at,repo_contributors,language,repo_language)
					VALUES(1,?,'example/old','Old','https://github.com/example/old/issues/1',CURRENT_TIMESTAMP,250,'Python','Python')`, tc.project)
				if err != nil {
					t.Fatal(err)
				}
				const link = "https://github.com/example/demo/issues/1"
				body := fmt.Sprintf(`{"id":1,"title":"Updated","state":"open","body":%q,"html_url":%q}`, tc.body, link)
				metadata := `{"id":101,"owner":{"id":8},"visibility":"public","language":null}`
				if tc.body != "" {
					metadata = strings.Replace(metadata, "null", `"  "`, 1)
				}
				client := discoveryClient(t,
					discoveryReply{target: "/repos/example/old/issues/1", body: body},
					discoveryReply{target: "/repos/example/demo", body: metadata},
					discoveryReply{target: "/repos/example/demo/issues/1", body: body},
				)
				// A subsequent refresh at the new location must keep the fallback too.
				for range 2 {
					if _, err := revalidate(t.Context(), client, readCachedIssue(t, 1)); err != nil {
						t.Fatal(err)
					}
					var count int
					var language, repoLanguage string
					err = database.DB.QueryRow(`SELECT COALESCE(repo_contributors,-1),language,repo_language FROM issues
						WHERE github_id=1 AND project_id='101' AND url=?`, link).Scan(&count, &language, &repoLanguage)
					if err != nil || count != tc.count || language != tc.language || repoLanguage != tc.repoLanguage {
						t.Fatalf("contributors %d, language %q, repo language %q, err %v", count, language, repoLanguage, err)
					}
				}
			})
		})
	}
}

func TestRefreshStaleRejectsReplacedIdentities(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		scriptActivity(t)
		enabled, reset, used := feedChecks.enabled, feedChecks.reset, feedChecks.used
		defer func() { feedChecks.enabled, feedChecks.reset, feedChecks.used = enabled, reset, used }()
		feedChecks.enabled, feedChecks.reset, feedChecks.used = true, time.Now().Add(time.Minute), 0
		const link = "https://github.com/example/demo/issues/1"
		if _, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,created_at)
			VALUES(1,'example/demo','First',?,CURRENT_TIMESTAMP)`, link); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ before, after, owner string }{
			{"path:example/demo", "path:example/other", "path:example"},
			{"path:example/other", "101", "path:example"},
			{"102", "101", "path:example"},
			{"path:example/demo", "101", "path:another"},
		} {
			if _, err := database.DB.Exec(`UPDATE issues SET project_id=?, namespace_id=? WHERE id=1`, tc.after, tc.owner); err != nil {
				t.Fatal(err)
			}
			card := models.Issue{ID: 1, Platform: "github", Host: "github.com", GitHubID: new(int64(1)), Repo: "example/demo", URL: link,
				LookupKey: "1", ProjectID: tc.before, NamespaceID: "path:example"}
			if !RefreshStale(t.Context(), []models.Issue{card}, map[int64]bool{1: true}) || feedChecks.used != 0 {
				t.Fatalf("expected reload without requests for %v", tc)
			}
		}
	})
}

func TestContributorResponse(t *testing.T) {
	const last = `<https://api.github.com/repositories/42/contributors?per_page=1&page=72>; rel="last"`
	for _, tc := range []struct {
		link, body string
		want       *int
	}{
		{last, "[{}]", new(72)},
		{last, "[]", nil},
		{strings.Replace(last, "api.github.com", "example.org", 1), "[{}]", nil},
		{strings.Replace(last, "per_page=1", "per_page=50", 1), "[{}]", nil},
		{strings.Replace(last, "last", "next", 1), "[{}]", nil},
		{"", "[{}]{", nil},
		{"", "[null]", nil},
	} {
		h := http.Header{}
		h.Set("Link", tc.link)
		client := discoveryClient(t, discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", header: h, body: tc.body})
		got := fetchContributorCount(t.Context(), client, "example/demo")
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("unexpected contributor count for link %q, body %q", tc.link, tc.body)
		}
	}
}
