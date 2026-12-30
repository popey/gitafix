package github

import (
	"errors"
	"strings"
	"testing"

	"gitafix/database"
	"gitafix/issues"
)

func TestIncompleteGitHubIssueCannotReplaceCachedContent(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		if _, err := database.DB.Exec(`INSERT INTO issues(github_id,project_id,namespace_id,repo,title,description,url,state,created_at)
            VALUES(42,'23','8','example/demo','Useful title','Useful instructions','https://github.com/example/demo/issues/7','closed',CURRENT_TIMESTAMP)`); err != nil {
			t.Fatal(err)
		}
		check := func(state string) {
			t.Helper()
			var same int
			err := database.DB.QueryRow(`SELECT count(*) FROM issues WHERE github_id=42 AND state=? AND last_checked_at IS NULL AND title='Useful title' AND description='Useful instructions'`, state).Scan(&same)
			if err != nil || same != 1 {
				t.Fatalf("partial response changed the cached %s issue: count %d, error %v", state, same, err)
			}
		}
		const open = `"state":"open",`
		good := hit(42, "demo", "Reopened", "")
		for _, bad := range []string{
			strings.Replace(good, open, "", 1),
			strings.Replace(good, open, open+`"closed_at":"2026-01-01T00:00:00Z",`, 1),
			strings.Replace(good, `"body":null,`, "", 1),
		} {
			client := discoveryClient(t, discoveryReply{target: searchTarget("Go", "good first issue", 1), body: results(bad)})
			if _, err := issues.Import(t.Context(), provider{client: client, language: "Go", label: "good first issue"}, 1); err != nil && !errors.Is(err, issues.ErrIncomplete) {
				t.Fatal(err)
			}
			check("closed")
		}
		if _, err := database.DB.Exec("UPDATE issues SET state='open'"); err != nil {
			t.Fatal(err)
		}
		const target = "/repos/example/demo/issues/7"
		client := discoveryClient(t,
			discoveryReply{target: target, body: strings.Replace(good, `"body":null,`, "", 1)},
			discoveryReply{target: target, body: good})
		p := provider{client: client}
		cached := readCachedIssue(t, 42)
		if _, err := issues.Refresh(t.Context(), p, cached); !errors.Is(err, issues.ErrIncomplete) {
			t.Fatalf("missing body accepted: %v", err)
		}
		check("open")
		if _, err := issues.Refresh(t.Context(), p, cached); err != nil {
			t.Fatalf("explicit null rejected: %v", err)
		}
		var cleared bool
		if err := database.DB.QueryRow("SELECT description='' AND last_checked_at IS NOT NULL FROM issues WHERE github_id=42").Scan(&cleared); err != nil || !cleared {
			t.Fatalf("null body: cleared %t, error %v", cleared, err)
		}
	})
}

func TestFailedContributorCountPreservesKnownMetricOnRename(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		if _, err := database.DB.Exec(`INSERT INTO issues(github_id,project_id,namespace_id,repo,title,url,repo_contributors,created_at)
            VALUES(42,'23','8','example/old','Original','https://github.com/example/old/issues/7',25,CURRENT_TIMESTAMP)`); err != nil {
			t.Fatal(err)
		}
		client := discoveryClient(t,
			discoveryReply{target: searchTarget("Go", "good first issue", 1), body: results(hit(42, "new", "Renamed", ""))},
			discoveryReply{target: "/repos/example/new", body: `{"id":23,"owner":{"id":8},"visibility":"public"}`},
			discoveryReply{target: "/repos/example/new/contributors?anon=true&per_page=1", status: 503})
		if _, err := issues.Import(t.Context(), provider{client: client, language: "Go", label: "good first issue"}, 1); err != nil {
			t.Fatal(err)
		}
		var count int
		err := database.DB.QueryRow("SELECT repo_contributors FROM issues WHERE github_id=42 AND repo='example/new'").Scan(&count)
		if err != nil || count != 25 {
			t.Fatalf("expected preserved contributor count, got %d, error %v", count, err)
		}
	})
}

func TestLegacyRenameKeepsLanguageAndContributorsUntilConfirmedTransfer(t *testing.T) {
	discoveryTest(t, func(t *testing.T) {
		_, err := database.DB.Exec(`INSERT INTO issues(github_id,repo,title,url,repo_contributors,language,repo_language,
            repo_stars,repo_forks,repo_description,created_at)
            VALUES(42,'example/old','Original','https://github.com/example/old/issues/7',250,'Python','Go',
            92,6,'Old project',CURRENT_TIMESTAMP)`)
		if err != nil {
			t.Fatal(err)
		}
		client := discoveryClient(t,
			discoveryReply{target: "/repos/example/old/issues/7", body: hit(42, "renamed", "Moved", "")},
			discoveryReply{target: "/repos/example/renamed", body: `{"visibility":"public","id":101,"owner":{"id":8}}`},
			discoveryReply{target: "/repos/example/renamed/issues/7", body: hit(42, "new", "Transferred", "")},
			discoveryReply{target: "/repos/example/new", body: `{"visibility":"public","id":202,"owner":{"id":8}}`})
		for _, tc := range []struct {
			repo, project, language string
			contributors            int
		}{
			{"example/renamed", "101", "Go", 250}, {"example/new", "202", "", -1},
		} {
			if _, err := issues.Refresh(t.Context(), provider{client: client}, readCachedIssue(t, 42)); err != nil {
				t.Fatal(err)
			}
			var count int
			var repoLanguage, language string
			var cleared bool
			err := database.DB.QueryRow(`SELECT COALESCE(repo_contributors,-1),repo_language,language,
                repo_stars IS NULL AND repo_forks IS NULL AND repo_description IS NULL
                FROM issues WHERE github_id=42 AND repo=? AND project_id=?`, tc.repo, tc.project).Scan(&count, &repoLanguage, &language, &cleared)
			if err != nil || count != tc.contributors || repoLanguage != tc.language || language != "Python" || !cleared {
				t.Errorf("%s: contributors %d, repo language %q, language %q, cleared %t, err %v", tc.repo, count, repoLanguage, language, cleared, err)
			}
		}
	})
}
