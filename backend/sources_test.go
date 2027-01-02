package main

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/github"
	"gitafix/issues"
	"gitafix/sources"
	"gitafix/workers"
)

type unavailableSource struct{}

func (unavailableSource) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("private-value")
}

func TestPrivateSourceSettings(t *testing.T) {
	env := map[string]string{
		"ISSUE_SOURCES": `[{"platform":"github"},{"platform":"gitlab","seeds":[{"id":"147","language_hint":"private-hint"}],"label_aliases":{"private-alias":"beginner"}}]`,
		"GITHUB_TOKEN":  "private-value", "GITLAB_TOKEN": "private-other",
	}
	clients, err := sources.Load(func(k string) string { return env[k] }, unavailableSource{})
	if err != nil {
		t.Fatal(err)
	}
	github.SetClient(clients["github"])
	t.Cleanup(func() { github.SetClient(nil) })
	testAPI(t)
	h := newRouter(time.Time{}, netip.Addr{}, nil, sources.Platforms(clients))
	cookie := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	for _, resp := range []string{call(t, h, nil, "GET", "config", "", 200).Body.String(), call(t, h, cookie, "GET", "github/user/demo/profile", "", 502).Body.String()} {
		if strings.Contains(resp, "private-") || strings.Contains(resp, "seeds") || strings.Contains(resp, "label_aliases") {
			t.Fatal("private source settings leaked through the API")
		}
	}
}

func TestServeOnlyAndDisabledGitHub(t *testing.T) {
	clients, err := sources.Load(func(name string) string {
		switch name {
		case "ISSUE_SOURCES":
			return `[{"platform":"github"},{"platform":"gitlab","seeds":[{"id":"1"}]},{"platform":"codeberg","seeds":[{"id":"example/tools"}]}]`
		case "GITHUB_TOKEN":
			return "example"
		}
		return ""
	}, unavailableSource{})
	if err != nil {
		t.Fatal(err)
	}
	defer github.SetClient(nil)
	for _, serveOnly := range []bool{true, false} {
		if !serveOnly {
			delete(clients, "github")
			delete(clients, "gitlab")
			delete(clients, "codeberg")
		}
		jobs := issueWorkers(clients, serveOnly)
		if err := jobs.RecheckURL(t.Context(), "https://github.com/example/demo/issues/1"); err != sources.ErrDisabled {
			t.Fatalf("CLI available: %v", err)
		}
		if _, err := github.FetchUserProfile(t.Context(), "demo"); err != sources.ErrDisabled {
			t.Fatalf("profile lookup available: %v", err)
		}
	}
}

type feedProvider struct{ checks int }

func (*feedProvider) Source() issues.Source {
	return issues.Source{Platform: "gitlab", Host: "gitlab.com"}
}
func (*feedProvider) Discover(context.Context, issues.Discovery) ([]issues.Issue, error) {
	return nil, issues.ErrIncomplete
}
func (p *feedProvider) Lookup(_ context.Context, ref issues.Reference) (issues.Issue, error) {
	p.checks++
	return issues.Issue{Reference: ref, State: issues.Open, Title: "Edited", Body: "short"}, nil
}

func TestRefreshReappliesFeedFilters(t *testing.T) {
	cached := testAPI(t)
	cookie := call(t, cached, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	if _, err := database.DB.Exec(`INSERT INTO issues(platform,host,external_id,lookup_key,project_id,repo,title,description,url,repo_stars,created_at,fetched_at)
        VALUES('gitlab','gitlab.com','1','1','42','example/demo','Initial','This description is long enough to appear in the feed.',
        'https://gitlab.com/example/demo/-/issues/1',100,CURRENT_TIMESTAMP,datetime('now','-2 days'))`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(call(t, cached, cookie, "GET", "issues", "", 200).Body.String(), "Initial") {
		t.Fatal("missing stale card")
	}
	p := new(feedProvider)
	active := newRouter(time.Time{}, netip.Addr{}, workers.New(workers.Job{Provider: p, Interactive: true}), []sources.Platform{{ID: "gitlab"}})
	if response := call(t, active, cookie, "GET", "issues", "", 200).Body.String(); p.checks != 1 || !strings.Contains(response, `"issues":[]`) {
		t.Fatalf("updated description no longer qualifies, response %s after %d checks", response, p.checks)
	}
}
