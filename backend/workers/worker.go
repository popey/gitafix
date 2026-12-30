// Package workers schedules independent discovery and validation for each
// enabled source. Only adapters registered at startup can make requests.
package workers

import (
	"context"
	"database/sql"
	"errors"
	"log"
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
	Provider    issues.Provider
	Pages       []Page
	Interactive bool
	Limited     func() bool // Keep the adapter's quota reserve for other uses.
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
			var oldestFirst bool
			for ctx.Err() == nil {
				j.validate(ctx, &oldestFirst)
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
			} else if !seeded {
				record(ctx, source, "discovery", j.Discover(ctx))
			}
			for wait(ctx, fetchInterval) == nil {
				record(ctx, source, "discovery", j.Discover(ctx))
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
	Added, Checked int
	Err            error
}

func (j Job) limited() bool {
	return j.Limited != nil && j.Limited()
}

// Discover commits successful searches independently. Preserve a failure
// even if later pages succeed, and count only committed inserts.
func (j Job) Discover(ctx context.Context) Result {
	var r Result
	// At most one page per configured seed (or built-in search).
	if len(j.Pages) == 0 || len(j.Pages) > 100 {
		return Result{Err: issues.ErrIncomplete}
	}
	for _, page := range j.Pages {
		if page.Provider.Source() != j.Provider.Source() || page.Limit < 1 || page.Limit > 100 {
			return Result{Err: issues.ErrIncomplete}
		}
	}
	for _, page := range j.Pages {
		if ctx.Err() != nil {
			r.Err = ctx.Err()
			break
		}
		if j.limited() {
			r.Err = sources.ErrBudget
			break
		}
		pageCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		added, err := issues.Import(pageCtx, page.Provider, page.Limit)
		cancel()
		r.Added += added
		if err != nil {
			r.Err = err
			if errors.Is(err, sources.ErrBudget) {
				break
			}
		}
		if err := wait(ctx, page.Delay); err != nil {
			r.Err = err
			break
		}
	}
	return r
}

const dueForValidation = `platform=? AND host=? AND state='open'
    AND COALESCE(last_checked_at,fetched_at)<datetime('now','-24 hours')`

// Interleave the oldest checks from the default feed with the oldest
// remaining checks so even a source with a small budget can serve both.
const validationQueue = `
 WITH recent AS (
    SELECT id, COALESCE(last_checked_at,fetched_at) AS checked
    FROM issues WHERE ` + dueForValidation + `
      AND created_at>=datetime('now','-30 days')
    ORDER BY checked,id LIMIT 50
 ), oldest AS (
    SELECT id, COALESCE(last_checked_at,fetched_at) AS checked
    FROM issues WHERE ` + dueForValidation + `
      AND id NOT IN (SELECT id FROM recent)
    ORDER BY checked,id LIMIT 100
 )
 SELECT id FROM (
    SELECT id, 0 AS queue, ROW_NUMBER() OVER (ORDER BY checked,id) AS position FROM recent
    UNION ALL
    SELECT id, 1, ROW_NUMBER() OVER (ORDER BY checked,id) FROM oldest
 ) ORDER BY position,queue != ? LIMIT 100`

func pending(ctx context.Context, source issues.Source, oldestFirst bool) ([]int64, error) {
	rows, err := database.DB.QueryContext(ctx, validationQueue, source.Platform, source.Host, source.Platform, source.Host, oldestFirst)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (j Job) Validate(ctx context.Context) Result {
	var oldestFirst bool
	return j.validate(ctx, &oldestFirst)
}

func (j Job) validate(ctx context.Context, oldestFirst *bool) (r Result) {
	source := j.Provider.Source()
	defer func() { record(ctx, source, "validation", r) }()
	if err := Cleanup(ctx, source); err != nil {
		r.Err = err
	}
	ids, err := pending(ctx, source, *oldestFirst)
	if err != nil {
		r.Err = err
		return
	}
	attempted := false
	for n, id := range ids {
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
		err := database.DB.QueryRowContext(ctx, "SELECT "+issues.CachedColumns+" FROM issues WHERE id=? AND "+dueForValidation, id, source.Platform, source.Host).Scan(issue.Dest()...)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			r.Err = err
			break
		}
		_, err = refresh(ctx, j.Provider, issue)
		if err != nil {
			r.Err = err
			if errors.Is(err, sources.ErrBudget) {
				break
			}
		} else {
			r.Checked++
		}
		attempted = true
		if n+1 < len(ids) {
			if err := wait(ctx, time.Second); err != nil {
				r.Err = err
				break
			}
		}
	}
	// A one-check budget may never reach the second queue. Alternate the
	// first slot after a truncated batch, including when its first lookup
	// failed transiently. A cooldown with no work must not consume a turn.
	if attempted && errors.Is(r.Err, sources.ErrBudget) {
		*oldestFirst = !*oldestFirst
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
