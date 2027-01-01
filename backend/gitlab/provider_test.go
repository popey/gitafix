package gitlab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gitafix/issues"
	"gitafix/sources"
)

const metadata = `[{"id":12,"path_with_namespace":"group/sub/demo","namespace":{"id":8,"full_path":"group/sub"},
"visibility":"public","web_url":"https://gitlab.com/group/sub/demo","star_count":0,"forks_count":3,"description":"Example"}]`
const hit = `{"id":9007199254740993,"iid":2,"project_id":12,"title":"Improve error message",
"description":"Explain the cause of the error more clearly.","state":"opened","created_at":"2026-01-01T12:00:00Z",
"web_url":"https://gitlab.com/group/sub/demo/-/work_items/2","labels":["New_Here","new-here","documentation"],
"issue_type":"issue","confidential":false,"user_notes_count":4}`

func reference() issues.Reference {
	return issues.Reference{Source: provider{}.Source(), ExternalID: "9007199254740993", LookupKey: "2",
		Project: issues.Project{ID: "12", Name: "group/sub/demo", URL: "https://gitlab.com/group/sub/demo"},
		URL:     "https://gitlab.com/group/sub/demo/-/work_items/2"}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type reply struct {
	body   string
	status int
	header http.Header
}

func fixture(t *testing.T, budget int, token string, replies ...reply) provider {
	t.Helper()
	env := map[string]string{
		"GITLAB_TOKEN": token,
		"ISSUE_SOURCES": fmt.Sprintf(`[{"platform":"gitlab","requests_per_minute":%d,"timeout_seconds":2,
			"seeds":[{"id":"12","language_hint":"Go"}],"label_aliases":{"new here":"good first issue"}}]`, budget),
	}
	n := 0
	clients, err := sources.Load(func(name string) string { return env[name] }, transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "gitlab.com" || r.Header.Get("Authorization") != "" || r.Header.Get("Private-Token") != "" || n == len(replies) {
			t.Fatalf("unexpected request %s", r.URL.Path)
		}
		res := replies[n]
		n++
		if res.status == -1 {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		if res.status == 0 {
			res.status = 200
		}
		return &http.Response{StatusCode: res.status, Header: res.header, Body: io.NopCloser(strings.NewReader(res.body))}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if n != len(replies) {
			t.Errorf("got %d requests, want %d", n, len(replies))
		}
	})
	return Job(clients["gitlab"]).Pages[0].Provider.(provider)
}

func TestDiscovery(t *testing.T) {
	for _, token := range []string{"", "unused"} {
		other := strings.NewReplacer("9007199254740993", "123", `"iid":2`, `"iid":3`, "work_items/2", "issues/3", `"New_Here","new-here"`, `"Difficulty::Good-first ISSUE"`).Replace(hit)
		p := fixture(t, 60, token, reply{body: metadata},
			reply{body: "[" + hit + "]", header: http.Header{"X-Next-Page": {"2"}}},
			reply{body: "[" + hit + "," + other + "]", header: http.Header{"Link": {`<https://other.invalid/>; rel="next"`}}},
			reply{body: "[]", header: http.Header{"X-Next-Page": {""}}},
			reply{body: `{"Python":50,"Go":50}`})
		batch, err := p.Discover(t.Context(), issues.Discovery{Limit: 100})
		if err != nil || len(batch) != 2 {
			t.Fatalf("batch %+v, %v", batch, err)
		}
		i := batch[0]
		if i.ExternalID != reference().ExternalID || i.URL != reference().URL || i.Project.Namespace != "group/sub" || i.Project.NamespaceID != "8" ||
			i.GitHubID != nil || i.CreatedAt.Hour() != 12 || *i.Comments != 4 || *i.Stars != 0 || *i.Forks != 3 || *i.ProjectDescription != "Example" ||
			!slices.Equal(i.Tags, []string{"New_Here", "documentation"}) || i.LanguageHint != "Go" || *i.ProjectLanguage != "Go" ||
			batch[1].ExternalID != "123" || batch[1].ProjectLanguage != i.ProjectLanguage {
			t.Fatalf("bad mapping %+v", batch)
		}
	}
}

func TestDiscoveryExclusions(t *testing.T) {
	for _, excluded := range []string{
		strings.Replace(hit, "false", "true", 1),
		strings.Replace(hit, `"issue"`, `"task"`, 1),
		strings.Replace(hit, `"New_Here","new-here"`, `"not easy"`, 1),
		strings.Replace(hit, `"opened"`, `"closed","closed_at":"2026-02-01T00:00:00Z"`, 1),
		strings.Replace(hit, "false", `false,"moved_to_id":42`, 1),
	} {
		p := fixture(t, 60, "unused", reply{body: metadata}, reply{body: "[" + excluded + "]"})
		if items, err := p.Discover(t.Context(), issues.Discovery{Limit: 100}); err != nil || len(items) != 0 {
			t.Fatal(items, err)
		}
	}
}

func TestBoundedScan(t *testing.T) {
	replies := []reply{{body: metadata}}
	for page := 1; page <= 4; page++ {
		replies = append(replies, reply{body: "[" + hit + "]", header: http.Header{"X-Page": {strconv.Itoa(page)}, "X-Next-Page": {strconv.Itoa(page + 1)}}})
	}
	p := fixture(t, 60, "", append(replies, reply{body: "{}"})...)
	items, err := p.Discover(t.Context(), issues.Discovery{Limit: 100})
	if err != nil || len(items) != 1 || *items[0].ProjectLanguage != "" {
		t.Fatalf("bounded scan: %v %v", items, err)
	}
	p = fixture(t, 60, "", reply{body: metadata}, reply{body: "[" + hit + "]"}, reply{status: 404})
	if items, err := p.Discover(t.Context(), issues.Discovery{Limit: 1}); err != nil || len(items) != 1 || items[0].ProjectLanguage != nil {
		t.Fatal(items, err)
	}
}

func TestDiscoveryErrors(t *testing.T) {
	p := fixture(t, 60, "")
	if _, err := p.Discover(t.Context(), issues.Discovery{}); err != issues.ErrIncomplete {
		t.Fatal(err)
	}
	p.seed.ID = "9999999999999999999"
	if _, err := p.Discover(t.Context(), issues.Discovery{Limit: 1}); err != issues.ErrIncomplete {
		t.Fatal(err)
	}
	for _, r := range []reply{
		{body: "null"}, {body: "[] []"}, {body: "[null]"}, {body: "[1,2]"}, {status: 403},
		{body: "[]", header: http.Header{"X-Page": {"2"}}}, {body: "[]", header: http.Header{"X-Next-Page": {"5"}}},
	} {
		p := fixture(t, 60, "", reply{body: metadata}, r)
		if items, err := p.Discover(t.Context(), issues.Discovery{Limit: 1}); err == nil || len(items) != 0 {
			t.Fatalf("accepted %v", r)
		}
	}
	for _, language := range []string{`null`, `{"Ruby":101}`, `{"Go":null}`, `{"":1}`, `{"Go":-1}`} {
		p := fixture(t, 60, "", reply{body: metadata}, reply{body: "[" + hit + "]"}, reply{body: language})
		var partial error
		items, err := p.Discover(t.Context(), issues.Discovery{Limit: 100, Partial: func(err error) { partial = err }})
		if err != nil || partial != issues.ErrIncomplete || len(items) != 1 || items[0].ProjectLanguage != nil {
			t.Fatalf("%s: %v %v %v", language, items, partial, err)
		}
	}
}

func TestPartialPage(t *testing.T) {
	p := fixture(t, 60, "unused", reply{body: metadata}, reply{body: "[" + hit + `,null,1,{"created_at":"invalid","id":22,"project_id":13,"iid":2}]`}, reply{body: `{"Go":98}`})
	var partial error
	items, err := p.Discover(t.Context(), issues.Discovery{Limit: 100, Partial: func(err error) { partial = err }})
	if err != nil || partial != issues.ErrIncomplete || len(items) != 1 || *items[0].ProjectLanguage != "Go" {
		t.Fatal(items, partial, err)
	}
}

func TestProjectChecks(t *testing.T) {
	// GitLab can supply both first and last links for the same single page.
	page := http.Header{
		"X-Page": {"1"}, "X-Per-Page": {"1"}, "X-Next-Page": {""}, "X-Prev-Page": {""},
		"X-Total": {"1"}, "X-Total-Pages": {"1"},
		"Link": {`<https://gitlab.com/api/v4/projects?page=1>; rel="first", <https://gitlab.com/api/v4/projects?page=1>; rel="last"`},
	}
	p := fixture(t, 60, "", reply{body: metadata, header: page}, reply{body: hit})
	if item, err := p.Lookup(t.Context(), reference()); err != nil || item.State != issues.Open {
		t.Fatal(item, err)
	}

	page.Set("X-Total", "0")
	page.Set("X-Total-Pages", "0")
	page.Set("Link", `<https://gitlab.com/api/v4/projects?page=0>; rel="last"`)
	p = fixture(t, 60, "", reply{body: "[]", header: page})
	if item, err := p.Lookup(t.Context(), reference()); err != nil || item.State != issues.ProjectUnavailable {
		t.Fatal(item, err)
	}

	for _, header := range []http.Header{
		{"X-Page": {"2"}},
		{"X-Page": {"1", "2"}},
		{"X-Prev-Page": {"1"}},
		{"X-Next-Page": {"2"}},
		{"X-Total": {"1"}},
		{"X-Total-Pages": {"2"}},
		{"Link": {`<https://gitlab.com/api/v4/projects?page=2>; rel="next"`}, "X-Next-Page": {""}},
		{"Link": {`<https://gitlab.com/api/v4/projects?page=1>; rel=prev`}},
		{"Link": {`<https://gitlab.com/api/v4/projects?page=2>; rel="last"`}},
		{"Link": {`<%zz>; rel="first"`}},
		{"Link": {`<https://gitlab.com/api/v4/projects?page=%zz>; rel="last"`}},
	} {
		r := reply{body: "[]", header: header}
		p := fixture(t, 60, "", r, r)
		if _, err := p.Lookup(t.Context(), reference()); err != issues.ErrIncomplete {
			t.Errorf("lookup with %v: got %v", header, err)
		}
		if _, err := p.Discover(t.Context(), issues.Discovery{Limit: 100}); err != issues.ErrIncomplete {
			t.Errorf("discovery with %v: got %v", header, err)
		}
	}
	for _, body := range []string{"[]", `[{"id":12,"visibility":"internal"}]`, `[{"id":12,"visibility":"private"}]`,
		`[{"id":12,"archived":true}]`, `[{"id":12,"forked_from_project":{"id":1}}]`} {
		p := fixture(t, 60, "unused", reply{body: body}, reply{body: body})
		if items, err := p.Discover(t.Context(), issues.Discovery{Limit: 100}); len(items) != 0 || err != nil {
			t.Fatal(items, err)
		}
		if item, err := p.Lookup(t.Context(), reference()); item.State != issues.ProjectUnavailable || err != nil {
			t.Fatal(item, err)
		}
	}
	for _, r := range []reply{{status: 404}, {status: 500}, {body: `null`}, {body: `[{},{}]`}, {body: `[{"id":22,"visibility":"private"}]`},
		{body: strings.Replace(metadata, "public", "", 1)}, {body: strings.Replace(metadata, "gitlab.com", "other.invalid", 1)},
		{body: strings.Replace(metadata, `"full_path":"group/sub"`, `"full_path":"group"`, 1)},
		{status: 301, header: http.Header{"Location": {projects + "/123"}}}} {
		p := fixture(t, 60, "unused", r, r)
		if _, err := p.Lookup(t.Context(), reference()); err == nil {
			t.Fatalf("trusted project: %+v", r)
		}
		if _, err := p.Discover(t.Context(), issues.Discovery{Limit: 100}); err == nil {
			t.Fatalf("ignored project error: %+v", r)
		}
	}
}

func TestLookup(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		state    issues.State
	}{
		{"opened", `closed","closed_at":"2026-02-01T00:00:00Z`, issues.Closed},
		{"false", "true", issues.Unavailable}, {`"issue"`, `"incident"`, issues.Unavailable},
		{"9007199254740993", "22", issues.Unavailable}, {"false", `false,"moved_to_id":200`, issues.Unavailable},
		{"false", "null", ""}, {"false", `false,"moved_to_id":-2`, ""}, {"opened", "closed", ""}, {"opened", "invalid", ""},
		{`"iid":2`, `"iid":3`, ""}, {`"project_id":12`, `"project_id":22`, ""},
		{"work_items/2", "issues/3", ""}, {"gitlab.com", "gitlab.com.other.invalid", ""}, {"description", "missing", ""},
		{"labels", "missing", ""}, {"New_Here", " ", ""}, {"issue_type", "missing", ""}, {"created_at", "missing", ""},
		{"false", `false,"closed_at":"2026-02-01T00:00:00Z"`, ""},
	} {
		p := fixture(t, 60, "unused", reply{body: metadata}, reply{body: strings.Replace(hit, tc.from, tc.to, 1)})
		item, err := p.Lookup(t.Context(), reference())
		if (tc.state == "") != (err != nil) || item.State != tc.state || (item.State == issues.Unavailable && (item.Reference != reference() || item.Title != "")) {
			t.Fatalf("%+v: %+v %v", tc, item, err)
		}
	}
	for _, status := range []int{404, 410, 401, 403, 503} {
		p := fixture(t, 60, "unused", reply{body: metadata}, reply{status: status})
		item, err := p.Lookup(t.Context(), reference())
		gone := status == 404 || status == 410
		if (err == nil) != gone || (item.State == issues.Unavailable) != gone {
			t.Fatal(status, item, err)
		}
	}
	p := fixture(t, 60, "")
	ref := reference()
	ref.Project.ID = "45"
	if item, err := p.Lookup(t.Context(), ref); err != nil || item.State != issues.ProjectUnavailable {
		t.Fatal(err)
	}
	ref.LookupKey = "../2"
	if _, err := p.Lookup(t.Context(), ref); err != issues.ErrIncomplete {
		t.Fatal(err)
	}
}

func TestAnonymousCooldown(t *testing.T) {
	for _, token := range []string{"", "unused"} {
		for _, status := range []int{429, 403, 503} {
			synctest.Test(t, func(t *testing.T) {
				p := fixture(t, 60, token, reply{body: metadata}, reply{body: "[" + hit + "]"},
					reply{status: status, header: http.Header{"Retry-After": {"10"}}}, reply{body: metadata}, reply{body: hit})
				var partial error
				items, err := p.Discover(t.Context(), issues.Discovery{Limit: 100, Partial: func(err error) { partial = err }})
				if err != nil || partial != sources.ErrBudget || len(items) != 1 || !Job(p.client).Limited() {
					t.Fatal(items, partial, err)
				}
				synctest.Sleep(9 * time.Second)
				if _, err := p.Lookup(t.Context(), reference()); err != sources.ErrBudget {
					t.Fatal(err)
				}
				if _, err := p.client.Get(t.Context(), projects); err != sources.ErrBudget {
					t.Fatal(err)
				}
				synctest.Sleep(time.Second)
				if item, err := p.Lookup(t.Context(), reference()); err != nil || item.State != issues.Open {
					t.Fatal(item, err)
				}
			})
		}
	}
}

func TestPacingAndTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := fixture(t, 1, "", reply{body: metadata}, reply{body: "[" + hit + "]"}, reply{body: "{}"})
		if Job(p.client).Interactive {
			t.Fatal("one request cannot complete an interactive check")
		}
		start := time.Now()
		if _, err := p.Discover(t.Context(), issues.Discovery{Limit: 100}); err != nil || time.Since(start) != 2*time.Minute {
			t.Fatal(err, time.Since(start))
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := p.Lookup(ctx, reference()); err != sources.ErrBudget {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		stop()
		if _, err := p.Lookup(ctx, reference()); err != context.Canceled {
			t.Fatal(err)
		}
		p = fixture(t, 60, "", reply{body: metadata}, reply{status: -1})
		if _, err := p.Lookup(t.Context(), reference()); !errors.Is(err, context.DeadlineExceeded) || p.client.Paused() {
			t.Fatal(err)
		}
	})
}

func TestConflictingCoordinates(t *testing.T) {
	other := strings.NewReplacer("9007199254740993", "123", `"iid":2`, `"iid":3`, "work_items/2", "issues/3").Replace(hit)
	for _, malformed := range []string{
		strings.Replace(hit, "opened", "closed", 1), // Missing closed_at.
		`{"created_at":"invalid","id":9007199254740993,"project_id":12,"iid":2}`,
		`{"created_at":"invalid","id":22,"project_id":12,"iid":2}`,
		`{"id":"invalid","project_id":12,"iid":2}`,
		`{"id":9007199254740993,"project_id":12,"state":"closed"}`,
		`{"id":9007199254740993,"project_id":12,"iid":"invalid"}`,
	} {
		for _, pair := range [][2]string{{hit, malformed}, {malformed, hit}} {
			p := fixture(t, 60, "", reply{body: metadata},
				reply{body: "[" + pair[0] + "," + other + "]", header: http.Header{"X-Next-Page": {"2"}}},
				reply{body: "[" + pair[1] + "]"}, reply{body: "{}"})
			var partial error
			batch, err := p.Discover(t.Context(), issues.Discovery{Limit: 100, Partial: func(err error) { partial = err }})
			if err != nil || partial != issues.ErrIncomplete || len(batch) != 1 || batch[0].ExternalID != "123" {
				t.Errorf("conflicting duplicate: got %d hits, partial %v, error %v", len(batch), partial, err)
			}
		}
	}

	for _, conflict := range []string{
		strings.Replace(hit, "false", "true", 1),
		strings.Replace(hit, "false", `false,"moved_to_id":10`, 1),
		strings.Replace(hit, `"opened"`, `"closed","closed_at":"2026-02-01T00:00:00Z"`, 1),
		strings.Replace(hit, "9007199254740993", "22", 1),
		strings.NewReplacer(`"iid":2`, `"iid":4`, "work_items/2", "issues/4").Replace(hit),
	} {
		p := fixture(t, 60, "", reply{body: metadata}, reply{body: "[" + hit + "]", header: http.Header{"X-Next-Page": {"2"}}}, reply{body: "[" + conflict + "]"})
		if batch, err := p.Discover(t.Context(), issues.Discovery{Limit: 100}); err != issues.ErrIncomplete || len(batch) > 0 {
			t.Fatal(batch, err)
		}
	}
}

// A lookup can be between requests when discovery receives a throttle.
func TestConcurrentThrottle(t *testing.T) {
	started, resume := make(chan struct{}), make(chan struct{})
	env := map[string]string{"ISSUE_SOURCES": `[{"platform":"gitlab","seeds":[{"id":"12"}]}]`, "GITLAB_TOKEN": "unused"}
	clients, err := sources.Load(func(key string) string { return env[key] }, transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.URL.Path != "/api/v4/projects" {
			t.Errorf("unexpected request %s", r.URL.Path)
			return nil, issues.ErrIncomplete
		}
		select {
		case <-started:
			return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
		default:
			close(started)
			<-resume
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(metadata))}, nil
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	job := Job(clients["gitlab"])
	done := make(chan error, 1)
	go func() {
		_, err := job.Provider.Lookup(t.Context(), reference())
		done <- err
	}()
	<-started
	_, err = job.Pages[0].Provider.Discover(t.Context(), issues.Discovery{Limit: 100})
	close(resume)
	if lookupErr := <-done; lookupErr != sources.ErrBudget || err != sources.ErrBudget || !job.Limited() {
		t.Fatal(lookupErr, err)
	}
}
