package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/container"
	"github.com/hs3434/agent-sandbox/pkg/resource"
)

// Early-death latch regression (2026-12-24 prod finding): a companion push
// verdict can land while the spawn RPC is still in flight — before the
// write-ahead PutHandle. The old unknown-handle branch audited "(unrecorded)"
// and DROPPED the verdict, leaving a stale-running row that only a later
// reconcile flipped. The latch holds it; the spawn path's consume drains it,
// so the row is born dead and the very first async_read tells the truth.

// earlyDeathBackend fires the death hook BEFORE ExecAsync returns — the
// concurrent-push race shape, deterministic in one goroutine. The hook is
// wired by the test at construction (the compose-time ruling: hook wiring
// lives at New(), not on the spawn path).
type earlyDeathBackend struct {
	*fakeBackend
	deadFn func(handleID, terminal string)
}

func (e *earlyDeathBackend) Exec(_ context.Context, _ resource.ResourceID, _ string, _ ...container.ExecOptions) (container.ExecResult, error) {
	return container.ExecResult{}, nil
}

// Kill completes the asyncExecFace; ReconcileLedger marks the stub as a
// companion-axis backend (exeEnv routing in ShellExec's async branch reads
// this face's presence).
func (e *earlyDeathBackend) Kill(_ context.Context, _ resource.ResourceID, _ int) error { return nil }

func (e *earlyDeathBackend) ReconcileLedger(_ context.Context) ([]map[string]any, error) {
	return nil, nil
}

func (e *earlyDeathBackend) ExecAsync(_ context.Context, id resource.ResourceID, _ string) (*container.Handle, error) {
	h := &container.Handle{ID: "cp-early-death-1", EnvID: id, PGID: 4242, Cmd: "sleep 90", State: container.HandleRunning}
	if e.deadFn != nil {
		e.deadFn(h.ID, "exit_unknown") // verdict beats the RPC return + PutHandle
	}
	return h, nil
}

func TestEarlyDeathVerdictLatchedIntoBornDeadRow(t *testing.T) {
	h := newHarness(t)
	eb := &earlyDeathBackend{fakeBackend: h.fb}
	eb.deadFn = h.orch.markHandleDead // compose-time wiring (hook at construction)
	h.orch.backends["loop"] = eb

	res, err := h.orch.ShellExec(context.Background(), "loop", "", true, 0, "sleep 90")
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	hid, _ := res["handle_id"].(string)
	if hid != "cp-early-death-1" {
		t.Fatalf("handle id = %q", hid)
	}

	// POSITIVE arm: the row is born DEAD — the first read tells the truth,
	// no running flicker, no waiting for a reconcile pass.
	row, err := h.st.GetHandle(hid)
	if err != nil {
		t.Fatalf("get handle: %v", err)
	}
	if row.State != "dead" {
		t.Fatalf("early-death row = %s (%s), want dead — verdict was dropped, not latched", row.State, row.ExitReason)
	}
	if row.ExitReason != "exit_unknown" {
		t.Fatalf("exit_reason = %q, want exit_unknown", row.ExitReason)
	}
	// the latch path itself must have fired (anti-vacuity: proves the fix
	// ran, not some coincidence of ordering)
	evs, _ := h.bus.Query(audit.Query{Limit: 200})
	latchApplied := false
	for _, e := range evs {
		if e.Action == "early-death latch applied" && strings.Contains(e.Detail, hid) {
			latchApplied = true
		}
	}
	if !latchApplied {
		t.Fatal("no 'early-death latch applied' audit — latch did not participate")
	}
}

// spawnOnlyBackend: a HEALTHY spawn — no verdict, ever.
type spawnOnlyBackend struct{ *fakeBackend }

func (s *spawnOnlyBackend) Exec(_ context.Context, _ resource.ResourceID, _ string, _ ...container.ExecOptions) (container.ExecResult, error) {
	return container.ExecResult{}, nil
}

func (s *spawnOnlyBackend) Kill(_ context.Context, _ resource.ResourceID, _ int) error { return nil }

func (s *spawnOnlyBackend) ReconcileLedger(_ context.Context) ([]map[string]any, error) {
	return nil, nil
}

func (s *spawnOnlyBackend) ExecAsync(_ context.Context, id resource.ResourceID, _ string) (*container.Handle, error) {
	return &container.Handle{ID: "cp-healthy-1", EnvID: id, PGID: 4243, Cmd: "sleep 90", State: container.HandleRunning}, nil
}

func TestHealthySpawnUnaffectedByLatch(t *testing.T) {
	h := newHarness(t)
	h.orch.backends["loop"] = &spawnOnlyBackend{fakeBackend: h.fb}

	// NEGATIVE arm (anti-vacuity pair, same surface): without an early
	// verdict the row must stay RUNNING — the latch drain must be a no-op,
	// never a false death on a healthy spawn.
	res, err := h.orch.ShellExec(context.Background(), "loop", "", true, 0, "sleep 90")
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	hid, _ := res["handle_id"].(string)
	row, err := h.st.GetHandle(hid)
	if err != nil {
		t.Fatalf("get handle: %v", err)
	}
	if row.State != "running" {
		t.Fatalf("healthy row = %s (%s), want running — the latch leaked a false death", row.State, row.ExitReason)
	}
	// and no latch events for this id
	evs, _ := h.bus.Query(audit.Query{Limit: 200})
	for _, e := range evs {
		if strings.Contains(e.Detail, hid) && strings.Contains(e.Detail, "latch") {
			t.Fatalf("latch event on a healthy spawn: %s", e.Detail)
		}
	}
}
