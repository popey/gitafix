package github

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/issues"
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
	var names []string
	for rows.Next() {
		var i issues.Cached
		if err := rows.Scan(i.Dest()...); err != nil {
			t.Fatal(err)
		}
		names = append(names, i.Project.Name)
	}
	if rows.Err() != nil || len(names) != 2 || names[0] != "recent" || names[1] != "old" {
		t.Fatalf("bad queue %v", names)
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
