package issues

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"gitafix/config"
	"gitafix/database"
	"gitafix/models"
)

const CachedColumns = `id,platform,host,external_id,repo,project_id,project_url,namespace,namespace_id,lookup_key,url,state,
    CAST(last_checked_at AS TEXT),(SELECT MAX(id) FROM issues),beginner_score`

type Cached struct {
	ID int64
	Reference
	State     State
	Card      *models.Issue // Only set for a card about to be shown.
	checkedAt sql.NullString
	lastID    int64
	score     sql.Null[int]
}

func (c *Cached) Dest() []any {
	return []any{&c.ID, &c.Platform, &c.Host, &c.ExternalID, &c.Project.Name, &c.Project.ID, &c.Project.URL,
		&c.Project.Namespace, &c.Project.NamespaceID, &c.LookupKey, &c.URL, &c.State, &c.checkedAt, &c.lastID, &c.score}
}

func find(ctx context.Context, source Source, id string) (Cached, error) {
	var c Cached
	err := database.DB.QueryRowContext(ctx, "SELECT "+CachedColumns+` FROM issues
        WHERE platform=? AND host=? AND external_id=?`, source.Platform, source.Host, id).Scan(c.Dest()...)
	if err == sql.ErrNoRows {
		return Cached{}, nil
	}
	return c, err
}

// RecheckURL looks up an exact cached open link only within this source.
func RecheckURL(ctx context.Context, p Provider, url string) error {
	source := p.Source()
	var c Cached
	err := database.DB.QueryRowContext(ctx, "SELECT "+CachedColumns+` FROM issues
        WHERE platform=? AND host=? AND url=? AND state='open'`, source.Platform, source.Host, url).Scan(c.Dest()...)
	if err != nil {
		return err
	}
	_, err = Refresh(ctx, p, c)
	return err
}

// Match the snapshot observed before the request. A stale lookup must
// neither insert a new record nor change a different or already closed one.
const checkedIssue = `id=? AND platform=? AND host=? AND external_id=? AND repo=? AND project_id=?
    AND project_url=? AND namespace=? AND namespace_id=? AND lookup_key=? AND url=? AND state=? AND last_checked_at IS ?`

func (c Cached) args(values ...any) []any {
	return append(values, c.ID, c.Platform, c.Host, c.ExternalID, c.Project.Name, c.Project.ID, c.Project.URL,
		c.Project.Namespace, c.Project.NamespaceID, c.LookupKey, c.URL, c.State, c.checkedAt)
}

// Start times and completed checks must be strictly ordered even when
// several operations share a clock tick. SQLite CURRENT_TIMESTAMP alone
// has only second precision.
const checkLayout = "2006-01-02 15:04:05.000000000"

var checkClock struct {
	sync.Mutex
	last time.Time
}

func checkTime() time.Time {
	checkClock.Lock()
	defer checkClock.Unlock()
	now := time.Now().UTC()
	if !now.After(checkClock.last) {
		now = checkClock.last.Add(time.Nanosecond)
	}
	checkClock.last = now
	return now
}

// Mark the catalogue before discovery starts. New rows have no last check,
// so record the largest allocated ID as well as the time of the request.
func discoveryStart(ctx context.Context) (int64, string, error) {
	var lastID int64
	err := database.DB.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM issues").Scan(&lastID)
	return lastID, checkTime().Format(checkLayout), err
}

// A Launchpad bug can back tasks in several projects. Retire only open
// tasks whose public evidence predates the request. Use the original
// ID bound for older rows without a check time. Saves keep their IDs.
func (s Source) hideLookup(ctx context.Context, key string, lastID int64, lookupStarted time.Time) error {
	if s.Platform != "launchpad" || s.Host != "launchpad.net" || key == "" || lookupStarted.IsZero() {
		return ErrIncomplete
	}
	tx, err := database.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// A task can close while the private read is in flight. Retain the
	// latest withdrawal independently of how many open tasks remain.
	var latest string
	err = tx.QueryRowContext(ctx, `INSERT INTO issue_lookup_withdrawals
		(platform,host,lookup_key,withdrawn_at) VALUES (?,?,?,?)
		ON CONFLICT(platform,host,lookup_key) DO UPDATE SET
			withdrawn_at=MAX(withdrawn_at,excluded.withdrawn_at)
		RETURNING withdrawn_at`, s.Platform, s.Host, key, lookupStarted.UTC().Format(checkLayout)).Scan(&latest)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE issues SET state='unavailable', last_checked_at=?
		WHERE platform=? AND host=? AND lookup_key=? AND state='open'
		AND ((last_checked_at IS NULL AND id<=?) OR last_checked_at<=?)`,
		latest, s.Platform, s.Host, key, lastID, latest)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (c Cached) unavailable(ctx context.Context, wholeProject bool, started time.Time) (bool, error) {
	const update = `UPDATE issues SET state='unavailable',last_checked_at=? WHERE `
	if wholeProject {
		// GitLab and Codeberg verify numeric IDs, so this includes siblings that
		// still have the old path after a rename. Path-based checks must
		// remain scoped to the exact project and path that were checked.
		path := "repo=?"
		if c.Platform == "github" && c.Host == "github.com" {
			path += " COLLATE NOCASE"
		}
		_, err := database.DB.ExecContext(ctx, update+`platform=? AND host=? AND state='open'
            AND ((platform='gitlab' AND host='gitlab.com') OR (platform='codeberg' AND host='codeberg.org') OR `+path+`)
            AND id<=? AND (id=? OR last_checked_at IS NULL OR last_checked_at<?)
            AND project_id=(SELECT project_id FROM issues WHERE `+checkedIssue+`)`,
			c.args(checkTime().Format(checkLayout), c.Platform, c.Host, c.Project.Name, c.lastID, c.ID, started.Format(checkLayout))...)
		return err == nil, err
	}
	_, err := database.DB.ExecContext(ctx, update+checkedIssue, c.args(checkTime().Format(checkLayout))...)
	return err == nil, err
}

type change struct {
	cached      Cached
	item        Issue
	lookup      bool
	hint        *string
	task, human string
	confidence  float64
	tags        *string
	score       *int

	written  bool
	language string
}

// Discovery and single-item lookups refresh rows in place. Prepare content
// before taking the write lock, and commit the entire bounded batch together.
func save(ctx context.Context, changes []change) (int, error) {
	if len(changes) == 0 {
		return 0, ctx.Err()
	}
	for i := range changes {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		c := &changes[i]
		c.task = issueLanguage(c.item.Body)
		// Only an omitted lookup hint may reuse the stored value. An
		// unrecognized setting clears it just like removal on discovery.
		if !c.lookup || c.item.LanguageHint != "" {
			c.hint = new(config.HintLabel(c.item.LanguageHint))
		}
		if c.item.ProjectLanguage != nil {
			c.item.ProjectLanguage = new(strings.TrimSpace(*c.item.ProjectLanguage))
		}
		c.human, c.confidence = detectHumanLanguage(c.item.Title, c.item.Body)
		if c.item.Tags != nil {
			encoded, err := json.Marshal(c.item.Tags)
			if err != nil {
				return 0, err
			}
			c.tags = new(string(encoded))
			c.score = new(beginnerScore(c.item.Tags, c.item.LabelAliases))
		}
	}

	tx, err := database.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	inserted := 0
	for i := range changes {
		c := &changes[i]
		if err := c.write(ctx, tx); err == sql.ErrNoRows {
			continue // Another request changed this snapshot.
		} else if err != nil {
			return 0, err
		}
		c.written = true
		if c.cached.ID == 0 {
			inserted++
		}
	}
	// Promoting a legacy project or owner also changes sibling identities.
	// Wait until every hit has been checked against its original snapshot.
	promoted := make(map[Project]bool)
	for i := range changes {
		c := &changes[i]
		if !c.written || promoted[c.item.Project] {
			continue
		}
		if err := PromoteProject(ctx, tx, c.item.Source, c.item.Project); err != nil {
			return 0, err
		}
		promoted[c.item.Project] = true
	}
	// Import validates the whole page against one source. Track additions
	// at commit, including known-repository imports and pages committed
	// before a scheduled poll is interrupted. Unregistered sources have no row.
	if inserted > 0 {
		source := changes[0].item.Source
		if _, err := tx.ExecContext(ctx, `UPDATE source_worker_status SET last_addition=CURRENT_TIMESTAMP
			WHERE platform=? AND host=? AND enabled=1`, source.Platform, source.Host); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

// REPLACE would break saves, swipes and flags.
func (c *change) write(ctx context.Context, tx *sql.Tx) error {
	item, cached := c.item, c.cached
	p := item.Project
	var checkedAt *string
	publicTask := item.Platform == "launchpad" && item.State == Open
	if publicTask {
		// A pending privacy check must be able to retire a delayed
		// public result, including a cache hit inserted after it started.
		checkedAt = new(item.LookupStarted.Format(checkLayout))
	} else if cached.ID != 0 {
		checkedAt = new(checkTime().Format(checkLayout))
	}
	// Keep the withdrawal check in the write itself. A separate SELECT
	// would start a deferred SQLite read transaction that cannot wait
	// for another writer when upgrading its lock. Open snapshots already
	// have the checkedIssue guard.
	visible := "1"
	var visibilityArgs []any
	if publicTask && cached.State != Open {
		visible = `NOT EXISTS (SELECT 1 FROM issue_lookup_withdrawals
			WHERE platform=? AND host=? AND lookup_key=? AND withdrawn_at>=?)`
		visibilityArgs = []any{item.Platform, item.Host, item.LookupKey, checkedAt}
	}
	write := func(query string, args ...any) error {
		return tx.QueryRowContext(ctx, query, append(args, visibilityArgs...)...).Scan(&c.language)
	}
	if cached.ID == 0 {
		return write(`
            INSERT INTO issues (platform,host,external_id,github_id,project_id,namespace_id,namespace,project_url,
                repo,lookup_key,url,title,description,repo_language,language_hint,language,tags,beginner_score,created_at,comment_count,repo_stars,
                repo_description,detected_language,language_confidence,repo_contributors,repo_forks,last_checked_at)
            SELECT ?,?,?,?,?,?,?,?,?,?,?,?,?,COALESCE(:lang,''),:hint,
                COALESCE(NULLIF(?,''),NULLIF(:lang,''),:hint),COALESCE(?,'[]'),?,?,?,?,?,?,?,?,?,?
            WHERE `+visible+`
            ON CONFLICT(platform,host,external_id) DO NOTHING RETURNING language`,
			item.Platform, item.Host, item.ExternalID, item.GitHubID, p.ID, p.NamespaceID, p.Namespace, p.URL,
			p.Name, item.LookupKey, item.URL, item.Title, item.Body, sql.Named("lang", item.ProjectLanguage), sql.Named("hint", c.hint),
			c.task, c.tags, c.score,
			item.CreatedAt, item.Comments, item.Stars, item.ProjectDescription, c.human, c.confidence, item.Contributors, item.Forks, checkedAt)
	}
	// A legacy path change alone cannot prove a transfer. Retain the
	// language and contributor count until superseded or a transfer is
	// confirmed. Other project details need a matching path or native ID.
	provisional := cached.Source.provisional(cached.Project.ID, cached.Project.Name)
	sameProject := cached.Project.ID == p.ID || (provisional && strings.EqualFold(cached.Project.Name, p.Name))
	// Legacy GitHub issues can have a separate task language. Do not
	// promote a seed hint to repository metadata or take a language
	// inherited from the previous project across a confirmed transfer.
	return write(`UPDATE issues SET
            state=?,closed_at=?,last_checked_at=?,
            repo=?,project_id=?,namespace_id=?,namespace=?,project_url=?,lookup_key=?,url=?,
            title=?,description=?,detected_language=?,language_confidence=?,
            repo_language=COALESCE(:lang,CASE WHEN :same OR :provisional THEN
                COALESCE(repo_language,CASE WHEN platform='github' THEN NULLIF(language,language_hint COLLATE NOCASE) END) END,''),
            language_hint=COALESCE(:hint,CASE WHEN :same THEN language_hint END,''),
            language=COALESCE(NULLIF(?,''),
                NULLIF(COALESCE(:lang,CASE WHEN :same THEN repo_language END),''),
                NULLIF(COALESCE(:hint,CASE WHEN :same THEN language_hint END),''),
                CASE WHEN platform='github' AND (:provisional OR language IS NOT repo_language COLLATE NOCASE)
                    THEN NULLIF(language,language_hint COLLATE NOCASE) END,''),
            tags=COALESCE(?,tags),beginner_score=COALESCE(?,beginner_score),comment_count=COALESCE(?,comment_count),
            repo_stars=COALESCE(?,CASE WHEN :same THEN repo_stars END),
            repo_description=COALESCE(?,CASE WHEN :same THEN repo_description END),
            repo_contributors=COALESCE(?,CASE WHEN :same OR :provisional THEN repo_contributors END),
            repo_forks=COALESCE(?,CASE WHEN :same THEN repo_forks END)
            WHERE `+checkedIssue+` AND `+visible+` RETURNING language`,
		cached.args(item.State, item.ClosedAt, checkedAt, p.Name, p.ID, p.NamespaceID, p.Namespace, p.URL, item.LookupKey, item.URL,
			item.Title, item.Body, c.human, c.confidence, sql.Named("lang", item.ProjectLanguage), sql.Named("same", sameProject), sql.Named("provisional", provisional),
			sql.Named("hint", c.hint), c.task, c.tags, c.score, item.Comments, item.Stars, item.ProjectDescription, item.Contributors, item.Forks)...)
}

// PromoteProject resolves provisional GitHub IDs with the issue update or
// activity import. Never move rows at the old path of a transferred issue
// or overwrite a native ID, even when names are reused.
func PromoteProject(ctx context.Context, tx *sql.Tx, source Source, p Project) error {
	if source.Platform != "github" || source.Host != "github.com" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE issues SET project_id=? WHERE platform=? AND host=?
        AND project_id='path:'||lower(?) AND repo=? COLLATE NOCASE`, p.ID, source.Platform, source.Host, p.Name, p.Name); err != nil {
		return err
	}
	if p.NamespaceID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE issues SET namespace_id=? WHERE platform=? AND host=?
        AND namespace_id='path:'||lower(?) AND namespace=? COLLATE NOCASE`, p.NamespaceID, source.Platform, source.Host, p.Namespace, p.Namespace)
	return err
}
