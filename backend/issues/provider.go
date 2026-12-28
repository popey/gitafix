// Package issues imports public issues and refreshes the local catalogue.
// Adapters own search queries, pagination, identifiers and access checks.
package issues

import (
	"context"
	"errors"
	"slices"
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
)

type Issue struct {
	Reference
	GitHubID    *int64 // Compatibility with the original catalogue.
	State       State
	Title, Body string
	Tags        []string
	CreatedAt   time.Time
	ClosedAt    *time.Time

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

// Import writes a bounded batch. Remember the exact identity observed before
// any additional project lookup so a delayed response cannot undo a transfer.
func Import(ctx context.Context, p Provider, limit int) (int, error) {
	if limit < 1 {
		return 0, errors.New("positive discovery limit required")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	lastID, started, err := discoveryStart(ctx)
	if err != nil {
		return 0, err
	}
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
	batch, err := p.Discover(ctx, Discovery{Limit: limit, CachedProject: current})
	if err != nil {
		return 0, err
	}
	if len(batch) > limit {
		return 0, errors.New("provider exceeded discovery limit")
	}
	// Validate the complete response before marking any row fresh.
	for _, item := range batch {
		if item.Source != source || !item.valid() || item.State != Open {
			return 0, ErrIncomplete
		}
		if _, err := current(item.ExternalID); err != nil {
			return 0, err
		}
		if snapshots[item.ExternalID].ID == 0 && item.CreatedAt.IsZero() {
			return 0, ErrIncomplete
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
	return save(ctx, changes)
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
	if item.State == Unavailable || item.State == ProjectUnavailable {
		if item.Reference != cached.Reference {
			return false, ErrIncomplete
		}
		return cached.unavailable(ctx, item.State == ProjectUnavailable, started)
	}
	if !item.valid() {
		return false, ErrIncomplete
	}
	changes := []change{{cached: cached, item: item}}
	if _, err := save(ctx, changes); err != nil {
		return false, err
	}
	result := changes[0]
	card := cached.Card
	edited := card != nil && (card.Language != result.language || card.Title != item.Title || card.Description != item.Body ||
		(item.Tags != nil && !slices.Equal(card.Tags, item.Tags)) ||
		(item.Comments != nil && (card.CommentCount == nil || *card.CommentCount != *item.Comments)))
	return !result.written || item.State != Open || cached.Reference != item.Reference || edited, nil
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
	if cached.ID != card.ID || cached.URL != card.URL || cached.Project.ID != card.ProjectID ||
		cached.Project.NamespaceID != card.NamespaceID || cached.State != Open {
		return true, nil
	}
	cached.Card = card
	return Refresh(ctx, p, cached)
}
