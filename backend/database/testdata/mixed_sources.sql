-- Load after upgrading github.sql. Both GitLab hosts reuse the native
-- GitHub ID 1001. Tracker numbers are local to a tracker, so the adapter
-- encodes the pair as a single opaque external key.
INSERT INTO issues (
    platform, host, external_id, project_id, namespace_id, namespace,
    repo, project_url, lookup_key, url, title, created_at, repo_stars
) VALUES
    ('gitlab', 'gitlab.com', '1001', '42', '5', 'sample', 'sample/site',
        'https://gitlab.com/sample/site', '1', 'https://gitlab.com/sample/site/-/issues/1',
        'First project', '2026-02-01', 10),
    ('gitlab', 'mirror.example.org', '1001', '42', '5', 'sample', 'sample/site',
        'https://mirror.example.org/sample/site', '1', 'https://mirror.example.org/sample/site/-/issues/1',
        'Mirrored path', '2026-02-01', 0),
    ('sourcehut', 'todo.sr.ht', '["tracker:a",1]', 'tracker:a', '', '', '~sample/a',
        'https://todo.sr.ht/~sample/a', '1', 'https://todo.sr.ht/~sample/a/1',
        'First tracker', '2026-02-01', NULL),
    ('sourcehut', 'todo.sr.ht', '["tracker:b",1]', 'tracker:b', '', '', '~sample/b',
        'https://todo.sr.ht/~sample/b', '1', 'https://todo.sr.ht/~sample/b/1',
        'Second tracker', '2026-02-01', NULL);
INSERT INTO saved_issues (user_id, issue_id)
    SELECT 'alice', id FROM issues WHERE github_id IS NULL;
INSERT INTO swipe_history (user_id, issue_id, direction)
    SELECT 'bob', id, 'left' FROM issues WHERE github_id IS NULL;
INSERT INTO issue_flags (user_id, issue_id, reasons)
    SELECT 'bob', id, '["stale"]' FROM issues WHERE platform='sourcehut';
