package mcpserver

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"strings"
)

// TokenAuth wraps an HTTP handler with Bearer-token checks against a
// token file (one token per line, mode 0600) — the legacy sandbox-mcp
// deployment shape (auth_tokens file + Authorization: Bearer <t>), so
// operators keep one mental model. Fail-closed: missing/unreadable/empty
// file refuses every request; a 0600-only file refuses to serve at all
// if perms are looser (the leak is louder than the outage).
type TokenAuth struct {
	Path string // token file path; empty = auth disabled (stdio-local use)
}

// Load reads the token set. Exported for startup-time validation (the
// daemon can refuse to boot with a misconfigured token file instead of
// serving an unauthenticated MCP face until the first request).
func (t *TokenAuth) Load() ([]string, error) {
	if t.Path == "" {
		return nil, nil // auth disabled by configuration, not by accident
	}
	fi, err := os.Stat(t.Path)
	if err != nil {
		return nil, fmt.Errorf("token file %s: %w", t.Path, err)
	}
	if fi.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("token file %s: mode %04o too open — auth tokens require 0600 (chmod 600 %s)", t.Path, fi.Mode().Perm(), t.Path)
	}
	raw, err := os.ReadFile(t.Path)
	if err != nil {
		return nil, fmt.Errorf("token file %s: %w", t.Path, err)
	}
	var toks []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			toks = append(toks, line)
		}
	}
	if len(toks) == 0 {
		return nil, fmt.Errorf("token file %s: empty — refusing fail-closed (auto-generate is the old daemon's laxity, not ours)", t.Path)
	}
	return toks, nil
}

// Middleware wraps next with the Bearer check. Requests without a valid
// token get 401 with a stable body (no echo of which tokens exist).
func (t *TokenAuth) Middleware(next http.Handler) (http.Handler, error) {
	toks, err := t.Load()
	if err != nil {
		return nil, err
	}
	if t.Path == "" {
		return next, nil // passthrough: local-only stdio-style deployment
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		const prefix = "Bearer "
		ok := false
		if strings.HasPrefix(got, prefix) {
			for _, tok := range toks {
				// constant-time compare per token; length differences
				// fall out of subtle's mismatch without timing leaks
				if subtle.ConstantTimeCompare([]byte(got[len(prefix):]), []byte(tok)) == 1 {
					ok = true
					break
				}
			}
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sandboxd-mcp"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized: valid Authorization: Bearer <token> required"}`))
			return
		}
		next.ServeHTTP(w, r)
	}), nil
}
