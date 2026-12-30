package workers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/models"
	"gitafix/sources"
)

type fake struct {
	source        issues.Source
	pages, checks int
	lookup        func(context.Context, issues.Reference) (issues.Issue, error)
	discover      func(context.Context, issues.Discovery) ([]issues.Issue, error)
}

func (p *fake) Source() issues.Source { return p.source }
func (p *fake) Discover(ctx context.Context, q issues.Discovery) ([]issues.Issue, error) {
	p.pages++
	if p.discover != nil {
		return p.discover(ctx, q)
	}
	i := p.item("1")
	return []issues.Issue{i, i}, nil // repeated hit
}
func (p *fake) Lookup(ctx context.Context, ref issues.Reference) (issues.Issue, error) {
	p.checks++
	if p.lookup != nil {
		return p.lookup(ctx, ref)
	}
	return p.item(ref.ExternalID), nil
}
func (p *fake) item(id string) issues.Issue {
	return issues.Issue{
		Reference: issues.Reference{Source: p.source, ExternalID: id, LookupKey: id,
			Project: issues.Project{ID: "42", Name: "example/demo"}, URL: "https://" + p.source.Host + "/example/demo/issues/" + id},
		State: issues.Open, Title: "Checked", CreatedAt: time.Now(),
	}
}
func (p *fake) job() Job {
	return Job{Provider: p, Interactive: true, Pages: []Page{{Provider: p, Limit: 2}}}
}

func withSources(t *testing.T, run func(*testing.T, *fake, *fake)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		if err := database.Initialize(filepath.Join(t.TempDir(), "workers.db")); err != nil {
			t.Fatal(err)
		}
		defer database.Close()
		if err := database.RunMigrations(); err != nil {
			t.Fatal(err)
		}
		run(t, &fake{source: issues.Source{Platform: "gitlab", Host: "gitlab.com"}}, &fake{source: issues.Source{Platform: "codeberg", Host: "codeberg.org"}})
	})
}

func (p *fake) populate(t *testing.T, count int) []models.Issue {
	t.Helper()
	cards := make([]models.Issue, count)
	for n := range cards {
		item := p.item(strconv.Itoa(n + 1))
		r, err := database.DB.Exec(`INSERT INTO issues(platform,host,external_id,lookup_key,project_id,repo,title,url,created_at,fetched_at)
            VALUES(?,?,?,?,?,?,'Original',?,CURRENT_TIMESTAMP,datetime('now','-2 days'))`,
			item.Platform, item.Host, item.ExternalID, item.LookupKey, item.Project.ID, item.Project.Name, item.URL)
		if err != nil {
			t.Fatal(err)
		}
		id, err := r.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		cards[n] = models.Issue{ID: id, Platform: item.Platform, Host: item.Host, ExternalID: item.ExternalID, ProjectID: item.Project.ID, URL: item.URL}
	}
	return cards
}

func TestSeedAndSchedules(t *testing.T) {
	withSources(t, func(t *testing.T, a, b *fake) {
		if _, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,created_at,fetched_at)
          VALUES(1,'example/demo','Disabled','https://github.com/example/demo/issues/1',CURRENT_TIMESTAMP,datetime('now','-4 days'))`); err != nil {
			t.Fatal(err)
		}
		a.populate(t, 1)
		a.lookup = func(ctx context.Context, _ issues.Reference) (issues.Issue, error) {
			<-ctx.Done()
			return issues.Issue{}, ctx.Err()
		}
		w := New(a.job(), b.job())
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); w.Run(ctx, 10*time.Minute, time.Minute) }()
		time.Sleep(61 * time.Second)
		synctest.Wait()
		cancel()
		<-done
		// The existing source skips the seed and both run on the next
		// discovery interval despite the blocked validation request.
		if a.pages != 1 || b.pages != 2 || a.checks != 1 || b.checks != 0 {
			t.Fatalf("checks/pages: %d/%d and %d/%d", a.checks, a.pages, b.checks, b.pages)
		}
		var rows, disabled int
		if err := database.DB.QueryRow("SELECT count(*),count(*) FILTER(WHERE platform='github' AND last_checked_at IS NULL) FROM issues").Scan(&rows, &disabled); err != nil || rows != 3 || disabled != 1 {
			t.Fatalf("expected exactly one per source and disabled GitHub untouched, got %d/%d: %v", rows, disabled, err)
		}
	})
}

func TestDiscoveryBoundsAndPartialFailure(t *testing.T) {
	withSources(t, func(t *testing.T, a, b *fake) {
		job := a.job()
		job.Pages = append(job.Pages, job.Pages[0])
		a.discover = func(_ context.Context, q issues.Discovery) ([]issues.Issue, error) {
			if q.Limit != 2 {
				t.Fatalf("limit %d", q.Limit)
			}
			if a.pages == 1 {
				return nil, issues.ErrIncomplete
			}
			return []issues.Issue{a.item("2")}, nil
		}
		if result := job.Discover(t.Context()); result.Added != 1 || !errors.Is(result.Err, issues.ErrIncomplete) {
			t.Fatalf("lost partial failure: %+v", result)
		}
		if result := job.Discover(t.Context()); result.Added != 0 || result.Err != nil {
			t.Fatalf("repeat import: %+v", result)
		}
		for _, pages := range [][]Page{nil, make([]Page, 101), {{Provider: b, Limit: 1}}, {{Provider: a, Limit: 101}}} {
			job.Pages = pages
			if result := job.Discover(t.Context()); result.Err == nil {
				t.Fatal("accepted invalid pages")
			}
		}
		if a.pages != 4 || b.pages != 0 {
			t.Fatal("invalid work reached provider")
		}
	})
}

func TestValidationFairnessAndProgress(t *testing.T) {
	withSources(t, func(t *testing.T, a, b *fake) {
		for _, p := range []*fake{a, b} {
			if _, err := database.DB.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<180)
            INSERT INTO issues(platform,host,external_id,lookup_key,project_id,repo,title,url,created_at,fetched_at)
            SELECT ?,?,x,x,'42','example/demo','Original',?||x,
            datetime('now', CASE WHEN x<=60 THEN '-2 days' ELSE '-90 days' END),
            datetime('now', CASE WHEN x<=60 THEN '-2 days' ELSE '-80 days' END) FROM n`, p.source.Platform, p.source.Host, "https://"+p.source.Host+"/example/demo/issues/"); err != nil {
				t.Fatal(err)
			}
			entries, err := pending(t.Context(), p.source, validationCursor{})
			if err != nil || len(entries) != 100 || entries[1].id-entries[0].id != 60 || entries[99].id-entries[0].id != 109 {
				t.Fatalf("queue %v: %v", entries, err)
			}
			// Resume past the first 100 old rows. The recent slice still
			// gets half the slots and both queues wrap without duplicates.
			cursor := validationCursor{after: [2]validationEntry{entries[0], entries[1]}}
			cursor.after[1].id += 99
			rotated, err := pending(t.Context(), p.source, cursor)
			if err != nil || len(rotated) != 100 || rotated[0].id != entries[2].id || rotated[1].id != cursor.after[1].id+1 || rotated[98].id != entries[0].id {
				t.Fatalf("rotated queue %v: %v", rotated, err)
			}
			seen := map[int64]bool{}
			for n, entry := range rotated {
				if entry.queue != n%2 || seen[entry.id] {
					t.Fatalf("entry %d out of order or repeated: %+v", n, entry)
				}
				seen[entry.id] = true
			}
		}
		a.lookup = func(_ context.Context, ref issues.Reference) (issues.Issue, error) {
			switch a.checks {
			case 1:
				return issues.Issue{}, context.DeadlineExceeded
			case 2:
				return a.item(ref.ExternalID), nil
			default:
				return issues.Issue{}, sources.ErrBudget
			}
		}
		if result := a.job().Validate(t.Context()); result.Checked != 1 || !errors.Is(result.Err, sources.ErrBudget) || a.checks != 3 {
			t.Fatalf("partial progress %+v, attempts %d", result, a.checks)
		}
		var checked int
		if err := database.DB.QueryRow("SELECT count(last_checked_at) FROM issues").Scan(&checked); err != nil || checked != 1 {
			t.Fatalf("failed checks marked fresh: %d, %v", checked, err)
		}
	})
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestThrottleCLIAndRecovery(t *testing.T) {
	withSources(t, func(t *testing.T, a, b *fake) {
		calls := 0
		clients, err := sources.Load(func(key string) string {
			if key == "ISSUE_SOURCES" {
				return `[{"platform":"gitlab","seeds":[{"id":"42"}]}]`
			}
			return ""
		}, transport(func(*http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"3"}}, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		client := clients["gitlab"]
		a.lookup = func(ctx context.Context, ref issues.Reference) (issues.Issue, error) {
			resp, err := client.Get(ctx, "https://gitlab.com/api/v4/projects/42")
			if err != nil {
				return issues.Issue{}, err
			}
			resp.Body.Close()
			return a.item(ref.ExternalID), nil
		}
		left, right := a.populate(t, 1)[0], b.populate(t, 1)[0]
		first := a.job()
		first.Limited = client.Paused
		w := New(first, b.job())
		ctx := t.Context()
		if result := first.Validate(ctx); result.Checked != 0 || !errors.Is(result.Err, sources.ErrBudget) {
			t.Fatalf("throttle: %+v", result)
		}
		if err := w.RecheckURL(ctx, left.URL); !errors.Is(err, sources.ErrBudget) {
			t.Fatalf("CLI during cooldown: %v", err)
		}
		if err := w.RecheckURL(ctx, right.URL); err != nil {
			t.Fatal(err)
		}
		if err := New(first).RecheckURL(ctx, right.URL); err != sql.ErrNoRows {
			t.Fatalf("disabled link: %v", err)
		}
		if err := w.RecheckURL(ctx, left.URL+"?unknown"); err != sql.ErrNoRows {
			t.Fatalf("uncached link: %v", err)
		}
		var title string
		if err := database.DB.QueryRow("SELECT title FROM issues WHERE id=? AND last_checked_at IS NULL", left.ID).Scan(&title); err != nil || title != "Original" {
			t.Fatalf("throttle changed row: %v", err)
		}
		time.Sleep(3 * time.Second)
		if err := w.RecheckURL(ctx, left.URL); err != nil || calls != 2 || a.checks != 2 || b.checks != 1 {
			t.Fatalf("CLI recovery: %d/%d/%d, %v", calls, a.checks, b.checks, err)
		}
		if _, err := database.DB.Exec("UPDATE issues SET url=? WHERE id=?", left.URL, right.ID); err != nil {
			t.Fatal(err)
		}
		if err := w.RecheckURL(ctx, left.URL); err != issues.ErrIncomplete {
			t.Fatalf("ambiguous link: %v", err)
		}
	})
}

func TestConcurrentInteractiveRefresh(t *testing.T) {
	withSources(t, func(t *testing.T, a, b *fake) {
		batch := append(a.populate(t, 10), b.populate(t, 10)...)
		stale := map[int64]bool{}
		for _, card := range batch {
			stale[card.ID] = true
		}
		a.lookup = func(ctx context.Context, _ issues.Reference) (issues.Issue, error) {
			<-ctx.Done()
			return issues.Issue{}, ctx.Err()
		}
		w := New(a.job(), b.job())
		start := time.Now()
		done := make(chan bool, 1)
		go func() { done <- w.RefreshStale(t.Context(), batch, stale) }()
		synctest.Wait()
		if w.RefreshStale(t.Context(), batch, stale) {
			t.Fatal("overlapping refresh")
		}
		if !<-done || time.Since(start) != 1500*time.Millisecond || a.checks != 1 || b.checks != 8 {
			t.Fatalf("interactive timeout after %s: %d/%d", time.Since(start), a.checks, b.checks)
		}
		w.RefreshStale(t.Context(), batch[10:], stale)
		w.RefreshStale(t.Context(), batch[10:], stale)
		if a.checks+b.checks != 16 {
			t.Fatalf("unexpected shared work: %d checks", a.checks+b.checks)
		}
		time.Sleep(time.Minute)
		if !w.RefreshStale(t.Context(), batch[10:11], stale) || b.checks != 16 {
			t.Fatal("minute budget did not recover")
		}
	})
}

func TestRunRotatesTruncatedValidationQueues(t *testing.T) {
	withSources(t, func(t *testing.T, a, b *fake) {
		// Each source can afford one lookup per run. The second source
		// starts in cooldown, so its rotation must be independent.
		var jobs []Job
		var order [2][]string
		start := time.Now()
		for i, p := range []*fake{a, b} {
			p.populate(t, 1)
			var next time.Time
			if p == b {
				next = start.Add(time.Minute)
			}
			job := p.job()
			job.Limited = func() bool { return time.Now().Before(next) }
			p.lookup = func(_ context.Context, ref issues.Reference) (issues.Issue, error) {
				order[i] = append(order[i], ref.ExternalID)
				next = time.Now().Add(time.Minute)
				// Take successful checks out of the queue without comparing
				// Go's virtual check time to SQLite's wall clock.
				return issues.Issue{Reference: ref, State: issues.Unavailable}, nil
			}
			jobs = append(jobs, job)
		}
		if _, err := database.DB.Exec(`UPDATE issues SET created_at=datetime('now','-90 days'),fetched_at=datetime('now','-80 days')`); err != nil {
			t.Fatal(err)
		}
		addRecent := func(id string) {
			t.Helper()
			for _, p := range []*fake{a, b} {
				item := p.item(id)
				if _, err := database.DB.Exec(`INSERT INTO issues(platform,host,external_id,lookup_key,project_id,repo,title,url,created_at,fetched_at)
                    VALUES(?,?,?,?,'42','example/demo','Recent',?,CURRENT_TIMESTAMP,datetime('now','-2 days'))`,
					item.Platform, item.Host, id, id, item.URL); err != nil {
					t.Fatal(err)
				}
			}
		}
		addRecent("2")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); New(jobs...).Run(ctx, time.Minute, time.Hour) }()
		time.Sleep(30 * time.Second)
		addRecent("3")
		time.Sleep(time.Minute)
		addRecent("4")
		time.Sleep(time.Minute)
		cancel()
		<-done
		for i, p := range []*fake{a, b} {
			if len(order[i]) < 2 || order[i][0] != "2" || order[i][1] != "1" {
				t.Fatalf("%s checked %v, want recent then oldest", p.source.Platform, order[i])
			}
			var old, recent int
			err := database.DB.QueryRow(`SELECT COUNT(*) FILTER(WHERE external_id='1'),COUNT(*) FILTER(WHERE external_id!='1')
                FROM issues WHERE platform=? AND state='unavailable'`, p.source.Platform).Scan(&old, &recent)
			if err != nil || old != 1 || recent != p.checks-1 || recent < 1 {
				t.Fatalf("%s checked %d old, %d recent in %d lookups: %v", p.source.Platform, old, recent, p.checks, err)
			}
		}
	})
}

func TestDiscoveryResumesWithoutLosingPartialFailure(t *testing.T) {
	withSources(t, func(t *testing.T, a, _ *fake) {
		job := a.job()
		second := &fake{source: a.source}
		job.Pages = append(job.Pages, second.job().Pages[0])
		a.discover = func(_ context.Context, q issues.Discovery) ([]issues.Issue, error) {
			q.Partial(sources.ErrBudget)
			return []issues.Issue{a.item("1")}, nil
		}
		second.discover = func(_ context.Context, _ issues.Discovery) ([]issues.Issue, error) {
			return []issues.Issue{second.item("2")}, nil
		}
		var sweep discoverySweep
		for i := range 2 {
			r, delay := job.discover(t.Context(), &sweep)
			if !errors.Is(r.Err, sources.ErrBudget) || r.Added != 1 || delay != 0 || a.pages != 1 || second.pages != i {
				t.Fatalf("fragment %d: %+v, delay %s, calls %d/%d", i, r, delay, a.pages, second.pages)
			}
		}
		// A successful next sweep can recover. A local preflight pause
		// should retry the untouched page, not mark the sweep incomplete.
		a.discover = nil
		job.BudgetDelay = func() time.Duration {
			if a.pages == 2 {
				return time.Minute
			}
			return 0
		}
		if r, delay := job.discover(t.Context(), &sweep); !errors.Is(r.Err, sources.ErrBudget) || delay != time.Minute || second.pages != 1 {
			t.Fatalf("local pause: %+v, delay %s, calls %d/%d", r, delay, a.pages, second.pages)
		}
		job.BudgetDelay = nil
		if r, _ := job.discover(t.Context(), &sweep); r.Err != nil || r.Added != 0 || a.pages != 2 || second.pages != 2 {
			t.Fatalf("recovery: %+v, calls %d/%d", r, a.pages, second.pages)
		}
	})
}

func TestDiscoveryPageDeadline(t *testing.T) {
	withSources(t, func(t *testing.T, a, _ *fake) {
		a.discover = func(ctx context.Context, _ issues.Discovery) ([]issues.Issue, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		start := time.Now()
		if r := a.job().Discover(t.Context()); !errors.Is(r.Err, context.DeadlineExceeded) || time.Since(start) != 30*time.Minute {
			t.Fatalf("deadline: %+v after %s", r, time.Since(start))
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(time.Second, cancel)
		start = time.Now()
		if r := a.job().Discover(ctx); !errors.Is(r.Err, context.Canceled) || time.Since(start) != time.Second {
			t.Fatalf("cancellation: %+v after %s", r, time.Since(start))
		}
	})
}

func TestRunAdvancesPastRecurringFailures(t *testing.T) {
	withSources(t, func(t *testing.T, recent, old *fake) {
		var jobs []Job
		var checked [2][]string
		for i, p := range []*fake{recent, old} {
			p.populate(t, 3)
			var next time.Time
			j := p.job()
			j.Limited = func() bool { return time.Now().Before(next) }
			p.lookup = func(_ context.Context, ref issues.Reference) (issues.Issue, error) {
				next = time.Now().Add(time.Minute)
				checked[i] = append(checked[i], ref.ExternalID)
				if ref.ExternalID == "1" {
					return issues.Issue{}, issues.ErrIncomplete
				}
				return issues.Issue{Reference: ref, State: issues.Unavailable}, nil
			}
			jobs = append(jobs, j)
		}
		// Tie the timestamps so the local ID has to break the tie. Each
		// provider has only one populated queue and one lookup per run.
		if _, err := database.DB.Exec(`UPDATE issues SET fetched_at=datetime('now','-2 days'),
            created_at=CASE WHEN platform=? THEN datetime('now','-90 days') ELSE CURRENT_TIMESTAMP END`, old.source.Platform); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 210*time.Second)
		defer cancel()
		New(jobs...).Run(ctx, time.Minute, time.Hour)
		for i, p := range []*fake{recent, old} {
			if !slices.Equal(checked[i], []string{"1", "2", "1", "3"}) {
				t.Errorf("%s validations: %v", p.source.Platform, checked[i])
			}
			var failed, done int
			err := database.DB.QueryRow(`SELECT
                COUNT(*) FILTER (WHERE external_id='1' AND state='open' AND title='Original' AND last_checked_at IS NULL),
                COUNT(*) FILTER (WHERE external_id IN ('2','3') AND state='unavailable' AND last_checked_at IS NOT NULL)
                FROM issues WHERE platform=?`, p.source.Platform).Scan(&failed, &done)
			if err != nil || failed != 1 || done != 2 {
				t.Errorf("%s: preserved %d failures, validated %d siblings: %v", p.source.Platform, failed, done, err)
			}
		}
	})
}

func TestValidationMovesThroughFailingBacklog(t *testing.T) {
	withSources(t, func(t *testing.T, p, _ *fake) {
		if _, err := database.DB.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<105)
            INSERT INTO issues(platform,host,external_id,lookup_key,project_id,repo,title,url,created_at,fetched_at)
            SELECT ?,?,x,x,'42','example/demo','Original',?||x,datetime('now','-90 days'),datetime('now','-80 days')
            FROM n`, p.source.Platform, p.source.Host, "https://"+p.source.Host+"/example/demo/issues/"); err != nil {
			t.Fatal(err)
		}
		p.lookup = func(_ context.Context, ref issues.Reference) (issues.Issue, error) {
			if want := strconv.Itoa((p.checks-1)%105 + 1); ref.ExternalID != want {
				t.Fatalf("lookup %d: got %s, want %s", p.checks, ref.ExternalID, want)
			}
			return issues.Issue{}, issues.ErrIncomplete
		}
		var cursor validationCursor
		for i := 1; i <= 2; i++ {
			r := p.job().validate(t.Context(), &cursor)
			if r.Checked != 0 || !errors.Is(r.Err, issues.ErrIncomplete) || p.checks != i*100 {
				t.Fatalf("batch %d: %+v, attempts %d", i, r, p.checks)
			}
		}
		var unchanged int
		if err := database.DB.QueryRow("SELECT COUNT(*) FROM issues WHERE last_checked_at IS NULL AND state='open'").Scan(&unchanged); err != nil || unchanged != 105 {
			t.Fatalf("unchanged rows %d: %v", unchanged, err)
		}
	})
}
