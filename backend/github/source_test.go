package github

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"gitafix/database"
	"gitafix/sources"
)

func useAuthenticatedGitHub(t *testing.T, reply func(*http.Request) string) {
	t.Helper()
	old := githubClient
	t.Cleanup(func() { SetClient(old) })
	SetClient(testClient(t, "example-credential", func(r *http.Request) (*http.Response, error) {
		auth := "Bearer example-credential"
		if strings.Contains(r.URL.Query().Get("q"), "type:pr") {
			auth = ""
		}
		if r.Header.Get("Authorization") != auth || r.URL.Host != "api.github.com" {
			t.Fatal("unexpected GitHub destination or credentials")
		}
		h := http.Header{}
		if auth == "" {
			h.Set("X-RateLimit-Limit", "10")
			h.Set("X-RateLimit-Remaining", "0")
		}
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(reply(r)))}, nil
	}))
}

func TestAuthenticatedIssueVisibility(t *testing.T) {
	for _, tc := range []struct {
		name, metadata, title, state string
		inconclusive                 bool
	}{
		{"private", `{"visibility":"private"}`, "original", "unavailable", false},
		{"internal", `{"visibility":"internal"}`, "original", "unavailable", false},
		{"contradictory", `{"visibility":"public","private":true}`, "original", "unavailable", false},
		{"missing visibility", `{"id":42,"owner":{"id":8}}`, "original", "open", true},
		{"wrong project", `{"visibility":"public","id":42,"owner":{"id":8},"full_name":"other/demo"}`, "original", "open", true},
		{"public", `{"visibility":"public","id":42,"owner":{"id":8},"full_name":"example/demo"}`, "updated", "open", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				const link = "https://github.com/example/demo/issues/7"
				if _, err := database.DB.Exec(`INSERT INTO issues
					(github_id,external_id,project_id,namespace_id,lookup_key,repo,title,url,created_at)
					VALUES (1,'1','42','8','7','example/demo','original',?,CURRENT_TIMESTAMP)`, link); err != nil {
					t.Fatal(err)
				}
				useAuthenticatedGitHub(t, func(r *http.Request) string {
					switch r.URL.Path {
					case "/repos/example/demo/issues/7":
						return `{"id":1,"title":"updated","state":"open","html_url":"https://github.com/example/demo/issues/7"}`
					case "/repos/example/demo":
						return tc.metadata
					case "/repos/example/demo/contributors":
						return "[]"
					default:
						t.Fatalf("unexpected request %s", r.URL.Path)
						return ""
					}
				})
				check := func(stage, title, state string, checked bool) {
					t.Helper()
					var gotTitle, gotState string
					var gotChecked bool
					err := database.DB.QueryRow(`SELECT title,state,last_checked_at IS NOT NULL FROM issues WHERE github_id=1`).Scan(&gotTitle, &gotState, &gotChecked)
					if err != nil || gotTitle != title || gotState != state || gotChecked != checked {
						t.Fatalf("%s: got %q, %q, checked %v, error %v", stage, gotTitle, gotState, gotChecked, err)
					}
				}
				// A search hit must not bypass the visibility check on an existing row.
				storeSearchResults(t.Context(), githubClient, []SearchIssue{
					{ID: 1, Number: 7, Title: "updated", HTMLURL: link, RepositoryURL: "https://api.github.com/repos/example/demo"},
				}, "Go")
				check("search", tc.title, "open", tc.title == "updated")
				if _, err := database.DB.Exec(`UPDATE issues SET title='original',last_checked_at=NULL`); err != nil {
					t.Fatal(err)
				}
				if err := RecheckURL(link); (err != nil) != tc.inconclusive {
					t.Fatalf("recheck: %v", err)
				}
				check("recheck", tc.title, tc.state, !tc.inconclusive)
			})
		})
	}
}

func TestAuthenticatedProfileAndActivity(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		if _, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader'); INSERT INTO user_preferences(user_id) VALUES('reader')`); err != nil {
			t.Fatal(err)
		}
		useAuthenticatedGitHub(t, func(r *http.Request) string {
			switch r.URL.Path {
			case "/users/demo":
				return `{"login":"demo","avatar_url":"https://example.org/tracker"}`
			case "/users/demo/starred", "/users/demo/repos":
				return `[
				{"visibility":"public","full_name":"org/project"},
				{"visibility":"public","private":true,"full_name":"org/secret"},
				{"visibility":"internal","full_name":"org/internal"},{"full_name":"org/unknown"}]`
			case "/users/demo/events/public":
				return `[{"type":"PullRequestEvent","public":true},{"type":"PullRequestEvent","public":false},{"type":"PullRequestEvent"}]`
			case "/search/issues":
				return `{"items":[{"repository_url":"https://api.github.com/repos/org/project"},{"repository_url":"https://example.org/repos/org/wrong"}]}`
			default:
				t.Fatalf("unexpected request %s", r.URL.Path)
				return ""
			}
		})
		profile, err := FetchUserProfile(t.Context(), "demo")
		if err != nil || profile.ReposAnalyzed != 1 || profile.PRsFound != 1 || profile.AvatarURL != "" {
			t.Fatalf("profile included unexpected data: %+v, err %v", profile, err)
		}
		if err := FetchUserActivity("reader", "demo"); err != nil {
			t.Fatal(err)
		}
		if lastSearchRateLimit.Load() != nil {
			t.Fatal("anonymous activity replaced authenticated quota")
		}
		repos, err := GetUserKnownRepos("reader")
		if err != nil || len(repos) != 1 || repos[0] != "org/project" {
			t.Fatalf("unexpected known repos %v, err %v", repos, err)
		}
	})
}

func TestDisabledGitHub(t *testing.T) {
	old := githubClient
	t.Cleanup(func() { SetClient(old) })
	SetClient(nil)
	_, profileErr := FetchUserProfile(t.Context(), "demo")
	for _, err := range []error{
		profileErr, FetchIssuesForLanguages([]string{"Go"}), FetchUserActivity("reader", "demo"),
		FetchIssuesFromKnownRepos("reader"), RecheckURL("https://github.com/example/demo/issues/1"),
	} {
		if err != sources.ErrDisabled {
			t.Fatalf("disabled source: %v", err)
		}
	}
}

func TestContributorPagination(t *testing.T) {
	for _, tc := range []struct {
		link string
		want *int
	}{
		{"https://api.github.com/repos/example/demo/contributors?per_page=1&page=72", new(72)},
		{"https://example.org/repos/example/demo/contributors?per_page=1&page=72", nil},
		{"https://api.github.com/repos/example/demo/contributors?per_page=1&page=72&token=example", nil},
		{"https://api.github.com/repos/example/../demo/contributors?per_page=1&page=72", nil},
	} {
		header := http.Header{}
		header.Set("Link", `<`+tc.link+`>; rel="last"`)
		client := discoveryClient(t, discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", header: header, body: "[{}]"})
		got := fetchContributorCount(t.Context(), client, "example/demo")
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("unexpected contributor count for pagination link %q", tc.link)
		}
	}
}
