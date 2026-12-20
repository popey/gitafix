#!/bin/sh
# Run once a day as the service owner, with a dedicated private destination.
set -eu
umask 077
db=${1:?database path required}
dest=${2:?backup directory required}
mkdir -p "$dest"
# The monitor can detect failures before the last good copy goes stale.
cleanup() {
    status=$?
    if [ "$status" -ne 0 ]; then
        touch "$dest/.failed"
    fi
    if [ -n "${tmp:-}" ]; then
        rm -f "$tmp/snapshot.db"
        rmdir "$tmp"
    fi
}
tmp=
trap cleanup EXIT
tmp=$(mktemp -d "$dest/.backup.XXXXXXXX")
# Use a fixed relative path for the SQLite shell's .backup command.
case "$db" in
  /*) ;;
  *) db=$PWD/$db ;;
esac
(cd "$tmp" && sqlite3 -readonly -cmd '.timeout 15000' "$db" '.backup snapshot.db')
test "$(sqlite3 -readonly "$tmp/snapshot.db" 'PRAGMA integrity_check; PRAGMA foreign_key_check;')" = ok
sqlite3 -readonly "$tmp/snapshot.db" 'SELECT count(*) FROM users; SELECT count(*) FROM saved_issues;' >/dev/null
mv "$tmp/snapshot.db" "$dest/gitafix-$(date -u +%F).db"
find "$dest" -maxdepth 1 -type f -name 'gitafix-????-??-??.db' -mtime +13 -delete
rm -f "$dest/.failed"
