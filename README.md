# gitafix

> Tinder for GitHub Issues - swipe to find your next open source contribution

gitafix helps developers discover beginner-friendly GitHub issues through a card-based swipe interface. Swipe right to save issues you want to tackle, left to skip. No decision paralysis - just quick binary choices.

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
- GitHub API integration

**Frontend:**
- Svelte 5
- Vite
- CSS (no framework)

**Infrastructure:**
- Docker & Docker Compose

## Quick Start

### Development

Use Go with CGO and a C compiler, Node.js 24 and npm. From the repository root,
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

`docker compose up --build` uses [docker-compose.yml](docker-compose.yml).
The frontend listens on host port 8088. Route /api to the backend on port
5015 through a same-origin proxy. The backend reads config.json and stores
SQLite data and reports under data/. Keep this directory private.

### GitHub access

A token is optional. For higher rate limits, export GITHUB_TOKEN for the
Go process or copy .env.example to .env for Compose. Use an expiring
read-only token limited to public data. Never grant private repository access.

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

- **Issue Filters** - Adjust GitHub stars and issue freshness (age) to narrow your matches
- **Favorites** - View and manage repos/orgs you've favorited (get priority boost)
- **Blocks** - View and unblock repos/orgs you've hidden
- **Swipe Stats** - See how many issues you've skipped, saved, and viewed total
- **Issue Pool** - See available issues, filtered matches (updates as you change filters), and total database size
- **Data Browser** - Tap any stat to view the underlying issues in a table
- **Reset Account** - Start fresh with a new anonymous ID and clean slate

All settings auto-save when changed.

### Favorites & Blocks

While viewing an issue's details:
- Tap the **❤️ heart** to favorite the repo (issues from favorited repos/orgs get boosted)
- Tap the **⋮ menu** to favorite the org, or block the repo/org entirely

Blocked repos and orgs will never appear in your swipe feed again. Manage your lists from the Profile page.

## Privacy

The browser stores preferences and an anonymous device identifier. The server
stores preferences, swipes, saved issues, favourites, blocks, reports and optional
GitHub profile information. Infrastructure logs can include IP addresses and
request details. Reset currently clears local state and leaves server records in place.

## Issue Serving Algorithm

gitafix uses a smart algorithm to serve relevant issues:

### Priority Scoring

Issues are scored based on label quality:
- `good first issue`, `first-timers-only` → **3 points**
- `beginner`, `easy`, `starter` → **2 points**
- `help wanted` → **1 point**

### Known Repos Boost

When you add your GitHub username, gitafix fetches your activity:
- **Starred repos** - repos you've starred
- **Forked repos** - repos you've forked
- **Contributed repos** - repos where you've opened PRs (last 2 years)

Issues from these repos get a **+1 priority boost**. This provides a slight preference for familiar repos while still mixing in new discoveries. (A +5 boost was too aggressive and front-loaded all known repos.)

### Filters

- **Repo diversity** - No consecutive issues from the same repository
- **Programming language** - Matches your selected languages (case-insensitive)
- **Human language** - Filters by detected language (English, Spanish, etc.) with confidence threshold
- **GitHub stars** - Filter by minimum star count (1+, 10+, 100+, 1k+, 10k+)
- **Issue freshness** - Filter by issue age (this week, month, quarter, year)
- **Quality filters**:
  - Minimum 1 star by default (excludes personal learning projects)
  - Description must be >20 characters
  - Issue must be open
- **Swipe history** - Never shows issues you've already swiped

All filter settings auto-save when changed. The "Issue Pool" stats on the Profile page update immediately to show how many issues match your current filters.

## Testing

```sh
go vet -C backend ./...
go test -C backend -race -shuffle=on ./...
npm --prefix frontend ci
npm --prefix frontend run build
```

The Go handler tests use a disposable SQLite database. API routes are registered
in [backend/main.go](backend/main.go). See [CONTRIBUTING.md](CONTRIBUTING.md)
for contribution guidelines and [SECURITY.md](SECURITY.md) for private reporting.

## License

[MIT](LICENSE)
