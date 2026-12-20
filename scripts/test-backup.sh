#!/bin/bash
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export HOME="$tmp" PATH="$tmp:$PATH"
# Exercise the SSH commands against a disposable home.
cat > "$tmp/ssh" <<'EOF'
#!/bin/bash
exec sh -c "${!#}"
EOF
chmod +x "$tmp/ssh"
base=$HOME/.local/share/gitafix/backups
sqlite3 "$tmp/source.db" 'create table users(id text); create table saved_issues(id int); insert into users values("test");'
if sh scripts/backup.sh "$tmp/missing.db" "$base/daily" 2>/dev/null; then exit 1; fi
test -f "$base/daily/.failed"
sh scripts/backup.sh "$tmp/source.db" "$base/daily"
test ! -e "$base/daily/.failed"
pull() { python3 scripts/pull-backup.py testhost "$tmp/copies"; }
pull
test -e "$base/offsite.ok"
zstd -dc "$tmp"/copies/*.zst > "$tmp/restore.db"
cmp "$base"/daily/*.db "$tmp/restore.db"
test "$(sqlite3 "$tmp/restore.db" 'select id from users')" = test
touch -d '2 days ago' "$base"/daily/*.db
if pull 2>/dev/null; then echo 'Accepted stale snapshot'; exit 1; fi
echo 'Compressed restore and stale snapshot checks passed'
