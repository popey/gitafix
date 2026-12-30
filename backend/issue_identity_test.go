package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"gitafix/database"
)

func TestIssueSourceJSON(t *testing.T) {
	h := testAPI(t)
	cookie := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	_, err := database.DB.Exec(`
        INSERT INTO issues (id,github_id,title,repo,url,description,repo_stars,created_at)
        VALUES(1,701,'GitHub','sample/site','https://github.com/sample/site/issues/1',
            'A public task with enough text to qualify',10,CURRENT_TIMESTAMP);
        INSERT INTO issues (id,platform,host,external_id,project_id,namespace_id,namespace,project_url,
            lookup_key,repo,title,url,description,repo_stars,created_at) VALUES
        (2,'gitlab','gitlab.com','701','88','11','sample','https://gitlab.com/sample/site',
            '1','sample/site','GitLab','https://gitlab.com/sample/site/-/issues/1',
            'Another public task in a similarly named project',5,CURRENT_TIMESTAMP),
        (3,'sourcehut','todo.sr.ht','["tracker:1",1]','tracker:1','','','',
            '1','~sample/one','Tracker','https://todo.sr.ht/~sample/one/1',
            'A third task without an available metric',NULL,CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}

	// Check the wire types independently of models.Issue. In particular
	// github_id remains numeric on GitHub and is absent on other sources.
	type issue struct {
		ID          int             `json:"id"`
		GitHubID    json.RawMessage `json:"github_id"`
		Platform    string          `json:"platform"`
		Host        string          `json:"host"`
		ExternalID  string          `json:"external_id"`
		ProjectID   string          `json:"project_id"`
		NamespaceID string          `json:"namespace_id"`
		Namespace   string          `json:"namespace"`
		ProjectURL  string          `json:"project_url"`
		LookupKey   string          `json:"lookup_key"`
		Repo        string          `json:"repo"`
		URL         string          `json:"url"`
		Stars       json.RawMessage `json:"repo_stars"`
		Forks       json.RawMessage `json:"repo_forks"`
	}
	want := map[int]issue{
		1: {1, json.RawMessage("701"), "github", "github.com", "701", "path:sample/site", "path:sample", "sample",
			"https://github.com/sample/site", "1", "sample/site", "https://github.com/sample/site/issues/1", json.RawMessage("10"), json.RawMessage("null")},
		2: {2, nil, "gitlab", "gitlab.com", "701", "88", "11", "sample",
			"https://gitlab.com/sample/site", "1", "sample/site", "https://gitlab.com/sample/site/-/issues/1", json.RawMessage("5"), json.RawMessage("null")},
		3: {3, nil, "sourcehut", "todo.sr.ht", `["tracker:1",1]`, "tracker:1", "", "",
			"", "1", "~sample/one", "https://todo.sr.ht/~sample/one/1", json.RawMessage("null"), json.RawMessage("null")},
	}
	check := func(path string, ids ...int) {
		t.Helper()
		var response struct {
			Issues []issue `json:"issues"`
			Saved  []struct {
				Issue issue `json:"issue"`
			} `json:"saved_issues"`
		}
		if err := json.Unmarshal(call(t, h, cookie, "GET", path, "", 200).Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		for _, entry := range response.Saved {
			response.Issues = append(response.Issues, entry.Issue)
		}
		expected := map[int]issue{}
		for _, id := range ids {
			expected[id] = want[id]
		}
		for _, got := range response.Issues {
			if w, ok := expected[got.ID]; !ok || !reflect.DeepEqual(got, w) {
				t.Fatalf("%s: unexpected issue %+v, want %+v", path, got, w)
			}
			delete(expected, got.ID)
		}
		if len(expected) > 0 {
			t.Fatalf("%s: missing issues %v", path, expected)
		}
	}
	call(t, h, cookie, "POST", "preferences", `{"min_repo_stars":1}`, 200)
	check("issues", 1, 2)
	check("library/all", 1, 2, 3)
	for id := 1; id <= 3; id++ {
		call(t, h, cookie, "POST", "saved", fmt.Sprintf(`{"issue_id":%d}`, id), 200)
	}
	for _, path := range []string{"saved", "saved/ranked", "library/saved"} {
		check(path, 1, 2, 3)
	}
}
