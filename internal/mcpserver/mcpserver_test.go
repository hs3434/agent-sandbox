package mcpserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/shell"
)

// callTool drives a tool handler directly (server-internal test seam).
func (s *Server) callTool(t *testing.T, name string, args json.RawMessage) (any, error) {
	t.Helper()
	return s.route(context.Background(), name, args)
}

func TestToolFaceComplete(t *testing.T) {
	// the face: 18 tools / 6 families (spec §4, AD-026/027 + async face unification: shell_list → status, process_wait → async_list)
	srv := New(Deps{}) // no backend wiring — face audit only
	got := srv.ToolNames()
	want := []string{
		// container family (4)
		"container_create", "container_remove", "container_build", "container_images",
		// shell family (4) + process surface (T11)
		"shell_exec", "shell_new", "shell_remove",
		"async_list", "async_read", "async_kill",
		// file family (4)
		"file_read", "file_write", "file_patch", "file_search",
		// sense family (3)
		"status", "events", "resource_inspect",
		// memory family (2)
		"state_get", "state_put",
	}
	if len(got) != len(want) {
		t.Fatalf("tool count = %d, want %d: %v", len(got), len(want), got)
	}
	set := map[string]bool{}
	for _, n := range got {
		set[n] = true
	}
	for _, n := range want {
		if !set[n] {
			t.Errorf("missing tool %q", n)
		}
	}
}

func TestFaceAuditNFR4And6(t *testing.T) {
	// NFR-4: update interface count = 0 — no tool named *_update/*_set/*_modify
	// NFR-6: credential_read count = 0 — structurally absent
	srv := New(Deps{})
	for _, n := range srv.ToolNames() {
		for _, banned := range []string{"update", "modify", "credential_read", "revert", "snapshot"} {
			if containsSub(n, banned) {
				t.Errorf("tool %q violates face audit (contains %q)", n, banned)
			}
		}
	}
}

func TestStateDocRoundtrip(t *testing.T) {
	// memory: single doc, no keys (AD-012)
	srv := New(Deps{})
	ctx := context.Background()
	res, err := srv.CallTool(ctx, "state_get", map[string]any{})
	if err != nil {
		t.Fatalf("state_get: %v", err)
	}
	// first read = blank slate with guidance (v3.10)
	if !containsSub(resText(res), "status") {
		t.Fatalf("blank template must point at status: %s", resText(res))
	}
	if _, err := srv.CallTool(ctx, "state_put", map[string]any{
		"doc": map[string]any{"plan": "ship m4"},
	}); err != nil {
		t.Fatalf("state_put: %v", err)
	}
	res, err = srv.CallTool(ctx, "state_get", map[string]any{})
	if err != nil {
		t.Fatalf("state_get2: %v", err)
	}
	if !containsSub(resText(res), "ship m4") {
		t.Fatalf("memory lost: %s", resText(res))
	}
}

func TestEventsCursor(t *testing.T) {
	sink, _ := audit.OpenSQLite(filepath.Join(t.TempDir(), "audit.db"))
	defer sink.Close()
	srv := New(Deps{Audit: audit.NewBus(sink), Tenant: "local"})
	ctx := context.Background()
	res, err := srv.CallTool(ctx, "events", map[string]any{"after_seq": 0})
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	// empty stream returns an explicit empty shape, not an error
	if !containsSub(resText(res), "events") {
		t.Fatalf("events shape wrong: %s", resText(res))
	}
}

func containsSub(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

// TestPiggybackDeliversEachEventOnce: the response body carries body events
// exactly once per session (cursor semantics — no replay of history).
func TestPiggybackDeliversEachEventOnce(t *testing.T) {
	sink, _ := audit.OpenSQLite(filepath.Join(t.TempDir(), "audit.db"))
	defer sink.Close()
	bus := audit.NewBus(sink)
	srv := New(Deps{Audit: bus, Tenant: "local"})

	for i := 0; i < 3; i++ {
		_ = bus.Emit(audit.Event{Tenant: "local", Action: "tick", Outcome: audit.OutcomeOK})
	}
	first := srv.piggyback(context.Background())
	if len(first) != 3 {
		t.Fatalf("first piggyback = %d events, want 3", len(first))
	}
	second := srv.piggyback(context.Background())
	if len(second) != 0 {
		t.Fatalf("second piggyback = %d events, want 0 (already delivered)", len(second))
	}
	// a new event is delivered once more
	_ = bus.Emit(audit.Event{Tenant: "local", Action: "tick2", Outcome: audit.OutcomeOK})
	third := srv.piggyback(context.Background())
	if len(third) != 1 {
		t.Fatalf("third piggyback = %d events, want 1", len(third))
	}
}

// recordingOrch spies which id Remove/Inspect received — the name-vs-default
// resolution order bug ({"name":"x"} removing the DEFAULT env because
// resolveID("") ran first) is invisible to response-shape tests.
type recordingOrch struct {
	removed   []string
	inspected []string
}

func (r *recordingOrch) Create(ctx context.Context, opts CreateOpts) (*ResourceMeta, error) {
	return &ResourceMeta{ID: "default:exec_env:" + opts.Name, Status: "running", Backend: "docker"}, nil
}
func (r *recordingOrch) Remove(ctx context.Context, id string, purge bool) error {
	r.removed = append(r.removed, id)
	return nil
}
func (r *recordingOrch) BuildAsync(ctx context.Context, envID, tag, dockerfile string) (map[string]any, error) {
	return map[string]any{"env": envID}, nil
}
func (r *recordingOrch) ListImages(ctx context.Context) ([]string, error) { return nil, nil }
func (r *recordingOrch) ShellExec(ctx context.Context, opts ExecOpts, cmd string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (r *recordingOrch) ShellNew(ctx context.Context, machine, purpose string) (*ShellInfo, error) {
	return &ShellInfo{}, nil
}
func (r *recordingOrch) ShellRemove(shellID string) bool { return true }
func (r *recordingOrch) AsyncList() []map[string]any     { return nil }
func (r *recordingOrch) AsyncRead(handleID string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (r *recordingOrch) AsyncKill(ctx context.Context, handleID string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (r *recordingOrch) FileRead(ctx context.Context, machine, path string) (string, error) {
	return "", nil
}
func (r *recordingOrch) FileWrite(ctx context.Context, machine, path, content string) error {
	return nil
}
func (r *recordingOrch) FilePatch(ctx context.Context, machine, path, oldS, newS string, all bool) (int, error) {
	return 0, nil
}
func (r *recordingOrch) FileSearch(ctx context.Context, p shell.SearchParams, machine string) (*shell.SearchResult, error) {
	return &shell.SearchResult{}, nil
}
func (r *recordingOrch) PathDurable(machine, path string) bool { return true }
func (r *recordingOrch) HandleState(handleID string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (r *recordingOrch) Status(ctx context.Context) (map[string]any, error) {
	return map[string]any{"default": "default-env"}, nil
}
func (r *recordingOrch) Inspect(ctx context.Context, id string, tailLines int) (map[string]any, error) {
	r.inspected = append(r.inspected, id)
	return map[string]any{"id": id}, nil
}
func (r *recordingOrch) WorkdirFor(name string) string { return "/x/" + name }

// TestRemoveNameNotShadowedByDefault pins the resolution order: explicit
// name beats the default env. The old code ran resolveID("") (default-env
// lookup) BEFORE consulting name, so {"name":"v1"} removed the default.
func TestRemoveNameNotShadowedByDefault(t *testing.T) {
	rec := &recordingOrch{}
	srv := New(Deps{Orch: rec, DefaultEnv: "default-env"})

	args := json.RawMessage(`{"name":"v1","purge":true}`)
	if _, err := srv.callTool(t, "container_remove", args); err != nil {
		t.Fatalf("container_remove: %v", err)
	}
	if len(rec.removed) != 1 || rec.removed[0] != "v1" {
		t.Fatalf("Remove got %v, want [v1] — name was shadowed by the default env", rec.removed)
	}

	if _, err := srv.callTool(t, "resource_inspect", json.RawMessage(`{"name":"v1"}`)); err != nil {
		t.Fatalf("resource_inspect: %v", err)
	}
	if len(rec.inspected) != 1 || rec.inspected[0] != "v1" {
		t.Fatalf("Inspect got %v, want [v1]", rec.inspected)
	}

	// no explicit target → default applies (follow-style unchanged)
	if _, err := srv.callTool(t, "container_remove", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("container_remove default: %v", err)
	}
	if len(rec.removed) != 2 || rec.removed[1] != "default-env" {
		t.Fatalf("Remove default-path got %v, want [v1 default-env]", rec.removed)
	}
}
