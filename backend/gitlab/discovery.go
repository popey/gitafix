package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"gitafix/issues"
	"gitafix/sources"
)

// Offset pagination only. Never follow an upstream URL or accept new
// filters. Some GitLab.com responses omit the page headers.
func more(h http.Header, page, count, size int) (bool, error) {
	if current := h.Get("X-Page"); current != "" && current != strconv.Itoa(page) {
		return false, issues.ErrIncomplete
	}
	if h.Values("X-Next-Page") != nil {
		next := h.Get("X-Next-Page")
		if next == "" {
			return false, nil
		}
		if next != strconv.Itoa(page+1) {
			return false, issues.ErrIncomplete
		}
		return true, nil
	}
	if links := h.Values("Link"); len(links) > 0 {
		return strings.Contains(strings.Join(links, ","), `rel="next"`), nil
	}
	return count == size, nil
}

func (p provider) Discover(ctx context.Context, q issues.Discovery) ([]issues.Issue, error) {
	if q.Limit <= 0 || p.seed.ID == "" {
		return nil, issues.ErrIncomplete
	}
	m, err := p.metadata(ctx, p.seed.ID)
	if err == errMissing {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Any restricts the scan to labelled issues. A comma-separated list
	// would require every alternative label on the same issue.
	const query = "%s/%s/issues?state=opened&confidential=false&issue_type=issue&labels=Any&order_by=updated_at&sort=desc&page=%d&per_page=%d"
	size := min(25, q.Limit)
	// Both directions must agree, including across page boundaries.
	type observation struct {
		iid      int64
		eligible bool
	}
	byID, byIID := map[int64]observation{}, map[int64]int64{}
	conflicts := map[string]bool{}
	var batch []issues.Issue
	var partial error
	for page := 1; page <= min(4, q.Limit/size); page++ {
		var rows []json.RawMessage
		headers, err := p.get(ctx, fmt.Sprintf(query, projects, p.seed.ID, page, size), &rows)
		if err != nil {
			partial = err
			break
		}
		if rows == nil || len(rows) > size {
			partial = issues.ErrIncomplete
			break
		}
		next, err := more(headers, page, len(rows), size)
		if err != nil {
			partial = err
			break
		}
		for _, raw := range rows {
			var hit issue
			if json.Unmarshal(raw, &hit) != nil {
				// Decoding can stop at a malformed timestamp before any IDs.
				// Recover only the stable ID, never partially decoded content.
				partial = issues.ErrIncomplete
				var identity struct{ ID int64 }
				if json.Unmarshal(raw, &identity) == nil && identity.ID > 0 {
					conflicts[decimal(identity.ID)] = true
				}
				continue
			}
			item, match, err := p.convert(m, hit)
			if err != nil && err != errMissing {
				partial = err
			}
			if hit.ProjectID != m.ID || hit.ID <= 0 || hit.IID <= 0 {
				if hit.ID > 0 {
					conflicts[decimal(hit.ID)] = true
				}
				continue
			}
			// An issue can change while the scan is running. Withhold
			// conflicting copies even if the first one looked eligible.
			now := observation{hit.IID, item.State == issues.Open && match}
			previous, duplicate := byID[hit.ID]
			if duplicate && previous != now {
				conflicts[decimal(hit.ID)] = true
			}
			if id := byIID[hit.IID]; id != 0 && id != hit.ID {
				conflicts[decimal(id)], conflicts[decimal(hit.ID)] = true, true
			}
			byID[hit.ID], byIID[hit.IID] = now, hit.ID
			if now.eligible && !duplicate {
				batch = append(batch, item)
			}
		}
		if !next || len(batch) == q.Limit {
			break
		}
	}
	if len(conflicts) > 0 {
		batch = slices.DeleteFunc(batch, func(i issues.Issue) bool { return conflicts[i.ExternalID] })
		if partial == nil {
			partial = issues.ErrIncomplete
		}
	}
	if len(batch) > 0 && partial != sources.ErrBudget {
		language, err := p.language(ctx)
		if err != nil {
			partial = err
		}
		for i := range batch {
			batch[i].ProjectLanguage = language
		}
	}
	if partial != nil {
		if len(batch) == 0 || q.Partial == nil {
			return nil, partial
		}
		q.Partial(partial)
	}
	return batch, ctx.Err()
}
