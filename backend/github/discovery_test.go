package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gitafix/database"
	"gitafix/sources"
)

// Run the real pacing timers on a virtual clock. Each run owns its SQLite
// connection and restores the process-wide quota observations before returning.
func discoveryTest(t *testing.T, run func(*testing.T)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		core, search := lastCoreRateLimit.Swap(nil), lastSearchRateLimit.Swap(nil)
		defer lastCoreRateLimit.Store(core)
		defer lastSearchRateLimit.Store(search)
		previous := database.DB
		defer func() { database.DB = previous }()
		if err := database.Initialize(":memory:"); err != nil {
			t.Fatal(err)
		}
		defer database.Close()
		database.DB.SetMaxOpenConns(1)
		if err := database.RunMigrations(); err != nil {
			t.Fatal(err)
		}
		run(t)
	})
}

type discoveryReply struct {
	target string
	body   string
	status int
	header http.Header
}

func testClient(t *testing.T, token string, transport transportFunc) *sources.Client {
	t.Helper()
	clients, err := sources.Load(func(name string) string {
		if name == "GITHUB_TOKEN" {
			return token
		}
		return ""
	}, transport)
	if err != nil {
		t.Fatal(err)
	}
	return clients["github"]
}

// An ordered script makes extra requests (including duplicate metadata
// lookups) fail even when the caller treats an upstream error as recoverable.
func discoveryClient(t *testing.T, replies ...discoveryReply) *sources.Client {
	t.Helper()
	t.Cleanup(func() {
		if !t.Failed() && len(replies) > 0 {
			t.Errorf("missing request for %s", replies[0].target)
		}
	})
	return testClient(t, "", func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "" {
			t.Fatal("expected unauthenticated HTTPS GET to api.github.com")
		}
		target := r.URL.Path
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.Query().Encode()
		}
		if len(replies) == 0 {
			t.Fatalf("unexpected request for %s", target)
		}
		reply := replies[0]
		replies = replies[1:]
		if target != reply.target {
			t.Fatalf("requested %s, want %s", target, reply.target)
		}
		if reply.status == 0 {
			reply.status = http.StatusOK
		}
		return &http.Response{StatusCode: reply.status, Header: reply.header, Body: io.NopCloser(strings.NewReader(reply.body))}, nil
	})
}

func searchTarget(language, label string, limit int) string {
	return "/search/issues?" + url.Values{
		"q":        {fmt.Sprintf(`language:%s label:"%s" state:open is:public is:issue`, language, label)},
		"per_page": {strconv.Itoa(limit)},
		"sort":     {"created"},
		"order":    {"desc"},
	}.Encode()
}

func hit(id int, repo, title, body string) string {
	encodedBody := "null"
	if body != "" {
		encodedBody = strconv.Quote(body)
	}
	return fmt.Sprintf(`{"id":%d,"number":7,"state":"open","title":%q,"body":%s,"created_at":"2026-01-01T00:00:00Z",
		"html_url":"https://github.com/example/%s/issues/7","repository_url":"https://api.github.com/repos/example/%s",
		"labels":[{"name":"good first issue"}],"comments":3}`, id, title, encodedBody, repo, repo)
}

func results(hits ...string) string {
	return `{"items":[` + strings.Join(hits, ",") + `]}`
}

func TestDiscoveryRefresh(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		first := searchTarget("C++", "good first issue", 30)
		second := searchTarget("C++", "help wanted", 20)
		task := hit(42, "mixed", "Update page", webTask)
		client := discoveryClient(t,
			discoveryReply{target: first, body: results(task, hit(43, "empty", "No body", ""))},
			discoveryReply{target: "/repos/example/mixed", body: `{"visibility":"public","id":101,"owner":{"id":8},"language":"Python","stargazers_count":20}`},
			discoveryReply{target: "/repos/example/mixed/contributors?anon=true&per_page=1", body: "[{}]"},
			discoveryReply{target: "/repos/example/empty", body: `{"visibility":"public","id":102,"owner":{"id":8},"language":null}`},
			discoveryReply{target: "/repos/example/empty/contributors?anon=true&per_page=1", body: "[]"},
			discoveryReply{target: second, body: results(task)},
			discoveryReply{target: first, body: results()},
			discoveryReply{target: second, body: results(hit(42, "mixed", "Update docs", "Document the loading state."))},
		)
		fetch := func() {
			t.Helper()
			if err := fetchIssuesForLanguages(t.Context(), client, []string{"C++"}); err != nil {
				t.Fatal(err)
			}
		}
		fetch()
		var id int64
		var title, body, taskLang, repoLang, tags string
		var stars, contributors, comments int
		err := database.DB.QueryRow(`SELECT id,title,description,language,repo_language,repo_stars,repo_contributors,tags,comment_count
			FROM issues WHERE github_id=42`).Scan(&id, &title, &body, &taskLang, &repoLang, &stars, &contributors, &tags, &comments)
		if err != nil {
			t.Fatal(err)
		}
		if title != "Update page" || body != webTask || taskLang != "TypeScript" || repoLang != "Python" {
			t.Errorf("initial task: title %q, body %q, language %q, repo language %q", title, body, taskLang, repoLang)
		}
		if stars != 20 || contributors != 1 || tags != `["good first issue"]` || comments != 3 {
			t.Errorf("initial metadata: stars %d, contributors %d, tags %q, comments %d", stars, contributors, tags, comments)
		}
		var description, language string
		err = database.DB.QueryRow("SELECT description,language FROM issues WHERE github_id=43").Scan(&description, &language)
		if err != nil || description != "" || language != "C++" {
			t.Fatalf("missing body and language: got %q, %q, err %v", description, language, err)
		}
		_, err = database.DB.Exec(`INSERT INTO users(id) VALUES('reader');
			INSERT INTO saved_issues(user_id,issue_id) VALUES('reader',?);
			UPDATE issues SET state='closed',closed_at=CURRENT_TIMESTAMP,last_checked_at=NULL WHERE id=?`, id, id)
		if err != nil {
			t.Fatal(err)
		}
		fetch()
		var savedID int64
		var count int
		var state string
		var closed, checked bool
		err = database.DB.QueryRow(`SELECT i.id,i.state,i.closed_at IS NOT NULL,i.last_checked_at IS NOT NULL,
			i.title,i.description,i.language,i.repo_language,(SELECT COUNT(*) FROM issues)
			FROM issues i JOIN saved_issues s ON s.issue_id=i.id
			WHERE s.user_id='reader' AND i.github_id=42`).Scan(&savedID, &state, &closed, &checked, &title, &body, &taskLang, &repoLang, &count)
		if err != nil {
			t.Fatalf("read saved task after refresh: %v", err)
		}
		if savedID != id || count != 2 || state != "open" || closed || !checked {
			t.Errorf("saved ID %d (want %d), rows %d, state %q, closed_at set %t, checked %t", savedID, id, count, state, closed, checked)
		}
		if title != "Update docs" || body != "Document the loading state." || taskLang != "Python" || repoLang != "Python" {
			t.Errorf("refreshed task: title %q, body %q, language %q, repo language %q", title, body, taskLang, repoLang)
		}
	})
}

func TestDiscoveryRepositoryFilters(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		var hits []string
		script := []discoveryReply{{target: searchTarget("Go", "good first issue", 30)}}
		for i, repo := range []struct {
			name, body string
			status     int
		}{
			{"private", `{"visibility":"private"}`, 200},
			{"internal", `{"visibility":"internal"}`, 200},
			{"fork", `{"visibility":"public","fork":true}`, 200},
			{"archive", `{"visibility":"public","archived":true}`, 200},
			{"malformed", `{"visibility":"public","fork":"invalid"}`, 200},
			{"unavailable", `{"visibility":"public"}`, 503},
		} {
			hits = append(hits, hit(i+1, repo.name, "Example", "Description"))
			script = append(script, discoveryReply{target: "/repos/example/" + repo.name, body: repo.body, status: repo.status})
		}
		script[0].body = results(hits...)
		script = append(script, discoveryReply{target: searchTarget("Go", "help wanted", 20), body: results()})
		if err := fetchIssuesForLanguages(t.Context(), discoveryClient(t, script...), []string{"Go"}); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := database.DB.QueryRow("SELECT COUNT(*) FROM issues").Scan(&count); err != nil || count != 0 {
			t.Fatalf("stored %d ineligible issues, err %v", count, err)
		}
	})
}

func TestDiscoverySearchFailure(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"malformed", 200, `{"items":[`},
		{"partial", 200, `{"incomplete_results":true,"items":[` + hit(99, "ignored", "Unavailable", "") + `]}`},
		{"transient", 503, results(hit(99, "ignored", "Unavailable", ""))},
	} {
		t.Run(test.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				client := discoveryClient(t,
					discoveryReply{target: searchTarget("C#", "good first issue", 30), status: test.status, body: test.body},
					discoveryReply{target: searchTarget("Go", "good first issue", 30), body: results()},
					discoveryReply{target: searchTarget("Go", "help wanted", 20), body: results()},
				)
				start := time.Now()
				if err := fetchIssuesForLanguages(t.Context(), client, []string{"C#", "Go"}); err != nil {
					t.Fatal(err)
				}
				// Both the failed C# search and the successful Go search incur a delay.
				if elapsed := time.Since(start); elapsed != 4*time.Second {
					t.Fatalf("elapsed %v, want 4s", elapsed)
				}
			})
		})
	}
}

func TestDiscoveryQuota(t *testing.T) {
	for _, test := range []struct {
		name   string
		core   bool
		status int
	}{
		{"last search request", false, 200},
		{"search denied", false, 403},
		{"last core request", true, 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				exhausted := http.Header{}
				exhausted.Set("X-RateLimit-Limit", "30")
				exhausted.Set("X-RateLimit-Remaining", "0")
				exhausted.Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
				script := []discoveryReply{{target: searchTarget("Go", "good first issue", 30), body: results(), status: test.status}}
				if test.core {
					// The first lookup exhausts core quota. Neither contributors
					// nor the second repository should be requested.
					script[0].body = results(hit(1, "demo", "Example", ""), hit(2, "other", "Another task", ""))
					script = append(script, discoveryReply{target: "/repos/example/demo", body: `{"visibility":"public","id":103,"owner":{"id":8}}`})
				}
				script[len(script)-1].header = exhausted
				err := fetchIssuesForLanguages(t.Context(), discoveryClient(t, script...), []string{"Go"})
				if !errors.Is(err, ErrRateLimited) {
					t.Fatalf("expected quota pause, got %v", err)
				}
				if paused := strings.Contains(err.Error(), "preserve GitHub API quota"); paused != (test.status == 200) {
					t.Fatalf("unexpected reason for stopping after HTTP %d: %v", test.status, err)
				}
				core, search := lowBudget(lastCoreRateLimit.Load()), lowBudget(lastSearchRateLimit.Load())
				if core != test.core || search == core {
					t.Fatalf("exhausted quotas: core %t, search %t", core, search)
				}
				if test.core {
					var contributors *int
					err := database.DB.QueryRow("SELECT repo_contributors FROM issues WHERE github_id=1").Scan(&contributors)
					if err != nil || contributors != nil {
						t.Fatalf("skipped contributor lookup should leave a null count, got %v, err %v", contributors, err)
					}
				}
			})
		})
	}
}

func TestDiscoveryCanceledBeforeSearch(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := fetchIssuesForLanguages(ctx, discoveryClient(t), []string{"Go"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation before the first request, got %v", err)
		}
	})
}

func TestDiscoveryCancellation(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		client := discoveryClient(t,
			discoveryReply{target: searchTarget("Go", "good first issue", 30), body: results()},
			discoveryReply{target: searchTarget("Go", "help wanted", 20), body: results()},
		)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		err := fetchIssuesForLanguages(ctx, client, []string{"Go", "Rust"})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second {
			t.Fatalf("expected cancellation during language delay, got %v after %v", err, time.Since(start))
		}
	})
}

func TestDiscoveryCancelDuringRequest(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		client := testClient(t, "", func(r *http.Request) (*http.Response, error) {
			if ctx.Err() != nil || r.URL.Path != "/search/issues" {
				t.Fatalf("unexpected request for %s", r.URL.Path)
			}
			cancel()
			if !errors.Is(r.Context().Err(), context.Canceled) {
				t.Fatal("cancellation did not reach the search request")
			}
			return nil, r.Context().Err()
		})
		if err := fetchIssuesForLanguages(ctx, client, []string{"Go", "Rust"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	})
}
