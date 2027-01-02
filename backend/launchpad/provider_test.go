package launchpad

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"gitafix/issues"
	"gitafix/sources"
)

const hit = `{"self_link":"https://api.launchpad.net/devel/app/+bug/1","target_link":"https://api.launchpad.net/devel/app","bug_link":"https://api.launchpad.net/devel/bugs/1","web_link":"https://bugs.launchpad.net/app/+bug/1","bug_target_display_name":"App","status_explanation":"Relevant task details","status":"Confirmed","is_complete":false}`
const details = `{"id":1,"self_link":"https://api.launchpad.net/devel/bugs/1","private":false,"information_type":"Public","duplicate_of_link":null,"tags":["easy"],"title":"Add examples","description":"Please update the tutorial.","date_created":"2026-01-01T12:00:00Z"}`
const list = `{"start":0,"entries":[` + hit + `]}`

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixture(t *testing.T, bodies ...string) provider {
	t.Helper()
	clients, err := sources.Load(func(k string) string {
		if k == "ISSUE_SOURCES" {
			return `[{"platform":"launchpad","seeds":[{"id":"app","language_hint":"Go"}]}]`
		}
		return ""
	}, transport(func(r *http.Request) (*http.Response, error) {
		if len(bodies) == 0 {
			t.Fatal("unexpected call", r.URL)
		}
		body := bodies[0]
		bodies = bodies[1:]
		status := 200
		switch body {
		case "timeout":
			return nil, context.DeadlineExceeded
		case "404":
			status = 404
		case "429":
			status = 429
		case "403":
			status = 403
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if len(bodies) != 0 {
			t.Errorf("missed %d requests", len(bodies))
		}
	})
	return Job(clients["launchpad"]).Pages[0].Provider.(provider)
}

func TestNext(t *testing.T) {
	first := fixture(t).search(10)
	next := first + "&memo=10&ws.start=10"
	if !validNext(first, next, 10) {
		t.Fatal(next)
	}
	for _, bad := range []string{"%", first, next + "#x", next + "&ws.start=10", next + "&extra=1", strings.Replace(next, "memo=10", "memo=1", 1), strings.Replace(next, "app?", "other?", 1), strings.Replace(next, "api.launchpad.net", "example.org", 1), strings.Replace(next, "size=10", "size=99", 1)} {
		if validNext(first, bad, 10) {
			t.Error(bad)
		}
	}
	q := issues.Discovery{Limit: 20}
	for _, tc := range [][]string{{"timeout"}, {"{}"}, {strings.Replace(list, "+bug/1", "+bug/2", 1)}, {strings.Replace(list, "Confirmed", "bad", 1)}, {strings.Replace(list, "false", "true", 1)}, {strings.Replace(list, `"start":0`, `"start":0,"next_collection_link":"https://example.org"`, 1)},
		{fmt.Sprintf(`{"start":0,"entries":[%s],"next_collection_link":"%s&ws.start=1"}`, hit, first), fmt.Sprintf(`{"start":1,"entries":[%s]}`, strings.Replace(hit, "Confirmed", "In Progress", 1))}} {
		if _, err := fixture(t, tc...).Discover(t.Context(), q); err == nil {
			t.Fatal(tc)
		}
	}
	if _, err := fixture(t).Discover(t.Context(), issues.Discovery{}); err == nil {
		t.Error("missing limit")
	}
}

func TestDiscovery(t *testing.T) {
	q := issues.Discovery{Limit: 20}
	for _, tc := range [][]string{
		{strings.Replace(list, "Confirmed", "Fix Committed", 1)},
		{strings.Replace(list, "Confirmed", "In Progress", 1)},
		{strings.ReplaceAll(list, "/app", "/other")},
		{list, "404"}, {list, strings.Replace(details, "false", "true", 1)},
		{list, strings.Replace(details, "Public", "Private Security", 1)},
		{list, strings.Replace(details, "Public", "Public Security", 1)},
		{list, strings.Replace(details, "null", `"https://api.launchpad.net/devel/bugs/2"`, 1)},
		{list, strings.Replace(details, "easy", "other", 1)},
	} {
		if got, err := fixture(t, tc...).Discover(t.Context(), q); err != nil || len(got) != 0 {
			t.Fatal(got, err)
		}
	}
	for _, bad := range []string{"429", "timeout", "{}", strings.Replace(details, `"duplicate_of_link":null,`, "", 1), strings.Replace(details, "null", "{}", 1), strings.Replace(details, `["easy"]`, "null", 1)} {
		if _, err := fixture(t, list, bad).Discover(t.Context(), q); err == nil {
			t.Fatal(bad)
		}
	}
	second := strings.ReplaceAll(hit, "/1", "/2")
	var partial error
	q.Partial = func(e error) { partial = e }
	got, err := fixture(t, `{"start":0,"entries":[`+hit+","+second+`]}`, details, "429").Discover(t.Context(), q)
	if err != nil || !errors.Is(partial, sources.ErrBudget) || len(got) != 1 || got[0].LanguageHint != "Go" || !strings.Contains(got[0].Body, "Relevant task details") {
		t.Fatal(got, partial, err)
	}
}

func TestLookup(t *testing.T) {
	p := fixture(t, list, details)
	hits, err := p.Discover(t.Context(), issues.Discovery{Limit: 10})
	if err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
	ref := hits[0].Reference
	for _, private := range []string{strings.Replace(details, "false", "true", 1), strings.Replace(details, "Public", "Private Security", 1)} {
		if item, err := fixture(t, hit, private).Lookup(t.Context(), ref); err != nil || item.State != issues.LookupUnavailable || item.Reference != ref {
			t.Fatal(item, err)
		}
	}
	for _, tc := range [][]string{{"404"}, {hit, "404"}, {strings.Replace(hit, "Confirmed", "In Progress", 1), details}} {
		if item, err := fixture(t, tc...).Lookup(t.Context(), ref); err != nil || item.State != issues.Unavailable || item.Reference != ref {
			t.Fatal(item, err)
		}
	}
	for _, tc := range [][]string{{strings.Replace(hit, "App", "", 1)}, {"403"}, {"timeout"}, {"{}"}, {strings.Replace(hit, "Confirmed", "bad", 1)}, {hit, "timeout"}, {hit, "429"}, {hit, strings.Replace(details, "false", "null", 1)}} {
		if item, err := fixture(t, tc...).Lookup(t.Context(), ref); err == nil || item.State != "" {
			t.Fatal(item, err)
		}
	}
	removed := ref
	removed.Project.ID = api + "other"
	if item, err := Job(p.client).Provider.Lookup(t.Context(), removed); err != nil || item.State != issues.Unavailable {
		t.Fatal(item, err)
	}
	ref.LookupKey = api + "bugs/2"
	if _, err := p.Lookup(t.Context(), ref); err != issues.ErrIncomplete {
		t.Fatal(err)
	}
}

func TestIncompleteRefresh(t *testing.T) {
	p := fixture(t, list, details)
	hits, err := p.Discover(t.Context(), issues.Discovery{Limit: 10})
	if err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
	ref := hits[0].Reference
	for _, body := range []string{
		strings.Replace(details, "Public", "invalid", 1),
		strings.Replace(details, `"description":"Please update the tutorial.",`, "", 1),
		strings.Replace(details, `"Please update the tutorial."`, "null", 1),
		strings.Replace(details, `"easy"`, "null", 1),
		strings.Replace(details, "easy", strings.Repeat("a", 256), 1),
		strings.Replace(details, "null", `"https://api.launchpad.net/devel/bugs/1"`, 1),
		strings.Replace(details, "null", `"https://api.launchpad.net/devel/bugs/foo"`, 1),
	} {
		if _, err := fixture(t, hit, body).Lookup(t.Context(), ref); err != issues.ErrIncomplete {
			t.Fatal(body, err)
		}
	}
	if _, err := fixture(t, strings.Replace(hit, "Confirmed", "Fix Released", 1)).Lookup(t.Context(), ref); err != issues.ErrIncomplete {
		t.Fatal(err)
	}
}

func TestEarlierTargetCannotOverwriteNewerRefresh(t *testing.T) {
	newer := strings.Replace(details, "Add examples", "Latest title", 1)
	p := fixture(t, list, details, list, newer)
	ctx := Job(p.client).DiscoveryContext(t.Context())
	q := issues.Discovery{Limit: 10}
	if _, err := p.Discover(ctx, q); err != nil {
		t.Fatal(err)
	}
	// Stand in for a stored task refreshed after the initial bug read.
	q.CachedProject = func(string) (issues.Project, error) { return issues.Project{ID: api + "app"}, nil }
	if got, err := p.Discover(ctx, q); err != nil || len(got) != 1 || got[0].Title != "Latest title" {
		t.Fatal(got, err)
	}
}

func TestMalformedFirstBug(t *testing.T) {
	first := strings.ReplaceAll(hit, "/1", "/2")
	var partial error
	q := issues.Discovery{Limit: 10, Partial: func(err error) { partial = err }}
	got, err := fixture(t, `{"start":0,"entries":[`+first+","+hit+`]}`, "{}", details).Discover(t.Context(), q)
	if err != nil || partial != issues.ErrIncomplete || len(got) != 1 || got[0].LookupKey != api+"bugs/1" {
		t.Fatal(got, err, partial)
	}
}

func TestSnapshotFailureAbortsPage(t *testing.T) {
	q := issues.Discovery{Limit: 10, CachedProject: func(string) (issues.Project, error) {
		return issues.Project{}, context.Canceled
	}}
	if _, err := fixture(t, list).Discover(t.Context(), q); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestFreshVisibilitySupersedesCachedBug(t *testing.T) {
	private := strings.Replace(details, "false", "true", 1)
	p := fixture(t, list, details, strings.ReplaceAll(list, "/app", "/second"), private, strings.ReplaceAll(list, "/app", "/third"), "404")
	ctx := Job(p.client).DiscoveryContext(t.Context())
	q := issues.Discovery{Limit: 10, CachedProject: func(task string) (issues.Project, error) {
		if strings.HasPrefix(task, api+"second/") {
			return issues.Project{ID: api + "second"}, nil
		}
		return issues.Project{}, nil
	}}
	for _, target := range []string{"app", "second", "third"} {
		p.seed.ID = target
		got, err := p.Discover(ctx, q)
		if err != nil || (len(got) == 1) != (target == "app") {
			t.Fatal(target, got, err)
		}
	}
}

func TestVisibilityWithdrawal(t *testing.T) {
	const identity = `{"id":1,"self_link":"https://api.launchpad.net/devel/bugs/1",`
	// Either signal can confirm the loss of visibility, even when the
	// rest of the record is redacted. Storage failures must propagate.
	q := issues.Discovery{Limit: 10, HideLookup: func(key string, started time.Time) error {
		if key != api+"bugs/1" || started.IsZero() {
			t.Fatal(key)
		}
		return context.Canceled
	}}
	for _, body := range []string{identity + `"private":true}`, identity + `"information_type":"Private Security"}`} {
		if _, err := fixture(t, list, body).Discover(t.Context(), q); err != context.Canceled {
			t.Fatal(body, err)
		}
	}
	q.HideLookup = func(string, time.Time) error {
		t.Fatal("unconfirmed withdrawal")
		return nil
	}
	for _, body := range []string{"403", "timeout", "429", identity + `"private":false}`,
		strings.Replace(identity, `"id":1`, `"id":2`, 1) + `"private":true}`} {
		if _, err := fixture(t, list, body).Discover(t.Context(), q); err == nil {
			t.Fatal(body)
		}
	}
}
