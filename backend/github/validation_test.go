package github

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/workers"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRevalidate(t *testing.T) {
	for _, test := range []struct {
		name                 string
		status, repoStatus   int
		body, state, sibling string
		fail                 bool
	}{
		{"blocked repo", 403, 403, `{"message":"Repository access blocked"}`, "unavailable", "unavailable", false},
		{"missing credentials", 401, 0, "", "open", "open", true},
		{"empty 403", 403, 0, "", "open", "open", true},
		{"permission denied", 403, 0, `{"message":"Resource not accessible by personal access token"}`, "open", "open", true},
		{"secondary limit", 403, 0, `{"message":"You have exceeded a secondary rate limit"}`, "open", "open", true},
		{"removed repo", 404, 404, "", "unavailable", "unavailable", false},
		{"removed issue", 410, 200, "", "unavailable", "open", false},
		{"temporary failure", 502, 0, "", "open", "open", true},
		{"quota", 429, 0, "", "open", "open", true},
		{"repo check inconclusive", 404, 503, "", "open", "open", true},
		{"invalid state", 200, 0, `{"id":1,"title":"test","state":"unknown","body":null,"html_url":"https://github.com/example/demo/issues/12"}`, "open", "open", true},
		{"missing close time", 200, 0, `{"id":1,"title":"test","state":"closed","body":null,"html_url":"https://github.com/example/demo/issues/12"}`, "open", "open", true},
		{"truncated", 200, 0, `{"id":1,"title":"test","state":"open","body":null,"html_url":"https://github.com/example/demo/issues/12"}{`, "open", "open", true},
		{"incomplete", 200, 0, "{}", "open", "open", true},
		{"closed", 200, 200, `{"id":1,"title":"test","state":"closed","body":null,"html_url":"https://github.com/example/demo/issues/12","closed_at":"2026-01-01T00:00:00Z"}`, "closed", "open", false},
		{"reused path", 200, 0, `{"id":123,"title":"Another issue","state":"open","body":null,"html_url":"https://github.com/example/demo/issues/12"}`, "unavailable", "open", false},
		{"redirect", 301, 0, `{"id":1,"title":"test","state":"open","body":null,"html_url":"https://github.com/example/moved/issues/65"}`, "open", "open", false},
	} {
		t.Run(test.name, func(t *testing.T) {

			if err := database.Initialize(filepath.Join(t.TempDir(), "issues.db")); err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			if err := database.RunMigrations(); err != nil {
				t.Fatal(err)
			}
			url := "https://github.com/example/demo/issues/12"
			_, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader');
   INSERT INTO issues(github_id,repo,title,url,created_at) VALUES
    (1,'example/demo','test',?,CURRENT_TIMESTAMP),
    (2,'example/demo','test','other',CURRENT_TIMESTAMP),
    (3,'example/unrelated','test','other',CURRENT_TIMESTAMP);
   INSERT INTO saved_issues(user_id,issue_id) VALUES('reader',1);
   INSERT INTO swipe_history(user_id,issue_id,direction) VALUES('reader',2,'left')`, url)
			if err != nil {
				t.Fatal(err)
			}
			client := testClient(t, "", func(r *http.Request) (*http.Response, error) {
				status, body := test.status, test.body
				header := http.Header{}
				switch r.URL.Path {
				case "/repos/example/demo/issues/12":
					if status == 301 {
						header.Set("Location", "https://api.github.com/repos/example/moved/issues/65")
					}
				case "/repos/example/moved/issues/65":
					status = 200
				case "/repos/example/moved":
					status, body = 200, `{"visibility":"public","id":10,"owner":{"id":8}}`
				case "/repos/example/demo":
					status = test.repoStatus
					if status == 200 {
						body = `{"visibility":"public","id":9,"owner":{"id":8}}`
					}
				default:
					return nil, fmt.Errorf("unexpected request")
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: header}, nil
			})
			changed, err := issues.Refresh(context.Background(), provider{client: client}, readCachedIssue(t, 1))
			if (err != nil) != test.fail || changed == test.fail {
				t.Fatalf("changed %t, err %v", changed, err)
			}
			if test.name == "empty 403" && err != issues.ErrIncomplete {
				t.Errorf("expected incomplete response, got %v", err)
			}
			if want := test.name == "quota" || test.name == "secondary limit"; want != client.Paused() {
				t.Fatal("unexpected source rate-limit state")
			}
			if err := workers.Cleanup(t.Context(), provider{}.Source()); err != nil {
				t.Fatal(err)
			}
			var state, sibling, other, repo, link string
			var saves, swipes, checked int
			err = database.DB.QueryRow(`SELECT state,repo,url,last_checked_at IS NOT NULL,
   (SELECT state FROM issues WHERE id=2),(SELECT state FROM issues WHERE id=3),
   (SELECT count(*) FROM saved_issues),(SELECT count(*) FROM swipe_history)
   FROM issues WHERE id=1`).Scan(&state, &repo, &link, &checked, &sibling, &other, &saves, &swipes)
			if err != nil || state != test.state || sibling != test.sibling || other != "open" || saves != 1 || swipes != 1 || (checked == 0) != test.fail {
				t.Fatalf("state %s, sibling %s, other %s, saves %d, swipes %d, checked %d, err %v", state, sibling, other, saves, swipes, checked, err)
			}
			if test.status == 301 && (repo != "example/moved" || link != "https://github.com/example/moved/issues/65") {
				t.Fatalf("got %s %s", repo, link)
			}
		})
	}
}

func TestRecheckMissingIssueAfterRepositoryRename(t *testing.T) {
	for _, tc := range []struct {
		name, metadata string
		incomplete     bool
	}{
		{"public", `{"id":42,"full_name":"example/new","visibility":"public"}`, false},
		{"missing visibility", `{"id":42,"full_name":"example/new"}`, true},
		{"missing identity", `{"full_name":"example/new","visibility":"public"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				const link = "https://github.com/example/old/issues/7"
				if _, err := database.DB.Exec(`INSERT INTO issues
					(github_id,external_id,project_id,lookup_key,repo,title,url,created_at) VALUES
					(1,'1','42','7','example/old','Deleted',?,CURRENT_TIMESTAMP),
					(2,'2','42','8','example/old','Sibling','https://github.com/example/old/issues/8',CURRENT_TIMESTAMP)`, link); err != nil {
					t.Fatal(err)
				}
				scriptActivity(t,
					discoveryReply{target: "/repos/example/old/issues/7", status: 301, header: http.Header{"Location": {"/repos/example/new/issues/7"}}},
					discoveryReply{target: "/repos/example/new/issues/7", status: 410},
					discoveryReply{target: "/repos/example/old", status: 301, header: http.Header{"Location": {"/repos/example/new"}}},
					discoveryReply{target: "/repos/example/new", body: tc.metadata},
				)
				if err := RecheckURL(link); (err != nil) != tc.incomplete {
					t.Fatalf("recheck: %v", err)
				}
				for id := 1; id <= 2; id++ {
					var state string
					var checked bool
					err := database.DB.QueryRow(`SELECT state,last_checked_at IS NOT NULL FROM issues WHERE github_id=?`, id).Scan(&state, &checked)
					want := "open"
					if id == 1 && !tc.incomplete {
						want = "unavailable"
					}
					if err != nil || state != want || checked != (want == "unavailable") {
						t.Fatalf("issue %d: state %s, checked %t, err %v", id, state, checked, err)
					}
				}
			})
		})
	}
}
