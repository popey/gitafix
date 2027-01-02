package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"gitafix/sources"
)

// ErrMissing applies to the requested resource only. A missing list
// endpoint does not establish that a project or its issues disappeared.
var ErrMissing = errors.New("source resource unavailable")

// GetPublicJSON reads a bounded anonymous response. Wait for local capacity between requests, including on a one-request
// budget. Never wait out an upstream throttle or extend a caller's deadline.
func GetPublicJSON(ctx context.Context, client *sources.Client, url string, dst any) (http.Header, error) {
	return GetPublicJSONWithStart(ctx, client, url, dst, nil)
}

// GetPublicJSONWithStart optionally records the request time after waiting
// for local capacity, so separate clients can order visibility checks.
func GetPublicJSONWithStart(ctx context.Context, client *sources.Client, url string, dst any, started *time.Time) (http.Header, error) {
	if delay := client.BudgetDelay(); delay > 0 && !client.Paused() {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return nil, sources.ErrBudget
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	if started != nil {
		*started = time.Now().UTC()
	}
	resp, err := client.GetAnonymous(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusGone:
		return nil, ErrMissing
	case http.StatusForbidden, http.StatusServiceUnavailable:
		if resp.Header.Get("Retry-After") != "" {
			client.Pause(resp.Header)
			return nil, sources.ErrBudget
		}
		fallthrough
	default:
		return nil, fmt.Errorf("source API status %d", resp.StatusCode)
	}

	// Bound decompressed data and reject truncated or concatenated JSON.
	const maxSize = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil || len(body) > maxSize || json.Unmarshal(body, dst) != nil {
		return nil, ErrIncomplete
	}
	return resp.Header, nil
}
