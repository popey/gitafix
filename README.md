# gitafix

> Tinder for open source issues - swipe to find your next open source contribution

gitafix helps developers discover beginner-friendly issues from GitHub and optionally GitLab.com, Codeberg and Launchpad through a card-based swipe interface. Swipe right to save issues you want to tackle, left to skip. No decision paralysis - just quick binary choices.

## Features

- **Swipe interface** - Inspired by Reigns, one card at a time with gesture-based decisions
- **Touch & mouse support** - Drag to swipe, tap to expand, or use keyboard arrows
- **Personalized onboarding** - Set your skills, languages, and frameworks
- **GitHub integration** - Add your username to prioritize issues from repos you know
- **Smart issue serving** - Diversity algorithm ensures variety across repos
- **Language filtering** - Filter by programming language AND human language (English, Spanish, etc.)
- **Saved issues** - Build a queue of issues to work on
- **Favorites & blocks** - Heart repos you love, block ones you don't want to see
- **Mobile-first** - Designed for phones, works great on desktop too

## Tech Stack

**Backend:**
- Go with Chi router
- SQLite database
- GitHub, GitLab.com, Codeberg and Launchpad REST APIs

**Frontend:**
- Svelte 5
- Vite
- CSS (no framework)

**Infrastructure:**
- Docker & Docker Compose

## Quick Start

### Development

Use Go with CGO and a C compiler, Node.js 26 and npm. From the repository root,
run these commands in separate terminals.

```sh
CONFIG_PATH=../config.json DATABASE_PATH=../data/gitafix.db go run -C backend .
```

```sh
npm --prefix frontend ci
npm --prefix frontend run dev
```

Open http://127.0.0.1:8088. Vite proxies /api to port 5010.
The backend fetches public issues in the background on first run.

### Docker

Use a recent Docker Engine and Compose v2 with health check start intervals.
From the repository root, create a private data directory writable by the
backend user and run the stack.

```sh
mkdir -p data
chmod 700 data
APP_UID=$(id -u) APP_GID=$(id -g) docker compose up -d --build --wait
```

Open http://127.0.0.1:8088. The frontend proxies /api to the backend.
Both published ports default to loopback. For deployment, serve the site
over HTTPS, set `BIND_IP` to a private interface if necessary and limit
inbound access to the reverse proxy. If it routes /api directly to port
5015, have it overwrite X-Real-IP and set `TRUSTED_PROXY_IP` to its exact
source IP. Only trust verified client addresses from upstream proxies.
Keep the environment file private. Set `APP_UID` and `APP_GID` to an
unprivileged account with access to `DATA_DIR` (defaults to ./data).

### Operations

- Check the images with `docker compose build && sh scripts/smoke.sh`.
  This needs sqlite3, curl and two free loopback ports (15015 and 18088).
- Monitor /api/health and Docker health status. Check the workers independently
  with `sqlite3 -readonly data/gitafix.db 'SELECT * FROM source_worker_status'`.
  For stalled sources, inspect backend logs and the provider's quota.
  Every ten minutes the worker checks up to 100 issues, splitting capacity
  between recent and older issues. Fresh searches run every six hours.
  Hourly reports reuse 31 daily slots.
- Schedule `scripts/backup.sh data/gitafix.db /private/path/to/backups`
  daily. It checks integrity and foreign keys before rotating snapshots
  after 14 days. Keep an encrypted copy off-host and test restores periodically.
- Before upgrades, record the current image tags, Compose configuration and
  data path. Stop writes, take a final snapshot and restore it to a new private
  directory with `sqlite3 new/gitafix.db ".restore /path/to/snapshot.db"`.
  Verify integrity and account, save and issue counts. Start both new images
  against the copy with `RELEASE_TAG` and `DATA_DIR` set. Check the site,
  API and logs before resuming writes. To roll back, stop the new stack and
  start the previous configuration, images and original database together.
  Preserve and reconcile any newer writes before switching back.

### Upgrading issue storage

The catalogue identifies an issue by `(platform, host, external_id)` and a
project by `(platform, host, project_id)`. Treat these IDs as opaque strings.
A tracker with local ticket numbers can encode its tracker ID and ticket
number together, for example `["tracker:a",1]`. The display path (`repo`),
namespace, web links and lookup coordinates can change independently.
Saves, swipes and flags still reference the local integer `id`.

Existing rows become GitHub.com issues. Their numeric `github_id` is also
returned as a string in `external_id`. Other sources omit `github_id`.
Older databases lack repository and owner IDs. Gitafix gives those rows
provisional, case-insensitive `path:` keys and resolves matching keys
when GitHub supplies verified repository metadata. GitHub remains the
default source.

The first startup rebuilds the issues table and indexes in a transaction.
Rehearse on a private restore and allow space for the old and new tables,
indexes, SQLite journal and snapshots. Check the migration time before
scheduling downtime. The database file can retain reusable free space.
Stop writes and take a verified snapshot before upgrading.

Each table rebuild checks its incoming and outgoing foreign keys. A broken
reference rolls back the upgrade and identifies the table and row ID.
Ordinary restarts leave existing orphaned rows untouched. Run
`PRAGMA foreign_key_check` on a private copy to investigate them.

**Rollback requires the pre-upgrade snapshot.** Older binaries assume
every issue has a GitHub ID. If rollback is necessary, stop both services
and preserve the entire migrated data directory for reconciling newer
writes. Restore the final pre-upgrade snapshot into a new private directory.

```sh
set -eu
umask 077
rollback=$(mktemp -d /private/path/to/rollback.XXXXXX)
sqlite3 -bail "$rollback/gitafix.db" ".restore /private/path/to/pre-upgrade.db"
sqlite3 -readonly "$rollback/gitafix.db" 'PRAGMA integrity_check; PRAGMA foreign_key_check;
  SELECT count(*) FROM users; SELECT count(*) FROM issues;
  SELECT count(*) FROM saved_issues; SELECT count(*) FROM swipe_history;
  SELECT count(*) FROM issue_flags;'
```

Expect `ok`, no foreign key errors and the same five counts as at cutover.
Give the backend user access to the restored directory. Restore the previous
Compose configuration and image tags, set `DATA_DIR` to this directory and
verify the old stack privately before resuming traffic. Reconcile any writes
since the snapshot before reopening the site.

### GitHub access

A token is optional. For higher rate limits, export GITHUB_TOKEN for the
Go process or copy .env.example to .env for Compose. Use an expiring
read-only token limited to public data. Never grant private repository access.

### Private issue source settings

Leave `ISSUE_SOURCES` unset or empty for GitHub alone. An explicit JSON
array replaces the default. Use `[]` to stop
all outbound source requests, including profile lookups, without deleting
cached issues or saves. `-serve-only` also suppresses these requests.

Set this in the backend environment or a private Compose `.env`. Keep
operator settings out of the public `config.json`. Only platform IDs and
display names from the configured sources appear in `/api/config`. This
also applies in `-serve-only` mode, which serves cached issues without
contacting providers. With `[]`, discovery is empty.

```dotenv
ISSUE_SOURCES='[{"platform":"github","requests_per_minute":300,"timeout_seconds":20}]'
```

Each source gets a separate rolling one-minute budget, including redirects.
The default is 600 requests for GitHub and 60 for other services. Choose
3 to 1,200 requests per minute for GitHub, or 1 to 1,200 for other services.
A GitHub search, repository lookup and contributor count take three requests
before any redirects. Keep room for validation and concurrent profile lookups.
The timeout is 1 to 60 seconds (default 30).
Existing GitHub quota reserves and shorter validation deadlines still apply.
An HTTP 429 pauses issue requests to the affected service for the requested
retry delay (one minute by default, capped at one hour). A source with no
cached rows gets its own startup search. Discovery and validation run
independently for each active adapter.

At low request budgets, GitHub discovery waits for local capacity between
metadata calls. Each search page has a 30-minute deadline. Between pages,
the worker checks the local budget and GitHub search reserve before advancing.
It resumes the untouched page after the reset with a small random delay.
The search reserve does not pause validation.
If a retry makes no progress it waits for the normal discovery interval.
An upstream throttle ends the current batch. The next scheduled run continues
with the remaining pages, and the interrupted sweep stays marked deferred.
Restarting the server resets the in-memory position to the first page.

Authenticated issue refreshes check repository visibility. PR activity searches
use anonymous access because those results omit repository visibility.

#### GitLab.com (opt-in)

To keep GitHub and add GitLab.com, replace the example project ID with the
numeric ID of a public project you approve. Use one GitLab entry with 1 to
100 distinct IDs, each written as a JSON string. Omit the GitHub entry to
run GitLab alone.

```dotenv
ISSUE_SOURCES='[{"platform":"github"},{"platform":"gitlab","seeds":[{"id":"123","language_hint":"Go"}],"label_aliases":{"first steps":"beginner"}}]'
```

All GitLab requests are anonymous, even if `GITLAB_TOKEN` is set. Leave it
empty. There is no instance-wide issue search or support for self-managed
hosts. Anonymous project details can omit archive status. Gitafix queries
the [Projects API](https://docs.gitlab.com/api/projects/) for public,
unarchived projects with the ID range restricted to the single seed. It
skips identified forks. GitLab can omit the fork relationship from public
responses, so check the project when choosing seeds.

Each six-hour poll scans up to four pages of 25 recently updated, labelled
[project issues](https://docs.gitlab.com/api/issues/#list-all-project-issues)
per seed. Only open, non-confidential issues of type `issue` qualify.
Gitafix matches beginner labels and aliases locally and keeps the first
spelling of each equivalent label. Older issues on busy projects may fall
outside the scan. Each scan shares one project lookup across its pages and
fetches language percentages once when there are matches. The largest
share supplies the project language, with ties broken by name. Allow up to
six requests per project plus two per recheck. Scheduled scans wait for
local capacity. At one request per minute, interactive checks are disabled.

Rechecks use the numeric project ID and project-local issue number (IID).
The GitLab issue ID identifies the saved row. A rename updates the checked
link, including nested groups and both `/-/issues/` and `/-/work_items/`
links. A move that creates a new issue ID leaves the original save and
swipe history attached to the unavailable original. Discovery can import
the new issue separately if its destination is configured. Removing a
seed while keeping GitLab enabled retires its recommendations on recheck
without contacting that project. Disabling the whole source leaves the
cache intact.

#### Codeberg (opt-in)

Keep GitHub and add one approved public Codeberg repository by replacing
`example/tools` with its current owner and name. Reads are anonymous
even if `CODEBERG_TOKEN` is set. Leave it empty.

```dotenv
ISSUE_SOURCES='[{"platform":"github"},{"platform":"codeberg","seeds":[{"id":"example/tools","language_hint":"Go"}]}]'
```

Each scan uses the [Forgejo repository API](https://codeberg.org/swagger.v1.json)
for metadata and up to four pages of 25 open issues per seed. There is
no site-wide search. The scan skips forks, archives, private, internal
and externally tracked repositories, pull requests and issues without a
matching beginner label. Older issues may fall outside the scan. Language,
stars and forks come from one repository read per scan. Allow two calls
per recheck. At one request per minute interactive checks are disabled.

In a disposable trial, select Codeberg, save a matching card and compare
its link after reload with `https://codeberg.org/OWNER/REPO/issues/NUMBER`.
Rechecks use the numeric repository ID, then the local issue number.
Update the approved seed after a rename. If the new path is configured,
the same issue ID keeps its save and receives the new link on refresh.
An unapproved path is retired on recheck. Disabling the platform leaves
cached saves accessible.

#### Launchpad (opt-in)

Use public project names or Ubuntu source packages. The example keeps
GitHub enabled and maps a local tag to the beginner category.

```dotenv
ISSUE_SOURCES='[{"platform":"github"},{"platform":"launchpad","seeds":[{"id":"example","language_hint":"Go"},{"id":"ubuntu/+source/example"}],"label_aliases":{"bitesize":"beginner"}}]'
```

Anonymous [task searches](https://api.launchpad.net/devel/#project-searchTasks)
request up to two pages of ten Confirmed or Triaged tasks per target.
Search tags are `good-first-issue`, `first-timers-only`, `beginner`, `easy`,
`starter`, `help-wanted` and configured aliases. Use lowercase hyphenated
Launchpad tags for aliases. Any one tag can match. Only the configured
target qualifies. Series tasks, private bugs, duplicates, completed work
and other statuses including In Progress and Fix Committed are excluded.

The [bug](https://api.launchpad.net/devel/#bug) supplies the title,
description and tags. A task can add a status explanation. Each scan
needs up to 22 reads per target, including one bug read per task.
A serial discovery run can reuse a public bug for up to one minute across
targets for new tasks. Existing tasks and rechecks read the bug afresh.
Interactive rechecks need a budget of at least two requests per minute. Repository metrics are
unknown. Clear star and programming language filters to see unclassified
tasks without hints.

The task API link identifies the issue, the target link identifies its
project, and the bug link is the lookup key. In a disposable trial, save
a task and check its target-specific `bugs.launchpad.net` link on reload.
When one task reaches Fix Released, its save is retained as closed.
Another target for the same bug can still be open. If Launchpad confirms
the bug is private, all open tasks for it leave discovery and saves remain.
The database keeps the latest confirmed withdrawal time for each affected
source and bug link in `issue_lookup_withdrawals`. This prevents older
public responses from republishing a task even if the last task has closed.
A later public read can restore eligible tasks.

#### Other source settings

The backend validates the following settings for future importers at
startup. Including an entry prepares a client but makes no requests.
Use one entry per platform with 1 to 100 distinct operator-approved seeds.
GitHub retains its built-in label and language searches and accepts only
the two budget settings.

| Platform | Service | Example seed ID | Credential policy |
| --- | --- | --- | --- |
| `sourcehut` | [todo.sr.ht](https://docs.sourcehut.org/todo.sr.ht/) | Tracker resource ID | This configuration requires `SOURCEHUT_TOKEN` |

Language hints are optional per seed. Up to 50 label aliases may map to
`good first issue`, `beginner` or `help wanted`. Service hosts are fixed.
Clients check HTTPS destinations for API calls, pagination and redirects.
Use anonymous access wherever possible and a distinct read-only credential
for each service that needs one. Leave credentials out of URLs and the
JSON settings. A credential never makes a private project eligible.

### Rehearse a source rollout

GitHub.com is the default. For each configured language, a scheduled sweep
requests one page of up to 30 newest public open issues labelled
`good first issue` and one of up to 20 labelled `help wanted`. Known
repository searches are separate. GitLab.com is opt-in and scans up to
100 labelled issues per approved project. See [source settings](#private-issue-source-settings)
for both examples, limits and visibility checks. Use only public targets.
A configured client or a name in Settings alone does not prove import works.

**Offline checks.** CI uses synthetic responses and temporary SQLite
databases for GitHub discovery, GitLab imports and rechecks, mixed feeds,
saves, blocks and worker monitoring. Chromium tests the built UI at 390
and 1280 px. Container smoke checks use `-serve-only`. None of these checks
proves current provider access, quota or label quality. To repeat the
core checks locally, start in a clean checkout and run the
[testing commands](#testing), then run the following.

```sh
bash scripts/test-backup.sh
python3 -B scripts/test_monitor.py
docker compose build
sh scripts/smoke.sh
```

**Disposable walkthrough.** Use a separate Compose project on free
loopback ports, a clean environment without credentials or a local
`.env`, and a synthetic database. Use a fresh browser profile. Keep the
following shell open. The override prevents provider calls.

```sh
export APP_UID=$(id -u) APP_GID=$(id -g)
trial=$(mktemp -d)
export DATA_DIR="$trial/data" API_PORT=15015 WEB_PORT=18088 BIND_IP=127.0.0.1
mkdir "$DATA_DIR"
go test -C backend -run '^TestMixedPlatformDiscovery$' -count=1 . \
  -args -mixed-db "$DATA_DIR/gitafix.db"
echo 'services: {backend: {command: ["-serve-only"]}}' > "$trial/offline.yml"
trial_stack() {
  docker compose -p "trial-$$" -f docker-compose.yml -f "$trial/offline.yml" "$@"
}
export ISSUE_SOURCES='[{"platform":"github"}]'
trial_stack up -d --no-build --wait
curl -fsS http://127.0.0.1:18088/api/config
```

1. Confirm GitHub alone in config and check `/api/health`. In Chromium
   at http://127.0.0.1:18088 choose Go and English. Save one GitHub
   card, reload and inspect its link without visiting the synthetic URL.
   Keep the same browser profile throughout this offline trial. Stop with
   `trial_stack down`. Back up and restore into a **new** directory.
   Expect `ok`, no foreign key errors and matching counts.

   ```sh
   sh scripts/backup.sh "$DATA_DIR/gitafix.db" "$trial/snapshots"
   mkdir "$trial/restored"
   snapshot=$(find "$trial/snapshots" -name '*.db' -print -quit)
   sqlite3 "$trial/restored/gitafix.db" ".restore $snapshot"
   for db in "$DATA_DIR/gitafix.db" "$trial/restored/gitafix.db"; do
     sqlite3 -readonly "$db" 'PRAGMA integrity_check; PRAGMA foreign_key_check;
       SELECT count(*) FROM users; SELECT count(*) FROM saved_issues;
       SELECT count(*) FROM issues;'
   done
   export DATA_DIR="$trial/restored"
   ```

2. Add GitLab to the restore. Run the following and reload. Expect
   both names in config, no seeds or secrets. Serve-only skips workers
   but still runs migrations. Disabling a platform clears its ranking
   preference (`preferred_platform`) while retaining the discovery filter
   (`platforms`).

   ```sh
   export ISSUE_SOURCES='[{"platform":"github"},{"platform":"gitlab","seeds":[{"id":"42"}]}]'
   trial_stack up -d --no-build --wait
   curl -fsS http://127.0.0.1:18088/api/config
   ```

3. Select GitLab alone in Settings, remove star and age minimums and
   save a GitLab example. Check host, language, label and link on reload.
   Follow all platforms, block GitLab's `example/api` and verify GitHub's
   namesake remains. Unblock and restrict discovery to GitLab again.
4. Run `export ISSUE_SOURCES='[{"platform":"github"}]'` and
   `trial_stack up -d --no-build --wait`. Reload. The restricted feed stays
   empty. Both saves and swipe history retain cached links, which may go
   stale while disabled. Reset to all platforms and verify GitHub returns.
5. Run `trial_stack down`, `export DATA_DIR="$trial/data"`, then
   `trial_stack up -d --no-build --wait`. Check health, original counts
   and only the pre-snapshot GitHub save. Finish with `trial_stack down`.
   For a real rollback restore matching images and configuration too,
   following the [upgrade procedure](#upgrading-issue-storage). Preserve
   and reconcile later writes.

**Explicit live smoke test, outside CI.** Only with permission, after
stopping the offline stack, use a fresh directory and browser profile.
Keep the same loopback and GitHub-only settings. This starts workers.

```sh
export DATA_DIR="$trial/live"
mkdir "$DATA_DIR"
live_stack() {
  docker compose -p "live-$$" -f docker-compose.yml "$@"
}
live_stack up -d --no-build --wait
```

- Verify GitHub, then add one approved public GitLab.com project using
  the GitLab example above. Repeat `live_stack up -d --no-build --wait`.
  After worker registration run the following. Expect an enabled row for
  GitHub and one for GitLab.com. Check discovery success and validation
  progress for both sources. Allow for quotas and
  the six-hour schedule on populated sources. See [monitoring](#monitoring-and-off-site-copies).

  ```sh
  sqlite3 -readonly "$DATA_DIR/gitafix.db" \
    'SELECT platform,host,enabled,discovery_success,validation_progress FROM source_worker_status;'
  ```

- Check actual labels, language and public destinations. An empty poll
  cannot demonstrate card quality. Repeat the save and block checks
  across platforms, saving one issue from each. Set `url` to the exact
  open saved link and run
  `live_stack exec -T backend ./gitafix -recheck "$url"`. This writes
  to the trial database. Verify `last_checked_at`, state, link and save.
- Select GitLab alone. Remove GitLab from the configuration, repeat
  startup and rerun the query. Only GitHub should remain. Check that
  the restricted feed is empty and both saves are still available.
  Run `live_stack down`. Remove only the disposable files after checking
  their paths.

## Usage

1. **Onboarding** - First launch asks about your skills and preferred languages
2. **Swipe** - Drag cards left (skip) or right (save), or tap to read more
3. **Saved** - View your saved issues via the heart icon
4. **Profile** - View your stats, browse your data, or reset your account

### Keyboard Shortcuts

| Key | Card View | Detail View |
|-----|-----------|-------------|
| ← or A | Skip issue | Skip and show next |
| → or D | Save issue | Save and show next |
| ↑ or W | Open details | - |
| Escape | - | Close details |

In detail view, Skip/Save advances to the next issue instead of closing, so you can browse entirely with buttons.

### Profile Features

- **Issue Filters** - Adjust minimum stars and issue freshness (age) to narrow your matches
- **Favorites** - View and manage repos/orgs you've favorited (get priority boost)
- **Blocks** - View and unblock repos/orgs you've hidden
- **Swipe Stats** - See how many issues you've skipped, saved, and viewed total
- **Issue Pool** - See available issues, filtered matches (updates as you change filters), and total database size
- **Data Browser** - Tap any stat to view the underlying issues in a table
- **Reset Account** - Start fresh with a new anonymous ID and clean slate

All settings auto-save when changed.

### Issue platforms

In **Profile → Settings**, follow all enabled platforms (the default) or
select one or more by name. The default includes future additions. Choosing
each platform individually keeps the list fixed. No linked account is
needed. A platform with no matches contributes no cards. A disabled platform
stays selected but contributes nothing until enabled again. With one source,
the picker is hidden. If a choice becomes unavailable, Settings offers a
reset to all enabled platforms. Saves, swipe history and the full catalogue
remain accessible.

`POST /api/preferences` accepts `platforms` as a nonempty array of distinct
enabled IDs. Send `null` to follow all enabled platforms. Omitting the field
preserves the existing choice. Sending only `platforms` leaves other settings
and GitHub enrichment untouched. Invalid IDs and empty arrays return HTTP 400.

With two or more selected platforms available, **Preferred platform**
can bring one platform's matching cards forward. **No preference** keeps
the usual ranking. To see only one platform, select it alone. Removing
the preferred platform from the selection or disabling it on the server
clears the preference, even if the platform is later restored.

Send `preferred_platform` with a selected, enabled ID or the empty string
for neutral. A preference-only request leaves other settings untouched.
Omitting the field preserves the stored preference while it remains selected.
If a deselection fails and the reader reselects the platform, send
`clear_preferred_if` with its ID alongside `platforms` instead of sending
`preferred_platform`. This clears only that ID and preserves a newer choice
made in another tab. A successful POST returns the resulting `preferred_platform`.

### Favorites & Blocks

While viewing an issue's details:
- Tap the **❤️ heart** to favorite the repo (issues from favorited repos/orgs get boosted)
- Tap the **⋮ menu** to favorite the org, or block the repo/org entirely

Blocking a project or group refreshes discovery immediately. Manage your
lists from Profile. Your saves and history remain available.

Each action applies to one project or group on one service and host. A group
action covers projects whose direct parent has that group ID. For a nested
path such as `team/subgroup/api`, it affects `team/subgroup` projects and
leaves sibling and child groups alone. Trackers without an explicit parent
offer only project actions. GitHub profile activity only boosts GitHub projects.

Clients changing `/api/favorites` or `/api/blocks` send `platform`, `host`,
`item_type` and `target_id`. For `repo` use the issue's `project_id`. For
`org` use its `namespace_id`. The server gets the display path from the
catalogue, so long nested names are supported. A removal still works by ID
after a rename or after the last cached issue disappears.

Older requests with only `item_type` and `item_name` (up to 150 bytes) apply
to GitHub.com. On upgrade, existing entries also belong to GitHub.com. Case
variants of the same target and relationship for one account collapse into the
earliest entry. Provisional GitHub keys use the case-insensitive path until
a matching lookup supplies a native ID. A path change before the first
verified lookup cannot always be distinguished from a transfer.

## Privacy

A first-party Secure, HttpOnly cookie gives this browser access to an anonymous
account for up to a year. Clearing the cookie loses access. Gitafix stores
preferences, saved issues, swipes, favourites, blocks, flags and optional GitHub
activity. Local storage holds onboarding choices and preferences. Infrastructure
logs may contain IP addresses and request details.

Reset Account deletes the account and related rows from the live database
before clearing local preferences. Backups, historical reports and independent
caches of public issue data may outlast the account.

### Upgrading from device IDs

Deploy the frontend and API together over HTTPS. Legacy migration is disabled
by default. To offer a one-time exchange of an existing browser ID, set
`LEGACY_MIGRATION_UNTIL` to a fixed UTC RFC3339 timestamp within 30 days.
Keep old logs private. Anyone with an unclaimed ID could claim that account
during this window. Never extend the deadline automatically. After it closes,
unmigrated users can start fresh. The UI keeps the old ID until the browser
confirms cookie access or the user chooses to start over.

## Issue Serving Algorithm

gitafix uses a smart algorithm to serve relevant issues:

### Priority Scoring

Issues are scored based on label quality:
- `good first issue`, `first-timers-only` → **3 points**
- `beginner`, `easy`, `starter` → **2 points**
- `help wanted` → **1 point**

The highest matching score wins. Imports ignore case and treat spaces,
hyphens and underscores alike. A source can map its own label to one of
these categories through `label_aliases`. Cards retain the original labels.

### Preferred platform

When a reader has a preference, the server mixes eligible platforms before
limiting the batch. Within each round of distinct projects, each platform
keeps its score, freshness and shuffle order. The preferred platform leads
and gets more turns when it has enough distinct projects. Other platforms
fill gaps as soon as one runs out. Very small batches rotate the lead as
the reader swipes. There is no fixed ratio. Library order and counts do
not use this preference.

### Known Repos Boost

When you add your GitHub username, gitafix fetches your activity:
- **Starred repos** - repos you've starred
- **Forked repos** - repos you've forked
- **Contributed repos** - repos where you've opened PRs (last 2 years)

Issues from these repos get a **+1 priority boost**. This provides a slight preference for familiar repos while still mixing in new discoveries. (A +5 boost was too aggressive and front-loaded all known repos.)

### Filters

- **Repo diversity** - Each batch takes one issue per eligible repository before offering repeats. Blocking a repository or organisation refreshes the feed immediately.
- **Programming language** - Matches your selected languages regardless of case.
  Names, IDs and aliases such as `Go` and `golang` match the same filter.
  Without a selection, tasks with unknown languages are included. Selecting
  any programming language excludes unclassified tasks. In mixed projects,
  a source path such as `frontend/src/page.tsx` and a matching TSX code block
  can identify a TypeScript task in a Python repository. Test files, build
  output and reproduction steps alone are weak evidence. Without a clear
  task language, Gitafix uses project metadata, then a configured seed
  language hint matching a language in `config.json`. Otherwise the language
  stays unknown. Written-language
  detection runs independently.
- **Human language** - Filters by detected language (English, Spanish, etc.) with confidence threshold
- **Minimum stars** - A positive minimum requires a known count at or above
  that value. With no minimum, trackers may have zero stars or no count.
  GitHub repositories always need at least one confirmed star. Missing
  counts appear as `null` in the API and are hidden on cards.
- **Issue freshness** - Filter by issue age (this week, month, quarter, year)
- **Quality filters**:
  - Description must be >20 characters
  - Issue must be open
- **Swipe history** - Never shows issues you've already swiped

All filter settings auto-save when changed. The "Issue Pool" stats on the Profile page update immediately to show how many issues match your current filters.

### Issue availability

The worker follows GitHub redirects and checks the stable issue ID before
updating a link. If an issue is missing, it checks the repository separately
before hiding other issues from that repository. Saves and swipe history
remain intact. Public search results can restore an issue that reappears.

When serving a batch, the server checks older GitLab, Codeberg and
Launchpad recommendations and, with a GitHub token, older GitHub
recommendations. Interactive checks
across all sources share a budget of 16 issues per minute and 1.5 seconds
per request. A cached link may still
be stale between checks or during API outages. To recheck a specific cached
open link on demand, run this command in the deployed Compose project.
The link must match a single open issue from an enabled source. The CLI
uses its stored platform and host.

```sh
docker compose exec -T backend ./gitafix -recheck https://github.com/OWNER/REPO/issues/123
```

## Testing

```sh
go vet -C backend ./...
go test -C backend -race -shuffle=on -coverpkg=./... -coverprofile=coverage.out ./...
go tool -C backend cover -func=coverage.out
npm --prefix frontend ci
npm --prefix frontend test
npm --prefix frontend run build
(cd frontend && npx playwright install chromium && npm run test:browser)
```

The Go commands measure statement coverage across all backend packages, including
handler code exercised by the router tests. Browser and shell tests are excluded.
The backend CI job reports the total and up to ten uncovered functions without
a pass threshold. Download the `go-coverage` artifact and extract `coverage.out`
into `backend/` at the tested commit to inspect it with the same `go tool` command.

The frontend store tests run offline with simulated API responses.
Browser tests need the sqlite3 CLI. They use a temporary database, the built frontend and a local API without scheduled workers. The Go handler tests use a disposable SQLite database. API routes are registered
in [backend/main.go](backend/main.go). See [CONTRIBUTING.md](CONTRIBUTING.md)
for contribution guidelines and [SECURITY.md](SECURITY.md) for private reporting.

## License

[MIT](LICENSE)

## Monitoring and off-site copies

Run these checks as an unprivileged service owner. The examples use
`~/.local/share/gitafix` for the data, state and backups. Use a private
directory (mode 700) and keep the environment file mode 600.

Run the monitor every five minutes from cron. It needs Python 3 and curl.
Use the site's HTTPS origin, without a path.

```sh
base="$HOME/.local/share/gitafix"
python3 scripts/monitor.py "$base" https://example.org --env /private/path/to/.env
```

The monitor writes `monitor.json`, logs changes to syslog under
`gitafix-monitor` and exits nonzero during a failure. It checks the homepage,
health endpoint, scheduled workers, failed SQLite backups and snapshots
older than 27 hours. Run with `--site-only` from an independent machine to
detect downtime when the application host itself is unreachable.

Each enabled platform and host has its own row in `source_worker_status`.
Timestamps use UTC. The monitor reports the source when it detects any of
these conditions.

- **Discovery** has gone 13 hours without a complete poll (two six-hour
  intervals plus an hour). A complete poll with zero additions counts.
  Failed, partial and quota-deferred runs leave the last success unchanged.
- **GitHub** has gone 13 hours without an actual insertion. Each import
  updates `last_addition` when it commits new rows, including imports from
  known repositories and pages saved before a poll was interrupted. Updates
  to existing rows never count. Quiet trackers have no minimum volume.
- **Validation** has made no progress for 45 minutes and open issues were
  last checked or fetched over 24 hours ago. The monitor checks the live
  queue because the last batch's `pending` count can go stale. A successful
  check in a mixed batch counts as progress. A complete idle pass also
  resets the timer, giving newly due rows time to be checked.

`discovery_result` describes a sweep of all configured pages. The `added`
count covers the most recently reported part of that sweep and resets on
each resume. For example, the first of two pages might add one issue before
a budget pause. If the second page returns no issues after the pause, the
final report shows `complete` and `added=0`. The `last_addition` timestamp
still records when the first page inserted the issue.

Upgrade the backend first, then replace the cron script. The backend keeps
the previous GitHub validation heartbeat. The new monitor uses the old
GitHub checks until the scheduler first registers its sources, even if a
CLI command already ran migrations. Check for `source_workers` in
`worker_status` and confirm the registered sources before switching cron.
An explicit `ISSUE_SOURCES=[]` registers an empty set and suppresses worker
alerts. Use `--site-only` for a `-serve-only` rehearsal. Each new source
gets one alert interval for its first success. Restarts preserve this
deadline and prior results. On first upgrade the GitHub addition check
uses the latest existing insertion if available. Re-enabling a disabled
source starts a new grace period, even if its cached issues are old.

Email is opt-in. Set the SMTP fields from [.env.example](.env.example) in
the monitor's private environment file and enable `SMTP_ENABLED=true` last.
Use one literal value per line. The monitor requires STARTTLS, sends changes
and recoveries, and retries failed delivery at the next check. SMTP values
stay outside the application containers.

### Pull a daily snapshot

The source host needs `backups/daily` populated by `scripts/backup.sh`.
Use Python 3.11+ on the destination and install zstd on both hosts. Schedule
this command hourly on the destination with a trusted SSH host key and
an available SSH agent. It skips a snapshot already copied that day unless
the source modification time changes.

```sh
python3 scripts/pull-backup.py user@source "$HOME/.local/share/gitafix/backups"
```

The transfer runs over SSH. The stored archives are compressed **without
encryption at rest**. Keep them on private storage. The script checks the
SHA-256 of the decompressed snapshot before publishing it, keeps 14 copies
and marks the source snapshot time in `backups/offsite.ok` on the server.
Add `--offsite` to the server monitor to report a missing marker or a gap
over 36 hours. If the destination sleeps or the agent is locked, the next
run tries again. Only the newest available daily copy is fetched.

To rehearse a restore, decompress into a new private directory and compare
the counts to the corresponding source snapshot. Expect `ok` and no rows
from the foreign key check.

```sh
umask 077
restore=$(mktemp -d)
zstd -d /private/path/to/snapshot.db.zst -o "$restore/test.db"
sqlite3 -readonly "$restore/test.db" 'PRAGMA integrity_check; PRAGMA foreign_key_check; SELECT count(*) FROM users; SELECT count(*) FROM saved_issues;'
```
