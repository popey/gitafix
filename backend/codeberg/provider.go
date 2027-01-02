// Package codeberg imports public issues from approved Codeberg repositories.
package codeberg

import (
	"context"
	"strconv"
	"strings"
	"time"

	"gitafix/issues"
	"gitafix/sources"
	"gitafix/workers"
)

const api = "https://codeberg.org/api/v1"

type provider struct {
	client  *sources.Client
	seed    sources.Seed
	aliases map[string]string
}

func (provider) Source() issues.Source {
	return issues.Source{Platform: "codeberg", Host: "codeberg.org"}
}

func Job(c *sources.Client) workers.Job {
	p := provider{client: c, aliases: c.LabelAliases()}
	j := workers.Job{Provider: p, Interactive: c.RequestsPerMinute() >= 2, BudgetDelay: c.BudgetDelay,
		Limited: func() bool { return c.Paused() || c.BudgetDelay() > 0 }}
	for _, seed := range c.Seeds() {
		p.seed = seed
		j.Pages = append(j.Pages, workers.Page{Provider: p, Limit: 100})
	}
	return j
}

type repository struct {
	ID       int64
	FullName string `json:"full_name"`
	URL      string `json:"html_url"`
	Owner    struct {
		ID    int64
		Login string
	}
	Private, Internal, Fork, Archived *bool
	HasIssues                         *bool     `json:"has_issues"`
	External                          *struct{} `json:"external_tracker"`
	Language, Description             *string
	Stars                             *int `json:"stars_count"`
	Forks                             *int `json:"forks_count"`
}

func decimal(n int64) string { return strconv.FormatInt(n, 10) }

func (m repository) project() issues.Project {
	return issues.Project{ID: decimal(m.ID), Name: m.FullName, URL: m.URL, NamespaceID: decimal(m.Owner.ID), Namespace: m.Owner.Login}
}

// Discovery uses the configured path. Rechecks use the immutable ID so
// neither a rename nor reuse of the old path can move a reader's save.
func (p provider) metadata(ctx context.Context, id string) (repository, sources.Seed, error) {
	var m repository
	endpoint := api + "/repos/" + p.seed.ID
	if id != "" {
		endpoint = api + "/repositories/" + id
	}
	_, err := issues.GetPublicJSON(ctx, p.client, endpoint, &m)
	if err != nil {
		return m, sources.Seed{}, err
	}
	if m.ID <= 0 || (id != "" && decimal(m.ID) != id) {
		return m, sources.Seed{}, issues.ErrIncomplete
	}
	for _, flag := range []*bool{m.Private, m.Internal, m.Fork, m.Archived} {
		if flag != nil && *flag {
			return m, sources.Seed{}, issues.ErrMissing
		}
	}
	if m.External != nil || (m.HasIssues != nil && !*m.HasIssues) {
		return m, sources.Seed{}, issues.ErrMissing
	}
	owner, name, _ := strings.Cut(m.FullName, "/")
	if owner == "" || name == "" || strings.Contains(name, "/") || m.Private == nil || m.Internal == nil || m.Fork == nil || m.Archived == nil || m.HasIssues == nil ||
		m.Owner.ID <= 0 || !strings.EqualFold(m.Owner.Login, owner) || m.URL != "https://codeberg.org/"+m.FullName ||
		!sources.ValidWebURL("codeberg", m.URL) || (m.Stars != nil && *m.Stars < 0) || (m.Forks != nil && *m.Forks < 0) {
		return m, sources.Seed{}, issues.ErrIncomplete
	}
	for _, seed := range p.client.Seeds() {
		if strings.EqualFold(seed.ID, m.FullName) && (id != "" || seed.ID == p.seed.ID) {
			return m, seed, nil
		}
	}
	if id == "" {
		return m, sources.Seed{}, issues.ErrIncomplete
	}
	return m, sources.Seed{}, issues.ErrMissing
}

type issue struct {
	ID, Number   int64
	URL          string `json:"html_url"`
	State, Title string
	Body         *string
	Repository   *struct {
		ID       int64
		FullName string `json:"full_name"`
	}
	Pull     *struct{} `json:"pull_request"`
	Labels   []struct{ Name string }
	Comments *int
	Created  time.Time  `json:"created_at"`
	Closed   *time.Time `json:"closed_at"`
}

func (p provider) convert(m repository, hit issue) (issues.Issue, bool, error) {
	if hit.ID <= 0 || hit.Number <= 0 || hit.URL != m.URL+"/issues/"+decimal(hit.Number) ||
		(hit.Repository != nil && (hit.Repository.ID != m.ID || hit.Repository.FullName != m.FullName)) {
		return issues.Issue{}, false, issues.ErrIncomplete
	}
	if hit.Pull != nil {
		return issues.Issue{}, false, issues.ErrMissing
	}
	if hit.Created.IsZero() || strings.TrimSpace(hit.Title) == "" || hit.Body == nil || (hit.Comments != nil && *hit.Comments < 0) {
		return issues.Issue{}, false, issues.ErrIncomplete
	}
	var labels []string
	for _, label := range hit.Labels {
		if strings.TrimSpace(label.Name) == "" {
			return issues.Issue{}, false, issues.ErrIncomplete
		}
		labels = append(labels, label.Name)
	}
	tags, match := issues.BeginnerLabels(labels, p.aliases)
	state := issues.State(hit.State)
	if (state != issues.Open && state != issues.Closed) || (hit.Closed != nil && (state != issues.Closed || hit.Closed.IsZero())) {
		return issues.Issue{}, false, issues.ErrIncomplete
	}
	return issues.Issue{Reference: issues.Reference{Source: p.Source(), Project: m.project(), ExternalID: decimal(hit.ID), LookupKey: decimal(hit.Number), URL: hit.URL},
		State: state, Title: hit.Title, Body: *hit.Body, CreatedAt: hit.Created, ClosedAt: hit.Closed, Comments: hit.Comments, Tags: tags,
		ProjectLanguage: m.Language, ProjectDescription: m.Description, Stars: m.Stars, Forks: m.Forks, LanguageHint: p.seed.LanguageHint, LabelAliases: p.aliases}, match, nil
}

func positive(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && decimal(n) == s
}

func (p provider) Lookup(ctx context.Context, ref issues.Reference) (issues.Issue, error) {
	if ref.Source != p.Source() || !positive(ref.LookupKey) || !positive(ref.ExternalID) || !positive(ref.Project.ID) ||
		ref.Project.URL != "https://codeberg.org/"+ref.Project.Name || ref.URL != ref.Project.URL+"/issues/"+ref.LookupKey {
		return issues.Issue{}, issues.ErrIncomplete
	}
	m, seed, err := p.metadata(ctx, ref.Project.ID)
	if err == issues.ErrMissing {
		return issues.Issue{Reference: ref, State: issues.ProjectUnavailable}, nil
	}
	if err != nil {
		return issues.Issue{}, err
	}
	p.seed = seed
	missing := issues.Issue{Reference: ref, State: issues.Unavailable}
	var hit issue
	_, err = issues.GetPublicJSON(ctx, p.client, api+"/repos/"+m.FullName+"/issues/"+ref.LookupKey, &hit)
	if err == issues.ErrMissing {
		return missing, nil
	}
	if err != nil {
		return issues.Issue{}, err
	}
	if decimal(hit.Number) != ref.LookupKey || (hit.State == "open" && hit.Labels == nil) {
		return issues.Issue{}, issues.ErrIncomplete
	}
	item, match, err := p.convert(m, hit)
	if err == issues.ErrMissing || (err == nil && (item.ExternalID != ref.ExternalID || (item.State == issues.Open && !match))) {
		return missing, nil
	}
	return item, err
}
