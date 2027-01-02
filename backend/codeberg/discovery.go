package codeberg

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"gitafix/issues"
)

func pageURL(repo string, page, size int) string {
	return fmt.Sprintf("%s/repos/%s/issues?state=open&type=issues&page=%d&limit=%d", api, repo, page, size)
}

// Validate the complete next link against the expected query. Rebuild
// the request locally so pagination cannot change projects or filters.
func more(h http.Header, want string, full bool) (bool, error) {
	links := h.Values("Link")
	if len(links) == 0 {
		return full, nil
	}
	expected, _ := url.Parse(want)
	found := false
	for _, link := range strings.Split(strings.Join(links, ","), ",") {
		raw, params, ok := strings.Cut(strings.TrimSpace(link), ">")
		if !ok || !strings.HasPrefix(raw, "<") {
			return false, issues.ErrIncomplete
		}
		for _, param := range strings.Split(params, ";") {
			name, value, _ := strings.Cut(strings.TrimSpace(param), "=")
			if !strings.EqualFold(strings.TrimSpace(name), "rel") || !strings.EqualFold(strings.Trim(strings.TrimSpace(value), "\""), "next") {
				continue
			}
			u, err := url.Parse(raw[1:])
			if err != nil || found {
				return false, issues.ErrIncomplete
			}
			u = expected.ResolveReference(u)
			query, err := url.ParseQuery(u.RawQuery)
			u.RawQuery = query.Encode()
			expected.RawQuery = expected.Query().Encode()
			if err != nil || u.String() != expected.String() {
				return false, issues.ErrIncomplete
			}
			found = true
		}
	}
	return found, nil
}

func (p provider) Discover(ctx context.Context, q issues.Discovery) ([]issues.Issue, error) {
	if q.Limit < 1 || p.seed.ID == "" {
		return nil, issues.ErrIncomplete
	}
	m, _, err := p.metadata(ctx, "")
	if err == issues.ErrMissing {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Cache metadata only for this scan. Reject inconsistent pages as a
	// unit so a conflicting repeat cannot mark a stale issue fresh.
	size := min(25, q.Limit)
	var batch []issues.Issue
	type observation struct {
		number   int64
		eligible bool
		tags     []string
	}
	ids := map[int64]observation{}
	numbers := map[int64]int64{}
	for page := 1; page <= min(4, q.Limit/size); page++ {
		var rows []issue
		h, err := issues.GetPublicJSON(ctx, p.client, pageURL(m.FullName, page, size), &rows)
		if err != nil {
			return nil, err
		}
		if rows == nil || len(rows) > size {
			return nil, issues.ErrIncomplete
		}
		for _, hit := range rows {
			if hit.ID <= 0 || hit.Number <= 0 {
				return nil, issues.ErrIncomplete
			}
			var item issues.Issue
			var match bool
			if hit.Pull == nil {
				item, match, err = p.convert(m, hit)
				if err != nil {
					return nil, err
				}
			}
			now := observation{hit.Number, match && item.State == issues.Open, item.Tags}
			prev, seen := ids[hit.ID]
			if seen && (prev.number != now.number || prev.eligible != now.eligible ||
				(now.eligible && !issues.SameLabels(prev.tags, now.tags))) {
				return nil, issues.ErrIncomplete
			}
			if numbers[hit.Number] != 0 && numbers[hit.Number] != hit.ID {
				return nil, issues.ErrIncomplete
			}
			ids[hit.ID], numbers[hit.Number] = now, hit.ID
			if now.eligible && !seen {
				batch = append(batch, item)
			}
		}
		next, err := more(h, pageURL(m.FullName, page+1, size), len(rows) == size)
		if err != nil {
			return nil, err
		}
		if !next {
			break
		}
	}
	return batch, ctx.Err()
}
