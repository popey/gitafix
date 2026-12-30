package github

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/models"
)

const webTask = "Change `frontend/pages/account.tsx` to match `frontend/pages/home.tsx`.\n\n```tsx\nconst busy = loading\n```"

func TestStoreIssueLanguage(t *testing.T) {
	if err := database.Initialize(filepath.Join(t.TempDir(), "issues.db")); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	var task string
	client := testClient(t, "", func(r *http.Request) (*http.Response, error) {
		body := `{"visibility":"public","id":101,"owner":{"id":8},"language":"Python","stargazers_count":20}`
		switch r.URL.Path {
		case "/search/issues":
			body = results(hit(1, "mixed", "Simplify loading state", task))
		case "/repos/example/mixed":
		case "/repos/example/mixed/contributors":
			body = "[]"
		default:
			return nil, fmt.Errorf("unexpected path %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, test := range []struct{ body, want string }{
		{webTask, "TypeScript"},
		{"Please improve the docs", "Python"},
		{webTask, "TypeScript"},
	} {
		task = test.body
		if _, err := issues.Import(t.Context(), provider{client: client, language: "Go", label: "good first issue"}, 1); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := database.DB.QueryRow("SELECT language FROM issues WHERE github_id=1").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != test.want {
			t.Errorf("got %q, want %q for %q", got, test.want, test.body)
		}
	}
}

// A cached card can have the right text but the wrong language. The handler
// must rerun its filters before returning it to a Python-only user.
func TestRevalidateLanguage(t *testing.T) {
	if err := database.Initialize(filepath.Join(t.TempDir(), "issues.db")); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	card := models.Issue{ID: 1, Platform: "github", Host: "github.com", ExternalID: "1", ProjectID: "101", NamespaceID: "8",
		URL: "https://github.com/example/mixed/issues/1", Title: "Update page", Description: webTask, Language: "Python"}
	_, err := database.DB.Exec(`INSERT INTO issues(github_id,external_id,project_id,namespace_id,namespace,project_url,lookup_key,repo,url,title,description,language,created_at)
        VALUES(1,'1','101','8','example','https://github.com/example/mixed','1','example/mixed','https://github.com/example/mixed/issues/1',?,?,?,CURRENT_TIMESTAMP)`, card.Title, card.Description, card.Language)
	if err != nil {
		t.Fatal(err)
	}
	body := webTask
	client := testClient(t, "", func(r *http.Request) (*http.Response, error) {
		reply := fmt.Sprintf(`{"id":1,"html_url":%q,"state":"open","title":"Update page","body":%q}`, card.URL, body)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	for _, test := range []struct {
		body, want string
		changed    bool
	}{
		{webTask, "TypeScript", true},
		{webTask, "TypeScript", false},
		{"Please update the documentation", "Python", true},
	} {
		body = test.body
		changed, err := issues.RefreshCard(t.Context(), provider{client: client}, &card)
		if err != nil || changed != test.changed {
			t.Fatalf("changed = %t, err = %v", changed, err)
		}
		err = database.DB.QueryRow("SELECT language,description FROM issues WHERE id=1").Scan(&card.Language, &card.Description)
		if err != nil || card.Language != test.want || card.Description != body {
			t.Fatalf("language = %q, description = %q, err = %v", card.Language, card.Description, err)
		}
	}
}

func TestMissingProjectLanguage(t *testing.T) {
	for _, language := range []string{"", "  "} {
		var item issues.Issue
		RepoInfo{Language: language}.details(&item)
		if item.ProjectLanguage != nil {
			t.Errorf("unexpected project language %q", *item.ProjectLanguage)
		}
	}
}

func TestLegacyDiscoveryPreservesKnownLanguage(t *testing.T) {
	for _, tc := range []struct {
		name, metadata string
		ordinary       bool
	}{
		{"known repo null", `"language":null,`, false},
		{"known repo empty", `"language":"",`, false},
		{"known repo missing", "", false},
		{"search hint cannot replace a stored language", `"language":null,`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				_, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,language,created_at)
                    VALUES(42,'example/demo','Legacy','https://github.com/example/demo/issues/7','Go',CURRENT_TIMESTAMP)`)
				if err != nil {
					t.Fatal(err)
				}
				p := provider{repo: "example/demo"}
				query := knownSearchTarget("good-first-issue", 1)
				if tc.ordinary {
					p = provider{language: "Python", label: "good first issue"}
					query = searchTarget(p.language, p.label, 1)
				}
				p.client = discoveryClient(t,
					discoveryReply{target: query, body: results(hit(42, "demo", "Updated", ""))},
					discoveryReply{target: "/repos/example/demo", body: `{` + tc.metadata + `"id":23,"owner":{"id":8},"visibility":"public"}`},
					discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", body: "[]"})
				if n, err := issues.Import(t.Context(), p, 1); err != nil || n != 0 {
					t.Fatalf("inserted %d, err %v", n, err)
				}
				var task, repo string
				err = database.DB.QueryRow(`SELECT language,repo_language FROM issues
                    WHERE github_id=42 AND project_id='23' AND namespace_id='8' AND title='Updated'`).Scan(&task, &repo)
				if err != nil || task != "Go" || repo != "Go" {
					t.Fatalf("task %q, project %q, err %v", task, repo, err)
				}
			})
		})
	}
}

func TestTransferWithoutProjectLanguage(t *testing.T) {
	for _, tc := range []struct{ name, body, repo, hint, want string }{
		{"retain issue language", "", "Go", "", "Python"},
		{"new task takes precedence", webTask, "Go", "", "TypeScript"},
		{"discard old seed hint", "", "", "Python", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				_, err := database.DB.Exec(`INSERT INTO issues(github_id,project_id,repo,title,url,language,repo_language,language_hint,
                    repo_contributors,repo_stars,repo_forks,repo_description,created_at)
                    VALUES(42,'101','example/old','Original','https://github.com/example/old/issues/7',
                    'Python',?,NULLIF(?,''),250,10,12,'Old project',CURRENT_TIMESTAMP)`, tc.repo, tc.hint)
				if err != nil {
					t.Fatal(err)
				}
				client := discoveryClient(t,
					discoveryReply{target: "/repos/example/old/issues/7", body: hit(42, "new", "Transferred", tc.body)},
					discoveryReply{target: "/repos/example/new", body: `{"visibility":"public","id":202,"owner":{"id":8},"language":null}`},
					discoveryReply{target: "/repos/example/new/issues/7", body: hit(42, "new", "Edited", "")})
				for _, stage := range []string{"transfer", "next check"} {
					if _, err := issues.Refresh(t.Context(), provider{client: client}, readCachedIssue(t, 42)); err != nil {
						t.Fatal(err)
					}
					var language, repo string
					var cleared bool
					err := database.DB.QueryRow(`SELECT language,COALESCE(repo_language,''),
                        COALESCE(language_hint,'')='' AND repo_contributors IS NULL AND repo_stars IS NULL AND repo_forks IS NULL AND repo_description IS NULL
                        FROM issues WHERE github_id=42 AND project_id='202' AND repo='example/new'`).Scan(&language, &repo, &cleared)
					if err != nil || language != tc.want || repo != "" || !cleared {
						t.Errorf("%s: language %q, project language %q, cleared %t, err %v", stage, language, repo, cleared, err)
					}
				}
			})
		})
	}
}
