package reports

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"gitafix/database"
)

func reportDB(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := database.Initialize(filepath.Join(dir, "test.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func reportFile(t *testing.T, dir string) string {
	t.Helper()
	if err := WriteReportToFile(dir); err != nil {
		t.Fatal(err)
	}
	reports := filepath.Join(dir, "reports")
	if info, err := os.Stat(reports); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("private reports directory: %v (%v)", info, err)
	}
	files, err := os.ReadDir(reports)
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one report: %v (%v)", files, err)
	}
	name := files[0].Name()
	if ok, _ := filepath.Match("day-[0-3][0-9]-stats.md", name); !ok {
		t.Fatalf("unexpected report name %q", name)
	}
	if info, err := files[0].Info(); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private report: %v (%v)", info, err)
	}
	md, err := os.ReadFile(filepath.Join(reports, name))
	if err != nil || !utf8.Valid(md) {
		t.Fatalf("invalid Markdown file (%v)", err)
	}
	return string(md)
}

func TestEmptyReport(t *testing.T) {
	dir := reportDB(t)
	report, err := GenerateReport()
	if err != nil {
		t.Fatal(err)
	}
	if report.TotalUsers != 0 || report.TotalIssues != 0 || report.TotalSwipes != 0 || report.SaveRate != 0 ||
		len(report.MostSavedRepos) != 0 || len(report.FlaggedIssues) != 0 {
		t.Fatalf("unexpected activity: %+v", report)
	}
	md := reportFile(t, dir)
	if !strings.Contains(md, "| Save Rate | 0.0% |") || !strings.Contains(md, "- **Open Issues:** 0") ||
		strings.Contains(md, "## Most") || strings.Contains(md, "## Flagged") {
		t.Fatalf("unexpected empty report:\n%s", md)
	}
}

func TestSourceReport(t *testing.T) {
	dir := reportDB(t)
	// The same paths and native IDs occur on two services. One project has
	// changed names, and a group shares its ID and name with that project.
	_, err := database.DB.Exec(`
		INSERT INTO users(id) VALUES ('reader-a'), ('reader-b');
		INSERT INTO user_preferences(user_id,languages) VALUES
			('reader-a','["JavaScript","日本語","日本語"]'), ('reader-b','["日本語"]');
		INSERT INTO issues(id,platform,host,github_id,external_id,project_id,repo,project_url,
			title,url,language,state,created_at) VALUES
			(1,'github','github.com',1,'1','7','team/demo','https://github.com/team/demo',
				'Repair | [x]' || char(10) || '<tag> & *test*','https://github.com/team/demo/issues/77','Go','open',CURRENT_TIMESTAMP),
			(2,'gitlab','gitlab.com',NULL,'1','7','team/old','https://gitlab.com/team/old',
				'Legacy','https://gitlab.com/team/old/-/issues/2','Go','closed',CURRENT_TIMESTAMP),
			(3,'gitlab','gitlab.com',NULL,'2','7','team/demo','https://gitlab.com/team/sub/demo',
				'Résumé','https://gitlab.com/team/sub/demo/-/issues/3','Go','open',CURRENT_TIMESTAMP),
			(4,'codeberg','codeberg.org',NULL,'1','7','a|b_[x]','','Missing','', 'C|D','unavailable',CURRENT_TIMESTAMP),
			(5,'gitlab','gitlab.com',NULL,'3','8','team/demo','https://github.com/team/demo',
				'Unsafe','javascript:alert(1)',NULL,'open',CURRENT_TIMESTAMP);
		INSERT INTO swipe_history(user_id,issue_id,direction) VALUES
			('reader-a',1,'right'), ('reader-b',1,'left'), ('reader-a',2,'right'),
			('reader-b',3,'right'), ('reader-a',3,'left'), ('reader-a',4,'right'), ('reader-b',5,'left');
		INSERT INTO user_blocks(user_id,platform,host,item_type,target_id,item_name) VALUES
			('reader-a','github','github.com','repo','7','team/demo'),
			('reader-a','gitlab','gitlab.com','repo','7','team/old'),
			('reader-b','gitlab','gitlab.com','repo','7','team/demo'),
			('reader-b','gitlab','gitlab.com','repo','8','team/demo'),
			('reader-a','gitlab','gitlab.com','org','7','team/demo'),
			('reader-a','codeberg','codeberg.org','repo','9','missing/path');
		INSERT INTO user_favorites(user_id,platform,host,item_type,target_id,item_name)
			SELECT user_id,platform,host,item_type,target_id,item_name FROM user_blocks;
		INSERT INTO issue_flags(user_id,issue_id,reasons) VALUES
			('reader-a',3,'["stale"]'), ('reader-b',3,'["wrong_language"]'), ('reader-a',4,'["a|b"]');`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.DB.Exec("UPDATE issues SET title=? WHERE id=4", strings.Repeat("修", 55)); err != nil {
		t.Fatal(err)
	}
	report, err := GenerateReport()
	if err != nil {
		t.Fatal(err)
	}
	if report.TotalUsers != 2 || report.ActiveUsersToday != 2 || report.ActiveUsersWeek != 2 ||
		report.TotalSwipes != 7 || report.SwipesToday != 7 || report.TotalSaves != 4 ||
		report.TotalIssues != 5 || report.OpenIssues != 3 || report.IssuesByLanguage["Go"] != 3 ||
		report.UserLanguagePrefs["日本語"] != 2 || report.UserLanguagePrefs["Java"] != 0 {
		t.Fatalf("unexpected totals: %+v", report)
	}

	github := RepoStats{"github", "github.com", "repo", "7", "team/demo", "https://github.com/team/demo", 1}
	gitlab := RepoStats{"gitlab", "gitlab.com", "repo", "7", "team/demo", "https://gitlab.com/team/sub/demo", 2}
	wantSaved := []RepoStats{gitlab, {"codeberg", "codeberg.org", "repo", "7", "a|b_[x]", "", 1}, github}
	if !reflect.DeepEqual(report.MostSavedRepos, wantSaved) {
		t.Fatalf("saved projects: %+v", report.MostSavedRepos)
	}
	wantTargets := []RepoStats{
		gitlab, {"codeberg", "codeberg.org", "repo", "9", "missing/path", "", 1}, github,
		{"gitlab", "gitlab.com", "org", "7", "team/demo", "", 1},
		{"gitlab", "gitlab.com", "repo", "8", "team/demo", "", 1},
	}
	if !reflect.DeepEqual(report.MostBlockedRepos, wantTargets) || !reflect.DeepEqual(report.MostFavoritedRepos, wantTargets) {
		t.Fatalf("blocks: %+v, favourites: %+v", report.MostBlockedRepos, report.MostFavoritedRepos)
	}

	md := reportFile(t, dir)
	for _, want := range []string{
		"| Save Rate | 57.1% |", "| Go | 3 | 2 | 60.0% |", "| 日本語 | 2 |",
		`| [Repair \| \[x\] &lt;tag&gt; &amp; \*test\*](https://github.com/team/demo/issues/77) | github.com | [team/demo](https://github.com/team/demo) | Go | 1 |`,
		"| gitlab.com | Project | [team/demo](https://gitlab.com/team/sub/demo) | 2 |",
		"| gitlab.com | Group | team/demo | 1 |", "| codeberg.org | Project | missing/path | 1 |",
		"| " + strings.Repeat("修", 47) + `... | codeberg.org | a\|b\_\[x\] | C\|D | 1 |`,
		"| Unsafe | gitlab.com | team/demo |  | 1 |",
		"## Flagged Issues (Admin Only)",
		`| [Résumé](https://gitlab.com/team/sub/demo/-/issues/3) | gitlab.com | [team/demo](https://gitlab.com/team/sub/demo) | 2 | \["stale"\], \["wrong\_language"\] |`,
		"| " + strings.Repeat("修", 37) + `... | codeberg.org | a\|b\_\[x\] | 1 | \["a\|b"\] |`,
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in report:\n%s", want, md)
		}
	}
	for _, bad := range []string{"]()", "javascript:", "reader-a", "reader-b", "https://github.com/missing"} {
		if strings.Contains(md, bad) {
			t.Errorf("unexpected text %q in report", bad)
		}
	}
}

func TestReportQueryFailure(t *testing.T) {
	dir := reportDB(t)
	if _, err := database.DB.Exec("DROP TABLE issue_flags"); err != nil {
		t.Fatal(err)
	}
	if err := WriteReportToFile(dir); err == nil {
		t.Fatal("wrote a partial report despite a failed query")
	}
}

func TestIndependentIssueAndProjectLinks(t *testing.T) {
	dir := reportDB(t)
	// A Launchpad issue can link to a different host from its source. Its
	// free-text project name must never turn into a link of its own.
	_, err := database.DB.Exec(`
		INSERT INTO users(id) VALUES ('reader');
		INSERT INTO issues(id,platform,host,external_id,project_id,repo,project_url,title,url,created_at) VALUES
			(1,'launchpad','launchpad.net','1','p1','https://example.org/label','','Bug',
				'https://bugs.launchpad.net/demo/+bug/1',CURRENT_TIMESTAMP),
			(2,'launchpad','launchpad.net','2','p2','demo','https://launchpad.net/demo',
				'WWW.example.org demo@example.org','',CURRENT_TIMESTAMP);
		INSERT INTO swipe_history(user_id,issue_id,direction) VALUES ('reader',1,'right'), ('reader',2,'left');`)
	if err != nil {
		t.Fatal(err)
	}
	md := reportFile(t, dir)
	if !strings.Contains(md, "| [Bug](https://bugs.launchpad.net/demo/+bug/1) | launchpad.net | https&#58;//example.org/label |") ||
		!strings.Contains(md, "| WWW&#46;example.org demo&#64;example.org | launchpad.net | [demo](https://launchpad.net/demo) |") ||
		strings.Count(md, "](") != 2 {
		t.Fatalf("unexpected issue or project links:\n%s", md)
	}
}

func TestUnavailableIssueDoesNotUndoProjectRename(t *testing.T) {
	dir := reportDB(t)
	// The old path was checked last, but a failed check cannot tell us
	// where the project is now. The old path may even have been reused.
	_, err := database.DB.Exec(`
		INSERT INTO users(id) VALUES ('reader');
		INSERT INTO issues(id,github_id,project_id,repo,project_url,title,url,created_at,state,last_checked_at) VALUES
			(1,11,'21','team/old','https://github.com/team/old','Old ticket',
				'https://github.com/team/old/issues/1','2026-01-01','unavailable','2026-01-04'),
			(2,12,'21','team/current','https://github.com/team/current','New ticket',
				'https://github.com/team/current/issues/2','2026-01-02','open','2026-01-03');
		INSERT INTO swipe_history(user_id,issue_id,direction) VALUES ('reader',1,'right'), ('reader',2,'right');
		INSERT INTO user_favorites(user_id,item_type,target_id,item_name) VALUES ('reader','repo','21','team/current');
		INSERT INTO user_blocks(user_id,item_type,target_id,item_name) VALUES ('reader','repo','21','team/current');
		INSERT INTO issue_flags(user_id,issue_id,reasons) VALUES ('reader',1,'["outdated"]');`)
	if err != nil {
		t.Fatal(err)
	}
	check := func(projectURL string) {
		t.Helper()
		r, err := GenerateReport()
		if err != nil {
			t.Fatal(err)
		}
		for _, list := range [][]RepoStats{r.MostSavedRepos, r.MostFavoritedRepos, r.MostBlockedRepos} {
			if len(list) != 1 || list[0].URL != projectURL || (projectURL != "" && list[0].Name != "team/current") {
				t.Errorf("stale project: %+v", list)
			}
		}
		if len(r.MostSavedIssues) != 2 || len(r.FlaggedIssues) != 1 {
			t.Fatalf("lost history: %+v", r)
		}
		for _, item := range []IssueStats{r.MostSavedIssues[0], r.FlaggedIssues[0].IssueStats} {
			if item.URL != "" || item.RepoURL != projectURL || (projectURL != "" && item.Repo != "team/current") {
				t.Errorf("stale ticket: %+v", item)
			}
		}
		if md := reportFile(t, dir); strings.Contains(md, "https://github.com/team/old") ||
			(projectURL == "" && strings.Contains(md, "https://github.com/")) {
			t.Errorf("linked an unavailable path:\n%s", md)
		}
	}
	check("https://github.com/team/current")
	if _, err := database.DB.Exec("UPDATE issues SET state='unavailable'"); err != nil {
		t.Fatal(err)
	}
	check("")
}
