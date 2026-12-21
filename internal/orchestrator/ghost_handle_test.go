package orchestrator

import (
	"context"
	"testing"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/container"
	"github.com/hs3434/agent-sandbox/pkg/resource"
)

// Ghost-handle regression (2026-12-18): a malformed backend reply used to
// reach the write-ahead ledger as a row with id "" and pgid 0 — a handle
// "running" forever that no async_read/async_kill could address. The
// orchestrator is the last line: it must refuse to ledger an unusable
// handle, whatever the backend handed up.

// ghostBackend answers ExecAsync with a poison handle (empty id, pgid 0).
type ghostBackend struct{ *fakeBackend }

func (g *ghostBackend) Exec(_ context.Context, _ resource.ResourceID, _ string, _ ...container.ExecOptions) (container.ExecResult, error) {
	return container.ExecResult{}, nil
}

func (g *ghostBackend) ExecAsync(_ context.Context, id resource.ResourceID, _ string) (*container.Handle, error) {
	return &container.Handle{ID: "", EnvID: id, PGID: 0, State: container.HandleRunning}, nil
}

func (g *ghostBackend) Kill(_ context.Context, _ resource.ResourceID, _ int) error { return nil }

func TestExecAsyncRefusesToLedgerGhostHandle(t *testing.T) {
	h := newHarness(t)
	h.orch.backends["loop"] = &ghostBackend{fakeBackend: h.fb}
	_, err := h.orch.ShellExec(context.Background(), "loop", "", true, 0, "echo hi")
	if err == nil {
		t.Fatal("ghost handle must be refused, not ledgered")
	}
	// the poison row must NOT exist in the ledger
	rows, err := h.st.ListHandles(resource.ResourceID(""))
	if err != nil {
		t.Fatalf("list handles: %v", err)
	}
	for _, r := range rows {
		if r.ID == "" {
			t.Fatalf("ghost row (empty id) found in ledger: %+v", r)
		}
	}
}

// nilBackend returns (nil, nil) — the belt guard must catch that too.
type nilBackend struct{ *fakeBackend }

func (n *nilBackend) Exec(_ context.Context, _ resource.ResourceID, _ string, _ ...container.ExecOptions) (container.ExecResult, error) {
	return container.ExecResult{}, nil
}

func (n *nilBackend) ExecAsync(_ context.Context, _ resource.ResourceID, _ string) (*container.Handle, error) {
	return nil, nil
}

func (n *nilBackend) Kill(_ context.Context, _ resource.ResourceID, _ int) error { return nil }

func TestExecAsyncRefusesNilHandle(t *testing.T) {
	h := newHarness(t)
	h.orch.backends["loop"] = &nilBackend{fakeBackend: h.fb}
	_, err := h.orch.ShellExec(context.Background(), "loop", "", true, 0, "echo hi")
	if err == nil {
		t.Fatal("(nil, nil) handle must be refused")
	}
}

// ledger-keeper: a healthy handle still lands, with its real identity.
type goodBackend struct{ *fakeBackend }

func (g *goodBackend) Exec(_ context.Context, _ resource.ResourceID, _ string, _ ...container.ExecOptions) (container.ExecResult, error) {
	return container.ExecResult{}, nil
}

func (g *goodBackend) ExecAsync(_ context.Context, id resource.ResourceID, cmd string) (*container.Handle, error) {
	return &container.Handle{ID: "cp-healthy", EnvID: id, PGID: 4321, Cmd: cmd, State: container.HandleRunning}, nil
}

func (g *goodBackend) Kill(_ context.Context, _ resource.ResourceID, _ int) error { return nil }

func TestExecAsyncLedgersHealthyHandle(t *testing.T) {
	h := newHarness(t)
	h.orch.backends["loop"] = &goodBackend{fakeBackend: h.fb}
	out, err := h.orch.ShellExec(context.Background(), "loop", "", true, 0, "echo hi")
	if err != nil {
		t.Fatalf("healthy async exec must pass: %v", err)
	}
	if out["handle_id"] != "cp-healthy" {
		t.Fatalf("handle id mismatch: %v", out)
	}
	row, err := h.st.GetHandle("cp-healthy")
	if err != nil || row == nil {
		t.Fatalf("healthy handle missing from ledger: %v %v", row, err)
	}
	if row.PGID != 4321 {
		t.Fatalf("pgid lost in write-ahead: %+v", row)
	}
}

// stateBackend is a fakeBackend whose live-truth probe is scripted: the
// status reconciler reads this instead of a real docker daemon.
type stateBackend struct {
	*fakeBackend
	state string // "running" / "exited" / "missing"
}

func (s *stateBackend) ContainerState(_ context.Context, _ resource.ResourceID) string {
	return s.state
}

// TestStatusReconcilesOutOfBandDeath pins the §4.3 honesty rule found live
// 2026-12-21: `docker kill` (or OOM, or a host reboot) never announces
// itself, so the registry row kept saying "running" forever. Status must
// probe daemon truth, correct the ledger, and say so in events.
func TestStatusReconcilesOutOfBandDeath(t *testing.T) {
	h := newHarness(t)
	sb := &stateBackend{fakeBackend: h.fb, state: "running"}
	h.orch.backends["loop"] = sb
	if _, err := h.orch.Create(context.Background(), CreateOpts{Name: "loop"}); err != nil {
		t.Fatalf("create: %v", err)
	}

	// truth says the body died while nobody was looking
	sb.state = "exited"
	st, err := h.orch.Status(context.Background())
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if got := st["docker"].(map[string]any)["loop"].(map[string]any)["status"]; got != "stopped" {
		t.Fatalf("status after out-of-band death = %q, want stopped (honest)", got)
	}
	// ledger corrected (not just display: the next status must agree)
	m, err := h.st.GetByName("local", resource.TypeExecEnv, "loop")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if m.Status != resource.StatusStopped {
		t.Fatalf("registry status = %q, want stopped", m.Status)
	}
	// death announced in the audit stream (the piggyback channel agents read)
	rows, err := h.bus.Query(audit.Query{Limit: 50})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	found := false
	for _, e := range rows {
		if e.Action == "body_died" && e.ResourceID == m.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("body_died event not emitted")
	}

	// idempotence: second status must not re-fire the event
	before, _ := h.bus.Query(audit.Query{Limit: 50})
	if _, err := h.orch.Status(context.Background()); err != nil {
		t.Fatalf("status 2: %v", err)
	}
	after, _ := h.bus.Query(audit.Query{Limit: 50})
	if len(after) != len(before) {
		t.Fatalf("event re-fired on second status: %d → %d", len(before), len(after))
	}

	// missing body (out-of-band remove) → error, same chain
	sb.state = "missing"
	st, _ = h.orch.Status(context.Background())
	if got := st["docker"].(map[string]any)["loop"].(map[string]any)["status"]; got != "error" {
		t.Fatalf("status after body loss = %q, want error", got)
	}
}

// TestStatusAcceptsRunningTruth pins the no-false-alarm side: when daemon
// truth agrees with the ledger, nothing is rewritten and nothing is emitted.
func TestStatusAcceptsRunningTruth(t *testing.T) {
	h := newHarness(t)
	sb := &stateBackend{fakeBackend: h.fb, state: "running"}
	h.orch.backends["loop"] = sb
	if _, err := h.orch.Create(context.Background(), CreateOpts{Name: "loop"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	before, _ := h.bus.Query(audit.Query{Limit: 50})
	if _, err := h.orch.Status(context.Background()); err != nil {
		t.Fatalf("status: %v", err)
	}
	after, _ := h.bus.Query(audit.Query{Limit: 50})
	if len(after) != len(before) {
		t.Fatalf("false alarm emitted: %d → %d events", len(before), len(after))
	}
	m, _ := h.st.GetByName("local", resource.TypeExecEnv, "loop")
	if m.Status != resource.StatusRunning {
		t.Fatalf("healthy body status rewritten to %q", m.Status)
	}
}

// logsBackend adds the Logs face to a fakeBackend with scripted output —
// the inspect-tail path reads PID-1 console through this.
type logsBackend struct {
	*fakeBackend
	logText string
}

func (l *logsBackend) Logs(_ context.Context, _ resource.ResourceID, tail int) (string, error) {
	lines := []string{"line-1", "line-2", "line-3", "line-4"}
	if tail > 0 && tail < len(lines) {
		lines = lines[len(lines)-tail:]
	}
	out := ""
	for _, ln := range lines {
		out += ln + "\n"
	}
	return out, nil
}

// TestInspectLogTail pins the observation half of the death story:
// body_died tells the agent THAT the body died; Inspect(tail=N) answers
// WHY with the PID-1 console tail. tail=0 stays log-free (shallow
// inspect is the cheap default); tail>0 includes the logs key.
func TestInspectLogTail(t *testing.T) {
	h := newHarness(t)
	lb := &logsBackend{fakeBackend: h.fb, logText: ""}
	h.orch.backends["loop"] = lb
	if _, err := h.orch.Create(context.Background(), CreateOpts{Name: "loop"}); err != nil {
		t.Fatalf("create: %v", err)
	}

	// tail=0: no logs key (shallow default — no surprise cost)
	ins, err := h.orch.Inspect(context.Background(), "loop", 0)
	if err != nil {
		t.Fatalf("inspect shallow: %v", err)
	}
	if _, has := ins["logs"]; has {
		t.Fatal("tail=0 must not include logs")
	}

	// tail=2: last two lines only
	ins, err = h.orch.Inspect(context.Background(), "loop", 2)
	if err != nil {
		t.Fatalf("inspect tail: %v", err)
	}
	logs, ok := ins["logs"].(string)
	if !ok || logs != "line-3\nline-4\n" {
		t.Fatalf("tail=2 logs = %q, want last two lines", logs)
	}
}
