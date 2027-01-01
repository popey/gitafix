package main

import (
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"gitafix/codeberg"
	"gitafix/database"
	"gitafix/models"
	"gitafix/sources"
)

type forgejo struct {
	t           *testing.T
	name, state string
}

func (f *forgejo) RoundTrip(r *http.Request) (*http.Response, error) {
	f.t.Helper()
	if r.Method != "GET" || r.URL.Host != "codeberg.org" || r.Header.Get("Authorization") != "" {
		f.t.Fatal("unexpected request")
	}
	issue := fmt.Sprintf(`{"id":301,"number":8,"title":"Update the documentation","body":"Please add a new example to the documentation.","labels":[{"name":"starter"}],"state":"%s","html_url":"https://codeberg.org/team/%s/issues/8","created_at":"2026-01-01T00:00:00Z"}`, f.state, f.name)
	var body string
	switch r.URL.RequestURI() {
	case "/api/v1/repos/team/app", "/api/v1/repositories/12":
		if f.state == "private" {
			body = `{"id":12,"private":true}`
			break
		}
		body = fmt.Sprintf(`{"id":12,"full_name":"team/%[1]s","html_url":"https://codeberg.org/team/%[1]s","owner":{"id":3,"login":"team"},"private":false,"internal":false,"archived":false,"fork":false,"has_issues":true,"language":"Go"}`, f.name)
	case "/api/v1/repos/team/app/issues?state=open&type=issues&page=1&limit=25":
		body = "[" + issue + "]"
	case "/api/v1/repos/team/renamed/issues/8":
		body = issue
	default:
		f.t.Fatalf("unexpected path %s", r.URL.RequestURI())
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestCodebergSavedRename(t *testing.T) {
	testAPI(t)
	api := &forgejo{t, "app", "open"}
	load := func() map[string]*sources.Client {
		clients, err := sources.Load(func(k string) string {
			if k == "ISSUE_SOURCES" {
				return fmt.Sprintf(`[{"platform":"codeberg","seeds":[{"id":"team/%s","language_hint":"Python"}]}]`, api.name)
			}
			return ""
		}, api)
		if err != nil {
			t.Fatal(err)
		}
		return clients
	}
	c := load()
	if result := codeberg.Job(c["codeberg"]).Discover(t.Context()); result.Err != nil || result.Added != 1 {
		t.Fatal(result)
	}
	h := newRouter(time.Time{}, netip.Addr{}, nil, sources.Platforms(c))
	cookie := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	feed := decodeResponse[models.IssuesResponse](t, call(t, h, cookie, "GET", "issues", "", 200)).Issues
	if len(feed) != 1 || feed[0].Platform != "codeberg" || feed[0].ExternalID != "301" || feed[0].Language != "Go" || feed[0].RepoStars != nil {
		t.Fatal(feed)
	}
	first := feed[0]
	call(t, h, cookie, "POST", "swipe", fmt.Sprintf(`{"issue_id":%d,"direction":"right"}`, first.ID), 200)
	if err := issueWorkers(c, true).RecheckURL(t.Context(), first.URL); err != sources.ErrDisabled {
		t.Fatal(err)
	}
	api.name = "renamed"
	jobs := issueWorkers(load(), false)
	link := first.URL
	for _, state := range []string{"open", "closed"} {
		api.state = state
		if err := jobs.RecheckURL(t.Context(), link); err != nil {
			t.Fatal(err)
		}
		link = "https://codeberg.org/team/renamed/issues/8"
		rows := decodeResponse[models.SavedIssuesResponse](t, call(t, h, cookie, "GET", "saved", "", 200)).SavedIssues
		if len(rows) != 1 || rows[0].Issue.ID != first.ID || rows[0].Issue.URL != link || rows[0].Issue.State != state {
			t.Fatal(rows)
		}
	}

	// A numeric project check also covers siblings still at the former path.
	if _, err := database.DB.Exec(`INSERT INTO issues(platform,host,external_id,project_id,repo,lookup_key,title,url,created_at)
 VALUES ('codeberg','codeberg.org','302','12','team/app','9','Old','https://codeberg.org/team/app/issues/9',CURRENT_TIMESTAMP),
 ('codeberg','codeberg.org','303','12','team/renamed','10','New','https://codeberg.org/team/renamed/issues/10',CURRENT_TIMESTAMP),
 ('codeberg','codeberg.org','304','13','team/app','9','Other','https://codeberg.org/team/app/issues/9',CURRENT_TIMESTAMP);
 UPDATE issues SET project_url='https://codeberg.org/'||repo`); err != nil {
		t.Fatal(err)
	}
	api.state = "private"
	if err := jobs.RecheckURL(t.Context(), "https://codeberg.org/team/renamed/issues/10"); err != nil {
		t.Fatal(err)
	}
	var states string
	if err := database.DB.QueryRow("SELECT group_concat(state,',' ORDER BY external_id) FROM issues").Scan(&states); err != nil || states != "closed,unavailable,unavailable,open" {
		t.Fatal(states, err)
	}
}
