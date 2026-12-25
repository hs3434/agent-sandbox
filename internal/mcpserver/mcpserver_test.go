package mcpserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/shell"
)

// callTool drives a tool handler directly (server-internal test seam).
func (s *Server) callTool(t *testing.T, name string, args json.RawMessage) (any, error) {
	t.Helper()
	return s.route(context.Background(), name, args)
}

func TestToolFaceComplete(t *testing.T) {
	// the face: 21 tools / 7 families (spec §4, AD-026/027 + async face unification: shell_list → status, process_wait → async_list; AD-041 adds machine_connect/machine_disconnect)
	srv := New(Deps{}) // no backend wiring — face audit only
	got := srv.ToolNames()
	want := []string{
		// container family (4)
		"container_create", "container_remove", "container_build", "container_images",
		// shell family (4) + process surface (T11)
		"shell_exec", "shell_new", "shell_remove",
		"async_list", "async_read", "async_kill",
		// machine connection (AD-041)
		"machine_connect", "machine_disconnect",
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

// TestEventsCursorEchoesWhenCaughtUp (2026-12-25 fuzz_explore finding):
// a caught-up call (after_seq = newest seq, no new events) used to return
// cursor=0 — which the contract treats as TAIL on the next call, rewinding
// and duplicating the newest window. The cursor must echo the caller's.
func TestEventsCursorEchoesWhenCaughtUp(t *testing.T) {
	sink, _ := audit.OpenSQLite(filepath.Join(t.TempDir(), "audit.db"))
	defer sink.Close()
	bus := audit.NewBus(sink)
	srv := New(Deps{Audit: bus, Tenant: "local"})
	for i := 0; i < 3; i++ {
		_ = bus.Emit(audit.Event{Tenant: "local", Action: "tick", Outcome: audit.OutcomeOK})
	}
	ctx := context.Background()
	type evResp struct {
		Events []map[string]any `json:"events"`
		Cursor int64            `json:"cursor"`
	}
	var r1 evResp
	raw, err := srv.CallTool(ctx, "events", map[string]any{"after_seq": 0})
	if err != nil || json.Unmarshal(raw, &r1) != nil {
		t.Fatalf("events tail: %v", err)
	}
	if len(r1.Events) != 3 || r1.Cursor == 0 {
		t.Fatalf("tail shape: n=%d cursor=%d", len(r1.Events), r1.Cursor)
	}
	// caught up: must be empty and echo the cursor (NOT 0)
	var r2 evResp
	raw2, err := srv.CallTool(ctx, "events", map[string]any{"after_seq": r1.Cursor})
	if err != nil || json.Unmarshal(raw2, &r2) != nil {
		t.Fatalf("events caught-up: %v", err)
	}
	if len(r2.Events) != 0 {
		t.Fatalf("caught-up events = %d, want 0", len(r2.Events))
	}
	if r2.Cursor != r1.Cursor {
		t.Fatalf("cursor regressed %d → %d (0 means TAIL on next call — duplicates)", r1.Cursor, r2.Cursor)
	}
	// and the echoed cursor yields only the new event afterwards
	_ = bus.Emit(audit.Event{Tenant: "local", Action: "tick4", Outcome: audit.OutcomeOK})
	var r3 evResp
	raw3, _ := srv.CallTool(ctx, "events", map[string]any{"after_seq": r2.Cursor})
	_ = json.Unmarshal(raw3, &r3)
	if len(r3.Events) != 1 || r3.Events[0]["action"] != "tick4" {
		t.Fatalf("after-echo events = %v, want [tick4]", r3.Events)
	}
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
	readText  string
	readBytes []byte
	readErr   error
	calls     []string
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

func (r *recordingOrch) MachineConnect(ctx context.Context, machine string) (map[string]any, error) {
	r.calls = append(r.calls, "machine_connect:"+machine)
	return map[string]any{"machine": machine, "state": "connected"}, nil
}

func (r *recordingOrch) MachineDisconnect(machine string) (map[string]any, error) {
	r.calls = append(r.calls, "machine_disconnect:"+machine)
	return map[string]any{"machine": machine, "state": "disconnected"}, nil
}
func (r *recordingOrch) AsyncList() []map[string]any { return nil }

func (r *recordingOrch) AsyncListLive() []map[string]any { return nil }
func (r *recordingOrch) AsyncRead(handleID string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (r *recordingOrch) AsyncKill(ctx context.Context, handleID string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (r *recordingOrch) FileRead(ctx context.Context, machine, path string) (string, error) {
	return r.readText, nil
}
func (r *recordingOrch) FileReadBytes(ctx context.Context, machine, path string) ([]byte, error) {
	if r.readErr != nil {
		return nil, r.readErr
	}
	if r.readBytes != nil {
		return r.readBytes, nil
	}
	return []byte(r.readText), nil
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

// TestFileReadPagination pins the offset/limit contract the schema has
// promised since P0 (bddfee6) but the handler ignored: line pages are
// 1-indexed, default 500 lines (max 2000), truncated pages carry a
// next-offset hint, and a trailing newline survives only when the page
// reaches the last line.
func TestFileReadPagination(t *testing.T) {
	rec := &recordingOrch{readText: "l1\nl2\nl3\nl4\nl5\n"}
	srv := New(Deps{Orch: rec, DefaultEnv: "default-env"})
	read := func(extra string) map[string]any {
		t.Helper()
		res, err := srv.callTool(t, "file_read", json.RawMessage(`{"path":"x.txt"`+extra+`}`))
		if err != nil {
			t.Fatalf("file_read: %v", err)
		}
		return res.(map[string]any)
	}

	// full read (no args): all 5 lines, trailing newline preserved
	r := read("")
	if r["content"] != "l1\nl2\nl3\nl4\nl5\n" || r["total_lines"] != 5 || r["truncated"] != false {
		t.Fatalf("full read: %+v", r)
	}
	if r["offset"] != 1 || r["limit"] != 500 {
		t.Fatalf("defaults: offset=%v limit=%v", r["offset"], r["limit"])
	}

	// page: offset=2 limit=2 → l2,l3 with a hint pointing at 4
	r = read(`,"offset":2,"limit":2`)
	if r["content"] != "l2\nl3" || r["truncated"] != true || r["total_lines"] != 5 {
		t.Fatalf("page: %+v", r)
	}
	if hint, _ := r["hint"].(string); !strings.Contains(hint, "offset=4") {
		t.Fatalf("hint = %q, want next offset 4", hint)
	}

	// last page runs to the end: trailing newline preserved, not truncated
	r = read(`,"offset":5,"limit":2`)
	if r["content"] != "l5\n" || r["truncated"] != false {
		t.Fatalf("last page: %+v", r)
	}
	if _, has := r["hint"]; has {
		t.Fatalf("unexpected hint on last page: %v", r["hint"])
	}

	// offset past EOF: empty content, explicit end-of-file hint
	r = read(`,"offset":99`)
	if r["content"] != "" || r["truncated"] != false {
		t.Fatalf("past EOF: %+v", r)
	}
	if hint, _ := r["hint"].(string); !strings.Contains(hint, "total 5 lines") {
		t.Fatalf("EOF hint = %q", hint)
	}

	// limit clamp: 99999 → 2000
	r = read(`,"limit":99999`)
	if r["limit"] != 2000 {
		t.Fatalf("limit clamp: %v", r["limit"])
	}

	// no trailing newline: page doesn't invent one
	rec.readText = "a\nb"
	r = read(`,"limit":1`)
	if r["content"] != "a" || r["truncated"] != true || r["total_lines"] != 2 {
		t.Fatalf("no-trailing page: %+v", r)
	}

	// empty file
	rec.readText = ""
	r = read("")
	if r["content"] != "" || r["total_lines"] != 0 {
		t.Fatalf("empty: %+v", r)
	}
}

func TestFileReadImageContentBlocks(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
	rec := &recordingOrch{readBytes: png}
	srv := New(Deps{Orch: rec, DefaultEnv: "default-env"})
	out, err := srv.callTool(t, "file_read", json.RawMessage(`{"path":"shot.png"}`))
	if err != nil {
		t.Fatalf("file_read png: %v", err)
	}
	mr, ok := out.(imageResult)
	if !ok {
		t.Fatalf("result type = %T, want imageResult", out)
	}
	if mr.meta["path"] != "shot.png" || mr.meta["durable"] != true {
		t.Fatalf("meta missing path/durable: %+v", mr.meta)
	}
	minfo, _ := mr.meta["media"].(map[string]any)
	if minfo["kind"] != "image" || minfo["mime_type"] != "image/png" || minfo["bytes"] != len(png) {
		t.Fatalf("media meta = %+v", minfo)
	}
	blocks := mr.mcpContent()
	if len(blocks) != 2 {
		t.Fatalf("content blocks = %d, want 2", len(blocks))
	}
	txt, ok := blocks[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("block[0] type = %T, want *mcp.TextContent", blocks[0])
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(txt.Text), &parsed); err != nil || parsed["path"] != "shot.png" {
		t.Fatalf("text block JSON = %q err=%v", txt.Text, err)
	}
	img, ok := blocks[1].(*mcp.ImageContent)
	if !ok || img.MIMEType != "image/png" || string(img.Data) != string(png) {
		t.Fatalf("block[1] = %#v, want image/png with original bytes", blocks[1])
	}
	// CallTool JSON seam carries metadata without duplicating the payload.
	jb, err := json.Marshal(mr)
	if err != nil || !strings.Contains(string(jb), `"mime_type":"image/png"`) || strings.Contains(string(jb), string(png)) {
		t.Fatalf("imageResult JSON = %s err=%v", jb, err)
	}
}

func TestFileReadImageErrorsAndLimits(t *testing.T) {
	// known-but-unsupported image format returns conversion advice (not generic binary)
	bmp := []byte{'B', 'M', 0x36, 0, 0, 0, 0, 0, 0, 0, 0x36, 0, 0, 0, 0x28, 0, 0, 0}
	srv := New(Deps{Orch: &recordingOrch{readBytes: bmp}})
	_, err := srv.callTool(t, "file_read", json.RawMessage(`{"path":"legacy.bmp"}`))
	if err == nil || !strings.Contains(err.Error(), "image/bmp") || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("unsupported image err = %v, want image/bmp advice", err)
	}

	// image over the configured cap is refused with actionable advice
	big := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 64)...)
	srv2 := New(Deps{Orch: &recordingOrch{readBytes: big}, MediaMaxBytes: 32})
	_, err = srv2.callTool(t, "file_read", json.RawMessage(`{"path":"huge.png"}`))
	if err == nil || !strings.Contains(err.Error(), "media_max_bytes") {
		t.Fatalf("oversize image err = %v, want media_max_bytes refusal", err)
	}

	// audio/video/unknown binary stay D-08 refused
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"wav", []byte("RIFF\x24\x00\x00\x00WAVEfmt ")},
		{"blob", []byte{0x00, 0x01, 0x02, 0x03}},
	} {
		srv3 := New(Deps{Orch: &recordingOrch{readBytes: tc.raw}})
		_, err := srv3.callTool(t, "file_read", json.RawMessage(`{"path":"x"}`))
		if err == nil || !strings.Contains(err.Error(), "binary") {
			t.Fatalf("%s err = %v, want binary refusal", tc.name, err)
		}
	}
}
