package handler

import (
	"net/http/httptest"
	"testing"
)

func TestClientIPUsesOnlyTrustedForwarding(t *testing.T) {
	h := &JobHandler{trustedProxyCIDRs: "10.0.0.0/8"}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "192.0.2.10:1234"
	r.Header.Set("X-Forwarded-For", "198.51.100.4")
	if got := h.clientIP(r); got != "192.0.2.10" {
		t.Fatalf("untrusted peer spoofed client IP: %s", got)
	}
	r.RemoteAddr = "10.1.2.3:1234"
	r.Header.Set("X-Forwarded-For", "203.0.113.8, 198.51.100.4, 10.2.3.4")
	if got := h.clientIP(r); got != "198.51.100.4" {
		t.Fatalf("expected nearest untrusted client, got %s", got)
	}
}
