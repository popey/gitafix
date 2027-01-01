package main

import (
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"gitafix/launchpad"
	"gitafix/models"
	"gitafix/sources"
)

const lpBug = `{"self_link":"https://api.launchpad.net/devel/bugs/42","id":42,"title":"Update the documentation","description":"Please add a new example to the documentation.","tags":["bitesize"],"information_type":"Public","private":false,"duplicate_of_link":null,"date_created":"2026-01-01T00:00:00+00:00"}`

func lpTask(target, status string) string {
	return fmt.Sprintf(`{"self_link":"https://api.launchpad.net/devel/%[1]s/+bug/42",
 "target_link":"https://api.launchpad.net/devel/%[1]s","web_link":"https://bugs.launchpad.net/%[1]s/+bug/42",
 "bug_link":"https://api.launchpad.net/devel/bugs/42","bug_target_display_name":"Example","status":"%[2]s","is_complete":%[3]t}`, target, status, status == "Fix Released")
}

type lpServer struct {
	t       *testing.T
	reads   int
	private bool
}

func (s *lpServer) RoundTrip(r *http.Request) (*http.Response, error) {
	s.t.Helper()
	if r.Method != "GET" || r.URL.Host != "api.launchpad.net" || r.Header.Get("Authorization") != "" {
		s.t.Fatal("unexpected request")
	}
	var body string
	switch r.URL.Path {
	case "/devel/example", "/devel/ubuntu/+source/example":
		q := r.URL.Query()
		if q.Get("ws.op") != "searchTasks" || q.Get("ws.size") != "10" || !slices.Equal(q["status"], []string{"Confirmed", "Triaged"}) || !slices.Contains(q["tags"], "bitesize") || q.Get("tags_combinator") != "Any" {
			s.t.Fatal(q)
		}
		hit := lpTask(strings.TrimPrefix(r.URL.Path, "/devel/"), "Triaged")
		switch q.Get("ws.start") {
		case "":
			body = fmt.Sprintf(`{"start":0,"entries":[%s],"next_collection_link":"%s&memo=1&ws.start=1"}`, hit, r.URL)
		case "1":
			body = fmt.Sprintf(`{"start":1,"entries":[%s]}`, hit)
		default:
			s.t.Fatal("unexpected page")
		}
	case "/devel/bugs/42":
		s.reads++
		body = lpBug
		if s.private {
			body = strings.ReplaceAll(body, "false", "true")
		}
	case "/devel/example/+bug/42":
		body = lpTask("example", "Fix Released")
	case "/devel/ubuntu/+source/example/+bug/42":
		body = lpTask("ubuntu/+source/example", "Confirmed")
	default:
		s.t.Fatal(r.URL)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestLaunchpadTargets(t *testing.T) {
	testAPI(t)
	api := &lpServer{t: t}
	clients, err := sources.Load(func(k string) string {
		if k == "ISSUE_SOURCES" {
			return `[{"platform":"launchpad","seeds":[{"id":"example"},{"id":"ubuntu/+source/example"}],"label_aliases":{"bitesize":"beginner"}}]`
		}
		return ""
	}, api)
	if err != nil {
		t.Fatal(err)
	}
	job := launchpad.Job(clients["launchpad"])
	for i, want := range []int{2, 0} {
		if result := job.Discover(t.Context()); result.Err != nil || result.Added != want || api.reads != 2*i+1 {
			t.Fatal(result, api.reads)
		}
	}
	h := newRouter(time.Time{}, netip.Addr{}, nil, sources.Platforms(clients))
	cookie := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	feed := decodeResponse[models.IssuesResponse](t, call(t, h, cookie, "GET", "issues", "", 200)).Issues
	if len(feed) != 2 || feed[0].ProjectID == feed[1].ProjectID || feed[0].ExternalID == feed[1].ExternalID {
		t.Fatal(feed)
	}
	for _, item := range feed {
		if item.Language != "" || item.RepoStars != nil || item.RepoForks != nil || item.CommentCount != nil || item.Repo != "Example" || item.LookupKey != "https://api.launchpad.net/devel/bugs/42" {
			t.Fatal(item)
		}
		call(t, h, cookie, "POST", "swipe", fmt.Sprintf(`{"issue_id":%d,"direction":"right"}`, item.ID), 200)
	}
	project, pkg := "https://bugs.launchpad.net/example/+bug/42", "https://bugs.launchpad.net/ubuntu/+source/example/+bug/42"
	if err := issueWorkers(clients, true).RecheckURL(t.Context(), project); err != sources.ErrDisabled {
		t.Fatal(err)
	}
	jobs := issueWorkers(clients, false)
	check := func(url, want string) {
		t.Helper()
		if err := jobs.RecheckURL(t.Context(), url); err != nil {
			t.Fatal(err)
		}
		rows := decodeResponse[models.SavedIssuesResponse](t, call(t, h, cookie, "GET", "saved", "", 200)).SavedIssues
		got := map[string]string{}
		for _, r := range rows {
			got[r.Issue.URL] = r.Issue.State
		}
		if len(rows) != 2 || got[project] != "closed" || got[pkg] != want {
			t.Fatal(got)
		}
	}
	check(project, "open")
	check(pkg, "open")
	api.private = true
	check(pkg, "unavailable")
	if api.reads != 6 {
		t.Fatal(api.reads)
	}
}
