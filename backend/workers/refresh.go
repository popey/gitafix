package workers

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"time"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/models"
	"gitafix/sources"
)

// RecheckURL dispatches an exact cached open link by its stored identity.
// Never guess a provider from user input or choose between ambiguous rows.
func (w *Workers) RecheckURL(ctx context.Context, url string) error {
	if len(w.jobs) == 0 {
		return sources.ErrDisabled
	}
	var found issues.Cached
	// Match the (platform, host, url) index even on large catalogues.
	for source := range w.jobs {
		rows, err := database.DB.QueryContext(ctx, "SELECT "+issues.CachedColumns+
			" FROM issues WHERE platform=? AND host=? AND url=? AND state='open' LIMIT 2", source.Platform, source.Host, url)
		if err != nil {
			return err
		}
		for rows.Next() {
			if found.ID != 0 {
				rows.Close()
				return issues.ErrIncomplete
			}
			if err := rows.Scan(found.Dest()...); err != nil {
				rows.Close()
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	if found.ID == 0 {
		return sql.ErrNoRows
	}
	j := w.jobs[found.Source]
	if j.limited() {
		return sources.ErrBudget
	}
	_, err := refresh(ctx, j.Provider, found)
	return err
}

func refresh(ctx context.Context, p issues.Provider, c issues.Cached) (bool, error) {
	// Allow two full configured requests for a lookup and visibility check.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return issues.Refresh(ctx, p, c)
}

const feedLimit = 16

// RefreshStale admits a single batch across all visitors. Reserve the
// shared allowance round-robin before starting one serial loop per source.
// Slow checks cannot hold up other sources or extend the shared deadline.
func (w *Workers) RefreshStale(ctx context.Context, batch []models.Issue, stale map[int64]bool) bool {
	if w == nil || !w.feedMu.TryLock() {
		return false
	}
	defer w.feedMu.Unlock()
	if !time.Now().Before(w.reset) {
		w.reset = time.Now().Add(time.Minute)
		w.used = 0
	}
	if w.used >= feedLimit || ctx.Err() != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	bySource := make(map[issues.Source][]*models.Issue)
	var order []issues.Source
	for i := range batch {
		card := &batch[i]
		source := issues.Source{Platform: card.Platform, Host: card.Host}
		j := w.jobs[source]
		if !stale[card.ID] || !j.Interactive || j.limited() {
			continue
		}
		if len(bySource[source]) == 0 {
			order = append(order, source)
		}
		bySource[source] = append(bySource[source], card)
	}
	counts := make(map[issues.Source]int)
	remaining := feedLimit - w.used
	for round := 0; remaining > 0; round++ {
		any := false
		for _, source := range order {
			if round < len(bySource[source]) && remaining > 0 {
				counts[source]++
				remaining--
				any = true
			}
		}
		if !any {
			break
		}
	}
	var group sync.WaitGroup
	var changed atomic.Bool
	var attempted atomic.Int32
	for source, count := range counts {
		group.Go(func() {
			j := w.jobs[source]
			for _, card := range bySource[source][:count] {
				if ctx.Err() != nil || j.limited() {
					break
				}
				attempted.Add(1)
				refresh, err := issues.RefreshCard(ctx, j.Provider, card)
				if refresh {
					changed.Store(true)
				}
				if err != nil {
					break
				}
			}
		})
	}
	group.Wait()
	w.used += int(attempted.Load())
	return changed.Load()
}
