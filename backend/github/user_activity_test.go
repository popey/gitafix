package github

import (
	"net/url"
	"slices"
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
