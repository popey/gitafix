# Decision on optional profile suggestions

Keep GitHub as the only lookup today. Pilot GitLab language suggestions
first if public reads prove useful. Keep discovery, filtering and manual
favourites available without a handle. A supplied handle is a request to
look up public data and does not establish ownership.

## Capabilities and decisions

The table describes documented APIs. The observations below record what
was actually checked. Local budgets are shared with imports. They do not
guarantee upstream capacity.

| Service | Lookup and relationships | Programming languages | Access and limits | Decision |
| --- | --- | --- | --- | --- |
| [GitHub](https://docs.github.com/en/rest/users/users) | Exact username, public repositories, stars, forks, events and PR search. Events and search give incomplete contribution history. | Repository language plus existing skill heuristics. | [REST limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api) include 60 anonymous core requests per hour per IP and separate search limits. Optional public read token. | Retain the current optional username and known-project boost. |
| [GitLab.com users](https://docs.gitlab.com/api/users/) | Use `GET /users?username=…` and verify the exact account. [User projects](https://docs.gitlab.com/api/projects/) and [starred projects](https://docs.gitlab.com/api/project_starring/) expose subsets. Personal projects omit group contributions. Require explicit public visibility and a matching numeric project ID. | [Project languages](https://docs.gitlab.com/api/projects/#list-repository-languages) gives percentages. Each project costs another request. | Try anonymous public reads only. Private profiles may hide lists. Respect [GitLab.com limits](https://docs.gitlab.com/user/gitlab_com/#rate-limits-on-gitlabcom) including endpoint and IP limits. | Offer a separate GitLab handle, preview languages from public owned projects and let readers choose. Defer boosts until starred project IDs and visibility can be verified. |
| [Codeberg OpenAPI](https://codeberg.org/swagger.v1.json) | `/api/v1/users/{username}`, then `/repos` or `/starred` under that user. Both lists return repositories. Reject private and internal projects and organisation accounts. A star does not demonstrate contribution. | Primary language or `/repos/{owner}/{repo}/languages` for a breakdown. | Anonymous access needs verification. No reliable per-user quota established. Bound pages and honour throttles. | Defer. If verified, preview primary languages on explicit Codeberg lookup and offer a separate star boost limited to matching public repository IDs. |
| [Launchpad](https://api.launchpad.net/devel/#person) | `/~name` can identify a team. Check `is_team`, privacy and visibility. A bug role, team membership or package association does not establish repository familiarity. | Person languages concern human languages. No reliable programming language signal for a bug target. | Public data supports [anonymous reads](https://documentation.ubuntu.com/launchpadlib/introduction.html). No fixed quota assumed. Avoid fan-out across tasks. | Skip handle entry and automatic suggestions. Offer manual target favourites. |
| [SourceHut Git](https://docs.sourcehut.org/git.sr.ht/) and [tickets](https://docs.sourcehut.org/todo.sr.ht/) | Separate GraphQL services expose user lookup and user repositories or trackers. Shared owner and name do not prove that a repository uses a tracker. | No verified tracker language statistic. | Authenticated queries require service-specific read access. Cursor pagination costs additional requests. No verified quota. | Skip handle entry and automatic boosts. Keep explicit tracker favourites independent of Git repositories. |

### Evidence from 1 January 2027

- The GitHub baseline is the offline profile and activity suite in
  `backend/github` and handler tests. Profile reads sample up to 100
  repositories and 100 public events. Stars, forks and authored PRs
  are separate activity reads. No live GitHub profile was needed.
- Anonymous GitLab username lookup returned one result for a service
  account. Both the public project query and starred query returned
  HTTP 200 with empty arrays. This does not verify project visibility
  fields or language coverage on populated lists.
- Codeberg published all three routes in its schema. Anonymous requests
  for an organisation and its two lists returned HTTP 403. This does
  not establish the access policy for individual accounts.
- An anonymous Launchpad team read returned a public entry with
  `is_team=true`. The SourceHut ticket endpoint rejected anonymous
  tracker lookup with HTTP 401. Git service capabilities are schema-only.

## Proposed opt-in and lifecycle

1. Show an empty, service-labelled input only for supported, enabled
   providers. Explain what is sent before lookup. Never copy, suggest or
   try a username on another host. Separate accepting suggested skills
   from enabling a project boost. Preserve manual edits and blocks.
2. Start with one bounded page per list. Limit optional language reads
   to three public projects. Skip enrichment when the shared source
   budget is low. Respect cooldowns and Retry-After. A failed or partial
   lookup must leave existing choices alone.
3. Key public snapshots by platform, canonical host and native account
   ID. Scope handle-to-ID mappings to that same source using its case
   rules. Scope opt-ins and derived relationships to the local reader
   too. Match projects by platform, host and project ID. Never match by
   name alone. Require fresh confirmation if a handle changes owner.
4. Follow the GitHub cache timing for new suggestions. Show fetch time,
   refresh after 12 hours and expire at 24 hours. Suppress derived boosts
   on expiry or loss of public visibility. Recheck eligibility before
   applying a result. A disabled source must make no background calls.
5. Unlink cancels pending work and deletes the reader's mapping and
   derived relationships immediately. Ignore late responses using a
   per-link revision. Account deletion performs this for every link.
   Expire shared snapshots independently. Keep explicit skills, saves
   and favourites on unlink. No sign-in, user tokens or new account
   linking protocol is required.

## Offline acceptance cases for a future implementation

| Fixture | Expected result |
| --- | --- |
| Two readers, identical handle and numeric IDs on two hosts, identical project path | Accept language suggestions for one reader on one host. Only that host receives requests. Caches stay separate. Neither reader gets a ranking boost. |
| Same readers, now explicitly enable boosts for one reader on a supported host | Only that reader gets a boost, limited to the matching project ID on that host. Language-only GitLab suggestions remain neutral. |
| Private or internal project, team, same-named Git and ticket resources | No derived relationship. No team suggestions or guessed tracker mapping. |
| Empty list, 429, incomplete page, stale snapshot and later private response | Preserve manual choices, honour cooldown and suppress unverified boosts. |
| Handle reuse, unlink or deletion during refresh, disabled provider | Discard late writes. No silent relink, cross-reader eviction or outbound call while disabled. |
