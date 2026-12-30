package github

import (
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitafix/database"
)

func TestShouldRefreshUserActivity(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		scriptActivity(t)
		if ShouldRefreshUserActivity("reader") {
			t.Fatal("refresh without preferences")
		}
		if _, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader');
			INSERT INTO user_preferences(user_id) VALUES('reader')`); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		fresh := now.Add(-ActivityRefreshInterval)
		active := now.Add(-UserInactiveThreshold)
		for _, tc := range []struct {
			name             string
			fetched, visited any
			want             bool
		}{
			{"new", nil, nil, true},
			{"never fetched, inactive", nil, active.Add(-time.Second), false},
			{"no visit, fresh", fresh.Add(time.Second), nil, false},
			{"no visit, stale", fresh.Add(-time.Second), nil, true},
			{"exactly fresh", fresh, now, false},
			{"recently active", fresh.Add(-time.Second), active.Add(time.Second), true},
			{"at activity limit", fresh.Add(-time.Second), active, true},
			{"inactive", fresh.Add(-time.Second), active.Add(-time.Second), false},
		} {
			if _, err := database.DB.Exec(`UPDATE user_preferences SET github_activity_fetched_at=?, last_active_at=?`,
				tc.fetched, tc.visited); err != nil {
				t.Fatal(err)
			}
			if got := ShouldRefreshUserActivity("reader"); got != tc.want {
				t.Errorf("%s: refresh = %t, want %t", tc.name, got, tc.want)
			}
		}
	})
}

func scriptActivity(t *testing.T, replies ...discoveryReply) {
	t.Helper()
	old := githubClient
	t.Cleanup(func() { SetClient(old) })
	SetClient(discoveryClient(t, replies...))
}

func TestFetchUserActivity(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		_, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader'),('other');
			INSERT INTO user_preferences(user_id) VALUES('reader');
            INSERT INTO issues(github_id,repo,title,url,created_at)
            VALUES(7,'org/star','Legacy','https://github.com/org/star/issues/1',CURRENT_TIMESTAMP);
            INSERT INTO user_blocks(user_id,item_type,item_name) VALUES('reader','org','org');
            INSERT INTO user_known_repos(user_id,repo_full_name,relationship)
			VALUES('other','org/star','owned'),('other','org/unrelated','starred')`)
		if err != nil {
			t.Fatal(err)
		}
		cutoff := time.Now().AddDate(-2, 0, 0).Format(time.DateOnly)
		scriptActivity(t,
			discoveryReply{target: "/users/demo/starred?per_page=100", body: `[
				{"id":55,"owner":{"id":9},"full_name":"org/star"}, {"id":55,"owner":{"id":9},"full_name":"org/star"}, {"full_name":"demo/own"},
				{"full_name":"org/secret","private":true}, {"full_name":"org/old","archived":true}]`},
			discoveryReply{target: "/users/demo/repos?per_page=100&sort=updated", body: `[
				{"full_name":"demo/fork","fork":true}, {"id":56,"full_name":"demo/own"},
				{"full_name":"demo/secret","private":true}, {"full_name":"demo/old","archived":true}]`},
			discoveryReply{target: "/search/issues?per_page=100&q=" + url.QueryEscape("author:demo is:public type:pr created:>"+cutoff),
				body: `{"items":[
					{"repository_url":"https://api.github.com/repos/org/contribution"},
					{"repository_url":"https://api.github.com/repos/org/contribution"},
					{"repository_url":"https://api.github.com/repos/demo/own"}]}`},
		)
		if err := FetchUserActivity("reader", "demo"); err != nil {
			t.Fatal(err)
		}
		// Activity can be the first metadata lookup after the upgrade.
		var resolved int
		err = database.DB.QueryRow(`SELECT count(*) FROM issues i JOIN user_blocks b
            ON b.platform=i.platform AND b.host=i.host AND b.target_id=i.namespace_id
            WHERE i.project_id='55' AND i.namespace_id='9' AND b.item_type='org'`).Scan(&resolved)
		if err != nil || resolved != 1 {
			t.Fatalf("activity did not resolve the legacy namespace block: count %d, err %v", resolved, err)
		}
		var fetched time.Time
		err = database.DB.QueryRow("SELECT github_activity_fetched_at FROM user_preferences WHERE user_id='reader'").Scan(&fetched)
		if err != nil || !fetched.Equal(time.Now()) || ShouldRefreshUserActivity("reader") {
			t.Fatalf("fetch timestamp = %v, err %v, expected fresh activity", fetched, err)
		}

		rows, err := database.DB.Query(`SELECT repo_full_name,relationship FROM user_known_repos
			WHERE user_id='reader' ORDER BY repo_full_name,relationship`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var repo, relation string
			if err := rows.Scan(&repo, &relation); err != nil {
				t.Fatal(err)
			}
			got = append(got, repo+" "+relation)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		want := []string{
			"demo/fork forked", "demo/own contributed", "demo/own owned", "demo/own starred",
			"org/contribution contributed", "org/star starred",
		}
		if !slices.Equal(got, want) {
			t.Errorf("relationships = %v, want %v", got, want)
		}

		var native int
		err = database.DB.QueryRow(`SELECT count(*) FROM user_known_repos
			WHERE user_id='reader' AND platform='github' AND host='github.com'
			AND ((repo_full_name='org/star' AND target_id='55') OR (repo_full_name='demo/own' AND target_id='56'))`).Scan(&native)
		if err != nil || native != 4 {
			t.Fatalf("expected all four relationships to follow the two known IDs, got %d, %v", native, err)
		}

		// An owned project is still ineligible when also starred or contributed to.
		repos, err := GetUserKnownReposForIssueFetch("reader")
		slices.Sort(repos)
		if err != nil || !slices.Equal(repos, []string{"demo/fork", "org/contribution", "org/star"}) {
			t.Errorf("issue fetch repos = %v, err %v", repos, err)
		}
	})
}

func TestFetchIssuesFromKnownRepos(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		_, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader');
			INSERT INTO user_known_repos(user_id,repo_full_name,relationship) VALUES
				('reader','demo/own','owned'),('reader','Demo/Own','contributed'),
				('reader','example/project','contributed'),('reader','example/project','starred');
			INSERT INTO user_known_repos(user_id,repo_full_name,relationship,platform,host,target_id) VALUES
				('reader','example/project','owned','gitlab','gitlab.com','101'),
				('reader','elsewhere/only','starred','gitlab','gitlab.com','102');
			INSERT INTO issues(github_id,repo,title,url,created_at) VALUES
				(42,'example/project','Legacy','url',CURRENT_TIMESTAMP),
				(43,'Example/Project','Sibling','url',CURRENT_TIMESTAMP);
			INSERT INTO issues(platform,host,external_id,project_id,namespace_id,namespace,repo,title,url,created_at) VALUES
				('gitlab','gitlab.com','42','101','8','example','example/project','Unrelated','url',CURRENT_TIMESTAMP);
			INSERT INTO user_blocks(user_id,item_type,item_name) VALUES
				('reader','repo','example/project'),('reader','org','example')`)
		if err != nil {
			t.Fatal(err)
		}

		repos, err := GetUserKnownRepos("reader")
		if err != nil || len(repos) != 2 || !slices.Contains(repos, "example/project") {
			t.Fatalf("unexpected GitHub projects %v, %v", repos, err)
		}

		// Only the external GitHub project should be searched, once per label spelling.
		search := func(label string) discoveryReply {
			q := "repo:example/project is:public is:issue is:open label:" + label
			return discoveryReply{target: "/search/issues?per_page=10&q=" + url.QueryEscape(q),
				body: results(hit(42, "project", "Update docs", ""))}
		}
		scriptActivity(t,
			search("good-first-issue"), search(`"good first issue"`),
			discoveryReply{target: "/repos/example/project", body: `{"visibility":"public","id":101,"owner":{"id":8},"language":"Go"}`},
			discoveryReply{target: "/repos/example/project/contributors?anon=true&per_page=1", body: "[]"},
		)
		if err := FetchIssuesFromKnownRepos("reader"); err != nil {
			t.Fatal(err)
		}
		var count int
		err = database.DB.QueryRow(`SELECT COUNT(*) FROM issues WHERE github_id=42 AND repo='example/project'`).Scan(&count)
		if err != nil || count != 1 {
			t.Fatalf("expected a single imported issue, count %d, err %v", count, err)
		}
		// Refreshing just one of two legacy GitHub issues must not split the
		// project or unblock either sibling. Leave the matching GitLab row alone.
		err = database.DB.QueryRow(`SELECT count(*) FROM issues i
			JOIN user_blocks r ON r.platform=i.platform AND r.host=i.host AND r.target_id=i.project_id AND r.item_type='repo'
			JOIN user_blocks g ON g.platform=i.platform AND g.host=i.host AND g.target_id=i.namespace_id AND g.item_type='org'
			WHERE i.project_id='101' AND i.namespace_id='8'`).Scan(&count)
		if err != nil || count != 2 {
			t.Fatalf("expected two blocked siblings with upgraded keys, got %d, %v", count, err)
		}
	})
}

func TestAnonymousPRSearchBackoff(t *testing.T) {
	for _, tc := range []struct {
		name              string
		status            int
		token, retryAfter string
		reset, wait       time.Duration
	}{
		{"primary", 403, "example", "", 90 * time.Second, 90 * time.Second},
		{"stale reset", 403, "example", "", -time.Second, time.Minute},
		{"secondary", 403, "example", "30", 0, 30 * time.Second},
		{"secondary without retry header", 403, "example", "", 0, time.Minute},
		{"throttled", 429, "example", "120", 0, 2 * time.Minute},
		{"anonymous only", 429, "", "", 0, time.Minute},
		{"just below cap", 429, "example", "3599", 0, time.Hour - time.Second},
		{"at cap", 429, "example", "3600", 0, time.Hour},
		{"just above cap", 429, "example", "3601", 0, time.Hour},
		{"bounded", 429, "example", "9223372036854775807", 0, time.Hour},
		{"max uint64", 429, "example", "18446744073709551615", 0, time.Hour},
		{"uint64 overflow", 429, "example", "18446744073709551616", 0, time.Minute},
		{"invalid", 429, "example", "invalid", 0, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			discoveryTest(t, func(t *testing.T) {
				if _, err := database.DB.Exec(`INSERT INTO users(id) VALUES('reader');
					INSERT INTO user_preferences(user_id) VALUES('reader')`); err != nil {
					t.Fatal(err)
				}
				old := githubClient
				defer SetClient(old)
				defer func() { activityPause.until = time.Time{} }()
				authQuota := &RateLimitInfo{Limit: 30, Remaining: 20, Reset: time.Now().Add(time.Minute)}
				if tc.token != "" {
					lastSearchRateLimit.Store(authQuota)
				}
				until := time.Now().Add(tc.wait)
				core, searches := 0, 0
				SetClient(testClient(t, tc.token, func(r *http.Request) (*http.Response, error) {
					status, body := 200, "[]"
					header := http.Header{}
					switch r.URL.Path {
					case "/users/demo/starred", "/users/demo/repos":
						core++
						if (r.Header.Get("Authorization") != "") != (tc.token != "") {
							t.Fatal("unexpected core authorization")
						}
					case "/search/issues":
						searches++
						if r.Header.Get("Authorization") != "" || !strings.Contains(r.URL.Query().Get("q"), "is:public type:pr") {
							t.Fatal("expected anonymous public PR search")
						}
						body = `{"items":[]}`
						if time.Now().Before(until) {
							status = tc.status
							if status == http.StatusForbidden && tc.retryAfter == "" && tc.reset == 0 {
								header.Set("X-RateLimit-Remaining", "8")
								body = `{"message":"You have exceeded a secondary rate limit."}`
							}
							header.Set("X-RateLimit-Limit", "10")
							if tc.retryAfter != "" {
								header.Set("Retry-After", tc.retryAfter)
							}
							if tc.reset != 0 {
								header.Set("X-RateLimit-Remaining", "0")
								header.Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(tc.reset).Unix(), 10))
							}
						}
					default:
						t.Fatalf("unexpected path %s", r.URL.Path)
					}
					return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
				}))

				// Repeat the feed's refresh decision after an anonymous throttle.
				for range 20 {
					if ShouldRefreshUserActivity("reader") {
						if err := FetchUserActivity("reader", "demo"); err != ErrRateLimited {
							t.Fatalf("expected throttling, got %v", err)
						}
					}
				}
				// A refresh already scheduled before the throttle must also stop.
				if err := FetchUserActivity("reader", "demo"); err != ErrRateLimited {
					t.Fatalf("expected paused activity, got %v", err)
				}
				if core != 2 || searches != 1 {
					t.Fatalf("20 feed checks made %d core and %d PR requests", core, searches)
				}
				if tc.token != "" && lastSearchRateLimit.Load() != authQuota {
					t.Fatal("anonymous search overwrote authenticated quota")
				}
				if validationPause.until.After(time.Now()) {
					t.Fatal("anonymous search paused issue validation")
				}
				time.Sleep(tc.wait - time.Second)
				if ShouldRefreshUserActivity("reader") {
					t.Fatal("retried during cooldown")
				}
				time.Sleep(time.Second)
				if !ShouldRefreshUserActivity("reader") {
					t.Fatal("activity still paused after retry deadline")
				}
				if err := FetchUserActivity("reader", "demo"); err != nil || core != 4 || searches != 2 || ShouldRefreshUserActivity("reader") {
					t.Fatalf("retry made %d core and %d PR requests total, err %v", core, searches, err)
				}
			})
		})
	}
}
