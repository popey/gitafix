package github

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/sources"
	"gitafix/workers"
)

func TestQuotaReserve(t *testing.T) {
	l := &RateLimitInfo{Limit: 100, Remaining: 9, Reset: time.Now().Add(time.Hour)}
	if !lowBudget(l) {
		t.Fatal("missing reserve")
	}
	l.Reset = time.Now().Add(-time.Minute)
	if lowBudget(l) || lowBudget(nil) {
		t.Fatal("stale quota blocked work")
	}
}

func TestValidationUsesCurrentIssueInQueue(t *testing.T) {
	const first = "/repos/example/demo/issues/1"
	const second = "/repos/example/demo/issues/2"
	const project = "/repos/example/demo"
	for _, tc := range []struct {
		name                    string
		replies                 []discoveryReply
		firstState, secondState string
		checked, successes      int
	}{
		{"first lookup resolves legacy IDs", []discoveryReply{
			{target: first, body: `{"id":1,"title":"Open","body":null,"state":"open","html_url":"https://github.com/example/demo/issues/1"}`},
			{target: project, body: `{"visibility":"public","id":23,"owner":{"id":8}}`},
			{target: second, body: `{"id":2,"title":"Closed","body":null,"state":"closed","closed_at":"2026-01-01T00:00:00Z","html_url":"https://github.com/example/demo/issues/2"}`},
		}, "open", "closed", 2, 1},
		{"missing sibling after promotion", []discoveryReply{
			{target: first, body: `{"id":1,"title":"Open","body":null,"state":"open","html_url":"https://github.com/example/demo/issues/1"}`},
			{target: project, body: `{"visibility":"public","id":23,"owner":{"id":8}}`},
			{target: second, status: 410},
			{target: project, body: `{"visibility":"public","id":23,"owner":{"id":8}}`},
		}, "open", "unavailable", 2, 1},
		{"project unavailable", []discoveryReply{
			{target: first, status: 404}, {target: project, status: 404},
		}, "unavailable", "unavailable", 2, 1},
		{"empty 403 leaves the other lookup available", []discoveryReply{
			{target: first, status: 403},
			{target: second, body: `{"id":2,"title":"Open","body":null,"state":"open","html_url":"https://github.com/example/demo/issues/2"}`},
			{target: project, body: `{"visibility":"public","id":23,"owner":{"id":8}}`},
		}, "open", "open", 1, 1},
		{"transient failures", []discoveryReply{
			{target: first, status: 503}, {target: second, status: 503},
		}, "open", "open", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				if _, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,created_at,fetched_at) VALUES
                    (1,'example/demo','First','https://github.com/example/demo/issues/1',CURRENT_TIMESTAMP,datetime('now','-3 days')),
                    (2,'example/demo','Second','https://github.com/example/demo/issues/2',CURRENT_TIMESTAMP,datetime('now','-2 days'))`); err != nil {
					t.Fatal(err)
				}
				defer SetClient(githubClient)
				SetClient(discoveryClient(t, tc.replies...))
				Job(githubClient).Validate(t.Context())
				var state1, state2 string
				var checked, successes int
				err := database.DB.QueryRow(`SELECT (SELECT state FROM issues WHERE github_id=1),
                    (SELECT state FROM issues WHERE github_id=2), COUNT(last_checked_at),
                    (SELECT count(*) FROM worker_status WHERE name='validation') FROM issues`).
					Scan(&state1, &state2, &checked, &successes)
				if err != nil || state1 != tc.firstState || state2 != tc.secondState || checked != tc.checked || successes != tc.successes {
					t.Fatalf("states %s/%s, checked %d, successes %d: %v", state1, state2, checked, successes, err)
				}
			})
		})
	}
}

func TestValidationResumesAfterRedirectExhaustsBudget(t *testing.T) {
	testValidationBudget(t, true)
}

func TestValidationRetriesPartialLookupWithFullBudget(t *testing.T) {
	testValidationBudget(t, false)
}

func testValidationBudget(t *testing.T, redirects bool) {
	t.Helper()
	discoveryTest(t, func(t *testing.T) {
		if _, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,created_at,fetched_at) VALUES
            (1,'example/old','First','https://github.com/example/old/issues/1',CURRENT_TIMESTAMP,datetime('now','-3 days')),
            (2,'example/demo','Second','https://github.com/example/demo/issues/2',CURRENT_TIMESTAMP,datetime('now','-2 days'))`); err != nil {
			t.Fatal(err)
		}
		const first = "/repos/example/old/issues/1"
		const moved = "/repos/example/moved/issues/1"
		const current = "/repos/example/new/issues/1"
		const second = "/repos/example/demo/issues/2"
		const project = "/repos/example/demo"
		var paths []string
		clients, err := sources.Load(func(key string) string {
			switch key {
			case "ISSUE_SOURCES":
				return `[{"platform":"github","requests_per_minute":3}]`
			case "GITHUB_TOKEN":
				return "example"
			}
			return ""
		}, transportFunc(func(r *http.Request) (*http.Response, error) {
			status, body, header := 200, "", http.Header{}
			path := r.URL.Path
			switch path {
			case "/rate_limit":
				return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
			case first:
				if !redirects {
					body = `{"id":1,"title":"Unconfirmed","body":null,"state":"open","html_url":"https://github.com/example/old/issues/1"}`
					break
				}
				status = 301
				header.Set("Location", moved)
			case "/repos/example/old":
				body = `{}` // Missing visibility leaves one request for the next row.
			case moved:
				status = 301
				header.Set("Location", current)
			case current:
				body = `{"id":1,"title":"Unconfirmed","body":null,"state":"open","html_url":"https://github.com/example/new/issues/1"}`
			case second:
				body = `{"id":2,"title":"Checked","body":null,"state":"open","html_url":"https://github.com/example/demo/issues/2"}`
			case project:
				body = `{"visibility":"public","id":42,"owner":{"id":8}}`
			default:
				t.Errorf("unexpected request %s", path)
				status = 500
			}
			paths = append(paths, path)
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: header}, nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		client := clients["github"]
		// An exhausted window before a batch must leave the first row in
		// place. The next window runs out during a visibility check.
		for range 3 {
			resp, err := client.Get(t.Context(), "https://api.github.com/rate_limit")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
		}
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
		defer cancel()
		workers.New(Job(client)).Run(ctx, time.Minute, time.Hour)
		want := []string{first, moved, current, second, project}
		if !redirects {
			// The first issue spent two slots. Give the interrupted second
			// issue the first turn when the next three slots are available.
			want = []string{first, "/repos/example/old", second, second, project}
		}
		if len(paths) < len(want) || !slices.Equal(paths[:len(want)], want) {
			t.Fatalf("got requests %v, want prefix %v", paths, want)
		}
		var unchanged, checked int
		err = database.DB.QueryRow(`SELECT
            COUNT(*) FILTER(WHERE github_id=1 AND last_checked_at IS NULL AND repo='example/old' AND title='First'),
            COUNT(*) FILTER(WHERE github_id=2 AND last_checked_at IS NOT NULL AND title='Checked')
            FROM issues`).Scan(&unchanged, &checked)
		if err != nil || unchanged != 1 || checked != 1 {
			t.Fatalf("unconfirmed %d, checked %d: %v", unchanged, checked, err)
		}
	})
}
