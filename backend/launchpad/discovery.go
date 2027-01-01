package launchpad

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gitafix/issues"
)

type page struct {
	Start   *int
	Entries []task
	Next    string `json:"next_collection_link"`
}

var tagPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]*$`)

func (p provider) search(size int) string {
	tags := []string{"good-first-issue", "first-timers-only", "beginner", "easy", "starter", "help-wanted"}
	for label := range p.aliases {
		tag := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(label, " ", "-"), "_", "-"))
		if tagPattern.MatchString(tag) {
			tags = append(tags, tag)
		}
	}
	slices.Sort(tags)
	q := url.Values{"ws.op": {"searchTasks"}, "ws.size": {strconv.Itoa(size)},
		"status": {"Confirmed", "Triaged"}, "tags": slices.Compact(tags), "tags_combinator": {"Any"}}
	return api + p.seed.ID + "?" + q.Encode()
}

// Launchpad may reorder multivalued filters and add a numeric memo.
// Require an exact forward step and the same target, filters and bound.
func validNext(first, raw string, start int) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["ws.start"]) != 1 || q.Get("ws.start") != strconv.Itoa(start) {
		return false
	}
	if memo, ok := q["memo"]; ok && (len(memo) != 1 || memo[0] != strconv.Itoa(start)) {
		return false
	}
	q.Del("ws.start")
	q.Del("memo")
	for _, v := range q {
		slices.Sort(v)
	}
	u.RawQuery = q.Encode()
	return u.String() == first
}

func (p provider) Discover(ctx context.Context, q issues.Discovery) ([]issues.Issue, error) {
	if p.seed.ID == "" || q.Limit < 1 {
		return nil, issues.ErrIncomplete
	}
	size := min(q.Limit, 10)
	first := p.search(size)
	next := first
	start := 0
	tasks := map[string]task{}
	var ordered []task
	for n := 0; n < min(2, q.Limit/size); n++ {
		var result page
		if _, err := issues.GetPublicJSON(ctx, p.client, next, &result); err != nil {
			return nil, err
		}
		if result.Start == nil || *result.Start != start || result.Entries == nil || len(result.Entries) > size {
			return nil, issues.ErrIncomplete
		}
		for _, t := range result.Entries {
			// Some project searches include series tasks outside the configured target.
			if t.Target != "" && t.Target != api+p.seed.ID {
				continue
			}
			if !p.matches(p.reference(t)) {
				return nil, issues.ErrIncomplete
			}
			state, err := t.state()
			if err != nil {
				return nil, err
			}
			if prior, ok := tasks[t.Self]; ok {
				if prior.Status != t.Status {
					return nil, issues.ErrIncomplete
				}
				continue
			}
			tasks[t.Self] = t
			if state == issues.Open {
				ordered = append(ordered, t)
			}
		}
		if result.Next == "" {
			break
		}
		start += len(result.Entries)
		if len(result.Entries) == 0 || !validNext(first, result.Next, start) {
			return nil, issues.ErrIncomplete
		}
		next = result.Next
	}
	cache, _ := ctx.Value(cacheKey{}).(map[string]entry)
	var batch []issues.Issue
	var partial error
	for _, t := range ordered {
		// A newer lookup may have committed between target pages. Only
		// share a prior public read for tasks that are still new locally.
		if q.CachedProject != nil {
			project, err := q.CachedProject(t.Self)
			if err != nil {
				return nil, err
			}
			if project.ID != "" {
				// A fresh read may revoke public visibility. No later target
				// can use the earlier entry, even if this request fails.
				delete(cache, t.Bug)
			}
		}
		b, err := p.details(ctx, t.Bug, cache)
		if err == errPrivate {
			if q.HideLookup != nil {
				if err := q.HideLookup(t.Bug, b.started); err != nil {
					return nil, err
				}
			}
			continue
		}
		if err == issues.ErrMissing {
			continue
		}
		if err != nil {
			partial = err
			if err == issues.ErrIncomplete {
				continue
			}
			break
		}
		if item := p.convert(t, b, issues.Open); item.State == issues.Open {
			batch = append(batch, item)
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
