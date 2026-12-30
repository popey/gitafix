package database_test

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gitafix/database"
)

type snapshot map[string][]string

type fixture struct {
	rows, schema snapshot
	sequences    map[string]int64
}

func TestRunMigrations(t *testing.T) {
	dir := t.TempDir()
	upgrade := filepath.Join(dir, "upgrade.db")
	original := prepareUpgrade(t, upgrade)

	// A fresh install may add to the historical schema. Its full schema is
	// the reference for both upgrade starts and the fresh install's restart.
	fresh := filepath.Join(dir, "fresh.db")
	current := checkStartup(t, fresh, true, original)
	// The GitHub-only unique key and not-null constraint give way to
	// a provider-scoped key. Keep checking every other historical column.
	replaceSchemaRow(t, original.schema["columns"], `["issues","github_id","INTEGER",1,null,0]`, `["issues","github_id","INTEGER",0,null,0]`)
	replaceSchemaRow(t, original.schema["unique keys"], `["issues","u",["github_id"]]`, `["issues","c",["platform","host","external_id"]]`)
	// An omitted metric on another tracker means unknown. Existing
	// explicitly stored counts, including zero, must survive the copy.
	for _, name := range []string{"comment_count", "repo_stars", "repo_contributors", "repo_forks"} {
		replaceSchemaRow(t, original.schema["columns"], `["issues","`+name+`","INTEGER",0,"0",0]`, `["issues","`+name+`","INTEGER",0,null,0]`)
	}
	for _, table := range []string{"user_favorites", "user_blocks"} {
		replaceSchemaRow(t, original.schema["unique keys"], `["`+table+`","u",["user_id","item_type","item_name"]]`,
			`["`+table+`","u",["platform","host","item_type","target_id","user_id"]]`)
	}
	replaceSchemaRow(t, original.schema["unique keys"], `["user_known_repos","u",["user_id","repo_full_name","relationship"]]`,
		`["user_known_repos","u",["platform","host","target_id","user_id","relationship"]]`)
	compare(t, original.schema, current, true)

	t.Run("fresh", func(t *testing.T) {
		restarted := checkStartup(t, fresh, false, original)
		compare(t, current, restarted, false)
	})
	t.Run("upgrade", func(t *testing.T) {
		for range 2 {
			upgraded := checkStartup(t, upgrade, false, original)
			compare(t, current, upgraded, false)
		}
	})
}

func replaceSchemaRow(t *testing.T, rows []string, old, current string) {
	t.Helper()
	i := slices.Index(rows, old)
	if i < 0 {
		t.Fatalf("missing historical schema row %s", old)
	}
	rows[i] = current
}

// Capture the expected rows and schema independently of RunMigrations.
func prepareUpgrade(t *testing.T, path string) fixture {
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
	sequences := make(map[string]int64)
	for _, name := range column(t, db, "SELECT name FROM sqlite_sequence") {
		sequences[name] = sequence(t, db, name)
	}
	return fixture{rows: dataRows(t, db), schema: schemaRows(t, db), sequences: sequences}
}

func loadSQL(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(string(script)); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func checkStartup(t *testing.T, path string, seed bool, original fixture) snapshot {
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
	compare(t, original.rows, dataRows(t, db), false)
	for _, name := range slices.Sorted(maps.Keys(original.sequences)) {
		if got, want := sequence(t, db, name), original.sequences[name]; got != want {
			t.Errorf("sqlite_sequence for %s: got %d, want %d", name, got, want)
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
	checkNewIDs(t, db, original.sequences)
	return schemaRows(t, db)
}

// Compare multisets so duplicates are counted and only differing rows are printed.
func compare(t *testing.T, want, got snapshot, allowExtra bool) {
	t.Helper()
	for _, section := range slices.Sorted(maps.Keys(want)) {
		diff := make(map[string]int)
		for _, row := range want[section] {
			diff[row]++
		}
		for _, row := range got[section] {
			diff[row]--
		}
		for _, row := range slices.Sorted(maps.Keys(diff)) {
			if n := diff[row]; n > 0 {
				t.Errorf("%s: missing %d × %s", section, n, row)
			} else if n < 0 && !allowExtra {
				t.Errorf("%s: extra %d × %s", section, -n, row)
			}
		}
	}
}

// Select all columns from 80117ba explicitly so new columns can be added.
func dataRows(t *testing.T, db *sql.DB) snapshot {
	t.Helper()
	return snapshot{
		"issues": column(t, db, `SELECT json_array(id, github_id, title, description, repo, language,
			tags, url, created_at, fetched_at, repo_language, comment_count, repo_stars, repo_description,
			state, closed_at, last_checked_at, detected_language, language_confidence, repo_contributors,
			repo_forks) FROM issues`),
		"users": column(t, db, `SELECT json_array(id, email, github_id, created_at, quote(session_digest),
			session_expires) FROM users`),
		"user_preferences": column(t, db, `SELECT json_array(user_id, languages, frameworks, organizations,
			issue_age_preference, tag_weights, created_at, updated_at, github_username, human_languages,
			github_activity_fetched_at, min_repo_stars, last_active_at) FROM user_preferences`),
		"saved_issues": column(t, db, `SELECT json_array(id, user_id, issue_id, preference_score,
			timestamp) FROM saved_issues`),
		"swipe_history": column(t, db, `SELECT json_array(id, user_id, issue_id, direction, viewed_time,
			more_info, timestamp) FROM swipe_history`),
		"issue_flags":    column(t, db, `SELECT json_array(id, user_id, issue_id, reasons, created_at) FROM issue_flags`),
		"user_favorites": column(t, db, `SELECT json_array(id, user_id, item_type, item_name, created_at) FROM user_favorites`),
		"user_blocks":    column(t, db, `SELECT json_array(id, user_id, item_type, item_name, created_at) FROM user_blocks`),
		"user_known_repos": column(t, db, `SELECT json_array(id, user_id, repo_full_name, relationship,
			discovered_at) FROM user_known_repos`),
		"github_profile_cache": column(t, db, `SELECT json_array(username, avatar_url, languages_json,
			skills_json, repos_analyzed, prs_found, reviews_found, fetched_at) FROM github_profile_cache`),
		"worker_status": column(t, db, `SELECT json_array(name, last_success) FROM worker_status`),
	}
}

func schemaRows(t *testing.T, db *sql.DB) snapshot {
	t.Helper()
	return snapshot{
		"columns": column(t, db, `SELECT json_array(s.name, c.name, c.type, c."notnull", c.dflt_value, c.pk)
			FROM sqlite_schema s JOIN pragma_table_info(s.name) c WHERE s.type='table'`),
		// Include expression indexes and partial predicates, which index_info omits.
		"schema objects": column(t, db, `SELECT sql FROM sqlite_schema
			WHERE type IN ('index', 'trigger', 'view') AND sql IS NOT NULL`),
		"unique keys": column(t, db, `SELECT json_array(s.name, i.origin, json_group_array(c.name ORDER BY c.seqno))
			FROM sqlite_schema s JOIN pragma_index_list(s.name) i JOIN pragma_index_info(i.name) c
			WHERE s.type='table' AND i."unique"=1 GROUP BY s.name, i.name`),
		// SQLite reports MATCH as NONE even when a MATCH clause is declared.
		"foreign keys": column(t, db, `SELECT json_array(s.name, f."from", f."table", f."to", f.on_delete,
			f.on_update, f."match") FROM sqlite_schema s JOIN pragma_foreign_key_list(s.name) f
			WHERE s.type='table'`),
	}
}

func sequence(t *testing.T, db *sql.DB, name string) int64 {
	t.Helper()
	var seq int64
	if err := db.QueryRow("SELECT seq FROM sqlite_sequence WHERE name = ?", name).Scan(&seq); err != nil {
		t.Fatalf("sqlite_sequence for %s: %v", name, err)
	}
	return seq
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

func checkNewIDs(t *testing.T, db *sql.DB, sequences map[string]int64) {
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
	if seq := sequences["issues"]; issueID <= seq {
		t.Errorf("new issue ID %d must exceed previous sequence %d", issueID, seq)
	}
	err = tx.QueryRow(`INSERT INTO saved_issues (user_id, issue_id) VALUES ('bob', ?) RETURNING id`, issueID).Scan(&saveID)
	if err != nil {
		t.Fatal(err)
	}
	if seq := sequences["saved_issues"]; saveID <= seq {
		t.Errorf("new save ID %d must exceed previous sequence %d", saveID, seq)
	}
}
