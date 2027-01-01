// Package launchpad imports public bug tasks for configured targets.
package launchpad

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"gitafix/issues"
	"gitafix/sources"
	"gitafix/workers"
)

const api = "https://api.launchpad.net/devel/"
const web = "https://bugs.launchpad.net/"

var errPrivate = errors.New("Launchpad bug is no longer public")

type provider struct {
	client  *sources.Client
	seed    sources.Seed
	aliases map[string]string
}

func (provider) Source() issues.Source {
	return issues.Source{Platform: "launchpad", Host: "launchpad.net"}
}

type cacheKey struct{}
type entry struct {
	bug     bug
	expires time.Time
}

func Job(client *sources.Client) workers.Job {
	p := provider{client: client, aliases: client.LabelAliases()}
	j := workers.Job{
		Provider: p, Interactive: client.RequestsPerMinute() >= 2,
		BudgetDelay: client.BudgetDelay,
		Limited:     func() bool { return client.Paused() || client.BudgetDelay() > 0 },
		DiscoveryContext: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, cacheKey{}, make(map[string]entry))
		},
	}
	for _, seed := range client.Seeds() {
		p.seed = seed
		j.Pages = append(j.Pages, workers.Page{Provider: p, Limit: 20})
	}
	return j
}

type task struct {
	Self        string `json:"self_link"`
	Target      string `json:"target_link"`
	Bug         string `json:"bug_link"`
	URL         string `json:"web_link"`
	Display     string `json:"bug_target_display_name"`
	Explanation string `json:"status_explanation"`
	Complete    *bool  `json:"is_complete"`
	Status      string
	Closed      *time.Time `json:"date_closed"`
}

type bug struct {
	started     time.Time
	ID          int64
	Self        string    `json:"self_link"`
	Created     time.Time `json:"date_created"`
	Private     *bool
	Visibility  string          `json:"information_type"`
	Duplicate   json.RawMessage `json:"duplicate_of_link"`
	Title       string
	Description *string
	Tags        []string
}

// Only the configured target and a canonical decimal bug ID may supply
// coordinates. Never follow a link to a different target or API version.
func bugID(link string) (string, bool) {
	n, ok := strings.CutPrefix(link, api+"bugs/")
	id, err := strconv.ParseInt(n, 10, 64)
	return n, ok && err == nil && id > 0 && strconv.FormatInt(id, 10) == n
}

func (p provider) matches(ref issues.Reference) bool {
	n, ok := bugID(ref.LookupKey)
	path := p.seed.ID + "/+bug/" + n
	return ok &&
		ref.Source == p.Source() && ref.Project.ID == api+p.seed.ID &&
		ref.ExternalID == api+path && ref.URL == web+path
}

func (p provider) reference(t task) issues.Reference {
	return issues.Reference{Source: p.Source(), ExternalID: t.Self, LookupKey: t.Bug, URL: t.URL,
		Project: issues.Project{ID: t.Target, Name: t.Display, URL: "https://launchpad.net/" + p.seed.ID}}
}

func (t task) state() (issues.State, error) {
	if t.Complete == nil || strings.TrimSpace(t.Display) == "" {
		return "", issues.ErrIncomplete
	}
	switch t.Status {
	case "Confirmed", "Triaged":
		if *t.Complete || t.Closed != nil {
			return "", issues.ErrIncomplete
		}
		return issues.Open, nil
	case "Fix Released", "Invalid", "Won't Fix", "Expired", "Does Not Exist":
		if !*t.Complete {
			return "", issues.ErrIncomplete
		}
		return issues.Closed, nil
	case "New", "Incomplete", "Opinion", "In Progress", "Deferred", "Fix Committed", "Unknown":
		return issues.Unavailable, nil
	default:
		return "", issues.ErrIncomplete
	}
}

func (p provider) details(ctx context.Context, link string, cache map[string]entry) (bug, error) {
	if e, ok := cache[link]; ok && time.Now().Before(e.expires) {
		return e.bug, nil
	}
	b := bug{started: time.Now().UTC()}
	if _, err := issues.GetPublicJSON(ctx, p.client, link, &b); err != nil {
		return bug{}, err
	}
	if b.ID <= 0 || api+"bugs/"+strconv.FormatInt(b.ID, 10) != link || b.Self != link {
		return bug{}, issues.ErrIncomplete
	}
	if b.Private != nil && *b.Private {
		return bug{started: b.started}, errPrivate
	}
	switch b.Visibility {
	case "Public":
		if b.Private == nil {
			return bug{}, issues.ErrIncomplete
		}
	case "Private", "Private Security", "Proprietary", "Embargoed":
		return bug{started: b.started}, errPrivate
	case "Public Security":
		return bug{}, issues.ErrMissing
	default:
		return bug{}, issues.ErrIncomplete
	}
	if len(b.Duplicate) == 0 {
		return bug{}, issues.ErrIncomplete
	}
	if string(b.Duplicate) != "null" {
		var other string
		if json.Unmarshal(b.Duplicate, &other) != nil || other == link {
			return bug{}, issues.ErrIncomplete
		}
		if _, ok := bugID(other); !ok {
			return bug{}, issues.ErrIncomplete
		}
		return bug{}, issues.ErrMissing
	}
	if b.Description == nil || strings.TrimSpace(b.Title) == "" || b.Created.IsZero() || b.Tags == nil {
		return bug{}, issues.ErrIncomplete
	}
	size := len(b.Title) + len(*b.Description)
	for _, tag := range b.Tags {
		if strings.TrimSpace(tag) == "" || len(tag) > 255 {
			return bug{}, issues.ErrIncomplete
		}
		size += len(tag)
	}
	// Bound both lifetime and retained content on large multi-target runs.
	if cache != nil && len(cache) < 100 && size < 128<<10 && len(b.Tags) < 100 {
		cache[link] = entry{b, time.Now().Add(time.Minute)}
	}
	return b, nil
}

func (p provider) convert(t task, b bug, state issues.State) issues.Issue {
	tags, match := issues.BeginnerLabels(b.Tags, p.aliases)
	if !match && state == issues.Open {
		state = issues.Unavailable
	}
	body := *b.Description
	if note := strings.TrimSpace(t.Explanation); note != "" {
		body += "\n\n" + note
	}
	return issues.Issue{Reference: p.reference(t), Title: b.Title, Body: body, Tags: tags, CreatedAt: b.Created, ClosedAt: t.Closed,
		State: state, LookupStarted: b.started, LanguageHint: p.seed.LanguageHint, LabelAliases: p.aliases}
}

func (p provider) Lookup(ctx context.Context, ref issues.Reference) (issues.Issue, error) {
	missing := issues.Issue{Reference: ref, State: issues.Unavailable}
	for _, seed := range p.client.Seeds() {
		if ref.Project.ID == api+seed.ID {
			p.seed = seed
			break
		}
	}
	if p.seed.ID == "" {
		return missing, nil
	}
	if !p.matches(ref) {
		return issues.Issue{}, issues.ErrIncomplete
	}
	var t task
	_, err := issues.GetPublicJSON(ctx, p.client, ref.ExternalID, &t)
	if err == issues.ErrMissing {
		return missing, nil
	}
	if err != nil {
		return issues.Issue{}, err
	}
	if !p.matches(p.reference(t)) || t.Self != ref.ExternalID {
		return issues.Issue{}, issues.ErrIncomplete
	}
	state, err := t.state()
	if err != nil {
		return issues.Issue{}, err
	}
	// A task state alone cannot confirm public access to the bug text.
	b, err := p.details(ctx, t.Bug, nil)
	if err == errPrivate {
		return issues.Issue{Reference: ref, State: issues.LookupUnavailable, LookupStarted: b.started}, nil
	}
	if err == issues.ErrMissing {
		return missing, nil
	}
	if err != nil {
		return issues.Issue{}, err
	}
	item := p.convert(t, b, state)
	if item.State == issues.Unavailable {
		return missing, nil
	}
	return item, nil
}
