import sqlite3
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import monitor


class MonitoringTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        self.db = self.base / "data/gitafix.db"
        self.db.parent.mkdir()
        self.daily = self.base / "backups/daily"
        self.daily.mkdir(parents=True)
        (self.daily / "gitafix-2026-01-01.db").write_bytes(b"test")
        db = sqlite3.connect(self.db)
        self.addCleanup(db.close)
        db.executescript("""
          CREATE TABLE issues(id INTEGER PRIMARY KEY, state TEXT, last_checked_at TEXT, fetched_at TEXT);
          CREATE TABLE worker_status(name TEXT, last_success TEXT);
          INSERT INTO issues VALUES(1,'open',NULL,datetime('now','-2 days'));
          INSERT INTO issues VALUES(2,'open',NULL,CURRENT_TIMESTAMP);
          INSERT INTO worker_status VALUES('validation',CURRENT_TIMESTAMP);
        """)
        self.conn = db

    @patch("monitor.website")
    def test_site_backup_and_workers(self, site):
        self.assertEqual(monitor.checks(self.base, "", False), [])
        self.assertEqual(len(monitor.checks(self.base, "", True)), 1)
        (self.base / "backups/offsite.ok").touch()
        (self.daily / ".failed").touch()
        self.conn.executescript("DELETE FROM issues WHERE id=2; DELETE FROM worker_status;")
        site.side_effect = ValueError()
        self.assertEqual(len(monitor.checks(self.base, "", True)), 4)
        self.conn.executescript("UPDATE issues SET state='closed';")
        self.assertEqual(len(monitor.workers(self.db)), 1)

    def migrate(self):
        self.conn.executescript("""
          ALTER TABLE issues ADD COLUMN platform TEXT DEFAULT 'github';
          ALTER TABLE issues ADD COLUMN host TEXT DEFAULT 'github.com';
          CREATE TABLE source_worker_status(
            platform TEXT, host TEXT, enabled INTEGER DEFAULT 1,
            enabled_since TEXT DEFAULT CURRENT_TIMESTAMP, discovery_result TEXT,
            discovery_success TEXT, last_addition TEXT, validation_result TEXT,
            validation_progress TEXT, pending INTEGER DEFAULT 0);
        """)

    def register(self):
        self.migrate()
        self.conn.executescript("""
          INSERT INTO worker_status VALUES('source_workers',CURRENT_TIMESTAMP);
          INSERT INTO source_worker_status(
            platform,host,enabled_since,discovery_success,last_addition,validation_progress)
          VALUES ('github','github.com',datetime('now','-2 days'),
                  CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP),
                 ('gitlab','gitlab.com',datetime('now','-2 days'),
                  CURRENT_TIMESTAMP,NULL,NULL);
        """)

    def test_upgrade_and_empty_registration(self):
        self.migrate()
        # Migrated by a CLI invocation, before a scheduler has started.
        self.conn.executescript("""
          UPDATE issues SET platform='gitlab',host='gitlab.com' WHERE id=2;
          DELETE FROM worker_status;
        """)
        problems = monitor.workers(self.db)
        self.assertEqual(len(problems), 2)
        self.assertTrue(all('github' in problem for problem in problems))
        self.conn.executescript("""
          INSERT INTO worker_status VALUES('source_workers',CURRENT_TIMESTAMP);
        """)
        self.assertEqual(monitor.workers(self.db), [])

    def test_stalled_source_live_queue_and_recovery(self):
        self.register()
        self.conn.executescript("""
          UPDATE source_worker_status SET discovery_success=datetime('now','-14 hours'),
            discovery_result='partial', validation_result='deferred' WHERE platform='gitlab';
          INSERT INTO issues VALUES(3,'open',NULL,datetime('now','-2 days'),'gitlab','gitlab.com');
        """)
        # A row became due after the last snapshot of zero pending issues.
        problems = monitor.workers(self.db)
        self.assertEqual(len(problems), 2)
        self.assertTrue(all('gitlab (gitlab.com)' in problem for problem in problems))
        self.assertIn('partial', problems[0])
        self.assertIn('deferred', problems[1])
        self.conn.executescript("""
          UPDATE source_worker_status SET discovery_success=CURRENT_TIMESTAMP,
            discovery_result='complete', pending=1 WHERE platform='gitlab';
          UPDATE issues SET last_checked_at=CURRENT_TIMESTAMP WHERE id=3;
        """)
        # No volume requirement for a quiet source, no stale snapshot alert.
        self.assertEqual(monitor.workers(self.db), [])
        self.conn.executescript("""
          UPDATE issues SET last_checked_at=NULL WHERE id=3;
          UPDATE source_worker_status SET validation_progress=CURRENT_TIMESTAMP,
            validation_result='partial' WHERE platform='gitlab';
        """)
        self.assertEqual(monitor.workers(self.db), [])

    def test_github_volume_and_disabled_sources(self):
        self.register()
        self.conn.executescript("""
          UPDATE source_worker_status SET last_addition=datetime('now','-14 hours'),
            discovery_result='complete' WHERE platform='github';
          INSERT INTO issues VALUES(3,'open',NULL,CURRENT_TIMESTAMP,'gitlab','gitlab.com');
        """)
        self.assertEqual(monitor.workers(self.db), ['github (github.com) has no new issues in 13 hours'])
        self.conn.executescript("""
          UPDATE source_worker_status SET enabled=0,discovery_success=NULL,
            validation_progress=NULL WHERE platform='github';
        """)
        self.assertEqual(monitor.workers(self.db), [])

    def test_initial_grace_and_missing_polls(self):
        self.register()
        self.conn.executescript("""
          UPDATE source_worker_status SET enabled_since=CURRENT_TIMESTAMP,
            discovery_success=NULL, validation_progress=NULL WHERE platform='github';
        """)
        self.assertEqual(monitor.workers(self.db), [])
        self.conn.executescript("""
          UPDATE source_worker_status SET enabled_since=datetime('now','-1 hour')
            WHERE platform='github';
        """)
        self.assertEqual(len(monitor.workers(self.db)), 1)
        self.conn.executescript("""
          UPDATE source_worker_status SET enabled_since=datetime('now','-14 hours')
            WHERE platform='github';
        """)
        self.assertEqual(len(monitor.workers(self.db)), 2)

    @patch("monitor.syslog.syslog")
    @patch("monitor.send")
    def test_opt_in_retry_dedup_and_recovery(self, send, log):
        alert = ["Site unavailable"]
        conf = {"SMTP_ENABLED": "true"}
        monitor.update(self.base, alert, {})
        send.assert_not_called()
        send.side_effect = OSError()
        self.assertTrue(monitor.update(self.base, alert, conf))
        send.side_effect = None
        monitor.update(self.base, alert, conf)
        monitor.update(self.base, alert, conf)
        self.assertEqual(send.call_count, 2)
        self.assertFalse(monitor.update(self.base, [], conf))
        send.assert_called_with(conf, "All checks passed")


if __name__ == "__main__":
    unittest.main()
