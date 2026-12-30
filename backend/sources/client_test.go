package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func clientsFor(t *testing.T, env map[string]string, transport roundTrip) map[string]*Client {
	t.Helper()
	clients, err := Load(func(name string) string { return env[name] }, transport)
	if err != nil {
		t.Fatal(err)
	}
	return clients
}

func reply(status int, location string) *http.Response {
	h := http.Header{}
	if location != "" {
		h.Set("Location", location)
	}
	return &http.Response{StatusCode: status, Header: h, Body: http.NoBody}
}

func TestDefaultsAndDisabledSources(t *testing.T) {
	calls := 0
	clients := clientsFor(t, map[string]string{"GITLAB_TOKEN": "unused"}, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "" {
			t.Fatal("default requests should be anonymous GitHub reads")
		}
		return reply(200, ""), nil
	})
	if len(clients) != 1 || clients["github"] == nil || clients["github"].Authenticated() {
		t.Fatal("expected only anonymous GitHub")
	}
	resp, err := clients["github"].Get(t.Context(), "https://api.github.com/search/issues")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, err := clients["gitlab"].Get(t.Context(), "https://gitlab.com/api/v4/projects/1"); err != ErrDisabled {
		t.Fatalf("disabled GitLab request: %v", err)
	}
	if _, err := clients["sourcehut"].Query(t.Context(), nil); err != ErrDisabled || calls != 1 {
		t.Fatalf("disabled query: %v, total transport calls %d", err, calls)
	}
	clients = clientsFor(t, map[string]string{"ISSUE_SOURCES": "[]", "GITHUB_TOKEN": "unused"}, nil)
	if len(clients) != 0 {
		t.Fatal("an empty list should disable every source")
	}
}

func TestInvalidSourceSettings(t *testing.T) {
	for _, raw := range []string{
		"null", "{}", "[", "[] []", "[{}]",
		`[{"platform":"unknown"}]`, `[{"platform":"github"},{"platform":"github"}]`,
		`[{"platform":"github","token":"private-value"}]`,
		`[{"platform":"github","api_origin":"https://example.org"}]`,
		`[{"platform":"github","requests_per_minute":0}]`,
		`[{"platform":"github","requests_per_minute":1}]`,
		`[{"platform":"github","requests_per_minute":2}]`,
		`[{"platform":"github","requests_per_minute":1201}]`,
		`[{"platform":"github","timeout_seconds":-1}]`,
		`[{"platform":"github","timeout_seconds":61}]`,
		`[{"platform":"github","seeds":[{"id":"ignored"}]}]`,
		`[{"platform":"gitlab"}]`, `[{"platform":"gitlab","seeds":[{"id":"group/project"}]}]`,
		`[{"platform":"gitlab","seeds":[{"id":"1","language_hint":"\nGo"}]}]`,
		`[{"platform":"gitlab","seeds":[{"id":"1"}],"label_aliases":{"starter":"unknown"}}]`,
		`[{"platform":"codeberg","seeds":[{"id":"example/demo"},{"id":"Example/Demo"}]}]`,
		`[{"platform":"codeberg","seeds":[{"id":"../demo"}]}]`,
		`[{"platform":"launchpad","seeds":[{"id":"https://example.org"}]}]`,
		`[{"platform":"sourcehut","seeds":[{"id":"demo"}]}]`, // Missing credential.
	} {
		clients, err := Load(func(name string) string {
			if name == "ISSUE_SOURCES" {
				return raw
			}
			return ""
		}, nil)
		if err == nil || strings.Contains(err.Error(), "private-value") || clients != nil {
			t.Fatalf("invalid settings %q accepted or exposed: %v", raw, err)
		}
	}
	for _, token := range []string{"private-value\n", "private-value"} {
		env := map[string]string{
			"ISSUE_SOURCES": `[{"platform":"github"},{"platform":"gitlab","seeds":[{"id":"1"}]}]`,
			"GITHUB_TOKEN":  "private-value", "GITLAB_TOKEN": token,
		}
		if _, err := Load(func(name string) string { return env[name] }, nil); err == nil || strings.Contains(err.Error(), "private-value") {
			t.Fatal("malformed or shared credential accepted or exposed")
		}
	}
}

func TestIsolatedClientsAndOrigins(t *testing.T) {
	env := map[string]string{
		"ISSUE_SOURCES": `[
			{"platform":"github"},
			{"platform":"gitlab","seeds":[{"id":"123","language_hint":"Go"}],"label_aliases":{"easy":"beginner"}},
			{"platform":"codeberg","seeds":[{"id":"example/tools"}]},
			{"platform":"launchpad","seeds":[{"id":"ubuntu/+source/example"},{"id":"project"}]},
			{"platform":"sourcehut","seeds":[{"id":"demo-rid"}]}]`,
		"GITHUB_TOKEN": "hub", "GITLAB_TOKEN": "lab", "CODEBERG_TOKEN": "berg", "SOURCEHUT_TOKEN": "hut",
	}
	calls := 0
	var expectedURL, expectedAuth string
	clients := clientsFor(t, env, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != expectedURL || r.Header.Get("Authorization") != expectedAuth {
			t.Fatal("credential or endpoint mismatch")
		}
		if r.URL.Host == "todo.sr.ht" && (r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json") {
			t.Fatal("expected GraphQL POST")
		}
		resp := reply(200, "")
		resp.Request = r
		return resp, nil
	})
	for _, tc := range []struct{ platform, api, web, auth string }{
		{"github", "https://api.github.com/repos/example/demo/issues/1", "https://github.com/example/demo/issues/1", "Bearer hub"},
		{"gitlab", "https://gitlab.com/api/v4/projects/123/issues?page=2", "https://gitlab.com/group/sub/project/-/issues/1", "Bearer lab"},
		{"codeberg", "https://codeberg.org/api/v1/repos/example/tools/issues?limit=5&page=3", "https://codeberg.org/example/tools/issues/1", "token berg"},
		{"launchpad", "https://api.launchpad.net/devel/ubuntu/+source/example?ws.op=searchTasks", "https://bugs.launchpad.net/ubuntu/+source/example/+bug/1", ""},
		{"sourcehut", "https://todo.sr.ht/query", "https://todo.sr.ht/~example/project/1", "Bearer hut"},
	} {
		if !ValidAPIURL(tc.platform, tc.api) || !ValidWebURL(tc.platform, tc.web) ||
			ValidWebURL(tc.platform, tc.api) || ValidAPIURL(tc.platform, tc.web) {
			t.Fatalf("incorrect URL policy for %s", tc.platform)
		}
		expectedURL, expectedAuth = tc.api, tc.auth
		c := clients[tc.platform]
		var resp *http.Response
		var err error
		if tc.platform == "sourcehut" {
			resp, err = c.Query(t.Context(), []byte(`{"query":"query { version { major } }"}`))
		} else {
			resp, err = c.Get(t.Context(), tc.api)
		}
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.Request.Header.Get("Authorization") != "" {
			t.Fatal("token returned in response request metadata")
		}
		for other, wrongClient := range clients {
			if other == tc.platform {
				continue
			}
			if _, err := wrongClient.Get(t.Context(), tc.api); err != ErrDestination || ValidWebURL(other, tc.web) {
				t.Fatalf("%s accepted a URL for %s", other, tc.platform)
			}
		}
	}
	if calls != 5 {
		t.Fatalf("got %d requests", calls)
	}
	lab := clients["gitlab"]
	lab.Seeds()[0].ID = "456"
	lab.LabelAliases()["easy"] = "help wanted"
	if lab.Seeds()[0] != (Seed{ID: "123", LanguageHint: "Go"}) || lab.LabelAliases()["easy"] != "beginner" {
		t.Fatal("mutable or incorrect private settings")
	}
	if data, err := json.Marshal(lab); err != nil || string(data) != "{}" {
		t.Fatal("source settings escaped to JSON")
	}
}

func TestRejectUnexpectedDestinations(t *testing.T) {
	client := clientsFor(t, map[string]string{"ISSUE_SOURCES": `[{"platform":"gitlab","seeds":[{"id":"1"}]}]`, "GITLAB_TOKEN": "private-value"}, func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected destination reached transport")
		return nil, nil
	})["gitlab"]
	for _, raw := range []string{
		"http://gitlab.com/api/v4/projects", "//gitlab.com/api/v4/projects", "https://gitlab.com.example.org/api/v4/projects",
		"https://private-value@gitlab.com/api/v4/projects", "https://gitlab.com:8443/api/v4/projects",
		"https://gitlab.com/api/v4/../other", "https://gitlab.com/api%2fv4/projects", "https://gitlab.com/api/v4/%2E%2E/other",
		"https://gitlab.com/api/v4/%5C%5Cexample.org", "https://gitlab.com/api/v4/projects#fragment",
		"https://gitlab.com/api/v4/projects?access_token=private-value", "https://gitlab.com/api/v4/projects?sudo=demo",
	} {
		if _, err := client.Get(t.Context(), raw); err == nil || strings.Contains(err.Error(), "private-value") || ValidAPIURL("gitlab", raw) || ValidWebURL("gitlab", raw) {
			t.Fatalf("invalid destination accepted or included in error: %q", raw)
		}
	}
}

func TestRedirectsAndErrorRedaction(t *testing.T) {
	for _, target := range []string{
		"/repos/example/moved/issues/1", "https://gitlab.com/api/v4/projects/1",
		"https://sub.api.github.com/example", "https://api.github.com:444/example",
		"http://api.github.com/example", "https://api.github.com/a?token=private-value", "https://private-value@api.github.com/a",
		"https://private-value%xx", "transport error", "loop",
	} {
		calls := 0
		client := clientsFor(t, map[string]string{"GITHUB_TOKEN": "private-value"}, func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Host != "api.github.com" || r.URL.Scheme != "https" || r.Header.Get("Authorization") != "Bearer private-value" {
				t.Fatal("unexpected redirect request")
			}
			if target == "transport error" {
				return nil, fmt.Errorf("private-value: %w", io.ErrUnexpectedEOF)
			}
			if target == "loop" {
				return reply(302, "/loop"), nil
			}
			if calls == 1 {
				return reply(301, target), nil
			}
			return reply(200, ""), nil
		})["github"]
		resp, err := client.Get(t.Context(), "https://api.github.com/repos/example/demo/issues/1")
		if strings.HasPrefix(target, "/repos/") {
			if err != nil || calls != 2 || resp.Request.URL.Path != target {
				t.Fatalf("valid redirect: %v (%d calls)", err, calls)
			}
			resp.Body.Close()
			continue
		}
		want := 1
		if target == "loop" {
			want = 6
		}
		if calls != want || err == nil || strings.Contains(err.Error(), "private-value") {
			t.Fatalf("unsafe or unbounded redirect, calls %d", calls)
		}
	}
}

func TestBudgetTimeoutAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const api = "https://api.github.com/repos/example/demo"
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		clients := clientsFor(t, map[string]string{"GITHUB_TOKEN": "example", "ISSUE_SOURCES": `[
			{"platform":"github","requests_per_minute":3,"timeout_seconds":3},
			{"platform":"gitlab","seeds":[{"id":"1"}],"requests_per_minute":1}]`},
			func(r *http.Request) (*http.Response, error) {
				calls++
				switch calls {
				case 1:
					return reply(301, "/moved"), nil
				case 2:
					return reply(301, "/moved-again"), nil
				case 5, 6:
					if calls == 6 {
						cancel()
					}
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return reply(200, ""), nil
			})
		c := clients["github"]
		resp, err := c.Get(ctx, api)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if _, err := c.GetAnonymous(ctx, api); err != ErrBudget || calls != 3 {
			t.Fatalf("redirect wasn't budgeted: %v", err)
		}
		resp, err = clients["gitlab"].Get(ctx, "https://gitlab.com/api/v4/projects/1")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		synctest.Sleep(time.Minute)
		start := time.Now()
		if _, err := c.Get(ctx, api); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 3*time.Second {
			t.Fatalf("timeout: %v after %v", err, time.Since(start))
		}
		if _, err := c.Get(ctx, api); !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight cancellation: %v", err)
		}
		if _, err := c.Get(ctx, api); !errors.Is(err, context.Canceled) || calls != 6 {
			t.Fatalf("prior cancellation: %v, calls %d", err, calls)
		}
	})
}

func TestCooldownIsLocalAndBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const api = "https://api.github.com/repos/example/demo"
		requests := 0
		clients := clientsFor(t, map[string]string{"ISSUE_SOURCES": `[{"platform":"github"},{"platform":"gitlab","seeds":[{"id":"1"}]}]`}, func(r *http.Request) (*http.Response, error) {
			requests++
			if requests == 1 {
				resp := reply(429, "")
				resp.Header.Set("Retry-After", time.Now().Add(5*time.Second).UTC().Format(http.TimeFormat))
				return resp, nil
			}
			return reply(200, ""), nil
		})
		c := clients["github"]
		for range 2 {
			if _, err := c.Get(t.Context(), api); err != ErrBudget {
				t.Fatalf("expected throttle, got %v", err)
			}
		}
		resp, err := clients["gitlab"].Get(t.Context(), "https://gitlab.com/api/v4/projects/1")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if requests != 2 {
			t.Fatalf("throttled call reached transport: %d", requests)
		}
		time.Sleep(5 * time.Second)
		if c.Paused() {
			t.Fatal("HTTP date ignored")
		}
		c.Pause(http.Header{"Retry-After": {"3599"}})
		time.Sleep(time.Hour - 2*time.Second)
		if !c.Paused() {
			t.Fatal("numeric retry expired early")
		}
		time.Sleep(time.Second)
		if c.Paused() {
			t.Fatal("numeric retry exceeded requested duration")
		}
		c.Pause(http.Header{"Retry-After": {"18446744073709551615"}})
		c.Pause(http.Header{"Retry-After": {"1"}})
		time.Sleep(time.Hour - time.Second)
		if !c.Paused() {
			t.Fatal("retry overflow or overlapping shorter pause")
		}
		time.Sleep(time.Second)
		if c.Paused() {
			t.Fatal("cooldown exceeded cap")
		}
	})
}
