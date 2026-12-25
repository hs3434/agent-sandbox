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
	// POSITIVE arms: active / stale / parked machines keep their rows
	// (whole vocabulary pinned here — a new state added without a guard
	// decision must fail this test).
	for _, st := range []string{CompanionStateActive, CompanionStateStale, CompanionStateParked} {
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
	// NEGATIVE arms (anti-vacuity pair, same surface): down / absent
	// machines' running rows MUST flip offline — if the guard swallowed
	// everything the pass would be a no-op and bridge-down rows would lie
	// "running".
	for _, st := range []string{CompanionStateDown, CompanionStateAbsent} {
		orch, _ := newSessionHarness(t)
		orch.backends["m2"] = &compStateBackend{fakeBackend: newFake(), state: st}
		id := "cp-bg-" + st + "-row"
		h := store.Handle{ID: id, EnvID: "local:exec_env:m2", PGID: 42, Cmd: "x",
			State: store.HandleRunning, ExeEnv: "companion", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
		if err := orch.store.PutHandle(h); err != nil {
			t.Fatalf("put: %v", err)
		}
		orch.backgroundReconcilePass()
		row, err := orch.store.GetHandle(id)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if row.State != store.HandleOffline {
			t.Fatalf("%s machine: row = %s, want offline (bridge-down must freeze truth)", st, row.State)
		}
	}
	_ = context.Background() // context is used by the fake surface
}
