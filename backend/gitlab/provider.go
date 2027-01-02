package gitlab

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"gitafix/issues"
	"gitafix/sources"
	"gitafix/workers"
)

type provider struct {
	client  *sources.Client
	seed    sources.Seed
	aliases map[string]string
}

func (provider) Source() issues.Source {
	return issues.Source{Platform: "gitlab", Host: "gitlab.com"}
}

// One worker page per seed. Cache metadata within that project scan only,
// so a later lookup always rechecks public access and sees path changes.
func Job(client *sources.Client) workers.Job {
	p := provider{client: client, aliases: client.LabelAliases()}
	j := workers.Job{
		Provider: p,
		// Interactive checks cannot wait for a second one-minute window.
		Interactive: client.RequestsPerMinute() >= 2,
		BudgetDelay: client.BudgetDelay,
		Limited:     func() bool { return client.Paused() || client.BudgetDelay() > 0 },
	}
	for _, seed := range client.Seeds() {
		p.seed = seed
		j.Pages = append(j.Pages, workers.Page{Provider: p, Limit: 100})
	}
	return j
}

type issue struct {
	ID, IID      int64
	ProjectID    int64  `json:"project_id"`
	URL          string `json:"web_url"`
	State, Title string
	Confidential *bool
	Type         string `json:"issue_type"`
	MovedTo      *int64 `json:"moved_to_id"`
	Description  json.RawMessage
	Labels       []string
	Created      time.Time  `json:"created_at"`
	Closed       *time.Time `json:"closed_at"`
	Comments     *int       `json:"user_notes_count"`
}

func issueURL(project, iid, url string) bool {
	return url == project+"/-/issues/"+iid || url == project+"/-/work_items/"+iid
}

func (p provider) convert(m project, hit issue) (issues.Issue, bool, error) {
	if hit.ID <= 0 || hit.IID <= 0 || hit.ProjectID != m.ID || hit.Confidential == nil || strings.TrimSpace(hit.Type) == "" ||
		(hit.MovedTo != nil && (*hit.MovedTo <= 0 || *hit.MovedTo == hit.ID)) {
		return issues.Issue{}, false, issues.ErrIncomplete
	}
	// A move creates another issue. Never copy its contents or attach
	// an existing user's history to that new ID.
	if *hit.Confidential || hit.Type != "issue" || hit.MovedTo != nil {
		return issues.Issue{}, false, issues.ErrMissing
	}
	var body string
	if !issueURL(m.URL, decimal(hit.IID), hit.URL) || hit.Created.IsZero() || strings.TrimSpace(hit.Title) == "" ||
		json.Unmarshal(hit.Description, &body) != nil || hit.Labels == nil || (hit.Comments != nil && *hit.Comments < 0) {
		return issues.Issue{}, false, issues.ErrIncomplete
	}
	for _, label := range hit.Labels {
		if strings.TrimSpace(label) == "" {
			return issues.Issue{}, false, issues.ErrIncomplete
		}
	}
	var state issues.State
	switch {
	case hit.State == "opened" && hit.Closed == nil:
		state = issues.Open
	case hit.State == "closed" && hit.Closed != nil && !hit.Closed.IsZero():
		state = issues.Closed
	default:
		return issues.Issue{}, false, issues.ErrIncomplete
	}
	tags, match := issues.BeginnerLabels(hit.Labels, p.aliases)
	return issues.Issue{
		Reference: issues.Reference{Source: p.Source(), Project: m.identity(), ExternalID: decimal(hit.ID), LookupKey: decimal(hit.IID), URL: hit.URL},
		State:     state, Title: hit.Title, Body: body, Tags: tags, CreatedAt: hit.Created, ClosedAt: hit.Closed,
		Comments: hit.Comments, Stars: m.Stars, Forks: m.Forks, ProjectDescription: m.Description,
		LanguageHint: p.seed.LanguageHint, LabelAliases: p.aliases,
	}, match, nil
}

func (p provider) Lookup(ctx context.Context, ref issues.Reference) (issues.Issue, error) {
	id, err := strconv.ParseInt(ref.ExternalID, 10, 64)
	iid, iidErr := strconv.ParseInt(ref.LookupKey, 10, 64)
	if ref.Source != p.Source() || err != nil || iidErr != nil || id <= 0 || iid <= 0 ||
		decimal(id) != ref.ExternalID || decimal(iid) != ref.LookupKey ||
		ref.Project.URL != "https://gitlab.com/"+ref.Project.Name || !issueURL(ref.Project.URL, ref.LookupKey, ref.URL) {
		return issues.Issue{}, issues.ErrIncomplete
	}
	for _, seed := range p.client.Seeds() {
		if seed.ID == ref.Project.ID {
			p.seed = seed
			break
		}
	}
	if p.seed.ID != ref.Project.ID {
		// The source is still enabled but this project was removed.
		// Retire its recommendations without contacting the old seed.
		return issues.Issue{Reference: ref, State: issues.ProjectUnavailable}, nil
	}
	m, err := p.metadata(ctx, ref.Project.ID)
	if err == issues.ErrMissing {
		return issues.Issue{Reference: ref, State: issues.ProjectUnavailable}, nil
	}
	if err != nil {
		return issues.Issue{}, err
	}
	missing := issues.Issue{Reference: ref, State: issues.Unavailable}
	var hit issue
	_, err = issues.GetPublicJSON(ctx, p.client, projects+"/"+ref.Project.ID+"/issues/"+ref.LookupKey, &hit)
	if err == issues.ErrMissing {
		return missing, nil
	}
	if err != nil {
		return issues.Issue{}, err
	}
	if hit.IID != iid {
		return issues.Issue{}, issues.ErrIncomplete
	}
	item, _, err := p.convert(m, hit)
	if err == issues.ErrMissing || (err == nil && hit.ID != id) {
		return missing, nil
	}
	return item, err
}
