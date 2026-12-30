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
	"gitafix/issues"
	"gitafix/sources"
	"gitafix/workers"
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

func incompleteResults(hits ...string) string {
	return `{"incomplete_results":true,"items":[` + strings.Join(hits, ",") + `]}`
}

func TestDiscoveryRefresh(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		first := searchTarget("C++", "good first issue", 30)
		second := searchTarget("C++", "help wanted", 20)
		task := hit(42, "mixed", "Update page", webTask)
		client := discoveryClient(t,
			discoveryReply{target: first, body: incompleteResults(task, hit(43, "empty", "No body", ""))},
			discoveryReply{target: "/repos/example/mixed", body: `{"visibility":"public","id":101,"owner":{"id":8},"language":"Python","stargazers_count":20}`},
			discoveryReply{target: "/repos/example/mixed/contributors?anon=true&per_page=1", body: "[{}]"},
			discoveryReply{target: "/repos/example/empty", body: `{"visibility":"public","id":102,"owner":{"id":8},"language":null}`},
			discoveryReply{target: "/repos/example/empty/contributors?anon=true&per_page=1", body: "[]"},
			discoveryReply{target: second, body: results(task)},
			discoveryReply{target: first, body: results()},
			discoveryReply{target: second, body: results(hit(42, "mixed", "Update docs", "Document the loading state."))},
		)
		fetch := func(want error) {
			t.Helper()
			if err := fetchIssuesForLanguages(t.Context(), client, []string{"C++"}); !errors.Is(err, want) {
				t.Fatal(err)
			}
		}
		fetch(issues.ErrIncomplete)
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
		fetch(nil)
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
		if err := fetchIssuesForLanguages(t.Context(), discoveryClient(t, script...), []string{"Go"}); !errors.Is(err, issues.ErrIncomplete) {
			t.Fatalf("metadata failure went unreported: %v", err)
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
		{"missing items", 200, `{"incomplete_results":true}`},
		{"malformed items", 200, `{"items":{}}`},
		{"missing credentials", 401, results(hit(99, "ignored", "Unavailable", ""))},
		{"permission denied", 403, `{"message":"Resource not accessible by personal access token"}`},
		{"transient", 503, results(hit(99, "ignored", "Unavailable", ""))},
	} {
		t.Run(test.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				client := discoveryClient(t,
					discoveryReply{target: searchTarget("C#", "good first issue", 30), status: test.status, body: test.body},
					discoveryReply{target: searchTarget("C#", "help wanted", 20), body: results(hit(42, "demo", "Second label", ""))},
					discoveryReply{target: "/repos/example/demo", body: `{"visibility":"public","id":101,"owner":{"id":8}}`},
					discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", body: "[]"},
					discoveryReply{target: searchTarget("Go", "good first issue", 30), body: results()},
					discoveryReply{target: searchTarget("Go", "help wanted", 20), body: results()},
				)
				start := time.Now()
				if err := fetchIssuesForLanguages(t.Context(), client, []string{"C#", "Go"}); err == nil {
					t.Fatal("missing partial search failure")
				}
				var title string
				if err := database.DB.QueryRow("SELECT title FROM issues WHERE github_id=42").Scan(&title); err != nil || title != "Second label" {
					t.Fatalf("second label returned %q, err %v", title, err)
				}
				// Both languages incur a delay, plus one contributor lookup.
				if elapsed := time.Since(start); elapsed != 4*time.Second+100*time.Millisecond {
					t.Fatalf("elapsed %v, want 4.1s", elapsed)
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
				if !errors.Is(err, sources.ErrBudget) {
					t.Fatalf("expected quota pause, got %v", err)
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

func TestLegacyContributorRefresh(t *testing.T) {
	for _, tc := range []struct {
		name, body   string
		status, want int
	}{
		{"quota exhausted", "", 0, 250},
		{"failed", "", 502, 250},
		{"malformed", "null", 200, 250},
		{"confirmed zero", "[]", 200, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				if _, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,repo_contributors,created_at)
                    VALUES(42,'example/demo','Original','https://github.com/example/demo/issues/7',250,CURRENT_TIMESTAMP)`); err != nil {
					t.Fatal(err)
				}
				replies := []discoveryReply{
					{target: knownSearchTarget("good-first-issue", 1), body: results(hit(42, "demo", "Updated", ""))},
					{target: "/repos/example/demo", body: `{"visibility":"public","id":23,"owner":{"id":8}}`},
				}
				if tc.status == 0 {
					h := http.Header{}
					h.Set("X-RateLimit-Limit", "60")
					h.Set("X-RateLimit-Remaining", "0")
					h.Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
					replies[1].header = h
				} else {
					replies = append(replies, discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", status: tc.status, body: tc.body})
				}
				p := provider{client: discoveryClient(t, replies...), repo: "example/demo"}
				if n, err := issues.Import(t.Context(), p, 1); err != nil || n != 0 {
					t.Fatalf("inserted %d, err %v", n, err)
				}
				var count int
				err := database.DB.QueryRow("SELECT repo_contributors FROM issues WHERE github_id=42 AND project_id='23' AND title='Updated'").Scan(&count)
				if err != nil || count != tc.want {
					t.Fatalf("got %d contributors, want %d, err %v", count, tc.want, err)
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

func TestDiscoveryIncompleteResultsKeepValidPublicHits(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		bad := hit(7, "broken", "Incomplete", "")
		partial := incompleteResults(
			strings.Replace(bad, `"body":null,`, "", 1),
			strings.Replace(bad, `"state":"open",`, "", 1),
			strings.Replace(bad, `"state":"open",`, `"state":"open","closed_at":"2026-01-01T00:00:00Z",`, 1),
			strings.Replace(bad, `"number":7`, `"number":"invalid"`, 1),
			hit(42, "demo", "Public", ""), hit(43, "private", "Private", ""),
		)
		var searches int
		useAuthenticatedGitHub(t, func(r *http.Request) string {
			switch r.URL.Path {
			case "/search/issues":
				searches++
				if strings.Contains(r.URL.Query().Get("q"), `label:"good first issue"`) {
					return partial
				}
				return results()
			case "/repos/example/demo":
				return `{"visibility":"public","id":101,"owner":{"id":8}}`
			case "/repos/example/demo/contributors":
				return "[]"
			case "/repos/example/private":
				return `{"visibility":"private","id":102,"owner":{"id":8}}`
			default:
				t.Fatalf("unexpected metadata lookup %s", r.URL.Path)
				return ""
			}
		})
		if err := FetchIssuesForLanguages([]string{"Go"}); !errors.Is(err, issues.ErrIncomplete) {
			t.Fatalf("expected incomplete search coverage: %v", err)
		}
		var count, public int
		err := database.DB.QueryRow("SELECT count(*),count(*) FILTER (WHERE github_id=42 AND title='Public') FROM issues").Scan(&count, &public)
		if err != nil || searches != 2 || count != 1 || public != 1 {
			t.Fatalf("%d searches, %d stored, %d public hits, err %v", searches, count, public, err)
		}
	})
}

func knownSearchTarget(label string, limit int) string {
	return "/search/issues?per_page=" + strconv.Itoa(limit) + "&q=" + url.QueryEscape("repo:example/demo is:public is:issue is:open label:"+label)
}

func TestKnownRepositorySearchFailure(t *testing.T) {
	for failed, name := range []string{"dashed", "spaced"} {
		t.Run(name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				good := hit(42, "demo", "Kept", "")
				pages := []discoveryReply{
					{target: knownSearchTarget("good-first-issue", 10), body: results(good, good)},
					{target: knownSearchTarget(`"good first issue"`, 10), body: results(good, good)},
				}
				pages[failed].status = http.StatusBadGateway
				pages[failed].body = results(hit(99, "demo", "Bad gateway", ""))
				client := discoveryClient(t, pages[0], pages[1],
					discoveryReply{target: "/repos/example/demo", body: `{"visibility":"public","id":101,"owner":{"id":8}}`},
					discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", body: "[]"})
				p := provider{client: client, repo: "example/demo"}
				if n, err := issues.Import(t.Context(), p, 20); err != nil || n != 1 {
					t.Fatalf("imported %d, err %v", n, err)
				}
				var title string
				if err := database.DB.QueryRow("SELECT title FROM issues WHERE github_id=42 AND last_checked_at IS NULL").Scan(&title); err != nil || title != "Kept" {
					t.Fatalf("remaining search result %q, err %v", title, err)
				}
			})
		})
	}
}

func TestSecondaryLimitStopsBothLabelSearches(t *testing.T) {
	for _, message := range []string{"You have exceeded a secondary rate limit.", "Abuse detection mechanism triggered."} {
		t.Run(message, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				// A secondary limit can apply while the primary quota is healthy.
				header := http.Header{}
				header.Set("X-RateLimit-Remaining", "28")
				requests := 0
				client := testClient(t, "", func(*http.Request) (*http.Response, error) {
					requests++
					body := strings.NewReader(fmt.Sprintf(`{"message":%q}`, message))
					return &http.Response{StatusCode: http.StatusForbidden, Header: header, Body: io.NopCloser(body)}, nil
				})
				if err := fetchIssuesForLanguages(t.Context(), client, []string{"Go", "Rust"}); !errors.Is(err, ErrRateLimited) || requests != 1 {
					t.Errorf("language search: %d requests, error %v", requests, err)
				}
				requests = 0
				if _, err := fetchRepoGoodFirstIssues(t.Context(), client, "example/demo", 20); !errors.Is(err, ErrRateLimited) || requests != 0 {
					t.Fatal("known search ignored shared throttle")
				}
				time.Sleep(time.Minute)
				if _, err := fetchRepoGoodFirstIssues(t.Context(), client, "example/demo", 20); !errors.Is(err, ErrRateLimited) || requests != 1 {
					t.Errorf("known repository search: %d requests, error %v", requests, err)
				}
			})
		})
	}
}

func TestKnownRepositoryFallbackRespectsCancellationAndQuota(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		first := knownSearchTarget("good-first-issue", 10)
		for _, reply := range []discoveryReply{
			{target: first, status: http.StatusTooManyRequests},
			{target: first, status: http.StatusForbidden, header: http.Header{"Retry-After": {"20"}}},
		} {
			if _, err := fetchRepoGoodFirstIssues(t.Context(), discoveryClient(t, reply), "example/demo", 20); !errors.Is(err, ErrRateLimited) {
				t.Fatalf("HTTP %d: got %v", reply.status, err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		client := discoveryClient(t, discoveryReply{target: first, status: http.StatusBadGateway})
		if _, err := fetchRepoGoodFirstIssues(ctx, client, "example/demo", 20); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected cancellation between label searches, got %v", err)
		}
	})
}

func TestKnownRepositoryPartialPagesRespectTotalLimit(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		good := hit(42, "demo", "Kept", "")
		client := discoveryClient(t,
			discoveryReply{target: knownSearchTarget("good-first-issue", 2), body: incompleteResults(good)},
			// The remaining slot is a duplicate. Ignore any excess hits.
			discoveryReply{target: knownSearchTarget(`"good first issue"`, 1), body: results(good, hit(99, "demo", "Overflow", ""))},
			discoveryReply{target: "/repos/example/demo", body: `{"visibility":"public","id":101,"owner":{"id":8}}`},
			discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", body: "[]"})
		if n, err := issues.Import(t.Context(), provider{client: client, repo: "example/demo"}, 2); err != nil || n != 1 {
			t.Fatalf("imported %d, err %v", n, err)
		}
	})
}

func TestContributorThrottleDefersDiscovery(t *testing.T) {
	for _, tc := range []struct {
		status   int
		lastPage bool
	}{{403, false}, {429, true}} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				client := discoveryClient(t,
					discoveryReply{target: searchTarget("Go", "good first issue", 30), body: results(hit(42, "demo", "Kept", ""))},
					discoveryReply{target: "/repos/example/demo", body: `{"visibility":"public","id":23,"owner":{"id":8}}`},
					discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", status: tc.status,
						header: http.Header{"Retry-After": {"120"}}, body: `{"message":"You have exceeded a secondary rate limit."}`},
				)
				job := languageJob(client, []string{"Go"})
				if tc.lastPage {
					job.Pages = job.Pages[:1]
				}
				start := time.Now()
				result := job.Discover(t.Context())
				if result.Added != 1 || !errors.Is(result.Err, sources.ErrBudget) || !client.Paused() {
					t.Fatalf("expected committed hit and quota deferral, got %+v, paused=%t", result, client.Paused())
				}
				var title string
				if err := database.DB.QueryRow("SELECT title FROM issues WHERE github_id=42 AND repo_contributors IS NULL").Scan(&title); err != nil || title != "Kept" {
					t.Fatalf("valid issue missing: %q, %v", title, err)
				}
				time.Sleep(time.Until(start.Add(119 * time.Second)))
				if !client.Paused() {
					t.Fatal("retry delay ended early")
				}
				time.Sleep(time.Second)
				if client.Paused() {
					t.Fatal("cooldown did not recover")
				}
			})
		})
	}
}

func TestDiscoveryCoverageOfIndividualHits(t *testing.T) {
	good := hit(42, "demo", "Public", "")
	for _, tc := range []struct {
		name, body string
		added      int
		want       error
	}{
		{"bad field type", `{"incomplete_results":false,"items":[{"number":"bad"}]}`, 0, issues.ErrIncomplete},
		{"missing field with valid sibling", results(strings.Replace(hit(7, "broken", "Missing body", ""), `"body":null,`, "", 1), good), 1, issues.ErrIncomplete},
		{"normal exclusions", results(good, good, hit(43, "private", "Private", ""), hit(44, "fork", "Fork", "")), 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				replies := []discoveryReply{{target: searchTarget("Go", "good first issue", 30), body: tc.body}}
				if tc.added > 0 {
					replies = append(replies,
						discoveryReply{target: "/repos/example/demo", body: `{"visibility":"public","id":23,"owner":{"id":8}}`},
						discoveryReply{target: "/repos/example/demo/contributors?anon=true&per_page=1", body: "[]"})
				}
				if tc.want == nil {
					replies = append(replies,
						discoveryReply{target: "/repos/example/private", body: `{"visibility":"private"}`},
						discoveryReply{target: "/repos/example/fork", body: `{"visibility":"public","fork":true}`})
				}
				replies = append(replies, discoveryReply{target: searchTarget("Go", "help wanted", 20), body: results()})
				result := languageJob(discoveryClient(t, replies...), []string{"Go"}).Discover(t.Context())
				if result.Added != tc.added || !errors.Is(result.Err, tc.want) {
					t.Fatalf("got %+v, want %d inserts and %v", result, tc.added, tc.want)
				}
			})
		})
	}
}

func TestRunResumesLowBudgetDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name string
		hits int
	}{{"empty pages", 0}, {"metadata exceeds a window", 3}} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				var searches []string
				var sent []time.Time
				clients, err := sources.Load(func(key string) string {
					if key == "ISSUE_SOURCES" {
						return `[{"platform":"github","requests_per_minute":3}]`
					}
					if key == "GITHUB_TOKEN" {
						return "example"
					}
					return ""
				}, transportFunc(func(r *http.Request) (*http.Response, error) {
					sent = append(sent, time.Now())
					var body string
					switch {
					case r.URL.Path == "/search/issues":
						searches = append(searches, r.URL.Query().Get("q"))
						var items []string
						if len(searches) == 1 {
							for i := range tc.hits {
								items = append(items, hit(i+1, "demo"+strconv.Itoa(i), "Issue", ""))
							}
						}
						body = results(items...)
					case strings.HasSuffix(r.URL.Path, "/contributors"):
						body = "[]"
					default:
						body = `{"visibility":"public","id":42,"owner":{"id":8}}`
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
				}))
				if err != nil {
					t.Fatal(err)
				}
				languages := []string{"Go", "Python", "Rust"}
				job := languageJob(clients["github"], languages)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()
				workers.New(job).Run(ctx, time.Hour, 6*time.Hour)
				if len(searches) != 6 {
					t.Fatalf("got %d searches, want all six in one sweep: %v", len(searches), searches)
				}
				for i, s := range searches {
					label := []string{"good first issue", "help wanted"}[i%2]
					if !strings.Contains(s, fmt.Sprintf(`language:%s label:"%s"`, languages[i/2], label)) {
						t.Fatalf("page %d: %s", i, s)
					}
				}
				for i := 3; i < len(sent); i++ {
					if sent[i].Sub(sent[i-3]) < time.Minute {
						t.Fatal("exceeded rolling rate budget")
					}
				}
				var count int
				if err := database.DB.QueryRow("SELECT count(*) FROM issues").Scan(&count); err != nil || count != tc.hits {
					t.Fatalf("imported %d of %d items: %v", count, tc.hits, err)
				}
			})
		})
	}
}

func TestDiscoveryRequiresPublicProjectMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"empty", "{}", 200, issues.ErrIncomplete},
		{"null", "null", 200, issues.ErrIncomplete},
		{"missing visibility", `{"id":42,"owner":{"id":8}}`, 200, issues.ErrIncomplete},
		{"missing owner", `{"id":42,"visibility":"public"}`, 200, issues.ErrIncomplete},
		{"missing id", `{"owner":{"id":8},"visibility":"public"}`, 200, issues.ErrIncomplete},
		{"missing repository", "", 404, nil},
		{"private", `{"visibility":"private"}`, 200, nil},
		{"internal", `{"visibility":"internal"}`, 200, nil},
		{"fork", `{"visibility":"public","fork":true}`, 200, nil},
		{"archive", `{"visibility":"public","archived":true}`, 200, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				client := discoveryClient(t,
					discoveryReply{target: searchTarget("Go", "good first issue", 30), body: results(hit(42, "demo", "Issue", ""))},
					discoveryReply{target: "/repos/example/demo", status: tc.status, body: tc.body},
					discoveryReply{target: searchTarget("Go", "help wanted", 20), body: results()})
				result := languageJob(client, []string{"Go"}).Discover(t.Context())
				if result.Added != 0 || !errors.Is(result.Err, tc.want) {
					t.Fatalf("discovery result %+v, want %v", result, tc.want)
				}
			})
		})
	}
}

func TestDiscoveryResumesUntouchedLabelAfterSearchReset(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		start := time.Now()
		var queries []string
		var sent []time.Duration
		client := testClient(t, "", func(r *http.Request) (*http.Response, error) {
			queries = append(queries, r.URL.Query().Get("q"))
			sent = append(sent, time.Since(start))
			header := http.Header{}
			header.Set("X-RateLimit-Limit", "30")
			header.Set("X-RateLimit-Remaining", "3")
			header.Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10))
			return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(results()))}, nil
		})
		job := languageJob(client, []string{"Go"})
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		workers.New(job).Run(ctx, time.Hour, 6*time.Hour)
		if len(queries) != 2 || !strings.Contains(queries[0], "good first issue") || !strings.Contains(queries[1], "help wanted") || sent[1]-sent[0] < time.Minute {
			t.Fatalf("searches %v at %v, want both labels separated by a quota reset", queries, sent)
		}
	})
}
