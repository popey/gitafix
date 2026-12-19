package middleware

import (
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// RateLimiter tracks request counts per IP
type RateLimiter struct {
	proxy    netip.Addr
	requests map[string][]time.Time
	mu       sync.RWMutex
	limit    int           // max requests per window
	window   time.Duration // time window
}

// NewRateLimiter creates a rate limiter with specified limits
func NewRateLimiter(limit int, window time.Duration, proxy netip.Addr) *RateLimiter {
	rl := &RateLimiter{
		proxy: proxy, requests: make(map[string][]time.Time),
		limit:  limit,
		window: window,
	}
	// Start cleanup goroutine
	go rl.cleanup()
	return rl
}

// cleanup removes old entries periodically
func (rl *RateLimiter) cleanup() {
	ticker := time.NewTicker(rl.window)
	for range ticker.C {
		rl.mu.Lock()
		now := time.Now()
		for ip, times := range rl.requests {
			// Filter to only recent requests
			var recent []time.Time
			for _, t := range times {
				if now.Sub(t) < rl.window {
					recent = append(recent, t)
				}
			}
			if len(recent) == 0 {
				delete(rl.requests, ip)
			} else {
				rl.requests[ip] = recent
			}
		}
		rl.mu.Unlock()
	}
}

// isAllowed checks if the IP is within rate limits
func (rl *RateLimiter) isAllowed(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	times := rl.requests[ip]

	// Filter to only requests within the window
	var recent []time.Time
	for _, t := range times {
		if now.Sub(t) < rl.window {
			recent = append(recent, t)
		}
	}

	// Check if under limit
	if len(recent) >= rl.limit {
		rl.requests[ip] = recent
		return false
	}

	// Add current request
	recent = append(recent, now)
	rl.requests[ip] = recent
	return true
}

// Trust one canonical address only when the immediate peer is configured
// to overwrite this header. Never use the caller-supplied forwarded chain.
func (rl *RateLimiter) getClientIP(r *http.Request) string {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	addr := peer.Addr().Unmap()
	if addr == rl.proxy {
		if client, err := netip.ParseAddr(r.Header.Get("X-Real-IP")); err == nil {
			return client.Unmap().String()
		}
	}
	return addr.String()
}

// Limit returns middleware that rate limits by IP
func (rl *RateLimiter) Limit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := rl.getClientIP(r)

		if !rl.isAllowed(ip) {
			http.Error(w, "Rate limit exceeded. Please slow down.", http.StatusTooManyRequests)
			return
		}

		next.ServeHTTP(w, r)
	})
}
