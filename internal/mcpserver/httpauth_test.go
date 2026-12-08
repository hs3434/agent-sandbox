package mcpserver

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func writeTokens(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "auth_tokens")
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
}

func TestTokenAuthRejectsNoToken(t *testing.T) {
	p := writeTokens(t, "tok-1\n", 0o600)
	auth := &TokenAuth{Path: p}
	h, err := auth.Middleware(okHandler())
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/mcp", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: got %d want 401", rec.Code)
	}
}

func TestTokenAuthRejectsWrongToken(t *testing.T) {
	p := writeTokens(t, "tok-1\n", 0o600)
	auth := &TokenAuth{Path: p}
	h, _ := auth.Middleware(okHandler())
	req := httptest.NewRequest("POST", "/mcp", nil)
	req.Header.Set("Authorization", "Bearer nope")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: got %d want 401", rec.Code)
	}
}

func TestTokenAuthAcceptsGoodToken(t *testing.T) {
	p := writeTokens(t, "# comment\ntok-1\ntok-2\n", 0o600)
	auth := &TokenAuth{Path: p}
	h, _ := auth.Middleware(okHandler())
	req := httptest.NewRequest("POST", "/mcp", nil)
	req.Header.Set("Authorization", "Bearer tok-2")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("good token: got %d want 200", rec.Code)
	}
}

func TestTokenAuthLoosePermsRefuses(t *testing.T) {
	p := writeTokens(t, "tok\n", 0o644)
	auth := &TokenAuth{Path: p}
	if _, err := auth.Middleware(okHandler()); err == nil {
		t.Fatal("0600-only rule: world/group-readable token file must refuse, got nil")
	}
}

func TestTokenAuthEmptyFileFailsClosed(t *testing.T) {
	p := writeTokens(t, "\n\n", 0o600)
	auth := &TokenAuth{Path: p}
	if _, err := auth.Middleware(okHandler()); err == nil {
		t.Fatal("empty token file must fail closed, got nil")
	}
}

func TestTokenAuthDisabledPassthrough(t *testing.T) {
	auth := &TokenAuth{Path: ""} // loopback deployment: auth off
	h, err := auth.Middleware(okHandler())
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/mcp", nil) // no header
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("disabled auth must passthrough: got %d want 200", rec.Code)
	}
}
