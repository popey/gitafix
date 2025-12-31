# BugSwipe

> Tinder for GitHub Issues - swipe to find your next open source contribution

BugSwipe helps developers discover beginner-friendly GitHub issues through a card-based swipe interface. Swipe right to save issues you want to tackle, left to skip. No decision paralysis - just quick binary choices.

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

```bash
# Backend
cd backend
go run .

# Frontend (separate terminal)
npm --prefix frontend install
npm --prefix frontend run dev
```

Frontend runs on `http://localhost:8088`, backend API on `http://localhost:5010`.

### Docker

```bash
docker compose up --build
```

### Environment Variables

Create a `.env` file (see `.env.example`):

```
GITHUB_TOKEN=your_github_token_here
```

A GitHub token increases API rate limits for fetching issues.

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

BugSwipe stores minimal data:

| Data | Purpose | Storage |
|------|---------|---------|
| Anonymous ID | Track your swipes | Random integer, not tied to identity |
| Preferences | Filter issues | Languages, frameworks you selected |
| Swipe history | Avoid repeats | Which issues you skipped/saved |
| GitHub username | Personalization | Only if you choose to add it |

**Not stored:** IP address, browser/device info, email, or any tracking cookies.

All stats are viewable in the Profile page. Use "Reset Account" to delete your local data and start fresh.

## Issue Serving Algorithm

BugSwipe uses a smart algorithm to serve relevant issues:

### Priority Scoring

Issues are scored based on label quality:
- `good first issue`, `first-timers-only` → **3 points**
- `beginner`, `easy`, `starter` → **2 points**
- `help wanted` → **1 point**

### Known Repos Boost

When you add your GitHub username, BugSwipe fetches your activity:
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

## API Endpoints

| Method | Endpoint | Description |
|--------|----------|-------------|
| GET | `/api/health` | Health check |
| GET | `/api/issues` | Get issues to swipe |
| POST | `/api/swipe` | Record a swipe decision |
| GET | `/api/saved` | Get saved issues |
| POST | `/api/saved` | Save an issue |
| DELETE | `/api/saved` | Remove saved issue |
| GET | `/api/preferences/:userID` | Get user preferences |
| POST | `/api/preferences/:userID` | Update preferences |
| GET | `/api/favorites` | Get user's favorited repos/orgs |
| POST | `/api/favorites` | Add a favorite |
| DELETE | `/api/favorites` | Remove a favorite |
| GET | `/api/blocks` | Get user's blocked repos/orgs |
| POST | `/api/blocks` | Block a repo/org |
| DELETE | `/api/blocks` | Unblock a repo/org |

## Project Structure

```
BugSwipe/
├── backend/
│   ├── main.go              # Entry point
│   ├── handlers/            # API handlers
│   │   ├── issues.go        # Issue serving with diversity algorithm
│   │   ├── issues_test.go   # Comprehensive test suite
│   │   └── ...
│   ├── models/              # Data models
│   ├── database/            # SQLite setup & migrations
│   └── github/              # GitHub API client
│       ├── client.go        # Issue fetching
│       ├── user_activity.go # User's GitHub activity
│       └── worker.go        # Background jobs
├── frontend/
│   ├── src/
│   │   ├── App.svelte       # Root component
│   │   └── lib/
│   │       ├── components/  # Svelte components
│   │       ├── stores/      # State management
│   │       └── api/         # API client
│   └── index.html
├── config.json              # Languages, frameworks config
├── data/                    # SQLite database (gitignored)
├── docker-compose.yml
├── TASKS.md                 # Task backlog
└── README.md
```

## Testing

Run the backend test suite:

```bash
go test -C backend -v ./handlers/...
```

Tests cover:
- Repo diversity (no consecutive same-repo issues)
- Known repos boost (+1 priority when labels equal)
- Known repos mixing (better labels beat known repo boost)
- Empty description filtering
- Zero-star repo filtering
- Programming language filtering
- Human language filtering
- Priority scoring by labels
- Swipe history exclusion

## Development Status

### Completed

- [x] Go backend with SQLite
- [x] REST API for issues, swipes, saved items
- [x] GitHub issue fetching (good first issue, help wanted, beginner labels)
- [x] Svelte 5 frontend with card-based UI
- [x] Touch swipe gestures and keyboard navigation
- [x] Onboarding flow (skills, languages, frameworks)
- [x] Programming language filtering
- [x] Human language detection and filtering
- [x] GitHub username integration
- [x] Known repos boost with mixing (+1 for starred, forked, contributed)
- [x] Repo diversity algorithm
- [x] Quality filters (empty descriptions, zero-star repos)
- [x] Priority scoring by label type
- [x] Comprehensive test suite
- [x] Docker configuration
- [x] Mobile-responsive design
- [x] Profile page with stats and data browser
- [x] Reset account functionality
- [x] Dark/light theme toggle
- [x] Issue filters (GitHub stars, issue freshness) with auto-save
- [x] Favorites & blocks for repos and orgs

### Planned

- [ ] Focus Mode - filter to specific orgs/projects
- [ ] GitHub OAuth for user accounts
- [ ] Multi-platform support: GitLab, Forgejo, Sourcehut
- [ ] Track contribution progress (did user submit a PR?)

See [TASKS.md](TASKS.md) for full backlog.

## License

MIT
