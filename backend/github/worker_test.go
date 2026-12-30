package github

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gitafix/database"
)

func TestQueueAndCleanup(t *testing.T) {
	if err := database.Initialize(filepath.Join(t.TempDir(), "workers.db")); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	_, err := database.DB.Exec(`
 INSERT INTO users(id) VALUES('example');
 INSERT INTO issues(github_id,repo,title,url,created_at,fetched_at,state,closed_at) VALUES
 (1,'recent','test','url',datetime('now','-4 days'),datetime('now','-3 days'),'open',NULL),
 (2,'old','test','url',datetime('now','-80 days'),datetime('now','-70 days'),'open',NULL),
 (3,'fresh','test','url',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'open',NULL),
 (4,'saved','test','url',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'closed',datetime('now','-2 days')),
 (5,'disposable','test','url',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'closed',datetime('now','-2 days')),
 (6,'swiped','test','url',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'closed',datetime('now','-2 days')),
 (7,'flagged','test','url',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'closed',datetime('now','-2 days'));
 INSERT INTO issues(platform,host,external_id,project_id,repo,title,url,created_at,fetched_at,state,closed_at) VALUES
 ('gitlab','gitlab.com','1','42','elsewhere','test','other-url',CURRENT_TIMESTAMP,datetime('now','-3 days'),'open',NULL),
 ('gitlab','gitlab.com','2','42','elsewhere','test','old-url',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'closed',datetime('now','-2 days'));
 INSERT INTO saved_issues(user_id,issue_id) VALUES('example',4);
 INSERT INTO swipe_history(user_id,issue_id,direction) VALUES('example',6,'left');
 INSERT INTO issue_flags(user_id,issue_id,reasons) VALUES('example',7,'[]');`)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := database.DB.Query(validationQueue)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil || len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("bad queue %v", ids)
	}
	oldClient := githubClient
	SetClient(discoveryClient(t))
	t.Cleanup(func() { SetClient(oldClient) })
	if err := RecheckURL("other-url"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GitHub CLI selected another source: %v", err)
	}
	deleteOldClosedIssues()
	var count int
	if err := database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE platform='gitlab'").Scan(&count); err != nil || count != 2 {
		t.Fatalf("GitHub cleanup changed another source: %d rows, err %v", count, err)
	}
	if err := database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE id IN (4,6,7)").Scan(&count); err != nil || count != 3 {
		t.Fatal("lost referenced issues")
	}
	if err := database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE id=5").Scan(&count); err != nil || count != 0 {
		t.Fatal("did not remove unreferenced closed issue")
	}
}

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
				validateIssues()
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
