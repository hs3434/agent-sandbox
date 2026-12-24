package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/hs3434/agent-sandbox/internal/config"
	"github.com/hs3434/agent-sandbox/internal/deploy"
	"github.com/hs3434/agent-sandbox/pkg/remote"
)

// Config hot-reload (2026-12-18, the "default answer" of the machine_connect
// P1 reservation — AD-026): SIGHUP re-reads sandbox.yaml and reconciles the
// ssh-axis machine set in place. Zero new tools: the config surface stays
// the only registration port ("machines are asset addresses, declaration is
// registration"); the operator edits the file, the daemon adapts without a
// restart — sessions, async handles, and the docker axis are untouched.
//
// Reconcile semantics (honest-diff):
//   added    → connect + arm deployer (identical to the boot wiring)
//   removed  → Disconnect (master torn down, machine unknown to new calls);
//              the remote companion installation stays in ~/.sandboxd-server
//              and is re-adopted on re-declare (probe→adopt, D-44) — only
//              reported, never destroyed (same philosophy as reconcile)
//   changed  → Disconnect + Connect under the same name (host/port/key/os
//              edits): the declared identity changed, so the old connection
//              is not who it says it is anymore
//   unchanged → untouched (idempotent — a reload with no diff is a no-op)
//
// Reload failures keep the CURRENT config in charge: a broken sandbox.yaml
// logs the parse error and leaves the running set alone (a config typo
// must never take the daemon's machines down).

// startHotReload wires SIGHUP to reloadPass. One instance, daemon lifetime.
func startHotReload(cfgPath string, m *machineSupervisor) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	go func() {
		for range ch {
			if err := m.reloadPass(cfgPath); err != nil {
				log.Printf("hot-reload: %v (current config stays in charge)", err)
			}
		}
	}()
	log.Printf("hot-reload: armed (SIGHUP → re-read %s)", cfgPath)
}

// machineSupervisor owns the ssh-axis machine set. The boot wiring builds
// it once; SIGHUP passes drive it in place. The map is shared with the
// orchestrator by reference (namedBackendsAsAny hands out the same
// pointers), so pass results are visible to every tool call immediately.
type machineSupervisor struct {
	mu        sync.Mutex // guards backends (reloadPass writes, status/sweeps read — map races are fatal, 2026-12-23 review)
	remoteBe  *remote.Backend
	backends  map[string]*remoteMachine
	auditRow  func(row deploy.AuditRow)
	seed      func(name string)         // orchestrator idle-clock seed (wired after New; nil-safe)
	hotAdd    func(name string, be any) // orchestrator routing-view registration (hot machines)
	hotRemove func(name string)         // orchestrator routing-view mask (removed machines)
	freeze    func(name string)         // orchestrator ledger freeze: the machine left the declaration — its rows are truth-unknowable (offline)
}

// view returns the backends map under lock (callers must NOT retain the map
// beyond the call — copy or re-lock for iteration).
func (m *machineSupervisor) view() map[string]*remoteMachine {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.backends
}

// reloadPass re-reads the config and reconciles the machine set. The
// added-machine wiring is identical to boot (connect → StartCompanion →
// capture-retention handshake → ArmDeployer → boot-scan goroutine), so a
// machine that arrives mid-flight behaves exactly like one declared at
// startup — no second code path to trust.
func (m *machineSupervisor) reloadPass(cfgPath string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("config parse failed: %w", err)
	}
	// capture-retention is a handshake knob (R3-1): a changed limit rides
	// every new companion connection; existing channels keep theirs until
	// the next reconnect — honest, eventually-consistent.
	retention := cfg.ResolveCaptureRetention()

	m.mu.Lock()
	defer m.mu.Unlock()
	added, removed := 0, 0
	// removed: in the running set but no longer declared
	for name := range m.backends {
		if _, stillDeclared := cfg.Machines[name]; stillDeclared {
			continue
		}
		m.remoteBe.Disconnect(name) // forget-path: registration dropped
		delete(m.backends, name)
		if m.hotRemove != nil {
			m.hotRemove(name) // mask the name in the orchestrator's routing view
		}
		if m.freeze != nil {
			m.freeze(name) // ruling 3 semantics: no declaration = no truth path = rows offline
		}
		removed++
		log.Printf("hot-reload: machine %q disconnected (declaration removed; remote companion left in place, re-declare re-deploys)", name)
	}
	// added + changed: walk the new declaration
	for name, mcfg := range cfg.Machines {
		prev, wasRunning := m.backends[name]
		if wasRunning {
			if oldT, _ := prev.be.TargetOf(name); oldT.Host == mcfg.Host &&
				int(oldT.Port) == mcfg.Port && oldT.User == mcfg.User &&
				oldT.Key == mcfg.Key && oldT.OSType == mcfg.OSType {
				continue // unchanged — untouched (idempotent reload)
			}
			// changed identity: drop the old connection, fall through to
			// reconnect under the same name
			m.remoteBe.Disconnect(name)
			delete(m.backends, name)
			log.Printf("hot-reload: machine %q re-declared (host/port/key/os changed) — reconnecting", name)
		}
		t := remote.Target{Name: name, Host: mcfg.Host, Port: mcfg.Port,
			User: mcfg.User, Key: mcfg.Key, OSType: mcfg.OSType}
		if err := m.remoteBe.Connect(t); err != nil {
			log.Printf("hot-reload: machine %q connect failed (will retry lazily): %v", name, err)
		}
		m.remoteBe.SetControlPersist(name, cfg.ResolveControlPersist(cfg.ResolveMachineIdle()))
		if m.seed != nil {
			m.seed(name) // declaration-time idle clock (never-used machines age too)
		}
		rm := remoteMachine{be: m.remoteBe, name: name, axis: mcfg.Axis()}
		rm.StartCompanion("default")              // D-18 owner id
		rm.cc.SetCaptureRetentionHours(retention) // D-38 knob delivery
		rm.autoDeploy = mcfg.AutoDeploy()         // D-42 per-machine opt-out
		rm.ArmDeployer(m.auditRow)
		m.backends[name] = &rm
		// routing visibility (review round): the orchestrator's boot
		// snapshot never mutates — hot machines register in its hot layer
		// so work routing + status see them
		if m.hotAdd != nil {
			m.hotAdd(name, &rm)
		}
		added++
		if wasRunning {
			added-- // re-declare is not an addition — count honesty
			log.Printf("hot-reload: machine %q reconnected under new declaration", name)
		} else {
			go func(name string, rm *remoteMachine) {
				if err := rm.EnsureDeployed(context.Background(), deploy.TriggerBoot); err != nil {
					log.Printf("deploy %q: %v (lazy fallback armed)", name, err)
				}
			}(name, &rm)
		}
	}
	log.Printf("hot-reload: machines added=%d removed=%d total=%d", added, removed, len(m.backends))
	return nil
}
