#!/bin/sh
# Run once a day as the service owner, with a dedicated private destination.
set -eu
umask 077
db=${1:?database path required}
dest=${2:?backup directory required}
mkdir -p "$dest"
tmp=$(mktemp -d "$dest/.backup.XXXXXXXX")
trap 'rm -f "$tmp/snapshot.db"; rmdir "$tmp"' EXIT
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
