package orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/container"
	"github.com/hs3434/agent-sandbox/pkg/resource"
)

// Early-verdict regression (2026-12-24 prod finding, operator ruling ㊼
// no-latch design): a companion push verdict can land while the spawn RPC is
// still in flight — before the write-ahead PutHandle. The verdict now writes
// a terminal placeholder row immediately (PutHandleDead); the spawn path's
// later PutHandle enriches the row while the dead state sticks. No in-memory
// queue, no wall-clock comparison — causality is the row's terminal
// stickiness (daemon/platform clocks drift; a timestamp race would reinvent
// the bug on every skew).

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

func (e *earlyDeathBackend) Kill(_ context.Context, _ resource.ResourceID, _ int) error { return nil }

// ReconcileLedger marks the stub as a companion-axis backend (exeEnv
// routing in ShellExec's async branch reads this face's presence).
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

func TestEarlyVerdictWritesBornDeadRow(t *testing.T) {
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

	// POSITIVE arm: the row is born DEAD with full spawn metadata — the
	// placeholder row got enriched by the write-ahead PutHandle without a
	// running flicker, and the very first read tells the truth.
	row, err := h.st.GetHandle(hid)
	if err != nil {
		t.Fatalf("get handle: %v", err)
	}
	if row.State != "dead" {
		t.Fatalf("early-verdict row = %s (%s), want dead — the running write overwrote the verdict", row.State, row.ExitReason)
	}
	if row.ExitReason != "exit_unknown" {
		t.Fatalf("exit_reason = %q, want exit_unknown", row.ExitReason)
	}
	if row.PGID != 4242 || row.Cmd != "sleep 90" || row.ExeEnv != "companion" {
		t.Fatalf("placeholder row not enriched: pgid=%d cmd=%q backend=%q", row.PGID, row.Cmd, row.ExeEnv)
	}
	// the early-verdict path itself must have fired (anti-vacuity: proves
	// the fix ran, not some coincidence of ordering)
	evs, _ := h.bus.Query(audit.Query{Limit: 200})
	fired := false
	for _, e := range evs {
		if e.Action == "handle dead (early verdict, row pending)" && strings.Contains(e.Detail, hid) {
			fired = true
		}
	}
	if !fired {
		t.Fatal("no 'early verdict, row pending' audit — the early path did not participate")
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

func TestHealthySpawnUnaffectedByEarlyVerdictPath(t *testing.T) {
	h := newHarness(t)
	h.orch.backends["loop"] = &spawnOnlyBackend{fakeBackend: h.fb}

	// NEGATIVE arm (anti-vacuity pair, same surface): without an early
	// verdict the row must be a normal RUNNING row — the early path must be
	// a no-op, never a false death on a healthy spawn.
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
		t.Fatalf("healthy row = %s (%s), want running — the early path leaked a false death", row.State, row.ExitReason)
	}
	// and no early-verdict events for this id
	evs, _ := h.bus.Query(audit.Query{Limit: 200})
	for _, e := range evs {
		if strings.Contains(e.Detail, hid) && strings.Contains(e.Action, "early verdict") {
			t.Fatalf("early-verdict event on a healthy spawn: %s", e.Detail)
		}
	}
}
