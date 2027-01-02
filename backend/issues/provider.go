// Package issues imports public issues and refreshes the local catalogue.
// Adapters own search queries, pagination, identifiers and access checks.
package issues

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitafix/models"
	"gitafix/sources"
)

type Source struct {
	Platform, Host string
}

type Project struct {
	ID, Name, URL          string
	NamespaceID, Namespace string
}

// ExternalID is stable within the source. The project, lookup key and
// canonical web URL can all change when an issue is transferred.
type Reference struct {
	Source
	ExternalID, LookupKey, URL string
	Project                    Project
}

type State string

const (
	Open               State = "open"
	Closed             State = "closed"
	Unavailable        State = "unavailable"
	ProjectUnavailable State = "project_unavailable"
	// LookupUnavailable applies to all tasks sharing a confirmed non-public
	// resource within one source, even across projects.
	LookupUnavailable State = "lookup_unavailable"
)

type Issue struct {
	Reference
	GitHubID    *int64 // Compatibility with the original catalogue.
	State       State
	Title, Body string
	Tags        []string
	CreatedAt   time.Time
	ClosedAt    *time.Time

	// Shared resources retain the original request time on cache hits.
	LookupStarted time.Time

	// Adapters supply the seed hint and source-specific aliases separately
	// from the provider's display labels. Discovery supplies the current
	// hint (empty removes it). A lookup can omit it by leaving it empty.
	LanguageHint string
	LabelAliases map[string]string

	// Nil fields were not returned by this request. Preserve known
	// metadata on refresh, including the distinction between zero and null.
	ProjectLanguage, ProjectDescription  *string
	Comments, Stars, Forks, Contributors *int
}

// Discovery bounds the number of candidates per call. An adapter may reuse
// a cached project for that issue if public visibility is independently known.
type Discovery struct {
	Limit         int
	CachedProject func(externalID string) (Project, error)
	// Partial records incomplete coverage when independently verified hits
	// can still be committed. An error from Discover rejects the whole page.
	Partial func(error)
	// HideLookup withdraws recommendations immediately on confirmed loss
	// of visibility. A later failure in this page must not lose that signal.
	HideLookup func(lookupKey string, lookupStarted time.Time) error
}

// Discover returns public open issues. Lookup either confirms a state for
// the requested identity, or returns an error. Denials, throttling, partial
// responses and transport failures must never report unavailability.
type Provider interface {
	Source() Source
	Discover(context.Context, Discovery) ([]Issue, error)
	Lookup(context.Context, Reference) (Issue, error)
}

var ErrIncomplete = errors.New("incomplete or inconsistent issue response")

func (r Reference) valid() bool {
	return r.ExternalID != "" && r.Project.ID != "" && r.Project.Name != "" && r.LookupKey != "" &&
		sources.WebLink(r.Platform, r.Host, r.URL) != "" &&
		(r.Project.URL == "" || sources.WebLink(r.Platform, r.Host, r.Project.URL) != "")
}

func (i Issue) valid() bool {
	return i.Reference.valid() && strings.TrimSpace(i.Title) != "" &&
		((i.State == Open && i.ClosedAt == nil) || i.State == Closed)
}

// Import writes a bounded batch and returns the number of new issues.
func Import(ctx context.Context, p Provider, limit int) (int, error) {
	added, _, err := ImportPage(ctx, p, limit)
	return added, err
}

// ImportPage also reports whether any insert or refresh committed. A provider
// can return verified hits alongside a partial coverage error.
func ImportPage(ctx context.Context, p Provider, limit int) (added int, written bool, err error) {
	if limit < 1 {
		return 0, false, errors.New("positive discovery limit required")
	}
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	lastID, started, err := discoveryStart(ctx)
	if err != nil {
		return 0, false, err
	}
	// Remember the exact identity observed before any additional project
	// lookup so a delayed response cannot undo a transfer.
	source := p.Source()
	snapshots := make(map[string]Cached)
	current := func(id string) (Project, error) {
		if c, ok := snapshots[id]; ok {
			return c.Project, nil
		}
		c, err := find(ctx, source, id)
		if err != nil {
			return Project{}, err
		}
		snapshots[id] = c
		return c.Project, nil
	}
	var partial error
	batch, err := p.Discover(ctx, Discovery{
		Limit: limit, CachedProject: current, Partial: func(err error) { partial = err },
		HideLookup: func(key string, lookupStarted time.Time) error {
			return source.hideLookup(ctx, key, lastID, lookupStarted)
		},
	})
	if err != nil {
		return 0, false, err
	}
	if len(batch) > limit {
		return 0, false, errors.New("provider exceeded discovery limit")
	}
	// Validate the complete response before marking any row fresh.
	for _, item := range batch {
		if item.Source != source || !item.valid() || item.State != Open {
			return 0, false, ErrIncomplete
		}
		if _, err := current(item.ExternalID); err != nil {
			return 0, false, err
		}
		if snapshots[item.ExternalID].ID == 0 && item.CreatedAt.IsZero() {
			return 0, false, ErrIncomplete
		}
	}
	changes := make([]change, 0, len(batch))
	for _, item := range batch {
		cached, ok := snapshots[item.ExternalID]
		if !ok {
			continue // Repeated hit on another page.
		}
		delete(snapshots, item.ExternalID)
		if cached.ID > lastID || cached.checkedAt.String > started {
			continue // A newer result committed before the provider returned this ID.
		}
		changes = append(changes, change{cached: cached, item: item})
	}
	added, err = save(ctx, changes)
	if err != nil {
		return 0, false, err
	}
	for i := range changes {
		if changes[i].written {
			return added, true, partial
		}
	}
	return added, false, partial
}

// Refresh returns true if the feed should be selected again, including when
// a concurrent operation has moved or closed the previously selected row.
func Refresh(ctx context.Context, p Provider, cached Cached) (bool, error) {
	if cached.Source != p.Source() || cached.ID <= 0 || cached.State != Open || !cached.Reference.valid() {
		return false, ErrIncomplete
	}
	started := checkTime()
	item, err := p.Lookup(ctx, cached.Reference)
	if err != nil {
		return false, err
	}
	if item.Source != cached.Source || item.ExternalID != cached.ExternalID {
		return false, ErrIncomplete
	}
	if item.State == Unavailable || item.State == ProjectUnavailable || item.State == LookupUnavailable {
		if item.Reference != cached.Reference {
			return false, ErrIncomplete
		}
		if item.State == LookupUnavailable {
			err := cached.Source.hideLookup(ctx, cached.LookupKey, cached.lastID, item.LookupStarted)
			return err == nil, err
		}
		return cached.unavailable(ctx, item.State == ProjectUnavailable, started)
	}
	if !item.valid() {
		return false, ErrIncomplete
	}
	changes := []change{{cached: cached, item: item, lookup: true}}
	if _, err := save(ctx, changes); err != nil {
		return false, err
	}
	result := changes[0]
	card := cached.Card
	edited := card != nil && (card.Language != result.language || card.Title != item.Title || card.Description != item.Body ||
		(item.Tags != nil && !slices.Equal(card.Tags, item.Tags)) ||
		(result.score != nil && (!cached.score.Valid || cached.score.V != *result.score)) ||
		metricChanged(card.CommentCount, item.Comments) || metricChanged(card.RepoStars, item.Stars) ||
		metricChanged(card.RepoContributors, item.Contributors) || metricChanged(card.RepoForks, item.Forks))
	return !result.written || item.State != Open || cached.Reference != item.Reference || edited, nil
}

func metricChanged(previous, current *int) bool {
	return current != nil && (previous == nil || *previous != *current)
}

// Only GitHub used path-based IDs before native project and owner IDs
// were available. A matching path lets us recognize a promotion in place.
func (s Source) provisional(id, name string) bool {
	return s.Platform == "github" && s.Host == "github.com" && name != "" && id == "path:"+strings.ToLower(name)
}

func (s Source) unchangedOrPromoted(previous, current, name string) bool {
	if previous == current {
		return true
	}
	if !s.provisional(previous, name) {
		return false
	}
	id, err := strconv.ParseInt(current, 10, 64)
	return err == nil && id > 0 && strconv.FormatInt(id, 10) == current
}

// RefreshCard takes a current snapshot before checking an older feed result.
func RefreshCard(ctx context.Context, p Provider, card *models.Issue) (bool, error) {
	source := p.Source()
	if card.Platform != source.Platform || card.Host != source.Host {
		return false, ErrIncomplete
	}
	cached, err := find(ctx, source, card.ExternalID)
	if err != nil {
		return false, err
	}
	if cached.ID != card.ID || cached.State != Open || cached.URL != card.URL ||
		(card.LookupKey != "" && cached.LookupKey != card.LookupKey) ||
		(card.Repo != "" && cached.Project.Name != card.Repo) ||
		(card.ProjectURL != "" && cached.Project.URL != card.ProjectURL) ||
		(card.Namespace != "" && cached.Project.Namespace != card.Namespace) ||
		!source.unchangedOrPromoted(card.ProjectID, cached.Project.ID, cached.Project.Name) ||
		!source.unchangedOrPromoted(card.NamespaceID, cached.Project.NamespaceID, cached.Project.Namespace) {
		return true, nil
	}
	// An earlier card can promote siblings without checking them. Validate
	// against the reloaded row, and reapply filters even if its text is unchanged.
	promoted := cached.Project.ID != card.ProjectID || cached.Project.NamespaceID != card.NamespaceID
	cached.Card = card
	changed, err := Refresh(ctx, p, cached)
	return promoted || changed, err
}
