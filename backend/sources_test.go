package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"gitafix/github"
	"gitafix/sources"
)

type unavailableSource struct{}

func (unavailableSource) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("private-value")
}

func TestPrivateSourceSettings(t *testing.T) {
	env := map[string]string{
		"ISSUE_SOURCES": `[{"platform":"github"},{"platform":"gitlab","seeds":[{"id":"147","language_hint":"private-hint"}],"label_aliases":{"private-alias":"beginner"}}]`,
		"GITHUB_TOKEN":  "private-value", "GITLAB_TOKEN": "private-other",
	}
	clients, err := sources.Load(func(k string) string { return env[k] }, unavailableSource{})
	if err != nil {
		t.Fatal(err)
	}
	github.SetClient(clients["github"])
	t.Cleanup(func() { github.SetClient(nil) })
	h := testAPI(t)
	cookie := call(t, h, nil, "POST", "session", "{}", 204).Result().Cookies()[0]
	for _, resp := range []string{call(t, h, nil, "GET", "config", "", 200).Body.String(), call(t, h, cookie, "GET", "github/user/demo/profile", "", 502).Body.String()} {
		if strings.Contains(resp, "private-") || strings.Contains(resp, "seeds") || strings.Contains(resp, "label_aliases") {
			t.Fatal("private source settings leaked through the API")
		}
	}
}
