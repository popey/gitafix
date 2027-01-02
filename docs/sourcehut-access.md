# SourceHut tracker read prerequisite

**Status on 1 January 2027** — anonymous requests to
`https://todo.sr.ht/query` for tracker lookup and for lookup through
a public tracker's owner returned HTTP 401. A public tracker page was
readable in a browser. No successful GraphQL ticket read has been
verified. Leave SourceHut out of `ISSUE_SOURCES`. The existing client
configuration alone does not install an importer.

## Verify access before implementing discovery

Use only a public tracker approved for this check. Follow the
[service access model](https://sourcehut.org/blog/2020-09-25-api-2-updates/)
and [todo.sr.ht schema](https://docs.sourcehut.org/todo.sr.ht/).
Use a separate read-only grant. Never put secrets in a URL, shell history,
test, screenshot or issue comment. The following are query documents for
an authorised GraphQL client. Do not run them in CI. At every step,
including Identify, stop on HTTP failure, GraphQL errors, incomplete
data, non-public visibility or any mismatch with the approved tracker.

1. Have the operator verify the full mapping between the approved owner,
   tracker name and opaque tracker resource ID (RID). A supplied RID alone
   cannot establish that association. The top-level `trackers` query lists
   the caller's own trackers. If the mapping is unverified, run Identify
   with the owner and tracker names from the approved public page. This requires
   additional PROFILE read access as well as TRACKERS read access.

   ```graphql
   query Identify($owner: String!, $name: String!) {
     user(username: $owner) {
       tracker(name: $name) { rid name visibility }
     }
   }
   ```

2. With TRACKERS read access alone, check
   `query Check($rid: ID!) { tracker(rid: $rid) { rid name visibility } }`.
   Require the RID and tracker name from the verified mapping and
   `PUBLIC`. Reject `UNLISTED` and `PRIVATE`. Do not fetch ticket data
   until this check succeeds.
3. For a known public ticket, verify the minimum combined read scopes
   TRACKERS and TICKETS. The schema declares these scopes. Their
   sufficiency on the deployed service still needs confirmation.

   ```graphql
   query Read($rid: ID!, $id: Int!) {
     tracker(rid: $rid) {
       rid visibility
       ticket(id: $id) { id ref status resolution }
     }
   }
   ```

4. Check for HTTP success, no GraphQL errors, unchanged public RID and a
   matching tracker-local ID. Compare the result with the public ticket
   at `https://todo.sr.ht/~OWNER/TRACKER/NUMBER`. This path pattern was
   observed in public tracker links. Verify the canonical owner before
   constructing links. Reading `owner` also requires PROFILE access.
   Record only the scope names, date and result. Keep payloads private.

## Import rules to test after verification

- Give two owners identically named trackers, each with ticket 1.
  Supply the other owner's RID and assert the client stops before Read.
- Bound `tickets(cursor:)` by page and candidate counts. Stop on a null
  cursor, reject repeated cursors and verify visibility on every page.
  Scope ticket identity to RID and ticket number. Two trackers can both
  have ticket 1. Never infer a Git repository from a tracker name.
- Require a beginner label and unresolved REPORTED or CONFIRMED status.
  Withhold PENDING and IN_PROGRESS work. Close only confirmed RESOLVED
  tickets. Preserve saves across state changes. Map subject, nullable
  body, labels and creation time. Leave repository metrics unknown.
- Exercise throttling, visibility changes and partial HTTP 200 responses
  with offline fixtures. Errors or missing data cannot confirm closure.
