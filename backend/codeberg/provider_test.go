package codeberg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"gitafix/issues"
	"gitafix/sources"
)

const repo = `{"id":11,"full_name":"org/app","html_url":"https://codeberg.org/org/app","owner":{"id":3,"login":"org"},"private":false,"internal":false,"fork":false,"archived":false,"has_issues":true,"language":"Go","stars_count":0,"forks_count":8}`
const hit = `{"id":123,"number":4,"repository":{"id":11,"full_name":"org/app"},"html_url":"https://codeberg.org/org/app/issues/4","title":"Help","body":"Please add a new example to the documentation.","comments":2,"labels":[{"name":"quick_win"}],"state":"open","created_at":"2026-12-12T16:00:00Z"}`

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type reply struct {
	body, link string
	status     int
}

func fixture(t *testing.T, responses ...reply) provider {
	t.Helper()
	env := map[string]string{"ISSUE_SOURCES": `[{"platform":"codeberg","seeds":[{"id":"org/app"}],"label_aliases":{"quick win":"beginner"}}]`, "CODEBERG_TOKEN": "unused"}
	c, err := sources.Load(func(k string) string { return env[k] }, transport(func(r *http.Request) (*http.Response, error) {
		if len(responses) == 0 || r.Method != "GET" || r.URL.Host != "codeberg.org" || r.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected request to %s", r.URL)
		}
		res := responses[0]
		responses = responses[1:]
		if res.status == -1 {
			return nil, context.DeadlineExceeded
		}
		if res.status == 0 {
			res.status = 200
		}
		h := http.Header{}
		if res.link != "" {
			h.Set("Link", res.link)
		}
		return &http.Response{StatusCode: res.status, Header: h, Body: io.NopCloser(strings.NewReader(res.body))}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if len(responses) != 0 {
			t.Errorf("missing %d requests", len(responses))
		}
	})
	return Job(c["codeberg"]).Pages[0].Provider.(provider)
}

func TestPages(t *testing.T) {
	q := issues.Discovery{Limit: 100}
	link := func(page int) string { return "<" + pageURL("org/app", page, 25) + ">; rel=\"next\"" }
	rows := reply{body: "[" + hit + "]"}
	first := rows
	first.link = link(2)
	p := fixture(t, reply{body: repo}, first, rows)
	got, err := p.Discover(t.Context(), q)
	if err != nil || len(got) != 1 || got[0].ExternalID != "123" || *got[0].Stars != 0 || *got[0].Forks != 8 || *got[0].Comments != 2 || got[0].Project.ID != "11" || got[0].Project.NamespaceID != "3" {
		t.Fatal(got, err)
	}
	// Both labels qualify, but their scores differ. Page order must
	// never decide which score is written to the catalogue.
	for _, labels := range [][2]string{{"good first issue", "help wanted"}, {"help wanted", "good first issue"}} {
		a := reply{body: strings.Replace(rows.body, "quick_win", labels[0], 1), link: link(2)}
		b := reply{body: strings.Replace(rows.body, "quick_win", labels[1], 1)}
		if got, err := fixture(t, reply{body: repo}, a, b).Discover(t.Context(), q); err != issues.ErrIncomplete || len(got) != 0 {
			t.Errorf("accepted conflicting labels %v: %v, %v", labels, got, err)
		}
	}
	equivalent := reply{body: strings.Replace(rows.body, "quick_win", "QUICK-WIN", 1)}
	if got, err := fixture(t, reply{body: repo}, first, equivalent).Discover(t.Context(), q); err != nil || len(got) != 1 || got[0].Tags[0] != "quick_win" {
		t.Fatal(got, err)
	}
	pages := []reply{{body: repo}}
	for i := 1; i <= 4; i++ {
		pages = append(pages, reply{body: rows.body, link: link(i + 1)})
	}
	if got, err := fixture(t, pages...).Discover(t.Context(), q); len(got) != 1 || err != nil {
		t.Fatal(got, err)
	}
	for _, bad := range []string{link(1), link(3), link(2) + "," + link(2), strings.Replace(link(2), "org/app", "org/other", 1), strings.Replace(link(2), "codeberg.org", "example.org", 1), strings.Replace(link(2), "open", "closed", 1), "bad", "<%>; rel=next"} {
		if _, err := fixture(t, reply{body: repo}, reply{body: rows.body, link: bad}).Discover(t.Context(), q); err != issues.ErrIncomplete {
			t.Error(bad, err)
		}
	}
	for _, bad := range []string{strings.Replace(hit, "123", "124", 1), strings.Replace(hit, "quick_win", "other", 1), strings.Replace(hit, "2026", "bad", 1)} {
		if _, err := fixture(t, reply{body: repo}, first, reply{body: "[" + bad + "]"}).Discover(t.Context(), q); err == nil {
			t.Error("accepted conflicting repeat")
		}
	}
}

func TestEligibility(t *testing.T) {
	ctx := t.Context()
	check := func(m, rows string, wantErr bool) {
		t.Helper()
		replies := []reply{{body: m}}
		if rows != "" {
			replies = append(replies, reply{body: rows})
		}
		got, err := fixture(t, replies...).Discover(ctx, issues.Discovery{Limit: 25})
		if len(got) != 0 || (err != nil) != wantErr {
			t.Fatal(m, rows, got, err)
		}
	}
	for _, flag := range []string{"private", "internal", "archived", "fork"} {
		check(strings.Replace(repo, flag+`":false`, flag+`":true`, 1), "", false)
	}
	check(strings.Replace(repo, "true", "false", 1), "", false)
	check(strings.Replace(repo, "{", `{"external_tracker":{},`, 1), "", false)
	for _, bad := range []string{"null", strings.Replace(repo, `"private":false,`, "", 1), strings.ReplaceAll(repo, "org/app", "org/else"), strings.Replace(repo, "org/app", "other/app", 1)} {
		check(bad, "", true)
	}
	for _, bad := range []string{"null", "[{}]", "[" + strings.Replace(hit, "/issues/4", "/issues/5", 1) + "]", "[" + strings.Replace(hit, `"Help"`, `""`, 1) + "]", "[" + strings.Replace(hit, "quick_win", "", 1) + "]", "[" + strings.Replace(hit, "open", "unknown", 1) + "]"} {
		check(repo, bad, true)
	}
	for _, skip := range []string{strings.Replace(hit, "{", `{"pull_request":{},`, 1), strings.Replace(hit, `"labels":[{"name":"quick_win"}],`, "", 1), strings.Replace(hit, "open", "closed", 1)} {
		check(repo, "["+skip+"]", false)
	}
	if _, err := (provider{}).Discover(ctx, issues.Discovery{}); err == nil {
		t.Error("invalid limit")
	}
}

func TestRecheck(t *testing.T) {
	ref := issues.Reference{Source: provider{}.Source(), Project: issues.Project{ID: "11", Name: "org/app", URL: "https://codeberg.org/org/app"}, ExternalID: "123", LookupKey: "4", URL: "https://codeberg.org/org/app/issues/4"}
	ctx := t.Context()
	if _, err := (provider{}).Lookup(ctx, issues.Reference{}); err == nil {
		t.Error("invalid ref")
	}
	for _, tc := range []struct {
		r     []reply
		state issues.State
		err   error
	}{
		{[]reply{{body: strings.ReplaceAll(repo, "org/app", "org")}}, "", issues.ErrIncomplete},
		{[]reply{{body: repo}, {body: strings.Replace(hit, `"labels":[{"name":"quick_win"}],`, "", 1)}}, "", issues.ErrIncomplete},
		{[]reply{{body: repo}, {body: strings.Replace(hit, `[{"name":"quick_win"}]`, "null", 1)}}, "", issues.ErrIncomplete},
		{[]reply{{body: repo}, {body: strings.Replace(hit, `[{"name":"quick_win"}]`, "[]", 1)}}, issues.Unavailable, nil},
		{[]reply{{status: 404}}, issues.ProjectUnavailable, nil},
		{[]reply{{body: strings.ReplaceAll(repo, "org/app", "org/other")}}, issues.ProjectUnavailable, nil},
		{[]reply{{body: repo}, {status: 410}}, issues.Unavailable, nil},
		{[]reply{{body: repo}, {body: strings.Replace(hit, "123", "987", 1)}}, issues.Unavailable, nil},
		{[]reply{{body: repo}, {body: strings.Replace(hit, "open", "closed", 1)}}, issues.Closed, nil},
		{[]reply{{body: repo}, {body: hit}}, issues.Open, nil},
		{[]reply{{status: -1}}, "", context.DeadlineExceeded},
		{[]reply{{body: repo}, {status: 429}}, "", sources.ErrBudget},
		{[]reply{{body: repo}, {body: "{}"}}, "", issues.ErrIncomplete},
	} {
		t.Run(fmt.Sprint(tc.state, tc.err), func(t *testing.T) {
			p := fixture(t, tc.r...)
			got, err := p.Lookup(ctx, ref)
			if got.State != tc.state || !errors.Is(err, tc.err) || (tc.err == sources.ErrBudget && !p.client.Paused()) {
				t.Fatal(got, err)
			}
		})
	}
}
