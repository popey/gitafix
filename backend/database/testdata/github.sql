INSERT INTO users (id, session_digest, session_expires) VALUES
    ('alice', zeroblob(32), 2000000000),
    ('bob', NULL, NULL);
INSERT INTO user_preferences (user_id, languages, min_repo_stars) VALUES
    ('alice', '["Go"]', 10),
    ('bob', '["TypeScript"]', 1);

INSERT INTO issues (id, github_id, title, repo, language, repo_language, url, created_at, state, closed_at) VALUES
    (7, 1003, 'Update examples', 'sample/docs', 'Go', NULL,
        'https://github.com/sample/docs/issues/3', '2026-01-01', 'open', NULL),
    (42, 1001, 'Fix navigation', 'sample/site', 'TypeScript', 'Python',
        'https://github.com/sample/site/issues/1', '2026-01-02', 'closed', '2026-02-01'),
    (90, 1002, 'Removed issue', 'sample/site', 'Python', 'Python',
        'https://github.com/sample/site/issues/2', '2026-01-03', 'closed', '2026-02-02');
-- A rebuild must preserve the sequence even when the largest ID was deleted.
DELETE FROM issues WHERE id = 90;

INSERT INTO saved_issues (id, user_id, issue_id) VALUES
    (11, 'alice', 7),
    (13, 'alice', 42),
    (16, 'bob', 42);
INSERT INTO swipe_history (id, user_id, issue_id, direction) VALUES
    (21, 'alice', 7, 'right'),
    (24, 'bob', 7, 'left'),
    (28, 'alice', 42, 'right'),
    (29, 'bob', 42, 'right');
INSERT INTO issue_flags (id, user_id, issue_id, reasons) VALUES
    (31, 'bob', 7, '["wrong_language"]'),
    (32, 'alice', 42, '["stale"]');

INSERT INTO user_favorites (id, user_id, item_type, item_name) VALUES
    (51, 'alice', 'repo', 'sample/docs'),
    (54, 'bob', 'org', 'sample');
INSERT INTO user_blocks (id, user_id, item_type, item_name) VALUES
    (61, 'alice', 'org', 'other'),
    (63, 'bob', 'repo', 'other/demo');
INSERT INTO user_known_repos (id, user_id, repo_full_name, relationship) VALUES
    (71, 'alice', 'sample/docs', 'starred'),
    (74, 'alice', 'sample/docs', 'contributed'),
    (79, 'bob', 'sample/site', 'forked');
