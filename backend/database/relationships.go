package database

import (
	"database/sql"
	"strings"
)

// Resolve a legacy GitHub path to an ID already in the catalogue. Only GitHub
// paths are case-insensitive. Use the same provisional keys as migrateIssues
// when an old client or an activity lookup precedes discovery.
const GitHubProjectTarget = `COALESCE((
	SELECT project_id FROM issues WHERE platform='github' AND host='github.com'
	AND repo=:name COLLATE NOCASE AND project_id NOT GLOB 'path:*'
	ORDER BY id DESC LIMIT 1), 'path:' || lower(:name))`

const GitHubNamespaceTarget = `COALESCE((
	SELECT namespace_id FROM issues WHERE platform='github' AND host='github.com'
	AND namespace=:name COLLATE NOCASE AND namespace_id<>'' AND namespace_id NOT GLOB 'path:*'
	ORDER BY id DESC LIMIT 1), 'path:' || lower(:name))`

func migrateRelationships(tx *sql.Tx) error {
	if _, err := tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_github_repo_path ON issues(repo COLLATE NOCASE)
			WHERE platform='github' AND host='github.com' AND project_id NOT GLOB 'path:*';
		CREATE INDEX IF NOT EXISTS idx_github_namespace_path ON issues(namespace COLLATE NOCASE)
			WHERE platform='github' AND host='github.com' AND namespace_id<>'' AND namespace_id NOT GLOB 'path:*';
	`); err != nil {
		return err
	}
	for _, table := range []string{"user_favorites", "user_blocks", "user_known_repos"} {
		if err := migrateRelationshipTable(tx, table); err != nil {
			return err
		}
	}

	// Follow a rename by ID. Bind provisional GitHub keys only to the matching
	// path, never to an arbitrary new project when an issue is transferred.
	// The target-first unique keys let these writes seek directly to the few
	// affected relationships across all readers.
	var sync strings.Builder
	for _, table := range []string{"user_favorites", "user_blocks"} {
		sync.WriteString(syncTarget(table, "item_name", "project_id", "repo", "repo"))
		sync.WriteString(syncTarget(table, "item_name", "namespace_id", "namespace", "org"))
	}
	sync.WriteString(syncTarget("user_known_repos", "repo_full_name", "project_id", "repo", ""))
	_, err := tx.Exec(`
		CREATE TRIGGER IF NOT EXISTS issue_new_targets AFTER INSERT ON issues
		WHEN NEW.project_id<>''
		BEGIN ` + sync.String() + ` END;
		CREATE TRIGGER IF NOT EXISTS issue_changed_targets
		AFTER UPDATE OF project_id,repo,namespace_id,namespace ON issues
		WHEN NEW.project_id<>OLD.project_id OR NEW.repo<>OLD.repo
		  OR NEW.namespace_id<>OLD.namespace_id OR NEW.namespace<>OLD.namespace
		BEGIN ` + sync.String() + ` END;
	`)
	return err
}

func syncTarget(table, name, key, path, kind string) string {
	scope := "platform=NEW.platform AND host=NEW.host"
	qualifier := "relationship"
	if kind != "" {
		scope += " AND item_type='" + kind + "'"
		qualifier = "item_type"
	}
	native := "NEW." + key
	display := "NEW." + path
	provisional := `CASE WHEN NEW.platform='github' AND NEW.host='github.com'
		AND ` + native + `<>'' AND ` + native + ` NOT GLOB 'path:*' THEN 'path:' || lower(` + display + `) END`
	// Preserve the existing native row on collision. An outer INSERT OR
	// IGNORE also applies to trigger statements, so UPDATE OR REPLACE alone
	// could leave duplicate provisional relationships behind.
	return `
		DELETE FROM ` + table + ` WHERE ` + scope + ` AND target_id=(` + provisional + `)
		AND EXISTS (SELECT 1 FROM ` + table + ` saved
			WHERE saved.platform=NEW.platform AND saved.host=NEW.host AND saved.target_id=` + native + `
			  AND saved.user_id=` + table + `.user_id AND saved.` + qualifier + `=` + table + `.` + qualifier + `);
		UPDATE ` + table + ` SET target_id=` + native + `, ` + name + `=` + display + `
		WHERE ` + scope + ` AND ` + native + `<>'' AND ` + display + `<>''
		  AND NOT (NEW.platform='github' AND NEW.host='github.com' AND ` + native + ` GLOB 'path:*')
		  AND target_id IN (` + native + `, ` + provisional + `)
		  AND (target_id<>` + native + ` OR ` + name + `<>` + display + `); `
}

func migrateRelationshipTable(tx *sql.Tx, table string) error {
	var upgraded bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='target_id')`, table).Scan(&upgraded); err != nil || upgraded {
		return err
	}

	columns := "id,user_id,item_type,item_name,created_at"
	fields := "item_type TEXT NOT NULL, item_name TEXT NOT NULL, created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP"
	key := "platform,host,item_type,target_id,user_id"
	target := "CASE WHEN item_type='org' THEN " + GitHubNamespaceTarget + " ELSE " + GitHubProjectTarget + " END"
	name := "item_name"
	if table == "user_known_repos" {
		columns = "id,user_id,repo_full_name,relationship,discovered_at"
		fields = "repo_full_name TEXT NOT NULL, relationship TEXT NOT NULL, discovered_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP"
		key = "platform,host,target_id,user_id,relationship"
		target = GitHubProjectTarget
		name = "repo_full_name"
	}

	// The old UNIQUE keys used binary paths. Keep the first row when the
	// same reader had multiple spellings of one case-insensitive GitHub name.
	if _, err := tx.Exec(`CREATE TABLE ` + table + `_new (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		` + fields + `,
		platform TEXT NOT NULL DEFAULT 'github' CHECK(platform<>'' AND platform=lower(platform)),
		host TEXT NOT NULL DEFAULT 'github.com' CHECK(host<>'' AND host=lower(host)),
		target_id TEXT NOT NULL DEFAULT '' CHECK(target_id<>'' OR (platform='github' AND host='github.com')),
		UNIQUE(` + key + `)
	);
	INSERT INTO ` + table + `_new (` + columns + `,target_id)
	SELECT ` + columns + `,` + strings.ReplaceAll(target, ":name", "old."+name) + ` FROM ` + table + ` old
	WHERE true ORDER BY id ON CONFLICT DO NOTHING;`); err != nil {
		return err
	}
	if err := replaceTable(tx, table); err != nil {
		return err
	}

	// Keep direct inserts from GitHub-only fixtures and scripts working.
	_, err := tx.Exec(`CREATE INDEX idx_` + table + `_user ON ` + table + `(user_id);
		CREATE TRIGGER ` + table + `_github_insert AFTER INSERT ON ` + table + `
		WHEN NEW.target_id=''
		BEGIN
			UPDATE ` + table + ` SET target_id=` + strings.ReplaceAll(target, ":name", "NEW."+name) + ` WHERE id=NEW.id;
			-- An outer INSERT OR IGNORE may suppress that UPDATE on a duplicate.
			DELETE FROM ` + table + ` WHERE id=NEW.id AND target_id='';
		END;
		CREATE TRIGGER ` + table + `_require_target BEFORE UPDATE OF target_id ON ` + table + `
		WHEN NEW.target_id=''
		BEGIN
			SELECT RAISE(ABORT,'missing relationship target');
		END;`)
	if err == nil && table == "user_known_repos" {
		_, err = tx.Exec(`CREATE INDEX idx_user_known_repos_repo ON user_known_repos(repo_full_name)`)
	}
	return err
}
