package workers

import (
	"context"
	"errors"
	"log"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/sources"
)

func record(ctx context.Context, source issues.Source, name string, result Result) {
	if ctx.Err() != nil {
		return
	}
	outcome := "complete"
	if errors.Is(result.Err, sources.ErrBudget) {
		outcome = "deferred"
	} else if result.Err != nil {
		outcome = "failed"
	}
	log.Printf("%s %s %s: added %d, checked %d", source.Platform, name, outcome, result.Added, result.Checked)
	// Preserve the legacy GitHub monitor heartbeat during rollout.
	if source.Platform == "github" && name == "validation" && result.Checked > 0 {
		if _, err := database.DB.ExecContext(ctx, "INSERT OR REPLACE INTO worker_status(name,last_success) VALUES('validation',CURRENT_TIMESTAMP)"); err != nil {
			log.Printf("Could not record validation: %v", err)
		}
	}
}
