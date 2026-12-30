package github

import (
	"testing"
	"time"

	"gitafix/database"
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
