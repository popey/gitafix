package main

import (
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gitafix/database"
	"gitafix/issues"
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
	t               *testing.T
	reads           int
	private         bool
	privateAt       int
	onPrivate       func()
	onPackageSearch func()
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
			if r.URL.Path == "/devel/ubuntu/+source/example" && s.onPackageSearch != nil {
				s.onPackageSearch()
			}
			body = fmt.Sprintf(`{"start":1,"entries":[%s]}`, hit)
		default:
			s.t.Fatal("unexpected page")
		}
	case "/devel/bugs/42":
		s.reads++
		body = lpBug
		if s.private || s.reads == s.privateAt {
			body = strings.ReplaceAll(body, "false", "true")
			if s.onPrivate != nil {
				s.onPrivate()
			}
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

func launchpadClients(t *testing.T, api *lpServer) map[string]*sources.Client {
	t.Helper()
	return launchpadClientsWithBudget(t, api, 120)
}

func launchpadClientsWithBudget(t *testing.T, api *lpServer, limit int) map[string]*sources.Client {
	t.Helper()
	clients, err := sources.Load(func(k string) string {
		if k == "ISSUE_SOURCES" {
			return fmt.Sprintf(`[{"platform":"launchpad","requests_per_minute":%d,"seeds":[{"id":"example"},{"id":"ubuntu/+source/example"}],"label_aliases":{"bitesize":"beginner"}}]`, limit)
		}
		return ""
	}, api)
	if err != nil {
		t.Fatal(err)
	}
	return clients
}

func TestLaunchpadPrivacyAfterBudgetWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if err := database.Initialize(filepath.Join(t.TempDir(), "launchpad.db")); err != nil {
			t.Fatal(err)
		}
		defer database.Close()
		if err := database.RunMigrations(); err != nil {
			t.Fatal(err)
		}
		fast := launchpad.Job(launchpadClients(t, &lpServer{t: t})["launchpad"])
		if result := fast.Discover(t.Context()); result.Err != nil || result.Added != 2 {
			t.Fatal(result)
		}
		time.Sleep(time.Second)
		// Two search pages use the full minute's budget. While the bug
		// request waits, a separate client confirms the package is public.
		client := launchpadClientsWithBudget(t, &lpServer{t: t, private: true}, 2)["launchpad"]
		page := launchpad.Job(client).Pages[0]
		done := make(chan error, 1)
		go func() {
			_, err := issues.Import(t.Context(), page.Provider, page.Limit)
			done <- err
		}()
		synctest.Wait()
		if client.BudgetDelay() == 0 {
			t.Fatal("expected the bug request to be waiting for capacity")
		}
		time.Sleep(time.Second)
		if err := issues.RecheckURL(t.Context(), fast.Provider, "https://bugs.launchpad.net/ubuntu/+source/example/+bug/42"); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		var count int
		if err := database.DB.QueryRow("SELECT count(*) FROM issues WHERE state='unavailable'").Scan(&count); err != nil || count != 2 {
			t.Fatalf("withdrawn %d tasks, want 2, error %v", count, err)
		}
	})
}

func TestLaunchpadPrivateRecheckDuringDiscovery(t *testing.T) {
	for _, order := range []string{"before insert", "after insert", "after closure"} {
		t.Run(order, func(t *testing.T) {
			testAPI(t)
			api := &lpServer{t: t}
			job := launchpad.Job(launchpadClients(t, api)["launchpad"])
			ctx := job.DiscoveryContext(t.Context())
			importTarget := func(i, want int) {
				t.Helper()
				page := job.Pages[i]
				if added, err := issues.Import(ctx, page.Provider, page.Limit); err != nil || added != want {
					t.Fatalf("target %d added %d, want %d, error %v", i, added, want, err)
				}
			}
			importTarget(0, 1)
			// The second target is new, so it can reuse the first public bug
			// read. Confirm privacy either side of its attempted insert.
			api.private = true
			if order == "after insert" {
				api.onPrivate = func() { importTarget(1, 1) }
			}
			const project = "https://bugs.launchpad.net/example/+bug/42"
			if order == "after closure" {
				// A second client commits Fix Released before the private
				// response arrives, leaving no open rows to retire.
				api.onPrivate = func() {
					other := launchpad.Job(launchpadClients(t, &lpServer{t: t})["launchpad"])
					if err := issues.RecheckURL(t.Context(), other.Provider, project); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := issues.RecheckURL(t.Context(), job.Provider, project); err != nil {
				t.Fatal(err)
			}
			if order != "after insert" {
				importTarget(1, 0)
			}
			var count int
			if err := database.DB.QueryRow("SELECT count(*) FROM issues WHERE state='open'").Scan(&count); err != nil || count != 0 {
				t.Fatalf("still open: %d, error %v", count, err)
			}
			if order == "after closure" {
				var state string
				if err := database.DB.QueryRow("SELECT state FROM issues WHERE url=?", project).Scan(&state); err != nil || state != "closed" {
					t.Fatal(state, err)
				}
			}
			// A new sweep gets fresh evidence that the bug is public again.
			api.private = false
			ctx = job.DiscoveryContext(t.Context())
			if order != "after insert" {
				importTarget(1, 1)
			} else {
				importTarget(1, 0)
			}
			if err := database.DB.QueryRow("SELECT count(*) FROM issues WHERE state='open'").Scan(&count); err != nil || count != 1 {
				t.Fatalf("reopened: %d, error %v", count, err)
			}
		})
	}
}

func TestLaunchpadTargets(t *testing.T) {
	testAPI(t)
	api := &lpServer{t: t}
	clients := launchpadClients(t, api)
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
	reader := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	checkFeed := func(want int) {
		t.Helper()
		items := decodeResponse[models.IssuesResponse](t, call(t, h, reader, "GET", "issues", "", 200)).Issues
		if len(items) != want {
			t.Fatalf("second reader sees %d tasks, want %d", len(items), want)
		}
	}
	check := func(url, projectState, packageState string) {
		t.Helper()
		if url != "" {
			if err := jobs.RecheckURL(t.Context(), url); err != nil {
				t.Fatal(err)
			}
		}
		rows := decodeResponse[models.SavedIssuesResponse](t, call(t, h, cookie, "GET", "saved", "", 200)).SavedIssues
		got := map[string]string{}
		for _, r := range rows {
			got[r.Issue.URL] = r.Issue.State
		}
		if len(rows) != 2 || got[project] != projectState || got[pkg] != packageState {
			t.Fatal(got)
		}
	}
	// The first target refreshes while public, then the second sees a
	// private bug in the same sweep. Neither may stay in discovery.
	checkFeed(2)
	// A public recheck during pagination still predates the private
	// bug request. The page start alone cannot order these observations.
	api.onPackageSearch = func() {
		api.onPackageSearch = nil
		if err := jobs.RecheckURL(t.Context(), pkg); err != nil {
			t.Fatal(err)
		}
		api.privateAt = api.reads + 1
	}
	discover := func() {
		t.Helper()
		if result := job.Discover(t.Context()); result.Err != nil || result.Added != 0 {
			t.Fatal(result)
		}
	}
	discover()
	checkFeed(0)
	check("", "unavailable", "unavailable")

	// A fresh public import restores the same saved rows. A bug-level
	// privacy change on a single URL recheck must also retire both.
	discover()
	checkFeed(2)
	api.private = true
	check(pkg, "unavailable", "unavailable")
	checkFeed(0)

	// A completed task only closes that target.
	api.private = false
	discover()
	check(project, "closed", "open")
	checkFeed(1)
	check(pkg, "closed", "open")
	api.private = true
	check(pkg, "closed", "unavailable")
	checkFeed(0)
	if api.reads != 14 {
		t.Fatal(api.reads)
	}
}
