package issues

import (
	"path/filepath"
	"strings"
	"testing"

	"gitafix/database"
)

func TestHideLookupScope(t *testing.T) {
	if err := database.Initialize(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	source := Source{"launchpad", "launchpad.net"}
	add := func(id, platform, host, key string) {
		t.Helper()
		_, err := database.DB.Exec(`INSERT INTO issues
			(platform,host,external_id,project_id,lookup_key,title,repo,url,created_at)
			VALUES (?,?,?,'example',?,'Example','Example','example',CURRENT_TIMESTAMP)`, platform, host, id, key)
		if err != nil {
			t.Fatal(err)
		}
	}
	add("old", source.Platform, source.Host, "42")
	add("refreshed", source.Platform, source.Host, "42")
	add("other bug", source.Platform, source.Host, "43")
	add("other host", source.Platform, "example.org", "42")
	add("other platform", "tracker", source.Host, "42")
	lastID, _, err := discoveryStart(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	started := checkTime()
	add("inserted", source.Platform, source.Host, "42")
	if _, err := database.DB.Exec(`UPDATE issues SET last_checked_at=? WHERE external_id='refreshed'`, checkTime().Format(checkLayout)); err != nil {
		t.Fatal(err)
	}
	if err := source.hideLookup(t.Context(), "42", lastID, started); err != nil {
		t.Fatal(err)
	}
	var hidden string
	if err := database.DB.QueryRow(`SELECT group_concat(external_id) FROM issues WHERE state!='open'`).Scan(&hidden); err != nil || hidden != "old" {
		t.Fatal(hidden, err)
	}
}

func TestWithdrawalPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "withdrawals.db")
	open := func() {
		t.Helper()
		if err := database.Initialize(path); err != nil {
			t.Fatal(err)
		}
		if err := database.RunMigrations(); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { database.Close() })
	open()
	source := Source{"launchpad", "launchpad.net"}
	older, latest := checkTime(), checkTime()
	if err := source.hideLookup(t.Context(), "42", 0, latest); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	open()
	// An older response arriving after restart cannot displace the
	// withdrawal, even when there are no issue rows for this bug.
	if err := source.hideLookup(t.Context(), "42", 0, older); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := database.DB.QueryRow("SELECT withdrawn_at FROM issue_lookup_withdrawals WHERE lookup_key='42'").Scan(&got); err != nil || got != latest.Format(checkLayout) {
		t.Fatal(got, err)
	}

	// A missing visibility record store must fail closed.
	if _, err := database.DB.Exec("DROP TABLE issue_lookup_withdrawals"); err != nil {
		t.Fatal(err)
	}
	batch := []change{{item: Issue{Reference: Reference{Source: source, LookupKey: "42"}, State: Open, LookupStarted: older}}}
	if n, err := save(t.Context(), batch); err == nil || !strings.Contains(err.Error(), "issue_lookup_withdrawals") || n != 0 || batch[0].written {
		t.Fatal(n, err)
	}
}
