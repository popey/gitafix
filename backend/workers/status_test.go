package workers

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/sources"
)

func statusDB(t *testing.T) {
	t.Helper()
	if err := database.Initialize(filepath.Join(t.TempDir(), "status.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
}

func expectStatus(t *testing.T, condition string, args ...any) {
	t.Helper()
	var ok bool
	if err := database.DB.QueryRow("SELECT "+condition, args...).Scan(&ok); err != nil || !ok {
		t.Fatalf("expected %s with %v (got %v, %v)", condition, args, ok, err)
	}
}

func TestRegistrationAcrossRestarts(t *testing.T) {
	statusDB(t)
	ctx := t.Context()
	github := issues.Source{Platform: "github", Host: "github.com"}
	gitlab := issues.Source{Platform: "gitlab", Host: "gitlab.com"}
	_, err := database.DB.Exec(`
		INSERT INTO worker_status VALUES('validation','2001-01-01');
		INSERT INTO issues(github_id,repo,title,url,created_at,fetched_at)
		VALUES(1,'a/b','Issue','url',CURRENT_TIMESTAMP,'2001-01-02')`)
	if err != nil {
		t.Fatal(err)
	}
	jobs := map[issues.Source]Job{github: {}, gitlab: {}}
	if err := register(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, "pending=1 AND last_addition='2001-01-02' FROM source_worker_status WHERE platform='github'")
	expectStatus(t, "pending=0 AND last_addition IS NULL FROM source_worker_status WHERE platform='gitlab'")
	expectStatus(t, "last_success='2001-01-01' FROM worker_status WHERE name='validation'")
	if _, err := database.DB.Exec("UPDATE source_worker_status SET enabled_since='2001-01-03',discovery_success='2001-01-04'"); err != nil {
		t.Fatal(err)
	}
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	delete(jobs, github)
	if err := register(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, "COUNT(*)=1 FROM source_worker_status")
	expectStatus(t, "platform='gitlab' AND enabled_since='2001-01-03' AND discovery_success='2001-01-04' FROM source_worker_status")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := register(cancelled, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled registration: %v", err)
	}
	expectStatus(t, "COUNT(*)=1 FROM source_worker_status")
	New().Run(ctx, time.Minute, time.Hour)
	expectStatus(t, "COUNT(*)=0 FROM source_worker_status")
	expectStatus(t, "COUNT(*)=1 FROM worker_status WHERE name='source_workers'")
	// Cached rows predate this activation. Give discovery its first interval.
	if err := register(ctx, map[issues.Source]Job{github: {}}); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, "last_addition IS NULL AND pending=1 AND discovery_success IS NULL FROM source_worker_status")
}

type statusProvider struct {
	batch []issues.Issue
	err   error
}

func (*statusProvider) Source() issues.Source {
	return issues.Source{Platform: "gitlab", Host: "gitlab.com"}
}

func (p *statusProvider) Discover(_ context.Context, _ issues.Discovery) ([]issues.Issue, error) {
	return p.batch, p.err
}

func (p *statusProvider) Lookup(_ context.Context, ref issues.Reference) (issues.Issue, error) {
	return issues.Issue{Reference: ref, State: issues.Open, Title: "Issue"}, p.err
}

func TestImportRecordsAdditionBeforeScheduledReport(t *testing.T) {
	statusDB(t)
	ctx := t.Context()
	github := &fake{source: issues.Source{Platform: "github", Host: "github.com"}}
	github.discover = func(context.Context, issues.Discovery) ([]issues.Issue, error) {
		item := github.item("1")
		item.GitHubID = new(int64(1))
		return []issues.Issue{item}, nil
	}
	jobs := New(github.job(), Job{Provider: &statusProvider{}}).jobs
	if err := register(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	// Imports from known repositories never submit a scheduler report.
	n, err := issues.Import(ctx, github, 1)
	if err != nil || n != 1 {
		t.Fatalf("imported %d: %v", n, err)
	}
	const fresh = `last_addition IS NOT NULL AND added=0 AND discovery_success IS NULL
		AND discovery_attempt IS NULL FROM source_worker_status WHERE platform='github'`
	expectStatus(t, fresh)
	expectStatus(t, "last_addition IS NULL FROM source_worker_status WHERE platform='gitlab'")

	// A scheduled page can also commit before shutdown interrupts reporting.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	record(cancelled, github.source, "discovery", Result{Added: n})
	if err := register(ctx, jobs); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, fresh)

	// Reporting an old result must not move the timestamp to the end of a long poll.
	if _, err := database.DB.Exec("UPDATE source_worker_status SET last_addition='2001-01-01' WHERE platform='github'"); err != nil {
		t.Fatal(err)
	}
	record(ctx, github.source, "discovery", Result{Added: n})
	expectStatus(t, `last_addition='2001-01-01' AND added=1 AND discovery_success IS NOT NULL
		FROM source_worker_status WHERE platform='github'`)
}

func TestAdditionStatusAndInsertRollbackTogether(t *testing.T) {
	statusDB(t)
	ctx := t.Context()
	p := &fake{source: issues.Source{Platform: "gitlab", Host: "gitlab.com"}}
	if err := register(ctx, New(p.job()).jobs); err != nil {
		t.Fatal(err)
	}
	if _, err := database.DB.Exec(`CREATE TRIGGER reject_addition BEFORE UPDATE OF last_addition
		ON source_worker_status BEGIN SELECT RAISE(ABORT,'status unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if n, err := issues.Import(ctx, p, 2); n != 0 || err == nil {
		t.Fatalf("expected failed import, got %d: %v", n, err)
	}
	expectStatus(t, "COUNT(*)=0 FROM issues")
	expectStatus(t, "last_addition IS NULL FROM source_worker_status")
}

func TestDiscoveryStatus(t *testing.T) {
	statusDB(t)
	ctx := t.Context()
	first, second := &statusProvider{}, &statusProvider{}
	source := first.Source()
	job := Job{Provider: first, Pages: []Page{{Provider: first, Limit: 1}, {Provider: second, Limit: 1}}}
	if err := register(ctx, New(job).jobs); err != nil {
		t.Fatal(err)
	}
	poll := func() { record(ctx, source, "discovery", job.Discover(ctx)) }
	poll()
	expectStatus(t, `discovery_result='complete' AND added=0 AND discovery_success IS NOT NULL
		AND last_addition IS NULL FROM source_worker_status`)
	if _, err := database.DB.Exec("UPDATE source_worker_status SET discovery_success='2001-01-01'"); err != nil {
		t.Fatal(err)
	}
	first.batch = []issues.Issue{{
		Reference: issues.Reference{Source: source, ExternalID: "7", LookupKey: "7",
			URL: "https://gitlab.com/a/b/-/issues/7", Project: issues.Project{ID: "11", Name: "a/b"}},
		Title: "Issue", State: issues.Open, CreatedAt: time.Now(),
	}}
	second.err = issues.ErrIncomplete
	poll()
	expectStatus(t, `discovery_result='partial' AND added=1 AND discovery_success='2001-01-01'
		AND last_addition IS NOT NULL FROM source_worker_status`)
	if _, err := database.DB.Exec("UPDATE source_worker_status SET last_addition='2001-01-02'"); err != nil {
		t.Fatal(err)
	}
	// Refreshing an existing issue and finding nothing both complete a page.
	const partial = `discovery_result='partial' AND added=0 AND discovery_success='2001-01-01'
		AND last_addition='2001-01-02' FROM source_worker_status`
	poll()
	expectStatus(t, partial)
	first.batch = nil
	poll()
	expectStatus(t, partial)

	// A budget pause between pages must preserve the completed empty page.
	var sweep discoverySweep
	job.BudgetDelay = func() time.Duration {
		if sweep.next == 1 {
			return time.Minute
		}
		return 0
	}
	r, _ := job.discover(ctx, &sweep)
	if !errors.Is(r.Err, sources.ErrBudget) || sweep.next != 1 {
		t.Fatalf("expected a pause before page two, got %+v at %d", r, sweep.next)
	}
	job.BudgetDelay = nil
	r, _ = job.discover(ctx, &sweep)
	record(ctx, source, "discovery", r)
	expectStatus(t, partial)
	first.err = issues.ErrIncomplete
	r, _ = job.discover(ctx, &sweep)
	record(ctx, source, "discovery", r)
	expectStatus(t, `discovery_result='failed' AND added=0 AND discovery_success='2001-01-01'
		AND last_addition='2001-01-02' FROM source_worker_status`)
	first.err = nil
	second.err = sources.ErrBudget
	poll()
	expectStatus(t, `discovery_result='deferred' AND added=0 AND discovery_success='2001-01-01'
		AND last_addition='2001-01-02' FROM source_worker_status`)
	second.err = nil
	poll()
	expectStatus(t, `discovery_result='complete' AND added=0 AND discovery_success>'2001-01-01'
		AND last_addition='2001-01-02' FROM source_worker_status`)
}

func TestDiscoveryAdditionsResetOnResume(t *testing.T) {
	statusDB(t)
	ctx := t.Context()
	empty := &statusProvider{}
	first := &fake{source: empty.Source()}
	job := first.job()
	job.Pages = append(job.Pages, Page{Provider: empty, Limit: 1})
	job.BudgetDelay = func() time.Duration {
		if first.pages > 0 {
			return time.Minute
		}
		return 0
	}
	if err := register(ctx, New(job).jobs); err != nil {
		t.Fatal(err)
	}

	var sweep discoverySweep
	r, delay := job.discover(ctx, &sweep)
	if delay != time.Minute || sweep.next != 1 {
		t.Fatalf("expected pause before second page, got delay %v at page %d", delay, sweep.next)
	}
	record(ctx, first.source, "discovery", r)
	expectStatus(t, `discovery_result='deferred' AND added=1 AND discovery_success IS NULL
		AND last_addition IS NOT NULL FROM source_worker_status`)

	// Give the first insertion a distinct time without waiting for SQLite's clock.
	if _, err := database.DB.Exec("UPDATE source_worker_status SET last_addition='2001-01-01'"); err != nil {
		t.Fatal(err)
	}
	job.BudgetDelay = nil
	r, _ = job.discover(ctx, &sweep)
	record(ctx, first.source, "discovery", r)
	expectStatus(t, `discovery_result='complete' AND added=0 AND discovery_success IS NOT NULL
		AND last_addition='2001-01-01' FROM source_worker_status`)
}

func TestIncompletePageStatus(t *testing.T) {
	statusDB(t)
	ctx := t.Context()
	p := &fake{source: issues.Source{Platform: "gitlab", Host: "gitlab.com"}}
	if err := register(ctx, New(p.job()).jobs); err != nil {
		t.Fatal(err)
	}
	p.populate(t, 1)
	poll := func(batch []issues.Issue, failure error, want string) {
		t.Helper()
		p.discover = func(_ context.Context, q issues.Discovery) ([]issues.Issue, error) {
			q.Partial(failure)
			return batch, nil
		}
		r := p.job().Discover(ctx)
		if r.Err != failure || r.Added != 0 {
			t.Fatalf("unexpected discovery result: %+v", r)
		}
		record(ctx, p.source, "discovery", r)
		expectStatus(t, `discovery_result=? AND added=0 AND discovery_success IS NULL
			AND last_addition IS NULL FROM source_worker_status`, want)
	}
	batch := []issues.Issue{p.item("1")}
	poll(batch, issues.ErrIncomplete, "partial")
	expectStatus(t, "title='Checked' AND last_checked_at IS NOT NULL FROM issues")
	poll(nil, issues.ErrIncomplete, "failed")
	poll(batch, sources.ErrBudget, "deferred")
	if n, err := issues.Import(ctx, p, 2); n != 0 || err != sources.ErrBudget {
		t.Fatalf("expected original budget error from Import, got %d: %v", n, err)
	}

	// A verified hit alone is insufficient if the update lost its snapshot.
	if _, err := database.DB.Exec(`CREATE TRIGGER skip_refresh BEFORE UPDATE ON issues
		BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	poll(batch, issues.ErrIncomplete, "failed")
}

func TestValidationStatus(t *testing.T) {
	statusDB(t)
	ctx := t.Context()
	p := &statusProvider{err: issues.ErrIncomplete}
	source := p.Source()
	job := Job{Provider: p}
	if err := register(ctx, New(job).jobs); err != nil {
		t.Fatal(err)
	}
	job.Validate(ctx)
	expectStatus(t, `validation_result='complete' AND checked=0 AND pending=0 AND validation_success IS NOT NULL
		AND validation_progress IS NOT NULL FROM source_worker_status`)
	if _, err := database.DB.Exec(`
		UPDATE source_worker_status SET validation_success='2001-01-01', validation_progress='2001-01-01';
		INSERT INTO issues(platform,host,external_id,lookup_key,project_id,repo,title,url,created_at,fetched_at)
		VALUES('gitlab','gitlab.com','7','7','11','a/b','Issue','https://gitlab.com/a/b/-/issues/7',CURRENT_TIMESTAMP,'2001-01-01')`); err != nil {
		t.Fatal(err)
	}
	job.Validate(ctx)
	expectStatus(t, `validation_result='failed' AND pending=1 AND checked=0
		AND validation_success='2001-01-01' AND validation_progress='2001-01-01' FROM source_worker_status`)
	job.Limited = func() bool { return true }
	job.Validate(ctx)
	expectStatus(t, `validation_result='deferred' AND validation_progress='2001-01-01' FROM source_worker_status`)
	record(ctx, source, "validation", Result{Checked: 1, Err: issues.ErrIncomplete})
	expectStatus(t, `validation_result='partial' AND checked=1 AND pending=1
		AND validation_success='2001-01-01' AND validation_progress>'2001-01-01' FROM source_worker_status`)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	record(cancelled, source, "validation", Result{})
	expectStatus(t, "validation_result='partial' FROM source_worker_status")
	p.err, job.Limited = nil, nil
	job.Validate(ctx)
	expectStatus(t, `validation_result='complete' AND pending=0 AND checked=1
		AND validation_success>'2001-01-01' FROM source_worker_status`)
	expectStatus(t, "COUNT(*)=0 FROM worker_status WHERE name='validation'")
}
