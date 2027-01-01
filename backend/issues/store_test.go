package issues

import (
	"path/filepath"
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
