package database_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gitafix/database"
)

func TestRunMigrations(t *testing.T) {
	dir := t.TempDir()
	upgrade := filepath.Join(dir, "upgrade.db")
	want := prepareUpgrade(t, upgrade)

	t.Run("upgrade", func(t *testing.T) {
		checkStartup(t, upgrade, false, want)
		checkStartup(t, upgrade, false, want)
	})
	t.Run("fresh", func(t *testing.T) {
		path := filepath.Join(dir, "fresh.db")
		checkStartup(t, path, true, want)
		checkStartup(t, path, false, want)
	})
}

// Capture the expected rows and schema independently of RunMigrations.
func prepareUpgrade(t *testing.T, path string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite3", path+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	loadSQL(t, db, "schema_80117ba.sql")
	loadSQL(t, db, "github.sql")
	return snapshot(t, db)
}

func loadSQL(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(script)); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func checkStartup(t *testing.T, path string, seed bool, want map[string][]string) {
	t.Helper()
	if err := database.Initialize(path); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	db := database.DB
	if seed {
		loadSQL(t, db, "github.sql")
	}
	for name, got := range snapshot(t, db) {
		if !slices.Equal(got, want[name]) {
			t.Errorf("%s: got %v, want %v", name, got, want[name])
		}
	}
	if got := column(t, db, "PRAGMA integrity_check"); !slices.Equal(got, []string{"ok"}) {
		t.Errorf("integrity_check: %v", got)
	}
	if got := column(t, db, "PRAGMA foreign_keys"); !slices.Equal(got, []string{"1"}) {
		t.Error("foreign key enforcement is disabled")
	}
	if got := column(t, db, `SELECT json_array("table", rowid, parent, fkid) FROM pragma_foreign_key_check`); len(got) != 0 {
		t.Errorf("foreign_key_check: %v", got)
	}
	checkNewIDs(t, db)
}

// Compare ordered rows, including IDs on both sides of every relationship.
// Explicit columns allow additive migrations and omit generated timestamps.
func snapshot(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	return map[string][]string{
		"issues": column(t, db, `SELECT json_array(id, github_id, title, repo, language, repo_language,
			url, created_at, state, closed_at) FROM issues ORDER BY id`),
		"users":            column(t, db, `SELECT json_array(id, quote(session_digest), session_expires) FROM users ORDER BY id`),
		"user_preferences": column(t, db, `SELECT json_array(user_id, languages, min_repo_stars) FROM user_preferences ORDER BY user_id`),
		"saved_issues":     column(t, db, `SELECT json_array(id, user_id, issue_id) FROM saved_issues ORDER BY id`),
		"swipe_history":    column(t, db, `SELECT json_array(id, user_id, issue_id, direction) FROM swipe_history ORDER BY id`),
		"issue_flags":      column(t, db, `SELECT json_array(id, user_id, issue_id, reasons) FROM issue_flags ORDER BY id`),
		"user_favorites":   column(t, db, `SELECT json_array(id, user_id, item_type, item_name) FROM user_favorites ORDER BY id`),
		"user_blocks":      column(t, db, `SELECT json_array(id, user_id, item_type, item_name) FROM user_blocks ORDER BY id`),
		"user_known_repos": column(t, db, `SELECT json_array(id, user_id, repo_full_name, relationship) FROM user_known_repos ORDER BY id`),
		// Include expression indexes and partial predicates, which index_info omits.
		"indexes": column(t, db, `SELECT sql FROM sqlite_schema WHERE type='index' AND sql IS NOT NULL ORDER BY name`),
		"unique keys": column(t, db, `SELECT json_array(s.name, i.origin, json_group_array(c.name ORDER BY c.seqno))
			FROM sqlite_schema s JOIN pragma_index_list(s.name) i JOIN pragma_index_info(i.name) c
			WHERE s.type='table' AND i."unique"=1
			GROUP BY s.name, i.name ORDER BY 1`),
		"foreign keys": column(t, db, `SELECT json_array(s.name, f."from", f."table", f."to", f.on_delete)
			FROM sqlite_schema s JOIN pragma_foreign_key_list(s.name) f WHERE s.type='table' ORDER BY 1`),
	}
}

func column(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		result = append(result, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func checkNewIDs(t *testing.T, db *sql.DB) {
	t.Helper()
	// Leave the original fixture intact for the next startup.
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var issueID, saveID int64
	err = tx.QueryRow(`INSERT INTO issues (github_id, title, repo, url, created_at)
		VALUES (1004, 'New issue', 'sample/docs', 'https://github.com/sample/docs/issues/4', CURRENT_TIMESTAMP)
		RETURNING id`).Scan(&issueID)
	if err != nil {
		t.Fatal(err)
	}
	if issueID <= 90 {
		t.Errorf("new issue ID %d must exceed deleted ID 90", issueID)
	}
	err = tx.QueryRow(`INSERT INTO saved_issues (user_id, issue_id) VALUES ('bob', ?) RETURNING id`, issueID).Scan(&saveID)
	if err != nil {
		t.Fatal(err)
	}
	if saveID <= 16 {
		t.Errorf("new save ID %d must exceed existing ID 16", saveID)
	}
}
