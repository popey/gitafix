package middleware

import (
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestProxyBoundary(t *testing.T) {
	rl := NewRateLimiter(1, time.Minute, netip.MustParseAddr("192.0.2.1"))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Real-IP", "192.0.2.3")
	req.Header.Set("X-Forwarded-For", "192.0.2.4, 192.0.2.5")
	req.RemoteAddr = "192.0.2.2:5000"
	if rl.getClientIP(req) != "192.0.2.2" || !rl.isAllowed(rl.getClientIP(req)) {
		t.Fatal("unexpected direct address")
	}
	req.RemoteAddr = "192.0.2.2:5001"
	if rl.isAllowed(rl.getClientIP(req)) {
		t.Fatal("port change reset limit")
	}
	req.RemoteAddr = "192.0.2.1:5001"
	if rl.getClientIP(req) != "192.0.2.3" {
		t.Fatal("trusted proxy ignored")
	}
}
