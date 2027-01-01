package main

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/gitlab"
	"gitafix/issues"
	"gitafix/models"
	"gitafix/sources"
)

type labResponse struct {
	target, body string
	status       int
	next         string
}
type labAPI struct {
	t     *testing.T
	queue []labResponse
}

func (l *labAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	l.t.Helper()
	if len(l.queue) == 0 || r.Method != "GET" || r.URL.Host != "gitlab.com" || r.Header.Get("Authorization") != "" {
		l.t.Errorf("unexpected GitLab request to %s", r.URL.Path)
		return nil, issues.ErrIncomplete
	}
	res := l.queue[0]
	l.queue = l.queue[1:]
	if r.URL.RequestURI() != "/api/v4/projects"+res.target {
		l.t.Errorf("got %s, want /api/v4/projects%s", r.URL.RequestURI(), res.target)
		return nil, issues.ErrIncomplete
	}
	h := http.Header{}
	if res.next != "" {
		h.Set("X-Next-Page", res.next)
	}
	if res.status == 0 {
		res.status = 200
	}
	return &http.Response{Header: h, StatusCode: res.status, Body: io.NopCloser(strings.NewReader(res.body))}, nil
}

func (l *labAPI) clients(seeds string) map[string]*sources.Client {
	l.t.Helper()
	env := map[string]string{"ISSUE_SOURCES": `[{"platform":"gitlab","seeds":[` + seeds + `],"label_aliases":{"first steps":"good first issue"}}]`, "GITLAB_TOKEN": "unused"}
	c, err := sources.Load(func(name string) string { return env[name] }, l)
	if err != nil {
		l.t.Fatal(err)
	}
	l.t.Cleanup(func() {
		if len(l.queue) != 0 {
			l.t.Errorf("missed %d requests", len(l.queue))
		}
	})
	return c
}

const labList = "/issues?state=opened&confidential=false&issue_type=issue&labels=Any&order_by=updated_at&sort=desc&page=1&per_page=25"
const labSeeds = `{"id":"12"},{"id":"13"}`

func labProject(id int, name string) labResponse {
	return labResponse{
		target: fmt.Sprintf("?visibility=public&archived=false&id_after=%d&id_before=%d&per_page=1", id-1, id+1),
		body: fmt.Sprintf(`[{"id":%d,"path_with_namespace":"team/nested/%s","visibility":"public","namespace":{"id":88,"full_path":"team/nested"},
		"web_url":"https://gitlab.com/team/nested/%s","star_count":7,"forks_count":2}]`, id, name, name),
	}
}

func labIssue(project, id, iid int, name string) string {
	return fmt.Sprintf(`{"id":%d,"iid":%d,"project_id":%d,"title":"Update the documentation","state":"opened","issue_type":"issue",
	"confidential":false,"web_url":"https://gitlab.com/team/nested/%s/-/issues/%d","description":"Please add a new example to the documentation.",
	"labels":["first_steps","FIRST-STEPS","help wanted"],"created_at":"2026-01-02T12:00:00Z","user_notes_count":3}`, id, iid, project, name, iid)
}

func TestGitLabCatalogue(t *testing.T) {
	h := testAPI(t)
	ctx := t.Context()
	a, b, c := labIssue(12, 101, 1, "old"), labIssue(12, 102, 2, "old"), labIssue(13, 103, 1, "other")
	api := &labAPI{t: t, queue: []labResponse{
		labProject(12, "old"), {target: "/12" + labList, body: "[" + a + "]", next: "2"},
		{target: strings.Replace("/12"+labList, "page=1", "page=2", 1), body: "[" + a + "," + b + "]"},
		{target: "/12/languages", body: `{"Python":21,"Go":79}`},
		labProject(13, "other"), {target: "/13" + labList, body: "[" + c + "]"}, {target: "/13/languages", body: "{}"},
	}}
	clients := api.clients(labSeeds)
	job := gitlab.Job(clients["gitlab"])
	if r := job.Discover(ctx); r.Err != nil || r.Added != 3 {
		t.Fatal(r)
	}
	reader := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	saver := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	feed := func() map[string]models.Issue {
		t.Helper()
		rows := decodeResponse[models.IssuesResponse](t, call(t, h, reader, "GET", "issues", "", 200)).Issues
		items := map[string]models.Issue{}
		for _, i := range rows {
			items[i.ExternalID] = i
		}
		if len(rows) != len(items) {
			t.Fatal("duplicate issue")
		}
		return items
	}
	got := feed()
	first, other := got["101"], got["103"]
	if len(got) != 3 || first.ID == 0 || other.ID == 0 || first.ID == other.ID || first.LookupKey != "1" || other.LookupKey != "1" ||
		first.ProjectID != "12" || other.ProjectID != "13" || first.Namespace != "team/nested" || first.Language != "Go" || first.DetectedLanguage != "en" ||
		first.Repo != "team/nested/old" || *first.CommentCount != 3 || *first.RepoStars != 7 || *first.RepoForks != 2 || len(first.Tags) != 2 {
		t.Fatalf("unexpected feed: %+v", got)
	}
	var score int
	if err := database.DB.QueryRow("SELECT beginner_score FROM issues WHERE id=?", first.ID).Scan(&score); err != nil || score != 3 {
		t.Fatal(score, err)
	}
	call(t, h, saver, "POST", "swipe", fmt.Sprintf(`{"issue_id":%d,"direction":"right"}`, first.ID), 200)
	saved := func(url, state string) {
		t.Helper()
		rows := decodeResponse[models.SavedIssuesResponse](t, call(t, h, saver, "GET", "saved", "", 200)).SavedIssues
		if len(rows) != 1 || rows[0].Issue.ID != first.ID || rows[0].Issue.URL != url || rows[0].Issue.State != state {
			t.Fatalf("wrong save: %+v", rows)
		}
		var id int64
		if err := database.DB.QueryRow("SELECT issue_id FROM swipe_history").Scan(&id); err != nil || id != first.ID {
			t.Fatal(id, err)
		}
	}
	saved(first.URL, "open")
	if err := issueWorkers(clients, true).RecheckURL(ctx, first.URL); err != sources.ErrDisabled {
		t.Fatal(err)
	}
	jobs := issueWorkers(clients, false)
	renamed := labIssue(12, 101, 1, "new")
	api.queue = []labResponse{labProject(12, "new"), {target: "/12/issues/1", body: renamed}}
	if err := jobs.RecheckURL(ctx, first.URL); err != nil {
		t.Fatal(err)
	}
	newURL := strings.Replace(first.URL, "/old/", "/new/", 1)
	saved(newURL, "open")
	if err := jobs.RecheckURL(ctx, first.URL); err != sql.ErrNoRows {
		t.Fatal(err)
	}

	// A malformed refresh cannot overwrite a save or mark a stale row fresh.
	due := func(id int64) {
		t.Helper()
		if _, err := database.DB.Exec("UPDATE issues SET last_checked_at=datetime('now','-2 days') WHERE id=?", id); err != nil {
			t.Fatal(err)
		}
	}
	due(first.ID)
	// An incomplete duplicate must leave the saved issue due, while an
	// unrelated new issue can still be imported on the same scan.
	api.queue = []labResponse{
		labProject(12, "new"),
		{target: "/12" + labList, body: "[" + renamed + "," + labIssue(12, 104, 3, "new") + "]", next: "2"},
		{target: strings.Replace("/12"+labList, "page=1", "page=2", 1), body: "[" + strings.Replace(renamed, "opened", "closed", 1) + "]"},
		{target: "/12/languages", body: "{}"},
	}
	if n, written, err := issues.ImportPage(ctx, job.Pages[0].Provider, 100); err != issues.ErrIncomplete || n != 1 || !written {
		t.Fatal(n, written, err)
	}
	api.queue = []labResponse{labProject(12, "new"), {target: "/12/issues/1", body: renamed + "{}"}}
	if r := job.Validate(ctx); r.Err != issues.ErrIncomplete || r.Checked != 0 {
		t.Fatal(r)
	}
	saved(newURL, "open")
	// A continuation contradicts an empty single-project response. Keep
	// all siblings visible and the original saved issue due for retry.
	project := labProject(12, "new")
	project.body = "[]"
	project.next = "2"
	api.queue = []labResponse{project}
	if r := job.Validate(ctx); r.Err != issues.ErrIncomplete || r.Checked != 0 {
		t.Fatal(r)
	}
	saved(newURL, "open")
	if rows := feed(); len(rows) != 4 || rows["102"].Repo != "team/nested/old" {
		t.Fatal(rows)
	}

	// The sibling at the old display path is also in the now private project.
	project.next = ""
	api.queue = []labResponse{project}
	if r := job.Validate(ctx); r.Err != nil || r.Checked != 1 {
		t.Fatal(r)
	}
	saved(newURL, "unavailable")
	if rows := feed(); len(rows) != 1 || rows["103"].ID != other.ID {
		t.Fatal(rows)
	}

	// Rediscovery restores the original local identity. A move with a new
	// global ID must never retarget the original save or its swipe.
	api.queue = []labResponse{labProject(12, "new"), {target: "/12" + labList, body: "[" + renamed + "]"}, {target: "/12/languages", body: "{}"}}
	if n, err := issues.Import(ctx, job.Pages[0].Provider, 100); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	saved(newURL, "open")
	api.queue = []labResponse{labProject(12, "new"), {target: "/12/issues/1", body: strings.Replace(renamed, `"opened"`, `"closed","moved_to_id":103,"closed_at":"2026-02-01T00:00:00Z"`, 1)}}
	if err := jobs.RecheckURL(ctx, newURL); err != nil {
		t.Fatal(err)
	}
	saved(newURL, "unavailable")
	if rows := feed(); len(rows) != 1 || rows["103"].ID != other.ID {
		t.Fatal(rows)
	}

	// Removing just one seed retires its stale cards locally.
	due(other.ID)
	reduced := api.clients(`{"id":"12"}`)
	if r := gitlab.Job(reduced["gitlab"]).Validate(ctx); r.Err != nil || r.Checked != 1 {
		t.Fatal(r)
	}
	if rows := feed(); len(rows) != 0 {
		t.Fatal(rows)
	}
}

func TestGitLabPartialAndInteractive(t *testing.T) {
	testAPI(t)
	ctx := t.Context()
	hit := labIssue(12, 101, 1, "demo")
	api := &labAPI{t: t, queue: []labResponse{
		labProject(12, "demo"), {target: "/12" + labList, body: "[" + hit + ",null]", next: "2"},
		{target: strings.Replace("/12"+labList, "page=1", "page=2", 1), status: 429},
	}}
	clients := api.clients(labSeeds)
	if r := gitlab.Job(clients["gitlab"]).Discover(ctx); r.Err != sources.ErrBudget || r.Added != 1 {
		t.Fatal(r)
	}
	if _, err := database.DB.Exec("UPDATE issues SET fetched_at=datetime('now','-2 days')"); err != nil {
		t.Fatal(err)
	}
	jobs := issueWorkers(clients, false)
	h := newRouter(time.Time{}, netip.Addr{}, jobs, sources.Platforms(clients))
	user := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	feed := func() []models.Issue {
		return decodeResponse[models.IssuesResponse](t, call(t, h, user, "GET", "issues", "", 200)).Issues
	}
	rows := feed()
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	if err := jobs.RecheckURL(ctx, rows[0].URL); err != sources.ErrBudget {
		t.Fatal(err)
	}
	call(t, h, user, "POST", "swipe", fmt.Sprintf(`{"issue_id":%d,"direction":"right"}`, rows[0].ID), 200)
	user = call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	h = newRouter(time.Time{}, netip.Addr{}, issueWorkers(api.clients(labSeeds), false), sources.Platforms(clients))
	api.queue = []labResponse{labProject(12, "demo"), {target: "/12/issues/1", body: strings.Replace(hit, `"opened"`, `"closed","closed_at":"2026-02-01T00:00:00Z"`, 1)}}
	if got := feed(); len(got) != 0 {
		t.Fatal(got)
	}
	if r := gitlab.Job(clients["gitlab"]).Validate(ctx); r.Err != nil {
		t.Fatal(r)
	}
	var state string
	if err := database.DB.QueryRow("SELECT state FROM issues JOIN saved_issues ON issues.id=saved_issues.issue_id WHERE issues.id=?", rows[0].ID).Scan(&state); err != nil || state != "closed" {
		t.Fatal(state, err)
	}
}
