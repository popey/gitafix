// Package sources keeps operator settings and outbound clients separate from
// the application configuration served to browsers.
package sources

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// A seed is a provider identifier, never a user-supplied service URL.
type Seed struct {
	ID           string `json:"id"`
	LanguageHint string `json:"language_hint"`
}

type settings struct {
	Platform          string            `json:"platform"`
	Seeds             []Seed            `json:"seeds"`
	LabelAliases      map[string]string `json:"label_aliases"`
	RequestsPerMinute *int              `json:"requests_per_minute"`
	TimeoutSeconds    *int              `json:"timeout_seconds"`
}

type service struct {
	host, apiHost, apiPath string
	tokenEnv, tokenPrefix  string
	seedPattern            *regexp.Regexp
}

// The host used for identity can differ from the API or a bug's browser link.
// When a service shares a host, only its API paths may receive credentials.
var services = map[string]service{
	"github":    {"github.com", "api.github.com", "/", "GITHUB_TOKEN", "Bearer ", nil},
	"gitlab":    {"gitlab.com", "gitlab.com", "/api/v4/", "GITLAB_TOKEN", "Bearer ", regexp.MustCompile(`^[1-9][0-9]{0,18}$`)},
	"codeberg":  {"codeberg.org", "codeberg.org", "/api/v1/", "CODEBERG_TOKEN", "token ", regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*/[A-Za-z0-9_][A-Za-z0-9_.-]*$`)},
	"launchpad": {"launchpad.net", "api.launchpad.net", "/devel/", "", "", regexp.MustCompile(`^(ubuntu/\+source/)?[a-z0-9][a-z0-9+.-]*$`)},
	"sourcehut": {"todo.sr.ht", "todo.sr.ht", "/query", "SOURCEHUT_TOKEN", "Bearer ", regexp.MustCompile(`^[A-Za-z0-9_~][A-Za-z0-9_~:+.=-]*$`)},
}

// Load runs before opening the database or starting any workers. The optional
// transport lets tests exercise the complete request path without a network.
func Load(getenv func(string) string, transport http.RoundTripper) (map[string]*Client, error) {
	raw := getenv("ISSUE_SOURCES")
	if raw == "" {
		raw = `[{"platform":"github"}]`
	}
	var configs []settings
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&configs) != nil || configs == nil || decoder.Decode(new(any)) != io.EOF {
		// Neither decoder errors nor input values are safe to log.
		return nil, errors.New("ISSUE_SOURCES must be a JSON array of source settings")
	}

	clients := make(map[string]*Client)
	usedTokens := make(map[string]bool)
	for i, cfg := range configs {
		service, ok := services[cfg.Platform]
		if !ok || clients[cfg.Platform] != nil {
			return nil, fmt.Errorf("ISSUE_SOURCES entry %d has an unknown or duplicate platform", i+1)
		}
		if err := cfg.validate(service); err != nil {
			return nil, fmt.Errorf("ISSUE_SOURCES %s: %w", cfg.Platform, err)
		}
		token := ""
		if service.tokenEnv != "" {
			token = getenv(service.tokenEnv)
			if strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
				return nil, fmt.Errorf("invalid %s", service.tokenEnv)
			}
		}
		if token != "" {
			if usedTokens[token] {
				return nil, errors.New("issue sources must use separate credentials")
			}
			usedTokens[token] = true
		}
		if cfg.Platform == "sourcehut" && token == "" {
			return nil, errors.New("SOURCEHUT_TOKEN required for SourceHut")
		}
		budget, timeout := 60, 30
		if cfg.Platform == "github" {
			budget = 600
		}
		if cfg.RequestsPerMinute != nil {
			budget = *cfg.RequestsPerMinute
		}
		if cfg.TimeoutSeconds != nil {
			timeout = *cfg.TimeoutSeconds
		}
		clients[cfg.Platform] = newClient(cfg, token, budget, time.Duration(timeout)*time.Second, transport)
	}
	return clients, nil
}

func (cfg settings) validate(service service) error {
	// Allow at least one complete GitHub search, repository lookup and
	// contributor count. The profile lookup also uses three requests.
	minimum := 1
	if cfg.Platform == "github" {
		minimum = 3
	}
	if n := cfg.RequestsPerMinute; n != nil && (*n < minimum || *n > 1200) {
		return fmt.Errorf("requests_per_minute must be %d to 1200", minimum)
	}
	if n := cfg.TimeoutSeconds; n != nil && (*n < 1 || *n > 60) {
		return errors.New("timeout_seconds must be 1 to 60")
	}
	if service.seedPattern == nil {
		if len(cfg.Seeds) != 0 || len(cfg.LabelAliases) != 0 {
			return errors.New("GitHub uses its built-in searches and labels")
		}
		return nil
	}
	if len(cfg.Seeds) == 0 || len(cfg.Seeds) > 100 {
		return errors.New("supply 1 to 100 approved seeds")
	}
	seen := make(map[string]bool)
	for _, seed := range cfg.Seeds {
		key := seed.ID
		if cfg.Platform == "codeberg" {
			key = strings.ToLower(key)
		}
		if seen[key] || len(key) > 255 || !service.seedPattern.MatchString(key) {
			return errors.New("invalid or duplicate seed")
		}
		seen[key] = true
		if hint := seed.LanguageHint; hint != "" && !validText(hint) {
			return errors.New("invalid language_hint")
		}
	}
	if len(cfg.LabelAliases) > 50 {
		return errors.New("too many label aliases")
	}
	for label, target := range cfg.LabelAliases {
		if !validText(label) || (target != "good first issue" && target != "beginner" && target != "help wanted") {
			return errors.New("invalid label alias")
		}
	}
	return nil
}

func validText(s string) bool {
	return s != "" && len(s) <= 100 && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Platform is the public part of a configured source. Keep clients and
// operator-supplied settings out of the response, even in serve-only mode.
type Platform struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func Platforms(clients map[string]*Client) []Platform {
	enabled := make([]Platform, 0, len(clients))
	for _, p := range []Platform{
		{"github", "GitHub"}, {"gitlab", "GitLab"}, {"codeberg", "Codeberg"},
		{"launchpad", "Launchpad"}, {"sourcehut", "SourceHut"},
	} {
		if clients[p.ID] != nil {
			enabled = append(enabled, p)
		}
	}
	return enabled
}
