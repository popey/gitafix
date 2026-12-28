package github

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitafix/database"
	"gitafix/models"
)

const webTask = "Change `frontend/pages/account.tsx` to match `frontend/pages/home.tsx`.\n\n```tsx\nconst busy = loading\n```"

func TestStoreIssueLanguage(t *testing.T) {
	if err := database.Initialize(filepath.Join(t.TempDir(), "issues.db")); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"visibility":"public","id":101,"owner":{"id":8},"language":"Python","stargazers_count":20}`
		switch r.URL.Path {
		case "/repos/example/mixed":
		case "/repos/example/mixed/contributors":
			body = "[]"
		default:
			return nil, fmt.Errorf("unexpected path %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	issue := SearchIssue{
		ID: 1, Title: "Simplify loading state", CreatedAt: time.Now(),
		HTMLURL:       "https://github.com/example/mixed/issues/1",
		RepositoryURL: "https://api.github.com/repos/example/mixed",
	}
	for _, test := range []struct{ body, want string }{
		{webTask, "TypeScript"},
		{"Please improve the docs", "Python"},
		{webTask, "TypeScript"},
	} {
		issue.Body = test.body
		storeSearchResults(t.Context(), client, "", []SearchIssue{issue}, "Go")
		var got string
		if err := database.DB.QueryRow("SELECT language FROM issues WHERE github_id=1").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != test.want {
			t.Errorf("got %q, want %q for %q", got, test.want, test.body)
		}
	}
}

func TestIssueLanguage(t *testing.T) {
	for _, test := range []struct{ body, want string }{
		{webTask, "TypeScript"},
		{"Change `src/app.py`\r\n```Python\r\nprint(42)\r\n```", "Python"},
		{"See `src/main.ts` only", ""},
		{"```tsx\nconst filename = `file.tsx`\n```", ""},
		{webTask + "\nAlso modify `service.py`", ""},
		{webTask + "\n```python\nprint(42)\n```", ""},
		{"Update `src/app.py`\n```ts\nexample\n```", ""},
		{"Try `test.js` as input.\n```js\ninvalid input\n```", ""},
		{"Save `/tmp/repro.py`.\n```python\nprint(1)\n```", ""},
		{"See `packages/sdk/dist/client.js`.\n```js\nrun()\n```", ""},
		{"Check `src/view.ts`.\n## Steps to reproduce\n```ts\nrun()\n```", ""},
		{"### Minimal repro\n" + webTask, ""},
		{"## How to reproduce?\n" + webTask, ""},
		{"### Evidence\n" + webTask, ""},
		{"Update `../outside/page.tsx`.\n```tsx\nrender()\n```", ""},
		{"Update `src/page.test.tsx`.\n```tsx\nrender()\n```", ""},
		{"## Reproduction\n```python\nrun()\n```\n## Fix\n" + webTask, "TypeScript"},
		{"Add this regression in `tests/basic/test_input.cpp`.\n```cpp\nrun();\n```", ""},
		{"Trace: `src/cli.py:50-54`.\n```py\nrun()\n```", ""},
		{"Edit `cli.py` at `src/cli.py:50-54`.\n```py\nrun()\n```", "Python"},
		{webTask + "\nAlso edit `api/service.py:30`", ""},
	} {
		if got := issueLanguage(test.body); got != test.want {
			t.Errorf("issueLanguage(%q) = %q, want %q", test.body, got, test.want)
		}
	}
}

// A cached card can have the right text but the wrong language. The handler
// must rerun its filters before returning it to a Python-only user.
func TestRevalidateLanguage(t *testing.T) {
	if err := database.Initialize(filepath.Join(t.TempDir(), "issues.db")); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.RunMigrations(); err != nil {
		t.Fatal(err)
	}
	card := models.Issue{Title: "Update page", Description: webTask, Language: "Python"}
	item := cachedIssue{id: 1, githubID: 1, repo: "example/mixed", url: "https://github.com/example/mixed/issues/1", projectID: "101", lookupKey: "1", card: &card}
	_, err := database.DB.Exec(`INSERT INTO issues(github_id,external_id,project_id,lookup_key,repo,url,title,description,language,created_at)
        VALUES(1,'1','101','1',?,?,?,?,?,CURRENT_TIMESTAMP)`, item.repo, item.url, card.Title, card.Description, card.Language)
	if err != nil {
		t.Fatal(err)
	}
	body := webTask
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		reply := fmt.Sprintf(`{"id":1,"html_url":%q,"state":"open","title":"Update page","body":%q}`, item.url, body)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})}
	for _, test := range []struct {
		body, want string
		changed    bool
	}{
		{webTask, "TypeScript", true},
		{webTask, "TypeScript", false},
		{"Please update the documentation", "Python", true},
	} {
		body = test.body
		changed, err := revalidate(t.Context(), client, "", item)
		if err != nil || changed != test.changed {
			t.Fatalf("changed = %t, err = %v", changed, err)
		}
		err = database.DB.QueryRow("SELECT language,description FROM issues WHERE id=1").Scan(&card.Language, &card.Description)
		if err != nil || card.Language != test.want || card.Description != body {
			t.Fatalf("language = %q, description = %q, err = %v", card.Language, card.Description, err)
		}
	}
}
