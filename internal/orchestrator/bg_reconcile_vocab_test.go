package orchestrator

import (
	"context"
	"testing"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/store"
)

// backgroundReconcilePass vocabulary regression (2026-12-25 prod-test F5):
// the pass skipped machines whose CompanionState() was "parked" or
// "connected" — but "connected" is NOT in the CompanionState vocabulary
// (active|stale|down|parked|absent). A healthy active machine matched
// nothing, so the 2-min tick flipped its running companion rows offline
// (observed as rows_offline "(events bridge down)" on a live machine right
// after machine_connect). A stale handler (old proto, in for a deployer
// swap) still answers the channel — its rows are alive too.

type compStateBackend struct {
	*fakeBackend
	state string
}

func (c *compStateBackend) CompanionState() string { return c.state }

func TestBackgroundReconcileSkipsHealthyCompanionStates(t *testing.T) {
	// POSITIVE arms: active and stale machines keep their running rows.
	for _, st := range []string{"active", "stale"} {
		orch, _ := newSessionHarness(t)
		orch.backends["m2"] = &compStateBackend{fakeBackend: newFake(), state: st}
		h := store.Handle{ID: "cp-bg-" + st, EnvID: "local:exec_env:m2", PGID: 42, Cmd: "x",
			State: store.HandleRunning, ExeEnv: "companion", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
		if err := orch.store.PutHandle(h); err != nil {
			t.Fatalf("put: %v", err)
		}
		orch.backgroundReconcilePass()
		row, err := orch.store.GetHandle("cp-bg-" + st)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if row.State != store.HandleRunning {
			t.Fatalf("state=%s machine: running row flipped to %s — the pass must not freeze a live bridge", st, row.State)
		}
	}
}

func TestBackgroundReconcileFreezesDownCompanion(t *testing.T) {
	// NEGATIVE arm (anti-vacuity pair, same surface): a down machine's
	// running rows MUST flip offline — if the guard swallowed everything
	// the pass would be a no-op and bridge-down rows would lie "running".
	orch, _ := newSessionHarness(t)
	orch.backends["m2"] = &compStateBackend{fakeBackend: newFake(), state: "down"}
	h := store.Handle{ID: "cp-bg-down-row", EnvID: "local:exec_env:m2", PGID: 42, Cmd: "x",
		State: store.HandleRunning, ExeEnv: "companion", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := orch.store.PutHandle(h); err != nil {
		t.Fatalf("put: %v", err)
	}
	orch.backgroundReconcilePass()
	row, err := orch.store.GetHandle("cp-bg-down-row")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if row.State != store.HandleOffline {
		t.Fatalf("down machine: row = %s, want offline (bridge-down must freeze truth)", row.State)
	}
	_ = context.Background() // context is used by the fake surface
}
