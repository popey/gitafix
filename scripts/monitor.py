#!/usr/bin/env python3
"""Check site availability, feed freshness and verified backups from cron."""
import argparse
import json
import os
from pathlib import Path
import smtplib
import sqlite3
import ssl
import subprocess
import syslog
import time
from email.message import EmailMessage


def website(url):
    for path, marker in (("/", "/assets/"), ("/api/health", '"status":"ok"')):
        result = subprocess.run(["curl", "--max-time", "12", "--retry", "1", "-fsS", url + path],
                                capture_output=True, timeout=30)
        if result.returncode or marker.encode() not in result.stdout:
            raise ValueError("unexpected response")


def workers(path):
    db = sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True)
    try:
        stale = db.execute("""
          SELECT EXISTS(SELECT 1 FROM issues WHERE state='open'
            AND COALESCE(last_checked_at,fetched_at)<datetime('now','-24 hours'))
          AND NOT EXISTS(SELECT 1 FROM worker_status WHERE name='validation'
            AND last_success >= datetime('now','-45 minutes'))
        """).fetchone()[0]
        # Look for actual feed additions, even if the search API returned success.
        fresh = db.execute("""
          SELECT fetched_at >= datetime('now','-13 hours')
          FROM issues ORDER BY id DESC LIMIT 1
        """).fetchone()
    finally:
        db.close()
    problems = []
    if stale:
        problems.append("No successful validation in 45 minutes with issues waiting")
    if not fresh or not fresh[0]:
        problems.append("No new issues ingested in 13 hours")
    return problems


def checks(base, url, offsite, site_only=False):
    problems = []
    try:
        website(url)
    except (OSError, ValueError, subprocess.TimeoutExpired):
        problems.append("Public frontend or health endpoint unavailable")
    if site_only:
        return problems
    try:
        problems.extend(workers(base / "data/gitafix.db"))
    except sqlite3.Error:
        problems.append("Worker status database unreadable")
    backups = base / "backups"
    latest = max((backups / "daily").glob("gitafix-????-??-??.db"), default=None)
    if not latest or not latest.stat().st_size or time.time() - latest.stat().st_mtime > 27 * 3600:
        problems.append("Daily SQLite backup missing or older than 27 hours")
    if (backups / "daily/.failed").exists():
        problems.append("Last SQLite backup failed")
    marker = backups / "offsite.ok"
    if offsite and (not marker.exists() or time.time() - marker.stat().st_mtime > 36 * 3600):
        problems.append("No off-site snapshot confirmed in 36 hours")
    return problems


def send(config, body):
    mail = EmailMessage()
    mail["Subject"] = "Gitafix monitoring update"
    mail["From"] = config["SMTP_FROM"]
    mail["To"] = config["SMTP_TO"]
    mail.set_content(body)
    with smtplib.SMTP(config["SMTP_HOST"], int(config.get("SMTP_PORT", 587)), timeout=15) as smtp:
        smtp.starttls(context=ssl.create_default_context())
        smtp.login(config["SMTP_USER"], config["SMTP_PASSWORD"])
        smtp.send_message(mail)


def update(base, problems, config):
    state = base / "monitor.json"
    old = json.loads(state.read_text()) if state.exists() else {}
    message = "\n".join(problems) or "All checks passed"
    changed = old.get("problems") != problems
    if changed:
        syslog.syslog(syslog.LOG_ERR if problems else syslog.LOG_INFO, message)
    pending = old.get("pending", False) or (changed and bool(problems or old.get("problems")))
    if pending and config.get("SMTP_ENABLED") == "true":
        try:
            send(config, message)
            pending = False
        except (OSError, ValueError, KeyError, smtplib.SMTPException):
            syslog.syslog(syslog.LOG_ERR, "SMTP alert delivery failed")
    else:
        pending = bool(problems and pending)
    tmp = state.with_suffix(".tmp")
    tmp.write_text(json.dumps(dict(checked=int(time.time()), problems=problems, pending=pending)) + "\n")
    tmp.replace(state)
    return bool(problems or pending)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("base", type=Path)
    parser.add_argument("url")
    parser.add_argument("--offsite", action="store_true")
    parser.add_argument("--site-only", action="store_true")
    parser.add_argument("--env", type=Path)
    args = parser.parse_args()
    os.umask(0o077)
    syslog.openlog("gitafix-monitor")
    config = {}
    if args.env:
        for line in args.env.read_text().splitlines():
            key, _, value = line.partition("=")
            if key.startswith("SMTP_"):
                config[key] = value.strip().strip("\"'")
    problems = checks(args.base, args.url.rstrip("/"), args.offsite, args.site_only)
    return int(update(args.base, problems, config))


if __name__ == "__main__":
    raise SystemExit(main())
