INSERT INTO users (id, email, github_id, created_at, session_digest, session_expires) VALUES
    ('alice', 'alice@example.com', 101, '2025-12-01', zeroblob(32), 2000000000),
    ('bob', 'bob@example.com', 205, '2025-12-02', NULL, NULL);
INSERT INTO user_preferences (
    user_id, languages, frameworks, organizations, issue_age_preference, tag_weights,
    created_at, updated_at, github_username, human_languages, github_activity_fetched_at,
    min_repo_stars, last_active_at
) VALUES
    ('alice', '["Go"]', '["Chi"]', '["sample"]', 90, '{"beginner":2}',
        '2025-12-03', '2026-02-14', 'sample-alice', '["en","cy"]', '2026-02-15', 10, '2026-02-16'),
    ('bob', '["TypeScript"]', '["Svelte"]', '["other"]', 7, '{"starter":3}',
        '2025-12-04', '2026-02-17', 'sample-bob', '["fr"]', '2026-02-18', 1, '2026-02-19');

INSERT INTO issues (
    id, github_id, title, description, repo, language, repo_language, tags, url, created_at,
    fetched_at, comment_count, repo_stars, repo_description, state, closed_at, last_checked_at,
    detected_language, language_confidence, repo_contributors, repo_forks
) VALUES
    (7, 1003, 'Update examples', 'Add a complete example for the router.', 'sample/docs',
        'Go', NULL, '["good first issue"]', 'https://github.com/sample/docs/issues/3',
        '2026-01-01', '2026-01-04', 3, 125, 'Sample documentation', 'open', NULL,
        '2026-02-10', 'en', 0.95, 15, 32),
    (42, 1001, 'Fix navigation', 'Corriger le menu de navigation.', 'sample/site',
        'TypeScript', 'Python', '["help wanted"]', 'https://github.com/sample/site/issues/1',
        '2026-01-02', '2026-01-05', 8, 250, 'Sample website', 'closed', '2026-02-01',
        '2026-02-02', 'fr', 0.89, 21, 43);

-- Preserve both sequences even when the highest allocated IDs no longer exist.
INSERT INTO issues (id, github_id, title, repo, url, created_at, fetched_at)
    VALUES (90, 1002, 'Removed issue', 'sample/site', 'https://github.com/sample/site/issues/2',
        '2026-01-03', '2026-01-06');
INSERT INTO saved_issues (id, user_id, issue_id, preference_score, timestamp) VALUES
    (11, 'alice', 7, 0.8, '2026-01-07'),
    (13, 'alice', 42, 0.6, '2026-01-09'),
    (16, 'bob', 42, 0.4, '2026-01-10'),
    (25, 'bob', 90, 0.2, '2026-01-11');
DELETE FROM saved_issues WHERE id = 25;
DELETE FROM issues WHERE id = 90;

INSERT INTO swipe_history (id, user_id, issue_id, direction, viewed_time, more_info, timestamp) VALUES
    (21, 'alice', 7, 'right', 120, TRUE, '2026-01-07'),
    (24, 'bob', 7, 'left', 15, FALSE, '2026-01-08'),
    (28, 'alice', 42, 'right', 50, FALSE, '2026-01-09'),
    (29, 'bob', 42, 'right', 85, TRUE, '2026-01-10');
INSERT INTO issue_flags (id, user_id, issue_id, reasons, created_at) VALUES
    (31, 'bob', 7, '["wrong_language"]', '2026-01-12'),
    (32, 'alice', 42, '["stale"]', '2026-01-13');

INSERT INTO user_favorites (id, user_id, item_type, item_name, created_at) VALUES
    (51, 'alice', 'repo', 'sample/docs', '2026-01-14'),
    (54, 'bob', 'org', 'sample', '2026-01-15');
INSERT INTO user_blocks (id, user_id, item_type, item_name, created_at) VALUES
    (61, 'alice', 'org', 'other', '2026-01-16'),
    (63, 'bob', 'repo', 'other/demo', '2026-01-17');
INSERT INTO user_known_repos (id, user_id, repo_full_name, relationship, discovered_at) VALUES
    (71, 'alice', 'sample/docs', 'starred', '2026-01-18'),
    (74, 'alice', 'sample/docs', 'contributed', '2026-01-19'),
    (79, 'bob', 'sample/site', 'forked', '2026-01-20');

INSERT INTO github_profile_cache (
    username, avatar_url, languages_json, skills_json, repos_analyzed, prs_found, reviews_found, fetched_at
) VALUES ('sample-alice', 'https://example.com/avatar.png', '["Go"]', '["backend"]', 9, 5, 2, '2026-02-15');
INSERT INTO worker_status (name, last_success) VALUES ('validation', '2026-02-20 13:45:12');
