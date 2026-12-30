package main

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"gitafix/config"
	"gitafix/database"
	"gitafix/handlers"
	"gitafix/issues"
	"gitafix/models"
	"gitafix/sources"
)

// Exercise import, revalidation and the authenticated views without a network.
type metadataFixture []issues.Issue

func (metadataFixture) Source() issues.Source {
	return issues.Source{Platform: "gitlab", Host: "gitlab.com"}
}
func (p metadataFixture) Discover(context.Context, issues.Discovery) ([]issues.Issue, error) {
	return p, nil
}
func (p metadataFixture) Lookup(_ context.Context, ref issues.Reference) (issues.Issue, error) {
	for _, item := range p {
		if item.ExternalID == ref.ExternalID {
			return item, nil
		}
	}
	return issues.Issue{}, issues.ErrIncomplete
}

func TestDiscoveryMetadata(t *testing.T) {
	if err := config.Load("../config.json"); err != nil {
		t.Fatal(err)
	}
	h := testAPI(t)
	user := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	clients, err := sources.Load(func(key string) string {
		if key == "ISSUE_SOURCES" {
			return `[{"platform":"gitlab","seeds":[{"id":"1","language_hint":"GoLang"}],"label_aliases":{"new-here":"good first issue"}}]`
		}
		return ""
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := clients["gitlab"]
	var p metadataFixture
	for _, id := range []string{"hint", "zero", "task", "unknown"} {
		p = append(p, issues.Issue{
			Reference: issues.Reference{Source: p.Source(), ExternalID: id, LookupKey: "1", URL: "https://gitlab.com/test/" + id + "/-/issues/1",
				Project: issues.Project{ID: id, Name: "test/" + id}},
			State: issues.Open, CreatedAt: time.Now().UTC(), Title: id, Body: "Update the documentation page.", LabelAliases: client.LabelAliases(),
		})
	}
	p[0].Tags = []string{"New_Here", "help wanted"}
	p[0].LanguageHint = client.Seeds()[0].LanguageHint
	p[0].Forks = new(0)
	p[1].Stars, p[1].Tags, p[1].ProjectLanguage, p[1].LanguageHint = new(0), []string{"difficulty: beginner"}, new("  CPP "), "Go"
	p[2].Stars, p[2].Tags, p[2].ProjectLanguage, p[2].LanguageHint = new(10), []string{"Help-Wanted"}, new("Python"), "Go"
	p[2].Body = "Please change the page in `src/app.ts` so that it matches the new design.\n```ts\nrun();\n```"
	p[3].ProjectLanguage, p[3].LanguageHint = new("  "), "unrecognized-private-setting"
	if n, err := issues.Import(t.Context(), p, len(p)); n != 4 || err != nil {
		t.Fatalf("imported %d: %v", n, err)
	}
	if _, err := database.DB.Exec(`INSERT INTO issues(github_id,title,description,repo,repo_stars,url,created_at) VALUES
 (1,'github-missing','A task with missing stars','sample/a',NULL,'https://github.com/sample/a/issues/1',CURRENT_TIMESTAMP),
 (2,'github-zero','A task with no stars yet','sample/b',0,'https://github.com/sample/b/issues/1',CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	read := func(path string) []models.Issue {
		t.Helper()
		return decodeResponse[models.IssuesResponse](t, call(t, h, user, "GET", path, "", 200)).Issues
	}
	check := func(prefs string, filtered, available []string) {
		t.Helper()
		call(t, h, user, "POST", "preferences", prefs, 200)
		for _, path := range []string{"issues", "library/filtered", "library/available"} {
			want := available
			if path == "library/filtered" {
				want = filtered
			}
			var got []string
			for _, card := range read(path) {
				got = append(got, card.Title)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("%s %s: got %v, want %v", path, prefs, got, want)
			}
		}
		counts := decodeResponse[handlers.StatsResponse](t, call(t, h, user, "GET", "stats", "", 200)).Remaining
		if counts.Total != 6 || counts.Filtered != len(filtered) || counts.Available != len(available) {
			t.Fatalf("%s: %+v", prefs, counts)
		}
	}
	all := []string{"hint", "task", "unknown", "zero"}
	check("{}", all, all)
	cards := read("issues")
	for i, lang := range []string{"Go", "CPP", "TypeScript", ""} {
		card := cards[i]
		if card.Title != p[i].Title || card.Language != lang || !slices.Equal(card.Tags, p[i].Tags) {
			t.Fatalf("rank %d: %+v", i, card)
		}
	}
	if cards[0].RepoStars != nil || cards[0].RepoForks == nil || *cards[0].RepoForks != 0 || cards[1].RepoStars == nil || *cards[1].RepoStars != 0 {
		t.Fatal("lost distinction between zero and missing metrics")
	}
	for prefs, want := range map[string][]string{
		`{"min_repo_stars":1}`: {"task"}, `{"min_repo_stars":10}`: {"task"}, `{"min_repo_stars":100}`: nil,
		`{"languages":["gO"]}`: {"hint"}, `{"languages":["C++"]}`: {"zero"}, `{"languages":["ts"]}`: {"task"}, `{"languages":["Python"]}`: nil,
	} {
		check(prefs, want, want)
	}
	call(t, h, user, "POST", "saved", fmt.Sprintf(`{"issue_id":%d}`, cards[0].ID), 200)
	check("{}", all, []string{"task", "unknown", "zero"})

	// Refreshes can omit project data, clear labels, change stars or remove task evidence.
	p[0].Tags, p[0].LanguageHint, p[0].Forks = nil, "", nil
	p[2].Stars = new(0)
	for i, want := range map[int]bool{0: false, 2: true} {
		if changed, err := issues.RefreshCard(t.Context(), p, &cards[i]); err != nil || changed != want {
			t.Fatalf("refresh %d: changed %t, err %v", i, changed, err)
		}
	}
	check(`{"min_repo_stars":1}`, nil, nil)
	p[2].Tags, p[2].ProjectLanguage, p[2].Body = []string{}, nil, "Please update the documentation page."
	if changed, err := issues.RefreshCard(t.Context(), p, &cards[2]); err != nil || !changed {
		t.Fatalf("edit changed %t, err %v", changed, err)
	}
	check(`{"languages":["Python"]}`, []string{"task"}, []string{"task"})
	// Written language is detected from the text regardless of the seed.
	p[3].LanguageHint = "golang"
	p[3].Body = "Veuillez modifier la documentation de cette page pour expliquer comment les utilisateurs peuvent mettre à jour leur profil et enregistrer leurs préférences."
	if changed, err := issues.RefreshCard(t.Context(), p, &cards[3]); err != nil || !changed {
		t.Fatalf("hint changed %t, err %v", changed, err)
	}
	check(`{"languages":["golang"],"human_languages":["en"]}`, []string{"hint"}, nil)
	check(`{"languages":["Go"],"human_languages":["fr"]}`, []string{"hint", "unknown"}, []string{"unknown"})
	for title, want := range map[string]int{"hint": 3, "task": 0} {
		var score int
		if err := database.DB.QueryRow("SELECT beginner_score FROM issues WHERE title=?", title).Scan(&score); err != nil || score != want {
			t.Fatalf("%s: score %d, err %v", title, score, err)
		}
	}
}

// Omitting optional metadata during a lookup must not prevent a subsequent
// discovery from clearing retired hints or explicitly empty project fields.
func TestReimportMetadata(t *testing.T) {
	if err := config.Load("../config.json"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                        string
		oldProject, project         *string
		hint, wantProject, wantHint string
	}{
		{"removed hint", nil, nil, "", "", ""},
		{"unrecognized hint", nil, nil, "invalid-setting", "", ""},
		{"project language cleared", new("Python"), new("  "), "Go", "", "Go"},
		{"project language omitted", new("Python"), nil, "Go", "Python", "Go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, card := importMetadataCard(t, tc.oldProject)
			p[0].LanguageHint, p[0].ProjectLanguage = "", nil
			if changed, err := issues.RefreshCard(t.Context(), p, &card); err != nil || changed {
				t.Fatalf("partial lookup changed=%t, err=%v", changed, err)
			}
			p[0].ProjectLanguage, p[0].LanguageHint = tc.project, tc.hint
			if n, err := issues.Import(t.Context(), p, 1); n != 0 || err != nil {
				t.Fatalf("reimported %d: %v", n, err)
			}
			var project, hint, language string
			if err := database.DB.QueryRow("SELECT repo_language,language_hint,language FROM issues WHERE id=?", card.ID).Scan(&project, &hint, &language); err != nil {
				t.Fatal(err)
			}
			wantLanguage := tc.wantProject
			if wantLanguage == "" {
				wantLanguage = tc.wantHint
			}
			if project != tc.wantProject || hint != tc.wantHint || language != wantLanguage {
				t.Fatalf("project=%q hint=%q language=%q, want %q %q %q", project, hint, language, tc.wantProject, tc.wantHint, wantLanguage)
			}
		})
	}
}

func TestRefreshCardAliasOnly(t *testing.T) {
	p, card := importMetadataCard(t, nil)
	p[0].LabelAliases = map[string]string{"test label": "good first issue"}
	for _, want := range []bool{true, false} {
		if changed, err := issues.RefreshCard(t.Context(), p, &card); err != nil || changed != want {
			t.Fatalf("alias-only change: changed=%t want=%t, err=%v", changed, want, err)
		}
	}
	p[0].LabelAliases = nil
	if changed, err := issues.RefreshCard(t.Context(), p, &card); err != nil || !changed {
		t.Fatalf("alias removed: changed=%t, err=%v", changed, err)
	}
}

func importMetadataCard(t *testing.T, language *string) (metadataFixture, models.Issue) {
	t.Helper()
	h := testAPI(t)
	user := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	p := make(metadataFixture, 1)
	p[0] = issues.Issue{
		Reference: issues.Reference{Source: p.Source(), ExternalID: "1", LookupKey: "1", URL: "https://gitlab.com/example/project/-/issues/1", Project: issues.Project{ID: "2", Name: "example/project"}},
		State:     issues.Open, CreatedAt: time.Now().UTC(), Title: "Example", Body: "Update the documentation page.", Tags: []string{"test label"},
		ProjectLanguage: language, LanguageHint: "golang",
	}
	if n, err := issues.Import(t.Context(), p, 1); n != 1 || err != nil {
		t.Fatalf("imported %d: %v", n, err)
	}
	cards := decodeResponse[models.IssuesResponse](t, call(t, h, user, "GET", "issues", "", 200)).Issues
	if len(cards) != 1 {
		t.Fatalf("got %d cards", len(cards))
	}
	return p, cards[0]
}
