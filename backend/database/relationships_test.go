package database_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gitafix/database"
)

func TestMigrateSourceRelationships(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	prepareUpgrade(t, path)
	if err := database.Initialize(path); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	db := database.DB
	// Old unique keys permitted case variants of the same GitHub target.
	_, err := db.Exec(`INSERT INTO user_favorites(id,user_id,item_type,item_name) VALUES(100,'alice','repo','Sample/Docs');
		INSERT INTO user_blocks(id,user_id,item_type,item_name) VALUES(100,'alice','org','OTHER');
		INSERT INTO user_known_repos(id,user_id,repo_full_name,relationship) VALUES(100,'alice','SAMPLE/docs','starred')`)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := database.RunMigrations(); err != nil {
			t.Fatal(err)
		}
		for table, want := range map[string][]string{
			"user_favorites":   {"51:github:github.com:path:sample/docs", "54:github:github.com:path:sample"},
			"user_blocks":      {"61:github:github.com:path:other", "63:github:github.com:path:other/demo"},
			"user_known_repos": {"71:github:github.com:path:sample/docs", "74:github:github.com:path:sample/docs", "79:github:github.com:path:sample/site"},
		} {
			got := column(t, db, `SELECT id||':'||platform||':'||host||':'||target_id FROM `+table+` ORDER BY id`)
			if !slices.Equal(got, want) || sequence(t, db, table) < 100 {
				t.Fatalf("%s: got %v, want %v and sequence >= 100", table, got, want)
			}
		}
		if _, err := db.Exec(`UPDATE user_blocks SET target_id='' WHERE id=61`); err == nil {
			t.Fatal("allowed an empty target ID")
		}
		_, err = db.Exec(`INSERT OR IGNORE INTO user_favorites(user_id,item_type,item_name) VALUES('alice','repo','sample/DOCS');
			INSERT OR IGNORE INTO user_blocks(user_id,item_type,item_name) VALUES('alice','org','Other');
			INSERT OR IGNORE INTO user_known_repos(user_id,repo_full_name,relationship) VALUES('alice','Sample/docs','starred')`)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRelationshipUpgradeRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relationships.db")
	old := prepareUpgrade(t, path)
	db := openFixture(t, path)
	// A broken reference from the last table rebuilt must also roll back
	// the issue, favourite and block upgrades in the same transaction.
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF;
		UPDATE user_known_repos SET user_id='missing' WHERE id=79;
		PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}
	before := dataRows(t, db)
	if err := database.RunMigrations(); err == nil || !strings.Contains(err.Error(), "user_known_repos at rowid 79 referencing users") {
		t.Fatalf("expected a broken reference from the rebuilt table, got %v", err)
	}
	compare(t, old.schema, schemaRows(t, db), false)
	compare(t, before, dataRows(t, db), false)
	if _, err := db.Exec("UPDATE user_known_repos SET user_id='bob' WHERE id=79"); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	compare(t, old.rows, dataRows(t, db), false)
}

func TestRelationshipPromotionMergesAnExistingTarget(t *testing.T) {
	if err := database.Initialize(filepath.Join(t.TempDir(), "relationships.db")); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	db := database.DB
	// A project that already had an ID moves to a formerly provisional path.
	_, err := db.Exec(`INSERT INTO users(id) VALUES('reader');
		INSERT INTO user_favorites(user_id,item_type,item_name,target_id)
		 VALUES('reader','repo','demo/old','77'),('reader','repo','demo/moved','path:demo/moved');
		INSERT INTO user_blocks(user_id,item_type,item_name,target_id)
		 VALUES('reader','org','old','9'),('reader','org','demo','path:demo');
		INSERT INTO user_known_repos(user_id,repo_full_name,relationship,target_id)
		 VALUES('reader','demo/old','starred','77'),('reader','demo/moved','starred','path:demo/moved'),
		       ('reader','demo/old','contributed','77');
		INSERT OR IGNORE INTO issues(github_id,external_id,project_id,namespace_id,namespace,repo,title,url,created_at)
		 VALUES(99,'99','77','9','demo','demo/moved','Example','url',CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string][]string{
		`SELECT target_id||':'||item_name FROM user_favorites`:                                                 {"77:demo/moved"},
		`SELECT target_id||':'||item_name FROM user_blocks`:                                                    {"9:demo"},
		`SELECT target_id||':'||repo_full_name||':'||relationship FROM user_known_repos ORDER BY relationship`: {"77:demo/moved:contributed", "77:demo/moved:starred"},
	} {
		if got := column(t, db, query); !slices.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}
