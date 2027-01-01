// Package workers schedules independent discovery and validation for each
// enabled source. Only adapters registered at startup can make requests.
package workers

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math/rand/v2"
	"sync"
	"time"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/sources"
)

// Page is one bounded search, followed by optional provider-specific pacing.
type Page struct {
	Provider issues.Provider
	Limit    int
	Delay    time.Duration
}

type Job struct {
	// DiscoveryContext scopes adapter caches to one serial run of pages.
	// Lookups, other runs and resumed sweeps never share these values.
	DiscoveryContext func(context.Context) context.Context
	Provider         issues.Provider
	Pages            []Page
	Interactive      bool
	Limited          func() bool          // Keep the adapter's quota reserve for other uses.
	BudgetDelay      func() time.Duration // Time until the next search can start, before attempting a page.
}

type Workers struct {
	jobs   map[issues.Source]Job
	feedMu sync.Mutex
	reset  time.Time
	used   int
}

func New(jobs ...Job) *Workers {
	w := &Workers{jobs: make(map[issues.Source]Job)}
	for _, j := range jobs {
		w.jobs[j.Provider.Source()] = j
	}
	return w
}

// Run blocks until cancellation. Each timer starts after its last batch to
// avoid stacking work when a service is slow or unreachable.
func (w *Workers) Run(ctx context.Context, validateInterval, fetchInterval time.Duration) {
	var group sync.WaitGroup
	if err := register(ctx, w.jobs); err != nil && ctx.Err() == nil {
		// A transient status write failure should not stop ingestion.
		log.Printf("Could not register source workers: %v", err)
		group.Go(func() {
			for wait(ctx, time.Minute) == nil {
				if register(ctx, w.jobs) == nil {
					return
				}
			}
		})
	}
	for source, j := range w.jobs {
		group.Go(func() {
			var cursor validationCursor
			for ctx.Err() == nil {
				j.validate(ctx, &cursor)
				if wait(ctx, validateInterval) != nil {
					return
				}
			}
		})
		group.Go(func() {
			var seeded bool
			err := database.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM issues WHERE platform=? AND host=?)", source.Platform, source.Host).Scan(&seeded)
			if err != nil {
				record(ctx, source, "discovery", Result{Err: err})
			}
			var sweep discoverySweep
			var delay time.Duration
			if err != nil || seeded {
				delay = fetchInterval
			}
			resumed := false
			for wait(ctx, delay) == nil {
				start := sweep.next
				result, retry := j.discover(ctx, &sweep)
				record(ctx, source, "discovery", result)
				// Resume after a budget reset with jitter. Allow one retry
				// without progress, then fall back to the normal interval.
				resumed = retry > 0 && (!resumed || sweep.next > start)
				delay = fetchInterval
				if resumed {
					delay = min(fetchInterval, retry+rand.N(time.Second))
				}
			}
		})
	}
	group.Wait()
}

func wait(ctx context.Context, duration time.Duration) error {
	if duration <= 0 {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(duration):
		return nil
	}
}

type Result struct {
	Added, Checked    int
	Err               error
	discoveryProgress bool
}

func (j Job) limited() bool {
	return j.Limited != nil && j.Limited()
}

// Discover commits successful searches independently. Preserve a failure
// even if later pages succeed, and count only committed inserts.
func (j Job) Discover(ctx context.Context) Result {
	r, _ := j.discover(ctx, new(discoverySweep))
	return r
}

// One sweep covers each configured page once. Count additions per fragment,
// but carry failed or partially processed pages through to the final result.
type discoverySweep struct {
	next     int
	failure  error
	progress bool
}

func (j Job) discover(ctx context.Context, sweep *discoverySweep) (Result, time.Duration) {
	var r Result
	if len(j.Pages) == 0 || len(j.Pages) > 100 {
		return Result{Err: issues.ErrIncomplete}, 0
	}
	for _, page := range j.Pages {
		if page.Provider.Source() != j.Provider.Source() || page.Limit < 1 || page.Limit > 100 {
			return Result{Err: issues.ErrIncomplete}, 0
		}
	}
	if j.DiscoveryContext != nil {
		ctx = j.DiscoveryContext(ctx)
	}
	for sweep.next < len(j.Pages) {
		if ctx.Err() != nil {
			r.Err = ctx.Err()
			return r, 0
		}
		// Discovery can resume after a local reset. Check the delay
		// before the shared preflight would stop it for the full interval.
		if j.BudgetDelay != nil {
			if delay := j.BudgetDelay(); delay > 0 {
				r.Err = sources.ErrBudget
				return r, delay
			}
		}
		if j.limited() {
			r.Err = sources.ErrBudget
			return r, 0
		}
		page := j.Pages[sweep.next]
		sweep.next++
		// GitHub's largest search may need 61 requests, including project
		// and contributor checks, at a configured minimum of three per minute.
		pageCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		added, written, err := issues.ImportPage(pageCtx, page.Provider, page.Limit)
		cancel()
		r.Added += added
		// Complete pages count even when empty. Incomplete pages only
		// advance the sweep if an insert or refresh actually committed.
		if err == nil || written {
			sweep.progress = true
		}
		if err != nil {
			if !errors.Is(sweep.failure, sources.ErrBudget) {
				sweep.failure = err
			}
			if errors.Is(err, sources.ErrBudget) {
				break
			}
		}
		if err := wait(ctx, page.Delay); err != nil {
			r.Err = err
			return r, 0
		}
	}
	r.Err = sweep.failure
	r.discoveryProgress = sweep.progress
	if sweep.next == len(j.Pages) {
		*sweep = discoverySweep{}
	}
	return r, 0
}

const dueForValidation = `platform=? AND host=? AND state='open'
    AND COALESCE(last_checked_at,fetched_at)<datetime('now','-24 hours')`

type validationEntry struct {
	id      int64
	checked string
	queue   int
}

// Each source remembers its position independently of the timestamp of
// the last successful check. A restart simply restores oldest-first order.
type validationCursor struct {
	oldestFirst bool
	after       [2]validationEntry
}

const remainingDue = `
    SELECT id, COALESCE(last_checked_at,fetched_at) AS checked
    FROM issues WHERE ` + dueForValidation + `
      AND id NOT IN (SELECT id FROM recent)`

// Keep the same 50 recent slots regardless of retries so a failed recent
// row cannot immediately jump into the other queue. For the remaining
// backlog, bound each side of the cursor before interleaving the queues.
// The separate checked>=? lets SQLite seek on the source check index.
const validationQueue = `
 WITH recent AS MATERIALIZED (
    SELECT id, COALESCE(last_checked_at,fetched_at) AS checked
    FROM issues WHERE ` + dueForValidation + `
      AND created_at>=datetime('now','-30 days')
    ORDER BY checked,id LIMIT 50
 ), oldest AS MATERIALIZED (` + remainingDue + `
      AND checked>=? AND (checked,id)>(?,?)
    ORDER BY checked,id LIMIT 100
 ), wrap AS (` + remainingDue + `
      AND (checked,id)<=(?,?)
    ORDER BY checked,id LIMIT (100 - (SELECT COUNT(*) FROM oldest))
 )
 SELECT id,checked,queue FROM (
    SELECT id,checked,0 AS queue,
        ROW_NUMBER() OVER (ORDER BY (checked,id) <= (?,?),checked,id) AS position FROM recent
    UNION ALL
    SELECT id,checked,1,ROW_NUMBER() OVER (ORDER BY wrapped,checked,id) FROM (
        SELECT id,checked,0 AS wrapped FROM oldest
        UNION ALL
        SELECT id,checked,1 FROM wrap
    )
 ) ORDER BY position,queue != ? LIMIT 100`

func pending(ctx context.Context, source issues.Source, cursor validationCursor) ([]validationEntry, error) {
	recent, oldest := cursor.after[0], cursor.after[1]
	rows, err := database.DB.QueryContext(ctx, validationQueue,
		source.Platform, source.Host,
		source.Platform, source.Host, oldest.checked, oldest.checked, oldest.id,
		source.Platform, source.Host, oldest.checked, oldest.id,
		recent.checked, recent.id, cursor.oldestFirst)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []validationEntry
	for rows.Next() {
		var e validationEntry
		if err := rows.Scan(&e.id, &e.checked, &e.queue); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func (j Job) Validate(ctx context.Context) Result {
	var cursor validationCursor
	return j.validate(ctx, &cursor)
}

func (j Job) validate(ctx context.Context, cursor *validationCursor) (r Result) {
	source := j.Provider.Source()
	defer func() { record(ctx, source, "validation", r) }()
	if err := Cleanup(ctx, source); err != nil {
		r.Err = err
	}
	entries, err := pending(ctx, source, *cursor)
	if err != nil {
		r.Err = err
		return
	}
	attempts := 0
	for n, entry := range entries {
		if ctx.Err() != nil {
			r.Err = ctx.Err()
			break
		}
		if j.limited() {
			r.Err = sources.ErrBudget
			break
		}
		// An earlier lookup can move a project, promote its legacy identity
		// or close a sibling, so always reload before making the request.
		var issue issues.Cached
		err := database.DB.QueryRowContext(ctx, "SELECT "+issues.CachedColumns+" FROM issues WHERE id=? AND "+dueForValidation, entry.id, source.Platform, source.Host).Scan(issue.Dest()...)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			r.Err = err
			break
		}
		attempts++
		_, err = refresh(ctx, j.Provider, issue)
		if err != nil {
			r.Err = err
			limited := errors.Is(err, sources.ErrBudget)
			// Give a lookup interrupted by earlier work a full window next
			// time. If it exhausted the window on its own, let others try.
			if !limited || attempts == 1 {
				cursor.after[entry.queue] = entry
			}
			if limited {
				break
			}
		} else {
			// Once this queue makes progress, give earlier failures a
			// chance to recover even if new rows keep becoming due.
			cursor.after[entry.queue] = validationEntry{}
			r.Checked++
		}
		if n+1 < len(entries) {
			if err := wait(ctx, time.Second); err != nil {
				r.Err = err
				break
			}
		}
	}
	// A one-check budget may never reach the second queue. Alternate the
	// first slot after a truncated batch, including when its first lookup
	// failed transiently. A cooldown with no work must not consume a turn.
	if attempts > 0 && errors.Is(r.Err, sources.ErrBudget) {
		cursor.oldestFirst = !cursor.oldestFirst
	}
	return
}

// Cleanup preserves user history, saved items and reports.
func Cleanup(ctx context.Context, source issues.Source) error {
	_, err := database.DB.ExecContext(ctx, `
   DELETE FROM issues WHERE platform=? AND host=? AND state='closed' AND closed_at < datetime('now','-24 hours')
   AND NOT EXISTS (SELECT 1 FROM saved_issues WHERE issue_id=issues.id)
   AND NOT EXISTS (SELECT 1 FROM swipe_history WHERE issue_id=issues.id)
   AND NOT EXISTS (SELECT 1 FROM issue_flags WHERE issue_id=issues.id)
 `, source.Platform, source.Host)
	return err
}
