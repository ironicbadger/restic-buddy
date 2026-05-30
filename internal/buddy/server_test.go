package buddy

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestServer(t *testing.T, quota int64, appendOnly bool, login *string) *Server {
	t.Helper()
	srv, err := NewServer(Options{
		DataDir:           t.TempDir(),
		DefaultQuotaBytes: quota,
		AppendOnly:        appendOnly,
		AllowUnknownUsers: true,
		Identity: IdentityFunc(func(_ context.Context, _ *http.Request) (Identity, error) {
			return Identity{LoginName: *login, NodeName: "node.tailnet.ts.net"}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestResticLifecycle(t *testing.T) {
	login := "friend@example.com"
	srv := newTestServer(t, 1024, true, &login)

	request(t, srv, http.MethodPost, "/laptop?create=true", nil, http.StatusOK)
	request(t, srv, http.MethodPost, "/laptop/config", bytes.NewBufferString("config"), http.StatusOK)
	request(t, srv, http.MethodHead, "/laptop/config", nil, http.StatusOK)

	body := request(t, srv, http.MethodGet, "/laptop/config", nil, http.StatusOK)
	if string(body) != "config" {
		t.Fatalf("config body = %q", body)
	}

	request(t, srv, http.MethodPost, "/laptop/data/abcdef", bytes.NewBufferString("pack"), http.StatusOK)

	req := httptest.NewRequest(http.MethodGet, "/laptop/data/", nil)
	req.Header.Set("Accept", resticV2ContentType)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var entries []listEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "abcdef" || entries[0].Size != 4 {
		t.Fatalf("unexpected entries: %#v", entries)
	}

	req = httptest.NewRequest(http.MethodGet, "/laptop/data/abcdef", nil)
	req.Header.Set("Range", "bytes=1-2")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "ac" {
		t.Fatalf("range response = %d %q", rec.Code, rec.Body.String())
	}
}

func TestQuotaIsPerUser(t *testing.T) {
	login := "alice@example.com"
	srv := newTestServer(t, 10, true, &login)

	request(t, srv, http.MethodPost, "/repo?create=true", nil, http.StatusOK)
	request(t, srv, http.MethodPost, "/repo/data/aaa111", bytes.NewBufferString("1234567890"), http.StatusOK)
	request(t, srv, http.MethodPost, "/repo/data/bbb222", bytes.NewBufferString("x"), http.StatusRequestEntityTooLarge)

	login = "bob@example.com"
	request(t, srv, http.MethodPost, "/repo?create=true", nil, http.StatusOK)
	request(t, srv, http.MethodPost, "/repo/data/bbb222", bytes.NewBufferString("1234567890"), http.StatusOK)

	alicePath := filepath.Join(srv.dataDir, "users", safeUserDir("alice@example.com"), "repo", "data", "aa", "aaa111")
	bobPath := filepath.Join(srv.dataDir, "users", safeUserDir("bob@example.com"), "repo", "data", "bb", "bbb222")
	if _, err := os.Stat(alicePath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bobPath); err != nil {
		t.Fatal(err)
	}
}

func TestAppendOnlyAllowsLockDeleteOnly(t *testing.T) {
	login := "friend@example.com"
	srv := newTestServer(t, 1024, true, &login)

	request(t, srv, http.MethodPost, "/repo?create=true", nil, http.StatusOK)
	request(t, srv, http.MethodPost, "/repo/locks/lock1", bytes.NewBufferString("lock"), http.StatusOK)
	request(t, srv, http.MethodDelete, "/repo/locks/lock1", nil, http.StatusOK)

	request(t, srv, http.MethodPost, "/repo/snapshots/snap1", bytes.NewBufferString("snap"), http.StatusOK)
	request(t, srv, http.MethodDelete, "/repo/snapshots/snap1", nil, http.StatusForbidden)
	request(t, srv, http.MethodPost, "/repo/snapshots/snap1", bytes.NewBufferString("snap"), http.StatusForbidden)
}

func TestRootShowsDashboardForBrowserGet(t *testing.T) {
	login := "friend@example.com"
	srv := newTestServer(t, 1024, true, &login)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "restic-buddy.tailnet.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"ts-restic-buddy",
		"friend@example.com",
		"rest:https://restic-buddy.tailnet.test/laptop",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard body missing %q:\n%s", want, body)
		}
	}
}

func TestWhoamiReportsRequestBaseURL(t *testing.T) {
	login := "friend@example.com"
	srv := newTestServer(t, 1024, true, &login)

	req := httptest.NewRequest(http.MethodGet, "/-/whoami", nil)
	req.Host = "restic-buddy.tailnet.test"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /-/whoami status = %d, want %d, body = %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if got := payload["repo_baseurl"]; got != "https://restic-buddy.tailnet.test" {
		t.Fatalf("repo_baseurl = %v", got)
	}
}

func request(t *testing.T, srv http.Handler, method, target string, body *bytes.Buffer, want int) []byte {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader(body.Bytes())
	}
	req := httptest.NewRequest(method, target, reader)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s status = %d, want %d, body = %s", method, target, rec.Code, want, rec.Body.String())
	}
	return rec.Body.Bytes()
}
