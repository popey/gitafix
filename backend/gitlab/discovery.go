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

// A bad timestamp can stop decoding before any IDs. Recover the two
// keys independently for conflict detection, discarding all other fields.
func recoverCoordinates(raw json.RawMessage) issue {
	var hit issue
	var identity struct{ ID int64 }
	if json.Unmarshal(raw, &identity) == nil {
		hit.ID = identity.ID
	}
	var lookup struct {
		ProjectID int64 `json:"project_id"`
		IID       int64
	}
	if json.Unmarshal(raw, &lookup) == nil {
		hit.ProjectID, hit.IID = lookup.ProjectID, lookup.IID
	}
	return hit
}

func (p provider) Discover(ctx context.Context, q issues.Discovery) ([]issues.Issue, error) {
	if q.Limit <= 0 || p.seed.ID == "" {
		return nil, issues.ErrIncomplete
	}
	m, err := p.metadata(ctx, p.seed.ID)
	if err == issues.ErrMissing {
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
		headers, err := issues.GetPublicJSON(ctx, p.client, fmt.Sprintf(query, projects, p.seed.ID, page, size), &rows)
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
			var item issues.Issue
			var match bool
			if json.Unmarshal(raw, &hit) != nil {
				partial = issues.ErrIncomplete
				hit = recoverCoordinates(raw)
			} else {
				var err error
				item, match, err = p.convert(m, hit)
				if err != nil && err != issues.ErrMissing {
					partial = err
				}
			}
			// A project-local number claimed by two IDs (or an unknown
			// ID) cannot identify a fresh issue in this scan.
			if hit.ProjectID == m.ID && hit.IID > 0 {
				if id, seen := byIID[hit.IID]; seen && id != hit.ID {
					conflicts[decimal(id)], conflicts[decimal(hit.ID)] = true, true
				}
				byIID[hit.IID] = hit.ID
			} else if hit.ID > 0 {
				conflicts[decimal(hit.ID)] = true
			}
			if hit.ID <= 0 {
				continue
			}
			// An issue can change while the scan is running. Withhold
			// conflicting copies even if the first one looked eligible.
			now := observation{hit.IID, item.State == issues.Open && match}
			previous, duplicate := byID[hit.ID]
			if duplicate && previous != now {
				conflicts[decimal(hit.ID)] = true
			}
			byID[hit.ID] = now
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
