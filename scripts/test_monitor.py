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
