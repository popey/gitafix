package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/issues"
	"gitafix/models"
	"gitafix/workers"
)

// Playwright starts the normal -serve-only binary on a copy of the imported catalogue.
var mixedDB = flag.String("mixed-db", "", "export the mixed-platform browser fixture to a new SQLite file")

type mixedProvider struct {
	items     []issues.Issue
	lookupErr error
}

func (p mixedProvider) Source() issues.Source { return p.items[0].Source }
func (p mixedProvider) Discover(context.Context, issues.Discovery) ([]issues.Issue, error) {
	return p.items, nil
}
func (p mixedProvider) Lookup(_ context.Context, ref issues.Reference) (issues.Issue, error) {
	for _, item := range p.items {
		if item.Reference == ref {
			return item, p.lookupErr
		}
	}
	return issues.Issue{}, issues.ErrIncomplete
}

type rejectOutbound struct{ t *testing.T }

func (r rejectOutbound) RoundTrip(req *http.Request) (*http.Response, error) {
	r.t.Errorf("unexpected outbound request to %s", req.URL.Host)
	return nil, errors.New("offline test")
}

func TestMixedPlatformDiscovery(t *testing.T) {
	transport := http.DefaultTransport
	http.DefaultTransport = rejectOutbound{t}
	t.Cleanup(func() { http.DefaultTransport = transport })

	h := testAPI(t)
	ctx := t.Context()
	hub := issues.Source{Platform: "github", Host: "github.com"}
	lab := issues.Source{Platform: "gitlab", Host: "gitlab.com"}
	hut := issues.Source{Platform: "sourcehut", Host: "todo.sr.ht"}
	api := issues.Project{ID: "42", Name: "example/api", NamespaceID: "7", Namespace: "example"}
	nested := issues.Project{ID: "43", Name: "org/sub/api", NamespaceID: "8", Namespace: "org/sub"}
	tracker := issues.Project{ID: "bugs", Name: "~team/bugs"}
	item := func(source issues.Source, project issues.Project, id, number, path, title string, tags ...string) issues.Issue {
		project.URL = "https://" + source.Host + "/" + project.Name
		return issues.Issue{
			Reference: issues.Reference{Source: source, Project: project, ExternalID: id, LookupKey: number, URL: project.URL + path + number},
			Title:     title, Body: "Please update the examples in the documentation.", Tags: tags, ProjectLanguage: new("Go"),
			State: issues.Open, CreatedAt: time.Now().UTC().Add(-72 * time.Hour),
		}
	}
	// Distinct label scores put the two saves first, then the GitLab project
	// to block on reload, then its GitHub namesake. The tail can shuffle.
	gh := &mixedProvider{items: []issues.Issue{
		item(hub, api, "701", "1", "/issues/", "Fix the example", "beginner"),
		item(hub, api, "702", "2", "/issues/", "Update the example", "help wanted"),
	}}
	gl := &mixedProvider{items: []issues.Issue{
		item(lab, api, "701", "1", "/-/issues/", "Fix the example", "good first issue"),
		item(lab, api, "702", "2", "/-/issues/", "Update the example", "beginner"),
		item(lab, nested, "703", "3", "/-/issues/", "Nested example"),
	}}
	sh := &mixedProvider{items: []issues.Issue{
		item(hut, tracker, `["bugs",1]`, "1", "/", "Tracker example"),
	}}
	for i := range gh.items {
		gh.items[i].GitHubID = new(int64(701 + i))
		gh.items[i].Stars = new(20)
		gl.items[i].Stars = new(20)
	}
	for _, p := range []*mixedProvider{gh, gl, sh} {
		if n, err := issues.Import(ctx, p, len(p.items)); err != nil || n != len(p.items) {
			t.Fatalf("import %s: added %d, err %v", p.Source().Platform, n, err)
		}
	}
	if *mixedDB != "" {
		if _, err := database.DB.Exec("VACUUM INTO ?", *mixedDB); err != nil {
			t.Fatal(err)
		}
	}

	// Separate sessions keep the saved cards eligible for another visitor.
	reader := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	saver := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	type entry struct {
		ID           int64
		Title, State string
	}
	read := func(user *http.Cookie, path string) map[string]entry {
		t.Helper()
		response := call(t, h, user, "GET", path, "", 200)
		out := map[string]entry{}
		add := func(i models.Issue) {
			t.Helper()
			if _, exists := out[i.URL]; exists {
				t.Fatalf("%s: duplicate issue URL %q", path, i.URL)
			}
			out[i.URL] = entry{i.ID, i.Title, i.State}
		}
		if path == "saved" {
			for _, s := range decodeResponse[models.SavedIssuesResponse](t, response).SavedIssues {
				add(s.Issue)
			}
		} else {
			for _, i := range decodeResponse[models.IssuesResponse](t, response).Issues {
				add(i)
			}
		}
		return out
	}
	feed := read(reader, "issues")
	a, b := gh.items[0].URL, gl.items[0].URL
	if len(feed) != 6 || feed[a].ID == 0 || feed[b].ID == 0 || feed[a].ID == feed[b].ID {
		t.Fatalf("unexpected imported cards: %v", feed)
	}
	saved := map[string]entry{a: feed[a], b: feed[b]}
	for _, s := range saved {
		call(t, h, saver, "POST", "saved", fmt.Sprintf(`{"issue_id":%d}`, s.ID), 200)
	}
	check := func() {
		t.Helper()
		for _, path := range []string{"issues", "library/available"} {
			if got := read(reader, path); !maps.Equal(got, feed) {
				t.Fatalf("%s: got %v, want %v", path, got, feed)
			}
		}
		for _, path := range []string{"saved", "library/saved"} {
			if got := read(saver, path); !maps.Equal(got, saved) {
				t.Fatalf("%s: got %v, want %v", path, got, saved)
			}
		}
	}
	check()

	// Only the two issues with external ID 701 are due. A transient failure must leave
	// its cached row eligible for both discovery and the next validation.
	if _, err := database.DB.Exec(`UPDATE issues SET last_checked_at=datetime('now','-2 days') WHERE external_id='701'`); err != nil {
		t.Fatal(err)
	}
	gh.items[0].State = issues.Closed
	gh.items[0].ClosedAt = new(time.Now().UTC().Add(-48 * time.Hour))
	gl.lookupErr = errors.New("temporarily unavailable")
	validate := func(p *mixedProvider, checked int) {
		t.Helper()
		result := (workers.Job{Provider: p}).Validate(ctx)
		if result.Checked != checked || !errors.Is(result.Err, p.lookupErr) {
			t.Fatalf("validate %s: %+v", p.Source().Platform, result)
		}
	}
	validate(gh, 1)
	validate(gl, 0)
	delete(feed, a)
	saved[a] = entry{saved[a].ID, gh.items[0].Title, "closed"}
	check()

	gl.lookupErr = nil
	gl.items[0].Title = "Revalidated example"
	validate(gl, 1)
	validate(gl, 0)
	validate(gh, 0) // Cleanup must preserve the old closed save.
	feed[b] = entry{saved[b].ID, gl.items[0].Title, "open"}
	saved[b] = feed[b]
	check()

	call(t, h, saver, "DELETE", "saved", fmt.Sprintf(`{"issue_id":%d}`, saved[a].ID), 200)
	delete(saved, a)
	check()
}
