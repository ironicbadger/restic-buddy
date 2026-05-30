package main

import (
	"net/http/httptest"
	"testing"

	"tailscale.com/ipn/ipnstate"
)

func TestServeHostnameExpandsShortName(t *testing.T) {
	got, err := serveHostname("restic-buddy", &ipnstate.Status{
		CurrentTailnet: &ipnstate.TailnetStatus{MagicDNSSuffix: "tailnet.ts.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != "restic-buddy.tailnet.ts.net" {
		t.Fatalf("serveHostname = %q", got)
	}
}

func TestIdentityFromServeHeadersRequiresLoopback(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "100.64.0.1:12345"
	req.Header.Set("Tailscale-User-Login", "friend@example.com")
	if _, ok := identityFromServeHeaders(req); ok {
		t.Fatal("identityFromServeHeaders trusted non-loopback request")
	}

	req.RemoteAddr = "127.0.0.1:12345"
	identity, ok := identityFromServeHeaders(req)
	if !ok {
		t.Fatal("identityFromServeHeaders did not trust loopback Serve request")
	}
	if identity.LoginName != "friend@example.com" {
		t.Fatalf("LoginName = %q", identity.LoginName)
	}
}
