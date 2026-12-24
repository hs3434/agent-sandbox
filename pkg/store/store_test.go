package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/resource"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func meta(name string) *resource.Meta {
	return &resource.Meta{
		ID:        resource.NewResourceID("local", resource.TypeExecEnv, name),
		Type:      resource.TypeExecEnv,
		Backend:   "docker",
		Status:    resource.StatusCreated,
		CreatedAt: time.Now(),
	}
}

func TestRegistryPutGet(t *testing.T) {
	s := newTestStore(t)
	m := meta("dev-1")
	if err := s.PutResource(m); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := s.GetResource(m.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ID != m.ID || got.Status != resource.StatusCreated {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
}

func TestRegistryNameKeyed(t *testing.T) {
	s := newTestStore(t)
	// name-keyed identity: same tenant/type/name = same resource (AD-021)
	m := meta("dev-1")
	if err := s.PutResource(m); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := s.GetByName("local", resource.TypeExecEnv, "dev-1")
	if err != nil {
		t.Fatalf("getByName: %v", err)
	}
	if got.ID != m.ID {
		t.Fatalf("name keying broken: %s != %s", got.ID, m.ID)
	}
}

func TestRegistryDuplicatePutRejected(t *testing.T) {
	s := newTestStore(t)
	if err := s.PutResource(meta("dev-1")); err != nil {
		t.Fatalf("put1: %v", err)
	}
	err := s.PutResource(meta("dev-1"))
	if err == nil {
		t.Fatal("duplicate put must fail")
	}
	if !IsExists(err) {
		t.Fatalf("want ErrExists, got %v", err)
	}
}

func TestRegistryUpdateStatus(t *testing.T) {
	s := newTestStore(t)
	m := meta("dev-1")
	s.PutResource(m)
	if err := s.UpdateStatus(m.ID, resource.StatusRunning); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ := s.GetResource(m.ID)
	if got.Status != resource.StatusRunning {
		t.Fatalf("status not updated: %s", got.Status)
	}
}

func TestRegistryListAndRemove(t *testing.T) {
	s := newTestStore(t)
	s.PutResource(meta("dev-1"))
	s.PutResource(meta("dev-2"))
	all, err := s.ListResources(resource.TypeExecEnv)
	if err != nil || len(all) != 2 {
		t.Fatalf("list: %v len=%d", err, len(all))
	}
	if err := s.RemoveResource(all[0].ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	all, _ = s.ListResources(resource.TypeExecEnv)
	if len(all) != 1 {
		t.Fatalf("after remove len=%d", len(all))
	}
}

func TestHandleLedgerPersistence(t *testing.T) {
	s := newTestStore(t)
	h := Handle{
		ID:     "h-1",
		EnvID:  resource.NewResourceID("local", resource.TypeExecEnv, "dev-1"),
		PGID:   4242,
		Cmd:    "npm start",
		State:  HandleRunning,
		ExeEnv: "docker",
	}
	if err := s.PutHandle(h); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := s.GetHandle("h-1")
	if err != nil || got.PGID != 4242 || got.State != HandleRunning {
		t.Fatalf("get: %v %+v", err, got)
	}
	// death transition: explicit dead mark, never silently cleaned (spec §4.2)
	if err := s.MarkHandleDead("h-1", "exit 0"); err != nil {
		t.Fatalf("mark dead: %v", err)
	}
	got, _ = s.GetHandle("h-1")
	if got.State != HandleDead || got.ExitReason != "exit 0" {
		t.Fatalf("dead mark lost: %+v", got)
	}
	// list per env
	s.PutHandle(Handle{ID: "h-2", EnvID: h.EnvID, PGID: 5, State: HandleRunning})
	hs, err := s.ListHandles(h.EnvID)
	if err != nil || len(hs) != 2 {
		t.Fatalf("list: %v len=%d", err, len(hs))
	}
}

func TestHandleSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "test.db")
	s, _ := Open(db)
	h := Handle{ID: "h-1", PGID: 9, State: HandleRunning}
	s.PutHandle(h)
	s.Close()

	s2, err := Open(db)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	got, err := s2.GetHandle("h-1")
	if err != nil || got.PGID != 9 {
		t.Fatalf("handle lost across restart: %v %+v", err, got)
	}
}

func TestListAllHandles(t *testing.T) {
	s := newTestStore(t)
	e1 := resource.NewResourceID("local", resource.TypeExecEnv, "dev-1")
	e2 := resource.NewResourceID("local", resource.TypeExecEnv, "dev-2")
	s.PutHandle(Handle{ID: "h-1", EnvID: e1, PGID: 1, State: HandleRunning})
	s.PutHandle(Handle{ID: "h-2", EnvID: e2, PGID: 2, State: HandleDead, ExitReason: "exited(0)"})
	all, err := s.ListAllHandles()
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("want 2 rows across envs, got %d", len(all))
	}
	if all[0].EnvID == "" {
		t.Fatalf("EnvID not populated")
	}
}

func TestValidHandleID(t *testing.T) {
	accept := []string{
		"8f0c1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f", // docker exec id (64 hex)
		"shell:sh-1732945123000123456",
		"bld-7k3m2xq9ab",
	}
	for _, id := range accept {
		if !ValidHandleID(id) {
			t.Errorf("want accept %q", id)
		}
	}
	reject := []string{
		"", "shell:", "shell:SH-1", "shell:../x", // bad shell grammar
		"bld-", "bld-UPPER", // bad bld grammar
		"../../workspace/secret", // path traversal
		"8f0c",                   // truncated exec id
		"exe:/etc/passwd",        // other prefix
		"h-1",                    // legacy test id
	}
	for _, id := range reject {
		if ValidHandleID(id) {
			t.Errorf("want reject %q", id)
		}
	}
	if !IsShellHandle("shell:sh-1") || IsShellHandle("bld-7k3m2xq9ab") {
		t.Errorf("IsShellHandle routing wrong")
	}
}

func TestTerminalStickinessVsLateRunningWrite(t *testing.T) {
	// early-verdict ordering (operator ruling ㊼): verdict first (PutHandleDead
	// placeholder), then the spawn's running write — the state must stay dead,
	// only metadata enriches. No wall-clock comparison anywhere: causality is
	// the terminal row already existing.
	s := newTestStore(t)
	if err := s.PutHandleDead("h-stick", "exit_unknown"); err != nil {
		t.Fatalf("PutHandleDead: %v", err)
	}
	if err := s.PutHandle(Handle{ID: "h-stick", EnvID: "m:exec_env:x", PGID: 7,
		Cmd: "sleep 9", State: HandleRunning, ExeEnv: "companion"}); err != nil {
		t.Fatalf("late running PutHandle: %v", err)
	}
	h, err := s.GetHandle("h-stick")
	if err != nil {
		t.Fatalf("GetHandle: %v", err)
	}
	if h.State != HandleDead || h.ExitReason != "exit_unknown" {
		t.Fatalf("terminal not sticky: %s/%s", h.State, h.ExitReason)
	}
	if h.PGID != 7 || h.Cmd != "sleep 9" {
		t.Fatalf("metadata not enriched: pgid=%d cmd=%q", h.PGID, h.Cmd)
	}

	// normal order untouched: running first, dead verdict later — flips fine
	if err := s.PutHandle(Handle{ID: "h-normal", EnvID: "m:exec_env:x", PGID: 8,
		Cmd: "sleep 9", State: HandleRunning, ExeEnv: "docker"}); err != nil {
		t.Fatalf("normal PutHandle: %v", err)
	}
	if err := s.MarkHandleDead("h-normal", "exited(0)"); err != nil {
		t.Fatalf("MarkHandleDead: %v", err)
	}
	if h, _ := s.GetHandle("h-normal"); h.State != HandleDead {
		t.Fatalf("normal death flow broken: %s", h.State)
	}

	// double verdict: first row stands (INSERT OR IGNORE loses the second)
	if err := s.PutHandleDead("h-stick", "exited(7)"); err != nil {
		t.Fatalf("second verdict: %v", err)
	}
	if h, _ := s.GetHandle("h-stick"); h.ExitReason != "exit_unknown" {
		t.Fatalf("double verdict overwrote: %s", h.ExitReason)
	}
}
