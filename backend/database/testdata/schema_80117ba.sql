-- Frozen schema from a fresh install at 80117ba, with formatting adjusted.
-- Keep this independent of subsequent changes to RunMigrations.

CREATE TABLE github_profile_cache (
    username TEXT PRIMARY KEY,
    avatar_url TEXT,
    languages_json TEXT DEFAULT '[]',
    skills_json TEXT DEFAULT '[]',
    repos_analyzed INTEGER DEFAULT 0,
    prs_found INTEGER DEFAULT 0,
    reviews_found INTEGER DEFAULT 0,
    fetched_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE issue_flags (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    issue_id INTEGER NOT NULL,
    reasons TEXT NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, issue_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (issue_id) REFERENCES issues(id)
);

CREATE TABLE issues (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    github_id INTEGER UNIQUE NOT NULL,
    title TEXT NOT NULL,
    description TEXT,
    repo TEXT NOT NULL,
    language TEXT,
    tags TEXT,
    url TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL,
    fetched_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    repo_language TEXT,
    comment_count INTEGER DEFAULT 0,
    repo_stars INTEGER DEFAULT 0,
    repo_description TEXT,
    state TEXT DEFAULT 'open',
    closed_at TIMESTAMP,
    last_checked_at TIMESTAMP,
    detected_language TEXT,
    language_confidence REAL DEFAULT 0,
    repo_contributors INTEGER DEFAULT 0,
    repo_forks INTEGER DEFAULT 0
);

CREATE TABLE saved_issues (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    issue_id INTEGER NOT NULL,
    preference_score REAL DEFAULT 0.0,
    timestamp TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, issue_id),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (issue_id) REFERENCES issues(id)
);

CREATE TABLE swipe_history (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    issue_id INTEGER NOT NULL,
    direction TEXT NOT NULL,
    viewed_time INTEGER DEFAULT 0,
    more_info BOOLEAN DEFAULT FALSE,
    timestamp TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (issue_id) REFERENCES issues(id)
);

CREATE TABLE user_blocks (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    item_type TEXT NOT NULL,
    item_name TEXT NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, item_type, item_name),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE user_favorites (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    item_type TEXT NOT NULL,
    item_name TEXT NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, item_type, item_name),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE user_known_repos (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    repo_full_name TEXT NOT NULL,
    relationship TEXT NOT NULL,
    discovered_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(user_id, repo_full_name, relationship),
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE user_preferences (
    user_id TEXT PRIMARY KEY,
    languages TEXT DEFAULT '[]',
    frameworks TEXT DEFAULT '[]',
    organizations TEXT DEFAULT '[]',
    issue_age_preference INTEGER DEFAULT 30,
    tag_weights TEXT DEFAULT '{}',
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    github_username TEXT,
    human_languages TEXT DEFAULT '["en"]',
    github_activity_fetched_at TIMESTAMP,
    min_repo_stars INTEGER DEFAULT 0,
    last_active_at TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE users (
    id TEXT PRIMARY KEY,
    email TEXT UNIQUE,
    github_id INTEGER UNIQUE,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    session_digest BLOB,
    session_expires INTEGER
);

CREATE TABLE worker_status (
    name TEXT PRIMARY KEY,
    last_success TIMESTAMP NOT NULL
);

CREATE INDEX idx_github_profile_cache_fetched ON github_profile_cache(fetched_at);
CREATE INDEX idx_issue_check ON issues(COALESCE(last_checked_at,fetched_at)) WHERE state='open';
CREATE INDEX idx_issue_date ON issues(created_at DESC,id DESC);
CREATE INDEX idx_issue_flags_issue ON issue_flags(issue_id);
CREATE INDEX idx_issue_language_date ON issues(LOWER(language),created_at DESC);
CREATE INDEX idx_issues_repo ON issues(repo);
CREATE INDEX idx_saved_issue ON saved_issues(issue_id);
CREATE INDEX idx_saved_issues_user ON saved_issues(user_id);
CREATE INDEX idx_swipe_history_user ON swipe_history(user_id);
CREATE INDEX idx_swipes_issue_direction ON swipe_history(issue_id,direction);
CREATE INDEX idx_user_blocks_user ON user_blocks(user_id);
CREATE INDEX idx_user_favorites_user ON user_favorites(user_id);
CREATE INDEX idx_user_known_repos_repo ON user_known_repos(repo_full_name);
CREATE INDEX idx_user_known_repos_user ON user_known_repos(user_id);
CREATE UNIQUE INDEX users_session ON users(session_digest) WHERE session_digest IS NOT NULL;
