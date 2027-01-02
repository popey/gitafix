package database

import "database/sql"

// Older databases don't contain the numeric repository or owner IDs.
// Prefix their provisional keys so they cannot collide with native IDs.
const githubIdentity = `
    CAST(github_id AS TEXT),
    'path:' || lower(repo),
    CASE WHEN instr(repo,'/') > 1 THEN 'path:' || lower(substr(repo,1,instr(repo,'/')-1)) ELSE '' END,
    substr(repo,1,instr(repo,'/')-1),
    'https://github.com/' || repo,
    CASE WHEN instr(url,'https://github.com/' || repo || '/issues/')=1
        THEN substr(url,length('https://github.com/' || repo || '/issues/')+1) ELSE '' END`

func migrateIssues(tx *sql.Tx) error {
	var upgraded bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('issues') WHERE name='external_id')`).Scan(&upgraded); err != nil {
		return err
	}
	if !upgraded {
		if _, err := tx.Exec(`CREATE TABLE issues_new (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            github_id INTEGER,
            title TEXT NOT NULL,
            description TEXT,
            repo TEXT NOT NULL,
            language TEXT,
            tags TEXT,
            url TEXT NOT NULL,
            created_at TIMESTAMP NOT NULL,
            fetched_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
            repo_language TEXT,
            comment_count INTEGER,
            repo_stars INTEGER,
            repo_description TEXT,
            state TEXT DEFAULT 'open',
            closed_at TIMESTAMP,
            last_checked_at TIMESTAMP,
            detected_language TEXT,
            language_confidence REAL DEFAULT 0,
            repo_contributors INTEGER,
            repo_forks INTEGER,
            platform TEXT NOT NULL DEFAULT 'github' CHECK(platform<>'' AND platform=lower(platform)),
            host TEXT NOT NULL DEFAULT 'github.com' CHECK(host<>'' AND host=lower(host)),
            external_id TEXT NOT NULL DEFAULT '',
            project_id TEXT NOT NULL DEFAULT '',
            namespace_id TEXT NOT NULL DEFAULT '',
            namespace TEXT NOT NULL DEFAULT '',
            project_url TEXT NOT NULL DEFAULT '',
            lookup_key TEXT NOT NULL DEFAULT '',
            CHECK (
                (platform='github' AND host='github.com' AND typeof(github_id)='integer'
                    AND (external_id='' OR external_id=CAST(github_id AS TEXT)))
                OR ((platform<>'github' OR host<>'github.com') AND github_id IS NULL AND external_id<>'')
            ),
            CHECK (project_id<>'' OR external_id='')
        )`); err != nil {
			return err
		}

		const oldColumns = `id,github_id,title,description,repo,language,tags,url,created_at,fetched_at,
            repo_language,comment_count,repo_stars,repo_description,state,closed_at,last_checked_at,
            detected_language,language_confidence,repo_contributors,repo_forks`
		if _, err := tx.Exec(`INSERT INTO issues_new (` + oldColumns + `,
                external_id,project_id,namespace_id,namespace,project_url,lookup_key)
            SELECT ` + oldColumns + `,` + githubIdentity + ` FROM issues`); err != nil {
			return err
		}
		if err := replaceTable(tx, "issues"); err != nil {
			return err
		}
	}

	// Additive upgrade for existing catalogues. Leave scores null until
	// the next import so startup never needs to parse every stored label.
	var hasMetadata bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('issues') WHERE name='beginner_score')`).Scan(&hasMetadata); err != nil {
		return err
	}
	if !hasMetadata {
		if _, err := tx.Exec(`ALTER TABLE issues ADD COLUMN beginner_score INTEGER;
            ALTER TABLE issues ADD COLUMN language_hint TEXT`); err != nil {
			return err
		}
	}

	_, err := tx.Exec(`
        -- A shared bug can become private even when every task is closed.
        CREATE TABLE IF NOT EXISTS issue_lookup_withdrawals (
            platform TEXT NOT NULL,
            host TEXT NOT NULL,
            lookup_key TEXT NOT NULL,
            withdrawn_at TEXT NOT NULL,
            PRIMARY KEY (platform,host,lookup_key)
        ) WITHOUT ROWID;

        CREATE UNIQUE INDEX IF NOT EXISTS idx_issue_source ON issues(platform,host,external_id);
        CREATE UNIQUE INDEX IF NOT EXISTS idx_issue_github ON issues(github_id) WHERE github_id IS NOT NULL;
        CREATE INDEX IF NOT EXISTS idx_issue_project ON issues(platform,host,project_id);
        CREATE INDEX IF NOT EXISTS idx_issue_namespace ON issues(platform,host,namespace_id);
        CREATE INDEX IF NOT EXISTS idx_issue_url ON issues(platform,host,url);
        CREATE INDEX IF NOT EXISTS idx_issue_source_check ON issues(platform,host,COALESCE(last_checked_at,fetched_at)) WHERE state='open';
        CREATE INDEX IF NOT EXISTS idx_issues_repo ON issues(repo);
        CREATE INDEX IF NOT EXISTS idx_issue_check ON issues(COALESCE(last_checked_at,fetched_at)) WHERE state='open';
        CREATE INDEX IF NOT EXISTS idx_issue_date ON issues(created_at DESC,id DESC);
        CREATE INDEX IF NOT EXISTS idx_issue_language_date ON issues(LOWER(language),created_at DESC);

        -- Preserve direct GitHub inserts from the old fixtures and tools.
        CREATE TRIGGER IF NOT EXISTS issues_github_insert
        AFTER INSERT ON issues WHEN NEW.external_id=''
        BEGIN
            UPDATE issues SET (external_id,project_id,namespace_id,namespace,project_url,lookup_key) = (
                WITH legacy(issue,project,owner,name,link,number) AS (SELECT ` + githubIdentity + `)
                SELECT issue, COALESCE(NULLIF(NEW.project_id,''),project),
                    COALESCE(NULLIF(NEW.namespace_id,''),owner), COALESCE(NULLIF(NEW.namespace,''),name),
                    COALESCE(NULLIF(NEW.project_url,''),link), COALESCE(NULLIF(NEW.lookup_key,''),number)
                FROM legacy
            ) WHERE id=NEW.id;
        END;
        CREATE TRIGGER IF NOT EXISTS issues_require_identity
        BEFORE UPDATE OF external_id,project_id ON issues WHEN NEW.external_id='' OR NEW.project_id=''
        BEGIN
            SELECT RAISE(ABORT,'missing issue or project identity');
        END;
    `)
	return err
}
