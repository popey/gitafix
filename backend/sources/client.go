package sources

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	ErrDisabled    = errors.New("issue source disabled")
	ErrDestination = errors.New("untrusted source destination")
	ErrBudget      = errors.New("source request budget exhausted")
	errRequest     = errors.New("source request failed")
)

// The transport and its credentials stay private. A missing client means a
// disabled source, even when its token is present in the process environment.
type Client struct {
	settings  settings
	http      http.Client
	anonymous http.RoundTripper
	pause     *cooldown
	budget    *budget
}

func (c *Client) RequestsPerMinute() int          { return len(c.budget.times) }
func (c *Client) Authenticated() bool             { return c != nil && c.anonymous != nil }
func (c *Client) Seeds() []Seed                   { return slices.Clone(c.settings.Seeds) }
func (c *Client) LabelAliases() map[string]string { return maps.Clone(c.settings.LabelAliases) }

func ValidAPIURL(platform, raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && validAPI(platform, u)
}

func validAPI(platform string, u *url.URL) bool {
	service, ok := services[platform]
	if !ok || !validURL(u) || u.Host != service.apiHost {
		return false
	}
	if platform == "sourcehut" {
		return u.Path == service.apiPath && u.RawQuery == ""
	}
	if !strings.HasPrefix(u.Path, service.apiPath) && !(platform == "launchpad" && strings.HasPrefix(u.Path, "/1.0/")) {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for name := range query {
		switch strings.ToLower(name) {
		case "token", "access_token", "private_token", "oauth_token", "sudo":
			return false
		}
	}
	return true
}

// WebLink returns a stored browser URL only when the record's source identity
// and the link both match the service. Bug links may use a different host.
func WebLink(platform, host, raw string) string {
	if host != services[platform].host || !ValidWebURL(platform, raw) {
		return ""
	}
	return raw
}

func ValidWebURL(platform, raw string) bool {
	service, ok := services[platform]
	u, err := url.Parse(raw)
	if !ok || err != nil || !validURL(u) || u.RawQuery != "" || u.ForceQuery {
		return false
	}
	if platform == "launchpad" && u.Host == "bugs.launchpad.net" {
		return true
	}
	return u.Host == service.host && (u.Host != service.apiHost || !strings.HasPrefix(u.Path, service.apiPath))
}

func validURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && u.Opaque == "" && u.Fragment == "" && u.RawPath == "" &&
		strings.HasPrefix(u.Path, "/") && path.Clean(u.Path) == u.Path &&
		!strings.ContainsAny(u.Path, "\\%?#") && strings.IndexFunc(u.Path, unicode.IsControl) < 0
}

// Each service has a rolling one-minute budget shared by all callers.
// Keep exactly the last N request times, including redirects.
type budget struct {
	mu    sync.Mutex
	times []time.Time
	next  int
}

// BudgetDelay reports when the oldest local request leaves the rolling
// window. Callers still compete for that slot when the request is sent.
func (c *Client) BudgetDelay() time.Duration {
	b := c.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	return max(0, time.Until(b.times[b.next].Add(time.Minute)))
}

func (b *budget) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if now.Sub(b.times[b.next]) < time.Minute {
		return false
	}
	b.times[b.next] = now
	b.next = (b.next + 1) % len(b.times)
	return true
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newClient(cfg settings, token string, limit int, timeout time.Duration, transport http.RoundTripper) *Client {
	if transport == nil {
		transport = http.DefaultTransport
		if standard, ok := transport.(*http.Transport); ok {
			transport = standard.Clone()
		}
	}
	b := budget{times: make([]time.Time, limit)}
	client := &Client{settings: cfg, pause: new(cooldown), budget: &b}
	client.http = http.Client{
		Timeout: timeout,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 5 || r.Method != via[0].Method || !validAPI(cfg.Platform, r.URL) {
				return ErrDestination
			}
			return nil
		},
	}
	withToken := func(token string) roundTrip {
		return func(r *http.Request) (*http.Response, error) {
			if !validAPI(cfg.Platform, r.URL) {
				return nil, ErrDestination
			}
			if err := r.Context().Err(); err != nil {
				return nil, err
			}
			if !b.take() {
				return nil, ErrBudget
			}
			// Inject credentials only after checking the destination on every hop.
			// The redirect machinery never sees a request containing the token.
			if token == "" {
				return transport.RoundTrip(r)
			}
			out := r.Clone(r.Context())
			out.Header.Set("Authorization", services[cfg.Platform].tokenPrefix+token)
			resp, err := transport.RoundTrip(out)
			if resp != nil {
				resp.Request = r
			}
			return resp, err
		}
	}
	client.http.Transport = withToken(token)
	if token != "" {
		client.anonymous = withToken("")
	}
	return client
}

// Get also accepts absolute pagination links. SourceHut only accepts a JSON
// GraphQL query via its single fixed endpoint.
func (c *Client) Get(ctx context.Context, raw string) (*http.Response, error) {
	if c == nil {
		return nil, ErrDisabled
	}
	if c.settings.Platform == "sourcehut" {
		return nil, ErrDestination
	}
	return c.do(ctx, http.MethodGet, raw, nil)
}

// GetAnonymous is for public endpoints whose results lack visibility
// metadata. All requests count against the same local budget.
func (c *Client) GetAnonymous(ctx context.Context, raw string) (*http.Response, error) {
	if c == nil {
		return nil, ErrDisabled
	}
	// Anonymous PR searches manage their own retry delay while sharing
	// the configured request budget with issue checks.
	anon := *c
	if c.settings.Platform == "github" {
		anon.pause = nil
	}
	// Anonymous project and issue reads must stay within the configured
	// project and keep the archive and visibility filters intact.
	if c.settings.Platform == "gitlab" || c.settings.Platform == "codeberg" || c.settings.Platform == "launchpad" {
		anon.http.CheckRedirect = func(*http.Request, []*http.Request) error { return ErrDestination }
	}
	if c.Authenticated() {
		anon.http.Transport, anon.anonymous = c.anonymous, nil
	}
	return anon.Get(ctx, raw)
}

type cooldown struct {
	sync.Mutex
	until time.Time
}

func (c *Client) Paused() bool {
	if c.pause == nil {
		return false
	}
	c.pause.Lock()
	defer c.pause.Unlock()
	return time.Now().Before(c.pause.until)
}

// Pause also handles provider-specific throttling responses such as a
// GitHub secondary limit. Cap untrusted retry hints before conversion.
func (c *Client) Pause(header http.Header) {
	now := time.Now()
	delay := time.Minute
	raw := header.Get("Retry-After")
	if seconds, err := strconv.ParseUint(raw, 10, 64); err == nil && seconds > 0 {
		if seconds <= 3600 {
			delay = time.Duration(seconds) * time.Second
		} else {
			delay = time.Hour
		}
	} else if retry, err := http.ParseTime(raw); err == nil && retry.After(now) {
		delay = retry.Sub(now)
	}
	if header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			delay = max(delay, time.Unix(reset, 0).Sub(now))
		}
	}
	until := now.Add(min(delay, time.Hour))
	c.pause.Lock()
	defer c.pause.Unlock()
	if until.After(c.pause.until) {
		c.pause.until = until
	}
}

func (c *Client) Query(ctx context.Context, query []byte) (*http.Response, error) {
	if c == nil {
		return nil, ErrDisabled
	}
	if c.settings.Platform != "sourcehut" {
		return nil, ErrDestination
	}
	return c.do(ctx, http.MethodPost, "https://todo.sr.ht/query", bytes.NewReader(query))
}

func (c *Client) do(ctx context.Context, method, raw string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, raw, body)
	if err != nil {
		return nil, ErrDestination
	}
	if c.settings.Platform == "github" {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Paused() {
		return nil, ErrBudget
	}
	resp, err := c.http.Do(req)
	if err == nil && resp.StatusCode == http.StatusTooManyRequests && c.pause != nil {
		c.Pause(resp.Header)
		resp.Body.Close()
		return nil, ErrBudget
	}
	if err == nil {
		return resp, nil
	}
	// net/http includes URLs (including redirect targets) in errors. Preserve
	// useful cancellation and budget semantics without logging unsafe values.
	for _, known := range []error{context.Canceled, context.DeadlineExceeded, ErrBudget, ErrDestination} {
		if errors.Is(err, known) {
			return nil, known
		}
	}
	return nil, errRequest
}
