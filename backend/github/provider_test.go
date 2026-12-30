package github

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/models"
)

// This adapter has only in-memory data. Its opaque upstream IDs, nested
// project paths and missing metrics exercise assumptions outside GitHub.
type offlineProvider struct {
	item      issues.Issue
	extra     []issues.Issue
	err       error
	during    func()
	limit     int
	omitCache bool
}

func (*offlineProvider) Source() issues.Source {
	return issues.Source{Platform: "gitlab", Host: "gitlab.com"}
}

func (p *offlineProvider) Discover(_ context.Context, q issues.Discovery) ([]issues.Issue, error) {
	p.limit = q.Limit
	if p.during != nil {
		if !p.omitCache {
			if _, err := q.CachedProject(p.item.ExternalID); err != nil {
				return nil, err
			}
		}
		p.during()
	}
	return append([]issues.Issue{p.item}, p.extra...), p.err
}

func (p *offlineProvider) Lookup(_ context.Context, ref issues.Reference) (issues.Issue, error) {
	if p.during != nil {
		p.during()
	}
	return p.item, p.err
}

func offlineIssue(number int) issues.Issue {
	id := fmt.Sprintf("local:%d", number)
	return issues.Issue{
		Reference: issues.Reference{
			Source: (&offlineProvider{}).Source(), ExternalID: id, LookupKey: fmt.Sprint(number),
			URL:     fmt.Sprintf("https://gitlab.com/sample/group/tools/-/issues/%d", number),
			Project: issues.Project{ID: "tools:a", Name: "sample/group/tools", Namespace: "sample/group", NamespaceID: "grp:1"},
		},
		Title: "Update page", Body: webTask, State: issues.Open, Tags: []string{"good first issue"},
		ProjectLanguage: new("Python"), Comments: new(3), Forks: new(0), CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func readSnapshot(t *testing.T, source issues.Source, id string) issues.Cached {
	t.Helper()
	var c issues.Cached
	err := database.DB.QueryRow("SELECT "+issues.CachedColumns+
		" FROM issues WHERE platform=? AND host=? AND external_id=?", source.Platform, source.Host, id).Scan(c.Dest()...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestProviderLifecycle(t *testing.T) {
	for _, name := range []string{"GitHub", "offline"} {
		t.Run(name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				const french = "Veuillez modifier la documentation de cette page pour expliquer comment les utilisateurs peuvent mettre à jour leur profil et enregistrer leurs préférences."
				fake := &offlineProvider{item: offlineIssue(7)}
				var adapter issues.Provider = fake
				externalID := fake.item.ExternalID
				if name == "GitHub" {
					externalID = "42"
					search := searchTarget("Python", "good first issue", 1)
					const lookup = "/repos/example/mixed/issues/7"
					const edited = `{"id":42,"html_url":"https://github.com/example/mixed/issues/7","title":"Documentation","body":"` + french + `","labels":[{"name":"help wanted"}],"comments":0,`
					adapter = provider{client: discoveryClient(t,
						discoveryReply{target: search, body: results(hit(42, "mixed", "Update page", webTask))},
						discoveryReply{target: "/repos/example/mixed", body: `{"id":15,"owner":{"id":5},"visibility":"public","language":"Python","forks_count":0}`},
						discoveryReply{target: "/repos/example/mixed/contributors?anon=true&per_page=1", body: "[]"},
						discoveryReply{target: lookup, body: edited + `"state":"open"}`},
						discoveryReply{target: lookup, body: edited + `"state":"closed","closed_at":"2026-01-02T00:00:00Z"}`},
						discoveryReply{target: search, body: results(hit(42, "mixed", "Reopened", webTask))},
					), language: "Python", label: "good first issue"}
				}

				ctx := t.Context()
				if n, err := issues.Import(ctx, adapter, 1); n != 1 || err != nil {
					t.Fatalf("imported %d: %v", n, err)
				}
				if name == "offline" && fake.limit != 1 {
					t.Fatalf("discovery limit = %d", fake.limit)
				}
				cached := readSnapshot(t, adapter.Source(), externalID)
				_, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader');
                    INSERT INTO saved_issues(user_id,issue_id) VALUES('reader',?)`, cached.ID)
				if err != nil {
					t.Fatal(err)
				}

				check := func(task string, fresh bool) {
					t.Helper()
					var id int64
					var title, body, state, language, repoLanguage, tags, human string
					var closed, checked bool
					var confidence float64
					var stars sql.NullInt64
					var forks, comments int
					err := database.DB.QueryRow(`SELECT i.id,title,description,state,language,repo_language,tags,detected_language,language_confidence,
                        closed_at IS NOT NULL,last_checked_at IS NOT NULL,repo_stars,repo_forks,comment_count
                        FROM issues i JOIN saved_issues s ON s.issue_id=i.id WHERE s.user_id='reader'`).
						Scan(&id, &title, &body, &state, &language, &repoLanguage, &tags, &human, &confidence, &closed, &checked, &stars, &forks, &comments)
					want := fake.item
					wantTags, _ := json.Marshal(want.Tags)
					if err != nil || id != cached.ID || title != want.Title || body != want.Body || state != string(want.State) ||
						closed != (want.State == issues.Closed) || checked != fresh || language != task || repoLanguage != "Python" ||
						tags != string(wantTags) || stars.Valid || forks != 0 || comments != *want.Comments {
						t.Fatalf("id %d, %q, %q, %s, closed %t checked %t, languages %s/%s, tags %s, metrics %v/%d/%d, err %v",
							id, title, body, state, closed, checked, language, repoLanguage, tags, stars, forks, comments, err)
					}
					if body == french && (human != "fr" || confidence <= 0) {
						t.Errorf("detected %s with confidence %v", human, confidence)
					}
				}
				check("TypeScript", false)
				fake.item.Title, fake.item.Body = "Documentation", french
				fake.item.Tags, fake.item.Comments = []string{"help wanted"}, new(0)
				if _, err := issues.Refresh(ctx, adapter, cached); err != nil {
					t.Fatal(err)
				}
				check("Python", true)
				fake.item.State, fake.item.ClosedAt = issues.Closed, new(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
				if changed, err := issues.Refresh(ctx, adapter, readSnapshot(t, adapter.Source(), externalID)); err != nil || !changed {
					t.Fatalf("close changed=%t: %v", changed, err)
				}
				check("Python", true)
				fake.item = offlineIssue(7)
				fake.item.Title = "Reopened"
				if n, err := issues.Import(ctx, adapter, 1); n != 0 || err != nil {
					t.Fatalf("reopened as %d new issues: %v", n, err)
				}
				check("TypeScript", true)
			})
		})
	}
}

func TestKnownRepositoryAndLanguageSearchShareIssue(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		if _, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader');
            INSERT INTO user_known_repos(user_id,repo_full_name,relationship) VALUES('reader','example/mixed','starred')`); err != nil {
			t.Fatal(err)
		}
		known := func(label string) discoveryReply {
			return discoveryReply{target: "/search/issues?per_page=10&q=" + url.QueryEscape("repo:example/mixed is:public is:issue is:open label:"+label),
				body: results(hit(42, "mixed", "Known repository", webTask))}
		}
		scriptActivity(t,
			discoveryReply{target: searchTarget("Go", "good first issue", 30), body: results(hit(42, "mixed", "Ordinary search", ""))},
			discoveryReply{target: "/repos/example/mixed", body: `{"id":15,"owner":{"id":5},"visibility":"public","language":"Go"}`},
			discoveryReply{target: "/repos/example/mixed/contributors?anon=true&per_page=1", body: "[]"},
			discoveryReply{target: searchTarget("Go", "help wanted", 20), body: results()},
			known("good-first-issue"), known(`"good first issue"`),
		)
		if err := FetchIssuesForLanguages([]string{"Go"}); err != nil {
			t.Fatal(err)
		}
		id := readCachedIssue(t, 42).ID
		if err := FetchIssuesFromKnownRepos("reader"); err != nil {
			t.Fatal(err)
		}
		var count int
		err := database.DB.QueryRow(`SELECT count(*) FROM issues WHERE id=? AND title='Known repository'
            AND language='TypeScript' AND repo_language='Go' AND last_checked_at IS NOT NULL AND (SELECT count(*) FROM issues)=1`, id).Scan(&count)
		if err != nil || count != 1 {
			t.Fatalf("known-repository import did not refresh the same row: %d, %v", count, err)
		}
	})
}

func TestInconclusiveResultsLeaveCachedIssueAlone(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		ctx := t.Context()
		original := offlineIssue(1)
		duplicate := original
		duplicate.Title = "Second page"
		// A repeated hit in the same discovery must not count as a later check.
		p := &offlineProvider{item: original, extra: []issues.Issue{duplicate}}
		if _, err := issues.Import(ctx, p, 0); err == nil {
			t.Fatal("accepted zero limit")
		}
		if _, err := issues.Import(ctx, p, 1); err == nil {
			t.Fatal("accepted oversized response")
		}
		if n, err := issues.Import(ctx, p, 2); err != nil || n != 1 {
			t.Fatalf("inserted %d duplicates, err %v", n, err)
		}
		cached := readSnapshot(t, p.Source(), original.ExternalID)
		verify := func() {
			t.Helper()
			var state, title string
			var checked bool
			err := database.DB.QueryRow("SELECT title,state,last_checked_at IS NOT NULL FROM issues WHERE id=?", cached.ID).Scan(&title, &state, &checked)
			if err != nil || title != original.Title || state != "open" || checked {
				t.Fatalf("got %q, state %s, checked %t, err %v", title, state, checked, err)
			}
		}
		verify()
		for _, bad := range []struct {
			name   string
			change func(*issues.Issue)
		}{
			{"unknown state", func(i *issues.Issue) { i.State = "" }},
			{"partial", func(i *issues.Issue) { i.Title = "" }},
			{"wrong source", func(i *issues.Issue) { i.Host = "other.example" }},
			{"wrong identity", func(i *issues.Issue) { i.ExternalID = "" }},
			{"missing lookup key", func(i *issues.Issue) { i.LookupKey = "" }},
			{"wrong issue URL", func(i *issues.Issue) { i.URL = "https://example.org/issues/1" }},
			{"wrong project URL", func(i *issues.Issue) { i.Project.URL = "https://example.org/project" }},
		} {
			invalid := duplicate
			bad.change(&invalid)
			if _, err := issues.Import(ctx, &offlineProvider{item: duplicate, extra: []issues.Issue{invalid}}, 2); !errors.Is(err, issues.ErrIncomplete) {
				t.Fatalf("import %s: %v", bad.name, err)
			}
			if _, err := issues.Refresh(ctx, &offlineProvider{item: invalid}, cached); !errors.Is(err, issues.ErrIncomplete) {
				t.Fatalf("lookup %s: %v", bad.name, err)
			}
			verify()
		}
		gone := issues.Issue{Reference: original.Reference, State: issues.Unavailable}
		for _, failure := range []error{ErrRateLimited, errors.New("missing credentials"), context.DeadlineExceeded, issues.ErrIncomplete} {
			if _, err := issues.Refresh(ctx, &offlineProvider{item: gone, err: failure}, cached); !errors.Is(err, failure) {
				t.Fatalf("failure %v returned %v", failure, err)
			}
			verify()
		}
		if changed, err := issues.Refresh(ctx, &offlineProvider{item: gone}, cached); err != nil || !changed {
			t.Fatalf("confirmed disappearance changed=%t: %v", changed, err)
		}
		if got := readSnapshot(t, p.Source(), original.ExternalID); got.State != issues.Unavailable {
			t.Fatalf("state %s", got.State)
		}
		if n, err := issues.Import(ctx, p, 2); n != 0 || err != nil {
			t.Fatalf("restoring public issue inserted %d: %v", n, err)
		}
		if got := readSnapshot(t, p.Source(), original.ExternalID); got.ID != cached.ID || got.State != issues.Open {
			t.Fatalf("restored issue %+v", got)
		}
	})
}

func TestConcurrentChecksOfSameLink(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		ctx := t.Context()
		original := offlineIssue(1)
		importOne := func(item issues.Issue) {
			t.Helper()
			if _, err := issues.Import(ctx, &offlineProvider{item: item}, 1); err != nil {
				t.Fatal(err)
			}
		}
		importOne(original)
		importOne(original) // A non-null last_checked_at, on the same virtual clock tick.
		for _, state := range []issues.State{issues.Open, issues.Closed, issues.Unavailable, issues.ProjectUnavailable} {
			earlier := readSnapshot(t, original.Source, original.ExternalID)
			late := &offlineProvider{item: original}
			late.item.State = state
			late.item.Title = "stale response"
			if state == issues.Closed {
				late.item.ClosedAt = new(time.Now())
			}
			newer := original
			newer.Title = "newer than " + string(state)
			var latest issues.Cached
			late.during = func() {
				importOne(newer)
				latest = readSnapshot(t, original.Source, original.ExternalID)
			}
			if changed, err := issues.Refresh(ctx, late, earlier); err != nil || !changed {
				t.Fatalf("stale %s changed=%t: %v", state, changed, err)
			}
			if current := readSnapshot(t, original.Source, original.ExternalID); current != latest {
				t.Fatalf("stale %s changed snapshot %+v", state, current)
			}
			var title string
			if err := database.DB.QueryRow("SELECT title FROM issues WHERE id=?", earlier.ID).Scan(&title); err != nil || title != newer.Title {
				t.Fatalf("stale %s overwrote title %q: %v", state, title, err)
			}
		}
		// A delayed project metadata lookup during discovery has the same guard.
		newer := original
		newer.Title = "more recent edit"
		if _, err := issues.Import(ctx, &offlineProvider{item: original, during: func() { importOne(newer) }}, 1); err != nil {
			t.Fatal(err)
		}
		var title string
		if err := database.DB.QueryRow("SELECT title FROM issues").Scan(&title); err != nil || title != newer.Title {
			t.Fatalf("late search wrote %q, err %v", title, err)
		}
	})
}

func TestDelayedProjectLookupProtectsNewerSiblings(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		ctx := t.Context()
		first := offlineIssue(1)
		if n, err := issues.Import(ctx, &offlineProvider{item: first, extra: []issues.Issue{offlineIssue(2), offlineIssue(3)}}, 3); n != 3 || err != nil {
			t.Fatalf("inserted %d: %v", n, err)
		}
		cached := readSnapshot(t, first.Source, first.ExternalID)
		p := &offlineProvider{item: issues.Issue{Reference: first.Reference, State: issues.ProjectUnavailable}, during: func() {
			if n, err := issues.Import(ctx, &offlineProvider{item: offlineIssue(2), extra: []issues.Issue{offlineIssue(4)}}, 2); n != 1 || err != nil {
				t.Fatalf("inserted %d: %v", n, err)
			}
		}}
		if changed, err := issues.Refresh(ctx, p, cached); err != nil || !changed {
			t.Fatalf("project changed=%t: %v", changed, err)
		}
		for n, want := range []issues.State{issues.Unavailable, issues.Open, issues.Unavailable, issues.Open} {
			item := readSnapshot(t, first.Source, offlineIssue(n+1).ExternalID)
			if item.State != want {
				t.Errorf("issue %d: state %s, want %s", n+1, item.State, want)
			}
		}
	})
}

func TestRefreshCardMetadata(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		p := &offlineProvider{item: offlineIssue(1)}
		if _, err := issues.Import(t.Context(), p, 1); err != nil {
			t.Fatal(err)
		}
		item := p.item
		c := readSnapshot(t, p.Source(), item.ExternalID)
		card := models.Issue{
			ID: c.ID, Platform: c.Platform, Host: c.Host, ExternalID: c.ExternalID, URL: c.URL,
			ProjectID: c.Project.ID, NamespaceID: c.Project.NamespaceID,
			Language: "TypeScript", Title: item.Title, Description: item.Body, Tags: item.Tags, CommentCount: item.Comments, RepoForks: item.Forks,
		}
		check := func(want bool) {
			t.Helper()
			if changed, err := issues.RefreshCard(t.Context(), p, &card); err != nil || changed != want {
				t.Fatalf("feed should rerun = %t, want %t, err %v", changed, want, err)
			}
		}
		check(false)
		p.item.Tags = []string{}
		check(true)
		card.Tags = p.item.Tags
		p.item.Comments = new(0)
		check(true)
		card.CommentCount = p.item.Comments
		check(false)
	})
}

func TestImportRollsBackBatchOnWriteFailure(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		if _, err := database.DB.Exec(`CREATE TEMP TRIGGER reject_second BEFORE INSERT ON issues
            WHEN NEW.external_id='local:2' BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`); err != nil {
			t.Fatal(err)
		}
		p := &offlineProvider{item: offlineIssue(1), extra: []issues.Issue{offlineIssue(2)}}
		if n, err := issues.Import(t.Context(), p, 2); err == nil || n != 0 {
			t.Fatalf("inserted %d, err %v", n, err)
		}
		var count int
		if err := database.DB.QueryRow("SELECT count(*) FROM issues").Scan(&count); err != nil || count != 0 {
			t.Fatalf("partial batch left %d rows, err %v", count, err)
		}
	})
}

func TestSearchCannotReopenIssueClosedDuringRequest(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		ctx := t.Context()
		const link = "https://github.com/example/mixed/issues/7"
		if _, err := database.DB.Exec(`INSERT INTO issues(github_id,project_id,namespace_id,repo,title,url,created_at)
            VALUES(42,'15','5','example/mixed','Original',?,CURRENT_TIMESTAMP)`, link); err != nil {
			t.Fatal(err)
		}
		target := searchTarget("Go", "good first issue", 1)
		search := provider{language: "Go", label: "good first issue"}
		search.client = testClient(t, "", func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/search/issues" {
				t.Fatalf("unexpected request %s", r.URL.Path)
			}
			// The newer lookup commits before the older search can inspect the cache.
			client := discoveryClient(t, discoveryReply{target: "/repos/example/mixed/issues/7", body: `{
                "id":42,"number":7,"state":"closed","title":"Closed after search started","body":null,
                "html_url":"https://github.com/example/mixed/issues/7",
                "created_at":"2026-01-01T00:00:00Z","closed_at":"2026-01-02T00:00:00Z"}`})
			if changed, err := issues.Refresh(ctx, provider{client: client}, readCachedIssue(t, 42)); err != nil || !changed {
				t.Fatalf("close changed=%t, err %v", changed, err)
			}
			body := results(hit(42, "mixed", "Stale open result", ""))
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		verify := func(wantState, wantTitle string) {
			t.Helper()
			if n, err := issues.Import(ctx, search, 1); err != nil || n != 0 {
				t.Fatalf("inserted %d, err %v", n, err)
			}
			var state, title string
			var closed bool
			err := database.DB.QueryRow("SELECT state,title,closed_at IS NOT NULL FROM issues WHERE github_id=42").Scan(&state, &title, &closed)
			if err != nil || state != wantState || title != wantTitle || closed != (wantState == "closed") {
				t.Fatalf("state %q, title %q, closed %t, err %v", state, title, closed, err)
			}
		}
		verify("closed", "Closed after search started")
		// A later search can reopen it, even on the same virtual clock tick.
		search.client = discoveryClient(t, discoveryReply{target: target, body: results(hit(42, "mixed", "Reopened", ""))})
		verify("open", "Reopened")
	})
}

func TestDiscoveryWithoutCacheSkipsNewerRows(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		ctx := t.Context()
		first, second := offlineIssue(1), offlineIssue(2)
		if _, err := issues.Import(ctx, &offlineProvider{item: first}, 1); err != nil {
			t.Fatal(err)
		}
		late := &offlineProvider{item: first, extra: []issues.Issue{second}, omitCache: true, during: func() {
			first.Title, second.Title = "Edited during search", "Inserted during search"
			if n, err := issues.Import(ctx, &offlineProvider{item: first, extra: []issues.Issue{second}}, 2); err != nil || n != 1 {
				t.Fatalf("nested import: inserted %d, err %v", n, err)
			}
		}}
		if n, err := issues.Import(ctx, late, 2); err != nil || n != 0 {
			t.Fatalf("late import: inserted %d, err %v", n, err)
		}
		for _, item := range []issues.Issue{first, second} {
			var title string
			var checked bool
			err := database.DB.QueryRow("SELECT title,last_checked_at IS NOT NULL FROM issues WHERE external_id=?", item.ExternalID).Scan(&title, &checked)
			if err != nil || title != item.Title || checked != (item.ExternalID == first.ExternalID) {
				t.Errorf("issue %s: title %q, checked %t, err %v", item.ExternalID, title, checked, err)
			}
		}
	})
}
