package orchestrator

import (
	"path/filepath"
	"testing"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/store"
)

// Restart-test regression (2026-12-25): the companion death hook was wired
// only on the lazy spawn path. After a daemon restart a PRE-EXISTING
// companion row's death push had no subscriber: async_kill killed the
// process, the companion pushed, nobody home — the ledger row stayed
// running. New() must wire every named backend at construction and HotAdd
// must wire hot-reloaded machines.

type deadHookStub struct {
	fn func(handleID, terminal string)
}

func (d *deadHookStub) SetHandleDeadHook(fn func(handleID, terminal string)) { d.fn = fn }

func TestNamedBackendDeadHookWiredAtConstruction(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sink, err := audit.OpenSQLite(filepath.Join(dir, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	stub := &deadHookStub{}
	_, err = New(Deps{
		Store: st, Audit: audit.NewBus(sink), Backend: fakeAdapter{newFake()},
		Backends: map[string]any{"win": stub}, WorkHome: dir, Tenant: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	if stub.fn == nil {
		t.Fatal("named backend's death hook must be wired at construction")
	}
}

func TestHotAddWiresDeathHook(t *testing.T) {
	h := newHarness(t)
	stub := &deadHookStub{}
	h.orch.HotAdd("win2", stub)
	if stub.fn == nil {
		t.Fatal("HotAdd must wire the death hook for hot-reloaded machines")
	}
	// masking (nil) must not panic
	h.orch.HotAdd("win2", nil)
}
