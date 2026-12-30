package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gitafix/config"
	"gitafix/database"
	"gitafix/github"
	"gitafix/models"
	"gitafix/sources"

	"github.com/go-chi/chi/v5"
)

type profileAPI struct {
	t                     *testing.T
	status                int
	avatar, repos, events string
	calls                 []string
}

func (api *profileAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	api.calls = append(api.calls, r.URL.RequestURI())
	if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "" {
		api.t.Error("expected anonymous HTTPS GET to api.github.com")
		return nil, fmt.Errorf("unexpected request")
	}
	var body string
	switch r.URL.Path {
	case "/users/demo":
		body = fmt.Sprintf(`{"login":"Demo","avatar_url":%q}`, api.avatar)
	case "/users/demo/repos":
		body = api.repos
	case "/users/demo/events/public":
		body = api.events
	default:
		api.t.Errorf("unexpected path %q", r.URL.Path)
		return nil, fmt.Errorf("unexpected path")
	}
	return &http.Response{StatusCode: api.status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func profileRequest(t *testing.T, username string) *httptest.ResponseRecorder {
	t.Helper()
	router := chi.NewRouter()
	router.Get("/github/user/{username}/profile", GetGitHubUserProfile)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/github/user/"+username+"/profile", nil))
	if w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("expected JSON, got %s", w.Header().Get("Content-Type"))
	}
	return w
}

func useProfileAPI(t *testing.T) *profileAPI {
	t.Helper()
	setupTestDB(t)
	api := &profileAPI{t: t, status: http.StatusOK}
	clients, err := sources.Load(func(string) string { return "" }, api)
	if err != nil {
		t.Fatal(err)
	}
	github.SetClient(clients["github"])
	t.Cleanup(func() { github.SetClient(nil) })
	return api
}

func TestGitHubProfileCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := useProfileAPI(t)
		github.InitLanguageMap([]config.Language{
			{ID: "systems", GitHubNames: []string{"C", "C++"}},
			{ID: "scripting", GitHubName: "Python"},
			{ID: "other", GitHubName: "Ruby"},
		})
		defer github.InitLanguageMap(config.Get().Languages)
		api.avatar = "https://avatars.githubusercontent.com/u/123?v=4"
		api.repos = `[{"language":"C"},{"language":"c++"},{"language":"PYTHON"},{"language":"Python"},
			{"language":"Ruby"},{"language":"Ruby","private":true},{"language":null},{"language":"unmapped"}]`
		api.events = `[{"type":"PullRequestEvent"},{"type":"PullRequestEvent"},{"type":"PullRequestReviewEvent"},
			{"type":"PushEvent","payload":{"commits":[{"message":"Fix README"},{"message":"Add tests"}]}},
			{"type":"IssueCommentEvent"}]`
		requests := []string{"/users/demo", "/users/demo/repos?per_page=100&sort=pushed", "/users/demo/events/public?per_page=100"}
		check := func(username string, want models.GitHubProfile, wantCalls []string) {
			t.Helper()
			before := time.Now()
			w := profileRequest(t, username)
			elapsed := time.Since(before)
			// Advance through both pacing timers and wait for any background write
			// before inspecting the transport, reading SQLite or tearing down.
			synctest.Sleep(time.Second)
			if !slices.Equal(api.calls, wantCalls) {
				t.Errorf("requests = %v, want %v", api.calls, wantCalls)
			}
			api.calls = nil
			if want.Cached && elapsed != 0 {
				t.Errorf("cache hit blocked for %s", elapsed)
			}
			var got models.GitHubProfile
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
				t.Fatalf("profile status %d, body %s, err %v", w.Code, w.Body, err)
			}
			slices.Sort(got.Languages)
			slices.Sort(got.Skills)
			if got.CachedAt != nil {
				*got.CachedAt = got.CachedAt.UTC()
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("profile = %#v, want %#v", got, want)
			}
		}
		cachedAt := func() *time.Time {
			t.Helper()
			var at time.Time
			if err := database.DB.QueryRow(`SELECT fetched_at FROM github_profile_cache WHERE username='demo'`).Scan(&at); err != nil {
				t.Fatal(err)
			}
			at = at.UTC()
			return &at
		}

		want := models.GitHubProfile{
			Username: "Demo", AvatarURL: api.avatar,
			Languages: []string{"scripting", "systems"},
			Skills:    []string{"code", "docs", "review", "testing"},
			Stats:     models.GitHubStats{ReposAnalyzed: 8, PRsFound: 2, ReviewsFound: 1},
		}
		check("demo", want, requests)
		want.Cached, want.CachedAt = true, cachedAt()
		want.Username = "DEMO"
		synctest.Sleep(time.Until(want.CachedAt.Add(12 * time.Hour)))
		check("DEMO", want, nil)

		// Just past 12 hours the caller still gets the old profile, then
		// subsequent hits should see the updated avatar and empty lists.
		api.avatar, api.repos, api.events = "https://avatars.githubusercontent.com/u/321?v=4", "[]", "[]"
		want.Username = "demo"
		check("demo", want, requests)
		empty := models.GitHubProfile{
			Username: "demo", AvatarURL: api.avatar, Languages: []string{}, Skills: []string{},
			Cached: true, CachedAt: cachedAt(),
		}
		check("demo", empty, nil)
		var languages, skills string
		err := database.DB.QueryRow(`SELECT languages_json,skills_json FROM github_profile_cache WHERE username='demo'`).Scan(&languages, &skills)
		if err != nil || languages != "[]" || skills != "[]" {
			t.Errorf("cached languages %q, skills %q, err %v", languages, skills, err)
		}

		// Entries written by earlier releases may contain JSON null.
		if _, err := database.DB.Exec(`UPDATE github_profile_cache SET languages_json='null', skills_json='null'`); err != nil {
			t.Fatal(err)
		}
		check("demo", empty, nil)
		synctest.Sleep(time.Until(empty.CachedAt.Add(24 * time.Hour)))
		if profile, refresh, err := github.GetCachedProfile("demo"); err != nil || profile == nil || !refresh {
			t.Fatalf("expected stale hit at 24h, got %+v, refresh %t, err %v", profile, refresh, err)
		}
		synctest.Sleep(time.Second)
		empty.Cached, empty.CachedAt, empty.Username = false, nil, "Demo"
		check("demo", empty, requests)
	})
}

func TestGitHubProfileErrors(t *testing.T) {
	for _, tc := range []struct {
		status, want int
		code, retry  string
	}{
		{404, 404, "user_not_found", ""},
		{403, 429, "rate_limited", "60"},
		{429, 429, "rate_limited", "60"},
		{503, 502, "github_error", ""},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			api := useProfileAPI(t)
			api.status = tc.status
			w := profileRequest(t, "demo")
			var body map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.want || body["error"] != tc.code || body["message"] == "" || w.Header().Get("Retry-After") != tc.retry {
				t.Errorf("status %d, body %s, retry %q", w.Code, w.Body, w.Header().Get("Retry-After"))
			}
			var n int
			if err := database.DB.QueryRow("SELECT COUNT(*) FROM github_profile_cache").Scan(&n); err != nil || n != 0 || !slices.Equal(api.calls, []string{"/users/demo"}) {
				t.Errorf("requests %v, cached rows %d, err %v", api.calls, n, err)
			}
		})
	}
}
