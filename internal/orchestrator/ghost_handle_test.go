package orchestrator

import (
	"context"
	"testing"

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
