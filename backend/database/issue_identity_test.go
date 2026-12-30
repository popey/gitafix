package database_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gitafix/database"
	"github.com/mattn/go-sqlite3"
)

func openFixture(t *testing.T, path string) *sql.DB {
	t.Helper()
	if err := database.Initialize(path); err != nil {
		t.Fatal(err)
	}
	db := database.DB
	t.Cleanup(func() { db.Close() })
	return db
}

func TestIssueIdentityUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sources.db")
	original := prepareUpgrade(t, path)
	db := openFixture(t, path)
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	const identities = `SELECT json_array(id,platform,host,external_id,project_id,namespace_id,
        namespace,project_url,lookup_key) FROM issues ORDER BY id`
	want := []string{
		`[7,"github","github.com","1003","path:sample/docs","path:sample","sample","https://github.com/sample/docs","3"]`,
		`[42,"github","github.com","1001","path:sample/site","path:sample","sample","https://github.com/sample/site","1"]`,
	}
	if got := column(t, db, identities); !slices.Equal(got, want) {
		t.Fatalf("backfilled identities %v, want %v", got, want)
	}
	loadSQL(t, db, "mixed_sources.sql")
	compare(t, original.rows, dataRows(t, db), true)
	var added, saves, swipes, flags int
	err := db.QueryRow(`SELECT count(*),count(s.id),count(h.id),count(f.id) FROM issues i
        LEFT JOIN saved_issues s ON s.issue_id=i.id
        LEFT JOIN swipe_history h ON h.issue_id=i.id
        LEFT JOIN issue_flags f ON f.issue_id=i.id
        WHERE i.id>? AND i.github_id IS NULL AND i.lookup_key='1'`, original.sequences["issues"]).Scan(&added, &saves, &swipes, &flags)
	if err != nil || added != 4 || saves != 4 || swipes != 4 || flags != 2 {
		t.Fatalf("new issues %d, saves %d, swipes %d, flags %d, err %v", added, saves, swipes, flags, err)
	}

	before := dataRows(t, db)
	before["source keys"] = column(t, db, identities)
	for range 2 {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		db = openFixture(t, path)
		if err := database.RunMigrations(); err != nil {
			t.Fatal(err)
		}
		after := dataRows(t, db)
		after["source keys"] = column(t, db, identities)
		compare(t, before, after, false)
		if got := column(t, db, "PRAGMA integrity_check"); !slices.Equal(got, []string{"ok"}) {
			t.Fatalf("integrity check: %v", got)
		}
		if got := column(t, db, "SELECT count(*) FROM pragma_foreign_key_check"); got[0] != "0" {
			t.Fatalf("foreign key errors: %v", got)
		}
	}

	for name, values := range map[string]string{
		"duplicate despite new path": `'gitlab','gitlab.com','1001','another',NULL`,
		"missing project":            `'gitlab','gitlab.com','distinct','',NULL`,
		"missing external ID":        `'sourcehut','todo.sr.ht','','tracker:a',NULL`,
		"synthetic GitHub ID":        `'gitlab','gitlab.com','1077','42',1077`,
		"inconsistent GitHub ID":     `'github','github.com','1077','42',1078`,
		"missing GitHub ID":          `'github','github.com','1077','42',NULL`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := db.Exec(`INSERT INTO issues(platform,host,external_id,project_id,github_id,title,repo,url,created_at)
                VALUES (` + values + `,'New title','other/name','https://example.org/issues/1',CURRENT_TIMESTAMP)`)
			var se sqlite3.Error
			if !errors.As(err, &se) || se.Code != sqlite3.ErrConstraint {
				t.Fatalf("expected a source constraint violation, got %v", err)
			}
		})
	}
}

func TestRestartWithExistingOrphan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	prepareUpgrade(t, path)
	db := openFixture(t, path)
	// This broken reference to users is unrelated to the issues rebuild,
	// even though the same table also references issues.
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF;
        UPDATE saved_issues SET user_id='missing' WHERE id=13;
        PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}
	before := dataRows(t, db)
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	compare(t, before, dataRows(t, db), false)
	// Model a write from an external SQLite client with enforcement disabled.
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF;
        UPDATE saved_issues SET issue_id=999 WHERE id=11;
        PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}
	before = dataRows(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openFixture(t, path)
	db.SetMaxOpenConns(1)
	if err := database.RunMigrations(); err != nil {
		t.Fatalf("restart with an existing orphan: %v", err)
	}
	compare(t, before, dataRows(t, db), false)
	_, err := db.Exec("UPDATE saved_issues SET issue_id=998 WHERE id=11")
	var constraint sqlite3.Error
	if !errors.As(err, &constraint) || constraint.ExtendedCode != sqlite3.ErrConstraintForeignKey {
		t.Fatalf("expected foreign key enforcement after restart, got %v", err)
	}
}

func TestIssueUpgradeRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollback.db")
	old := prepareUpgrade(t, path)
	db := openFixture(t, path)
	// Simulate an inconsistent old backup. Detect the orphan after the
	// replacement table has been copied and renamed.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF;
        UPDATE saved_issues SET issue_id=999 WHERE id=11;
        PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}
	before := dataRows(t, db)
	if err := database.RunMigrations(); err == nil || !strings.Contains(err.Error(), "saved_issues at rowid 11 referencing issues") {
		t.Fatalf("expected rollback on foreign key check, got %v", err)
	}
	compare(t, old.schema, schemaRows(t, db), false)
	compare(t, before, dataRows(t, db), false)
	for name, seq := range old.sequences {
		if got := sequence(t, db, name); got != seq {
			t.Errorf("rolled-back %s sequence %d, want %d", name, got, seq)
		}
	}
	if got := column(t, db, "PRAGMA foreign_keys"); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("foreign keys after rollback: %v", got)
	}
	if _, err := db.Exec("UPDATE saved_issues SET issue_id=7 WHERE id=11"); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(); err != nil {
		t.Fatalf("retry after repair: %v", err)
	}
	compare(t, old.rows, dataRows(t, db), false)
}

func TestSourceQueryIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plans.db")
	prepareUpgrade(t, path)
	db := openFixture(t, path)
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	for index, condition := range map[string]string{
		"idx_issue_source":    "external_id='1001'",
		"idx_issue_project":   "project_id='path:sample/site'",
		"idx_issue_namespace": "namespace_id='path:sample'",
		"idx_issue_url":       "url='https://github.com/sample/docs/issues/3'",
		"idx_issue_source_check": `state='open' AND COALESCE(last_checked_at,fetched_at)<datetime('now','-24 hours')
            ORDER BY COALESCE(last_checked_at,fetched_at) LIMIT 100`,
	} {
		var id, parent, unused int
		var detail string
		err := db.QueryRow(`EXPLAIN QUERY PLAN SELECT id FROM issues
            WHERE platform='github' AND host='github.com' AND `+condition).Scan(&id, &parent, &unused, &detail)
		if err != nil || !strings.Contains(detail, "INDEX "+index+" ") {
			t.Errorf("expected %s, got plan %q, err %v", index, detail, err)
		}
	}
}

func TestUpgradeEmptiedCatalogue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	old := prepareUpgrade(t, path)
	db := openFixture(t, path)
	if _, err := db.Exec(`DELETE FROM saved_issues; DELETE FROM issue_flags;
        DELETE FROM swipe_history; DELETE FROM issues;`); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	if got := sequence(t, db, "issues"); got != old.sequences["issues"] {
		t.Fatalf("sequence reset to %d after migrating an empty catalogue", got)
	}
	// A legacy insert can supply a verified repository ID even if it
	// omits the new external issue key. Keep that stronger identity.
	if _, err := db.Exec(`INSERT INTO issues(github_id,project_id,namespace_id,repo,title,url,created_at)
        VALUES(1001,'501','201','Example/Repo','New issue','https://github.com/Example/Repo/issues/4',CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	got := column(t, db, `SELECT json_array(external_id,project_id,namespace_id,namespace,lookup_key) FROM issues`)
	if !slices.Equal(got, []string{`["1001","501","201","Example","4"]`}) {
		t.Fatalf("incomplete GitHub insert: %v", got)
	}
}
