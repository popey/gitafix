package workers

import (
	"context"
	"errors"
	"log"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/sources"
)

// Publish the entire set atomically. A migration alone (e.g. -report) must
// not look like an explicit empty set. Keep history and the original grace
// period across restarts, but start a new period when a source is re-enabled.
func register(ctx context.Context, jobs map[issues.Source]Job) error {
	tx, err := database.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE source_worker_status SET enabled=0"); err != nil {
		return err
	}
	for source := range jobs {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO source_worker_status(platform,host,last_addition,pending)
			VALUES (?1,?2,
				CASE WHEN NOT EXISTS (SELECT 1 FROM worker_status WHERE name='source_workers')
					THEN (SELECT MAX(fetched_at) FROM issues WHERE platform=?1 AND host=?2) END,
				(SELECT COUNT(*) FROM issues WHERE `+dueForValidation+`))
			ON CONFLICT(platform,host) DO UPDATE SET enabled=1,pending=excluded.pending`,
			source.Platform, source.Host, source.Platform, source.Host)
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM source_worker_status WHERE enabled=0;
		INSERT OR REPLACE INTO worker_status(name,last_success) VALUES('source_workers',CURRENT_TIMESTAMP)`); err != nil {
		return err
	}
	return tx.Commit()
}

func record(ctx context.Context, source issues.Source, name string, result Result) {
	if ctx.Err() != nil {
		return
	}
	outcome := "complete"
	switch {
	case errors.Is(result.Err, sources.ErrBudget):
		outcome = "deferred"
	case result.Err != nil && (result.Added > 0 || result.Checked > 0):
		outcome = "partial"
	case result.Err != nil:
		outcome = "failed"
	}

	log.Printf("%s (%s) %s %s: added %d, checked %d", source.Platform, source.Host, name, outcome, result.Added, result.Checked)
	var err error
	switch name {
	case "discovery":
		// Earlier pages may have committed new rows even if a later page
		// failed. Empty successful polls must never advance last_addition.
		_, err = database.DB.ExecContext(ctx, `
			UPDATE source_worker_status SET discovery_attempt=CURRENT_TIMESTAMP,
				discovery_result=?1,added=?2,
				discovery_success=CASE WHEN ?1='complete' THEN CURRENT_TIMESTAMP ELSE discovery_success END,
				last_addition=CASE WHEN ?2>0 THEN CURRENT_TIMESTAMP ELSE last_addition END
			WHERE platform=?3 AND host=?4`, outcome, result.Added, source.Platform, source.Host)
	case "validation":
		// A mixed batch can still be making progress. A clean idle pass
		// gives newly due rows time to be picked up by the next batch.
		_, err = database.DB.ExecContext(ctx, `
			UPDATE source_worker_status SET validation_attempt=CURRENT_TIMESTAMP,
				validation_result=?1,checked=?2,
				validation_success=CASE WHEN ?1='complete' THEN CURRENT_TIMESTAMP ELSE validation_success END,
				validation_progress=CASE WHEN ?2>0 OR ?1='complete' THEN CURRENT_TIMESTAMP ELSE validation_progress END,
				pending=(SELECT COUNT(*) FROM issues WHERE `+dueForValidation+`)
			WHERE platform=? AND host=?`, outcome, result.Checked, source.Platform, source.Host, source.Platform, source.Host)
		// Keep the old monitor working during a rolling upgrade.
		if err == nil && result.Checked > 0 && source.Platform == "github" && source.Host == "github.com" {
			_, err = database.DB.ExecContext(ctx, `
				INSERT OR REPLACE INTO worker_status(name,last_success) VALUES('validation',CURRENT_TIMESTAMP)`)
		}
	}
	if err != nil && ctx.Err() == nil {
		log.Printf("Could not record %s for %s (%s): %v", name, source.Platform, source.Host, err)
	}
}
