package issues

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestLaunchpadWriteContention(t *testing.T) {
	for _, mode := range []string{"insert", "reopen"} {
		t.Run(mode, func(t *testing.T) {
			if err := database.Initialize(filepath.Join(t.TempDir(), "contention.db")); err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			if err := database.RunMigrations(); err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			source := Source{"launchpad", "launchpad.net"}
			var batch []change
			for _, id := range []string{"42", "43"} {
				if mode == "reopen" {
					if _, err := database.DB.Exec(`INSERT INTO issues
						(platform,host,external_id,project_id,lookup_key,title,repo,url,created_at,state)
						VALUES ('launchpad','launchpad.net',?,'example',?,'Example','Example',?,CURRENT_TIMESTAMP,'closed')`, id, id, id); err != nil {
						t.Fatal(err)
					}
				}
				before, err := find(ctx, source, id)
				if err != nil {
					t.Fatal(err)
				}
				item := Issue{Reference: Reference{Source: source, ExternalID: id, LookupKey: id, URL: id,
					Project: Project{ID: "example", Name: "Example"}}, State: Open, Title: "Example", CreatedAt: checkTime(), LookupStarted: checkTime()}
				batch = append(batch, change{cached: before, item: item})
			}
			// An independent writer holds a reserved lock while withdrawing
			// the second bug. The first task should wait and then commit.
			writer, err := database.DB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Rollback()
			if _, err := writer.Exec(`INSERT INTO issue_lookup_withdrawals
				(platform,host,lookup_key,withdrawn_at) VALUES ('launchpad','launchpad.net','43',?)`, checkTime().Format(checkLayout)); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := save(ctx, batch)
				done <- err
			}()
			// Start the contention interval only once both connections are in use.
			deadline := time.After(2 * time.Second)
			for database.DB.Stats().InUse < 2 {
				select {
				case err := <-done:
					t.Fatalf("save returned before contention: %v", err)
				case <-deadline:
					t.Fatal("save did not acquire a second connection")
				case <-time.After(time.Millisecond):
				}
			}
			select {
			case err := <-done:
				t.Fatalf("save returned while writer held the lock: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			if err := writer.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			var open string
			if err := database.DB.QueryRow("SELECT group_concat(external_id) FROM issues WHERE state='open'").Scan(&open); err != nil || open != "42" {
				t.Fatalf("open tasks %q, want only 42, error %v", open, err)
			}
		})
	}
}
