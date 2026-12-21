package database

import (
	"log"
	"strings"
)

func RunMigrations() error {
	migrations := []string{
		`CREATE TABLE IF NOT EXISTS issues (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			github_id INTEGER UNIQUE NOT NULL,
			title TEXT NOT NULL,
			description TEXT,
			repo TEXT NOT NULL,
			language TEXT,
			tags TEXT,
			url TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL,
			fetched_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			email TEXT UNIQUE,
			github_id INTEGER UNIQUE,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`ALTER TABLE users ADD COLUMN session_digest BLOB`,
		`ALTER TABLE users ADD COLUMN session_expires INTEGER`,
		`CREATE UNIQUE INDEX IF NOT EXISTS users_session ON users(session_digest) WHERE session_digest IS NOT NULL`,
		`CREATE TABLE IF NOT EXISTS user_preferences (
			user_id TEXT PRIMARY KEY,
			languages TEXT DEFAULT '[]',
			frameworks TEXT DEFAULT '[]',
			organizations TEXT DEFAULT '[]',
			issue_age_preference INTEGER DEFAULT 30,
			tag_weights TEXT DEFAULT '{}',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS swipe_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL,
			issue_id INTEGER NOT NULL,
			direction TEXT NOT NULL,
			viewed_time INTEGER DEFAULT 0,
			more_info BOOLEAN DEFAULT FALSE,
			timestamp TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
			FOREIGN KEY (issue_id) REFERENCES issues(id)
		)`,
		`CREATE TABLE IF NOT EXISTS saved_issues (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL,
			issue_id INTEGER NOT NULL,
			preference_score REAL DEFAULT 0.0,
			timestamp TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, issue_id),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
			FOREIGN KEY (issue_id) REFERENCES issues(id)
		)`,
		// Create indexes for performance
		`CREATE INDEX IF NOT EXISTS idx_swipe_history_user ON swipe_history(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_saved_issues_user ON saved_issues(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_issues_repo ON issues(repo)`,
		// Add metadata columns to issues table
		// Preserve the original language when a task uses another language.
		`ALTER TABLE issues ADD COLUMN repo_language TEXT`,
		`ALTER TABLE issues ADD COLUMN comment_count INTEGER DEFAULT 0`,
		`ALTER TABLE issues ADD COLUMN repo_stars INTEGER DEFAULT 0`,
		`ALTER TABLE issues ADD COLUMN repo_description TEXT`,
		// Add state tracking for issue validation
		`ALTER TABLE issues ADD COLUMN state TEXT DEFAULT 'open'`,
		`ALTER TABLE issues ADD COLUMN closed_at TIMESTAMP`,
		`ALTER TABLE issues ADD COLUMN last_checked_at TIMESTAMP`,
		// Add github_username to user_preferences
		`ALTER TABLE user_preferences ADD COLUMN github_username TEXT`,
		// Create github_profile_cache table for caching GitHub lookups
		`CREATE TABLE IF NOT EXISTS github_profile_cache (
			username TEXT PRIMARY KEY,
			avatar_url TEXT,
			languages_json TEXT DEFAULT '[]',
			skills_json TEXT DEFAULT '[]',
			repos_analyzed INTEGER DEFAULT 0,
			prs_found INTEGER DEFAULT 0,
			reviews_found INTEGER DEFAULT 0,
			fetched_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_github_profile_cache_fetched ON github_profile_cache(fetched_at)`,
		// Human language detection for issue filtering
		`ALTER TABLE issues ADD COLUMN detected_language TEXT`,
		`ALTER TABLE issues ADD COLUMN language_confidence REAL DEFAULT 0`,
		// Human languages preference for filtering issues by written language
		`ALTER TABLE user_preferences ADD COLUMN human_languages TEXT DEFAULT '["en"]'`,
		// Contributor count for repos (useful metric for card display)
		`ALTER TABLE issues ADD COLUMN repo_contributors INTEGER DEFAULT 0`,
		// Fork count for repos
		`ALTER TABLE issues ADD COLUMN repo_forks INTEGER DEFAULT 0`,
		// Track repos the user knows about (starred, contributed to, etc.)
		`CREATE TABLE IF NOT EXISTS user_known_repos (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL,
			repo_full_name TEXT NOT NULL,
			relationship TEXT NOT NULL,
			discovered_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, repo_full_name, relationship),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_user_known_repos_user ON user_known_repos(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_user_known_repos_repo ON user_known_repos(repo_full_name)`,
		// Track when we last fetched a user's GitHub activity
		`ALTER TABLE user_preferences ADD COLUMN github_activity_fetched_at TIMESTAMP`,
		// Minimum repo stars filter (0 = no filter)
		`ALTER TABLE user_preferences ADD COLUMN min_repo_stars INTEGER DEFAULT 0`,
		// Track when user last visited/used the app (for deciding whether to refresh GitHub data)
		`ALTER TABLE user_preferences ADD COLUMN last_active_at TIMESTAMP`,
		// User favorites - repos/orgs the user wants to see more of
		`CREATE TABLE IF NOT EXISTS user_favorites (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL,
			item_type TEXT NOT NULL,
			item_name TEXT NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, item_type, item_name),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_user_favorites_user ON user_favorites(user_id)`,
		// User blocks - repos/orgs the user never wants to see
		`CREATE TABLE IF NOT EXISTS user_blocks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL,
			item_type TEXT NOT NULL,
			item_name TEXT NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, item_type, item_name),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_user_blocks_user ON user_blocks(user_id)`,
		// Issue flags - user reports of inappropriate issues (admin-only visibility)
		`CREATE TABLE IF NOT EXISTS issue_flags (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL,
			issue_id INTEGER NOT NULL,
			reasons TEXT NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, issue_id),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
			FOREIGN KEY (issue_id) REFERENCES issues(id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_issue_flags_issue ON issue_flags(issue_id)`,
		`CREATE INDEX IF NOT EXISTS idx_swipes_issue_direction ON swipe_history(issue_id,direction)`,
		`CREATE INDEX IF NOT EXISTS idx_saved_issue ON saved_issues(issue_id)`,
		`CREATE INDEX IF NOT EXISTS idx_issue_check ON issues(COALESCE(last_checked_at,fetched_at)) WHERE state='open'`,
		`CREATE TABLE IF NOT EXISTS worker_status(name TEXT PRIMARY KEY,last_success TIMESTAMP NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_issue_date ON issues(created_at DESC,id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_issue_language_date ON issues(LOWER(language),created_at DESC)`,
	}

	for _, migration := range migrations {
		_, err := DB.Exec(migration)
		if err != nil {
			// Ignore "duplicate column" errors from ALTER TABLE
			if strings.Contains(migration, "ALTER TABLE") && strings.Contains(err.Error(), "duplicate column") {
				continue
			}
			log.Printf("Migration failed: %v\nSQL: %s", err, migration)
			return err
		}
	}

	log.Println("Database migrations completed successfully")
	return nil
}
