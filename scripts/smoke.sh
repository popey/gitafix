#!/bin/sh
# Exercise the built images without contacting GitHub or touching real accounts.
set -eu
tmp=$(mktemp -d)
export APP_UID=$(id -u) APP_GID=$(id -g) DATA_DIR="$tmp/data"
export ISSUE_SOURCES='' GITHUB_TOKEN='' GITLAB_TOKEN='' CODEBERG_TOKEN='' SOURCEHUT_TOKEN=''
export TRUSTED_PROXY_IP='' LEGACY_MIGRATION_UNTIL=''
export API_PORT=15015 WEB_PORT=18088 BIND_IP=127.0.0.1
mkdir "$DATA_DIR"
echo 'services: {backend: {command: ["-serve-only"]}}' > "$tmp/test.yml"
compose() {
  docker compose -p "gitafix-smoke-$$" -f docker-compose.yml -f "$tmp/test.yml" "$@"
}
cleanup() {
  compose down
  rm -rf "$tmp"
}
trap cleanup EXIT
compose up -d --no-build --wait --wait-timeout 90
url=http://127.0.0.1:$WEB_PORT
curl -fsS -D "$tmp/headers" "$url/" -o "$tmp/index"
grep -iq '^content-security-policy:' "$tmp/headers"
grep -q '/assets/' "$tmp/index"
curl -fsS "$url/api/health" | grep -q '"status":"ok"'
curl -fsS "$url/api/config" >/dev/null
test "$(curl -sS -o /dev/null -w '%{http_code}' -H 'X-Gitafix: 1' "$url/api/saved")" = 401
sh scripts/backup.sh "$DATA_DIR/gitafix.db" "$tmp/backups"
