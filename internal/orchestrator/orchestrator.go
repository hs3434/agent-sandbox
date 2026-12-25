// Package orchestrator composes the control plane: registry (store) + audit +
// backend into lifecycle operations — create (with same-name self-healing),
// remove (workdir-preserving), and startup reconcile (spec §3.1/§7.2).
//
// Every lifecycle op runs under the per-env arbitration lock (409 conflict,
// never queued); audit records each transition; the workdir invariant
// (work_home/<name>) makes self-healing a naming-system side effect.
package orchestrator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/backend"
	"github.com/hs3434/agent-sandbox/pkg/container"
	"github.com/hs3434/agent-sandbox/pkg/resource"
	"github.com/hs3434/agent-sandbox/pkg/store"
)

// DefaultImage is the fallback body when the agent doesn't name one (I6:
// declaration surface; sandbox.yaml overrides in m4).
const DefaultImage = "busybox:latest"

// lifecycleOps is the backend subset the orchestrator drives.
type lifecycleOps interface {
	Create(ctx context.Context, name string, spec resource.ExecEnvSpec) (*resource.Meta, error)
	Remove(ctx context.Context, id resource.ResourceID, purge bool) error
}

// machineConnFace is the orchestrator's view of the ssh machine connection
// face (cmd/sandboxd machineConnAdapter): connect = explicit reconnect
// (machine_connect tool), disconnect = park (machine_disconnect + idle
// sweep), Declared = the sandbox.yaml machine names.
type machineConnFace interface {
	Connect(ctx context.Context, machine string) (string, error)
	Disconnect(machine string) error
	Declared() []string
}

// Deps wires the orchestrator (composition happens in cmd/sandboxd, I3).
type Deps struct {
	Store    *store.Store
	Audit    *audit.Bus
	Backend  lifecycleOps
	Backends map[string]any // named machines (ssh) — target selectors, AD-026
	// WorkHome is the daemon-local view: every os.* operation the
	// orchestrator performs (revive probe, capture sweep, capture read)
	// happens here (§13.1).
	WorkHome string
	// WorkHomeHost is the host view of the same tree, used solely for
	// WorkdirFor display (tool responses tell the agent where files live
	// from the docker-host perspective). Empty = WorkHome (bare metal).
	WorkHomeHost string
	Tenant       string
	ExecTimeout  time.Duration            // user-configurable (I6 layer 1)
	ImageLister  func() ([]string, error) // docker images (container_images tool)
	// CaptureRetentionHours bounds the docker-axis capture sweep (task
	// 472d263d, D-38). 0 = 24h default; negative already rejected at
	// config.Validate.
	CaptureRetentionHours int
	// AuditRetentionDays bounds the audit ledger (2026-12-18). 0 = keep
	// forever (the default — deletion of the accountability record is an
	// explicit operator declaration, never automatic); negative already
	// rejected at config.Validate.
	AuditRetentionDays int
	// EnsureDeployed is the unattended-deploy hook (task e2994cbd, D-42):
	// called before async exec on a machine whose companion is absent or
	// stale. Nil = no deployer wired (all machines opted out) — the lazy
	// fallback then keeps the historical honest refusal.
	EnsureDeployed func(ctx context.Context, machine string, trigger string) error
	// MachineIdle is the idle-disconnect window (AD-041): machines untouched
	// for this long with nothing in flight are parked by the sweep. 0 =
	// sweep disabled (compose root always resolves it — 0 only in tests
	// that never armed the machine sweep).
	MachineIdle time.Duration
	// SessionIdle is the persistent-session idle-TTL (AD-041): sessions idle
	// this long (busy sessions never count) are closed and removed from
	// status. 0 = sweep disabled (tests only).
	SessionIdle time.Duration
	// MachineConn is the connect/disconnect face over the ssh machine
	// adapters (UnparkConnect / Disconnect). Nil = no ssh machines — the
	// sweeps and machine tools then answer "not declared".
	MachineConn interface {
		Connect(ctx context.Context, machine string) (string, error)
		Disconnect(machine string) error
		Declared() []string
	}
	// SweepInterval is the lifecycle heartbeat (session TTL / machine idle
	// / long-run notify passes, AD-041). 0 = 30s contract default; the
	// ticker mode shares one goroutine regardless of the value.
	SweepInterval time.Duration
}

// Orchestrator is the control-plane composition: one default backend (docker)
// plus named backends (ssh machines from sandbox.yaml, AD-026 selector
// semantics).
type Orchestrator struct {
	mu              sync.Mutex
	sessions        map[string]*sessionRecord
	sessCtx         context.Context // lives as long as the process; sessions outlive individual tool calls
	sessCtxCancel   context.CancelFunc
	store           *store.Store
	audit           *audit.Bus
	backend         lifecycleOps
	backends        map[string]any // machine name -> backend (ssh machines)
	workHome        string
	workHomeHost    string // host view, WorkdirFor display only (§13.1)
	tenant          string
	locks           *resource.Orchestrator
	defaultEnvName  string                                                   // follow-style default (dwelling ops switch)
	execTimeout     time.Duration                                            // I6: config override ?: 60s contract default
	imageLister     func() ([]string, error)                                 // docker image enumeration (nil = unsupported)
	captureHours    int                                                      // docker-axis capture sweep window (D-38, 0 = 24h)
	auditDays       int                                                      // audit ledger prune window (0 = keep forever — the default)
	ensureDeploy    func(ctx context.Context, machine, trigger string) error // unattended deploy hook (e2994cbd D-42; nil = none)
	sessionIdle     time.Duration                                            // session idle-TTL (AD-041; 0 = sweep disabled)
	machineIdle     time.Duration                                            // machine idle-disconnect window (AD-041; 0 = sweep disabled)
	machineConn     machineConnFace                                          // connect/disconnect face (nil = no ssh machines)
	machineUsed     map[string]time.Time                                     // machine idle clock: last work touch (AD-041); seeded at declaration so never-used machines age too
	machineInflight map[string]int                                           // blocking work in flight (bracketed by machineBusyEnter/Exit; async liveness is ledger-truth via machineRunningHandles)
	gates           map[string]*sync.RWMutex                                 // per-machine work gate: work ops R-lock, idle-disconnect W-lock (queue-then-wake, AD-041 ruling 2)
	notifiedMu      sync.Mutex                                               // notifiedHandles guard (sweep goroutine only, but tests race it)
	notifiedHandles map[string]time.Time                                     // handle_id → last long-run alert (≥30min spacing, AD-041 ruling 5)
	sweepInterval   time.Duration                                            // lifecycle heartbeat cadence (0 = 30s; config surface AD-041 revision)
	hotMu           sync.Mutex                                               // guards hotBackends (hot-reload added machines; the boot snapshot map never mutates)
	hotBackends     map[string]any                                           // machines added via hot-reload (read-merged after the boot snapshot; removed ones masked)
}

// New validates deps and returns the composed orchestrator.
func New(deps Deps) (*Orchestrator, error) {
	if deps.Store == nil || deps.Audit == nil || deps.Backend == nil {
		return nil, fmt.Errorf("store, audit and backend are required")
	}
	if deps.WorkHome == "" {
		return nil, fmt.Errorf("work_home is required (workdir invariant)")
	}
	if deps.Tenant == "" {
		deps.Tenant = "default"
	}
	if err := os.MkdirAll(deps.WorkHome, 0o755); err != nil {
		return nil, fmt.Errorf("work_home mkdir: %w", err)
	}
	timeout := deps.ExecTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	sessCtx, sessCancel := context.WithCancel(context.Background())
	o := &Orchestrator{
		store:           deps.Store,
		audit:           deps.Audit,
		backend:         deps.Backend,
		backends:        deps.Backends,
		workHome:        deps.WorkHome,
		workHomeHost:    deps.WorkHomeHost,
		tenant:          deps.Tenant,
		locks:           resource.NewOrchestrator(),
		execTimeout:     timeout,
		imageLister:     deps.ImageLister,
		captureHours:    deps.CaptureRetentionHours,
		auditDays:       deps.AuditRetentionDays,
		sessionIdle:     deps.SessionIdle,
		machineIdle:     deps.MachineIdle,
		machineConn:     deps.MachineConn,
		machineUsed:     map[string]time.Time{},
		machineInflight: map[string]int{},
		gates:           map[string]*sync.RWMutex{},
		notifiedHandles: map[string]time.Time{},
		sweepInterval:   deps.SweepInterval, ensureDeploy: deps.EnsureDeployed,
		sessCtx:       sessCtx,
		sessCtxCancel: sessCancel,
	}
	o.reconcileHandles(deps.Backend)
	// death hook wired ONCE at construction (2026-12-24 live find): the
	// spawn-path lazy wiring left a window where the boot re-anchored
	// reapers' verdicts went to a nil hook and vanished silently — the
	// ledger row stayed running forever even though the death-watch was
	// alive and judging (reaper fires on container kill after restart →
	// nobody home). o.markHandleDead is a bound method on the fully
	// constructed receiver: safe past this point, and spawn-path
	// SetHandleDeadHook calls become idempotent re-writes of the same fn.
	if be, ok := deps.Backend.(interface {
		SetHandleDeadHook(func(handleID string, terminal string))
	}); ok {
		be.SetHandleDeadHook(o.markHandleDead)
	}
	// Companion machines get the same construction-time wiring (2026-12-25
	// restart test): they were wired only on the lazy spawn path, so after
	// a daemon restart a PRE-EXISTING companion row's death push had no
	// subscriber (async_kill killed the process, companion pushed, nobody
	// home — the row stayed running forever). Wire every named machine now;
	// hot-added machines are wired in HotAdd.
	for _, be := range deps.Backends {
		if hk, ok := be.(interface {
			SetHandleDeadHook(func(handleID string, terminal string))
		}); ok {
			hk.SetHandleDeadHook(o.markHandleDead)
		}
	}
	o.startCaptureSweep()
	o.startSessionSweep()
	o.startMachineIdleSweep()
	o.startAuditPrune()
	return o, nil
}

// startAuditPrune launches the audit-ledger prune (2026-12-18): boot +
// every 30min (same cadence as the capture sweep — one housekeeping
// heartbeat), events older than auditDays are deleted. Default-off:
// auditDays <= 0 means keep forever, and the loop still runs but prunes
// nothing — one code path, no special-casing at boot.
func (o *Orchestrator) startAuditPrune() {
	go func() {
		t := time.NewTicker(30 * time.Minute)
		defer t.Stop()
		for {
			o.auditPrunePass()
			select {
			case <-o.sessCtx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func (o *Orchestrator) auditPrunePass() {
	if o.auditDays <= 0 {
		return // keep forever is the default — deletion is opt-in only
	}
	sink, ok := o.audit.Sink().(*audit.SQLiteSink)
	if !ok {
		return // non-sqlite sink: no prune contract
	}
	n, err := sink.Prune(o.auditDays)
	if err != nil {
		o.auditEvent(resource.ResourceID("audit-prune"), "", "audit_prune_error", err.Error())
		return
	}
	if n > 0 {
		o.auditEvent(resource.ResourceID("audit-prune"), "", "audit_prune",
			fmt.Sprintf("deleted=%d window=%dd", n, o.auditDays))
	}
}

// ---- machine idle lifecycle (AD-041) ----

// machineSeed sets the idle clock for a machine at DECLARATION time (AD-041
// revision, self-review fix): a never-used machine must still age — "declared
// and never touched" is the idlest state there is, and the first-cut guard
// ("no touch record → skip") accidentally exempted such machines forever.
// Exported (compose path); hot-reload seeds via MachineSeed too.
func (o *Orchestrator) machineSeed(name string) {
	o.mu.Lock()
	o.machineUsed[name] = time.Now()
	if _, ok := o.gates[name]; !ok {
		o.gates[name] = &sync.RWMutex{}
	}
	o.mu.Unlock()
}

// MachineSeed is the exported compose-face of machineSeed.
func (o *Orchestrator) MachineSeed(name string) { o.machineSeed(name) }

// IDFor exposes the tenant-scoped env id for a machine name (compose-side
// wake hook bookkeeping).
func (o *Orchestrator) IDFor(name string) resource.ResourceID { return o.idFor(name) }

// Store exposes the ledger (compose-side wake hook: offline rows flip back
// to running when a work op wakes a parked machine).
func (o *Orchestrator) Store() *store.Store { return o.store }

// AuditEvent lets the compose side emit ledger-honesty events on the same
// bus the orchestrator uses (one audit voice, not two).
func (o *Orchestrator) AuditEvent(id resource.ResourceID, action, verb, detail string) {
	o.auditEvent(id, action, verb, detail)
}

// MachineGate exposes a machine's work gate (compose-side remote-liveness
// flips serialize against the sweep/reconcile through it).
func (o *Orchestrator) MachineGate(name string) *sync.RWMutex { return o.machineGate(name) }

// ReconcileMachine is the exported parked-wake reconcile (compose-side
// channel hooks run it on their own goroutine after a bridge recovery —
// synchronous call from the events goroutine would deadlock on the
// pump-routed reply).
func (o *Orchestrator) ReconcileMachine(ctx context.Context, machine string) {
	// bridge-up path: no re-deploy fallback (the bridge being up already
	// proves the daemon is alive — the manager is back)
	o.reconcileMachineRows(ctx, machine, nil)
}

// machineTouch records work activity on a machine (idle clock reset).
// Every machine-routing work op calls this; status NEVER does (ruling 3:
// observation must not wake the machine).
func (o *Orchestrator) machineTouch(name string) {
	o.mu.Lock()
	o.machineUsed[name] = time.Now()
	o.mu.Unlock()
}

// machineBusyEnter/machineBusyExit bracket BLOCKING work (blocking exec,
// session commands): the idle sweep skips machines with in-flight blocking
// work and only STARTS its idle clock when the work returns (ruling 2).
// ASYNC work is deliberately NOT counted here — its liveness is LEDGER
// truth (machineRunningHandles), which survives bracket bugs and control-
// plane restarts; a counting bracket for async would leak on every
// PutHandle failure path and pin the machine "busy" forever.
func (o *Orchestrator) machineBusyEnter(name string) {
	o.mu.Lock()
	o.machineInflight[name]++
	o.machineUsed[name] = time.Now() // busy time is not idle time
	o.mu.Unlock()
}

func (o *Orchestrator) machineBusyExit(name string) {
	o.mu.Lock()
	if o.machineInflight[name] > 0 {
		o.machineInflight[name]--
	}
	o.machineUsed[name] = time.Now() // idle clock starts when work RETURNS
	o.mu.Unlock()
}

// machineGate returns the machine's work gate (creating it lazily — the
// declaration seed usually made it already). Work ops hold the R-lock for
// the duration of the op; the idle sweep's disconnect takes the W-lock, so
// a disconnect WAITS for in-flight work instead of cutting under it, and a
// work op arriving mid-sweep queues behind the disconnect then self-heals
// via wakeForWork (queue-then-wake, AD-041 ruling 2).
func (o *Orchestrator) machineGate(name string) *sync.RWMutex {
	o.mu.Lock()
	defer o.mu.Unlock()
	g, ok := o.gates[name]
	if !ok {
		g = &sync.RWMutex{}
		o.gates[name] = g
	}
	return g
}

// MachineConnect is the machine_connect tool face (AD-041): explicit
// reconnection of a declared machine (parked → unparked + dial; thin →
// master rebuilt). Refreshes the idle clock. Unknown machines fail loudly.
func (o *Orchestrator) MachineConnect(ctx context.Context, machine string) (map[string]any, error) {
	if o.machineConn == nil {
		return nil, fmt.Errorf("no ssh machines declared (sandbox.yaml machines)")
	}
	declared := false
	for _, n := range o.machineConn.Declared() {
		if n == machine {
			declared = true
			break
		}
	}
	if !declared {
		return nil, fmt.Errorf("machine %q not declared (sandbox.yaml machines; status shows the ssh key)", machine)
	}
	st, err := o.machineConn.Connect(ctx, machine)
	o.machineTouch(machine)
	res := map[string]any{"machine": machine, "state": st}
	if err != nil {
		res["error"] = err.Error()
		return res, err // fail-loud: the tool face surfaces the reason
	}
	// NO online flip (ruling 2, 2026-12-23): the flip asserted running
	// with no evidence. The reconcile reads offline rows directly and
	// sets exact truth per row; if it cannot reach the daemon the rows
	// STAY offline (truth frozen until a later wake/bridge-up retries).
	// parked-wake reconcile (AD-041 ruling 1 closed loop): the parked window
	// missed death pushes — now that the channel is active again, pull the
	// machine's rows to daemon truth. The daemon may be GONE though (killed
	// while parked / died with its machine): when reconcile reports it
	// unreachable, re-deploy it (machine_connect is the human path — a
	// machine whose manager is dead gets its manager back as part of
	// connecting) and retry the truth pull once.
	o.reconcileMachineRows(ctx, machine, func() {
		if o.ensureDeploy != nil {
			_ = o.ensureDeploy(ctx, machine, "reconcile")
		}
	})
	o.auditEvent(o.idFor(machine), "tool_call", "machine_connect", st)
	return res, nil
}

// reconcileMachineRows resolves one machine's frozen rows against daemon
// truth after a parked wake (the parked window's missed death pushes
// converge here). ONE truth source (operator ruling 2026-12-23: the
// companion server is the process manager — its handle table is the
// manager's inventory, and what it doesn't recognize is unmanaged):
//   - daemon knows the row alive → running
//   - daemon knows the row dead → dead with its real exit
//   - daemon doesn't know the row → dead(exit_unknown): unmanaged is dead
//     for platform purposes. (The old PGID existence probe is GONE —
//     "some process owns that PID" says nothing about OUR process; PID
//     reuse would have lied "alive".)
//
// daemon unreachable (sessions.list failed) → re-deploy the manager (the
// caller's redeploy hook), retry the truth pull once; still unreachable →
// rows flip back offline (honest freeze, next wake retries). Never a
// fabricated exited(0).
func (o *Orchestrator) reconcileMachineRows(ctx context.Context, machine string, redeploy func()) {
	// wake = the machine can run processes again: re-arm the once-notice
	// flag so rows that surfaced their offline notice once may surface
	// again when the reconcile brings them back to running (operator
	// ruling: "offline 状态再次上线可以再显示")
	o.store.ClearShown(o.idFor(machine))
	gate := o.machineGate(machine)
	pull := func() ([]store.Handle, map[string]container.Handle, bool) {
		gate.RLock()
		defer gate.RUnlock()
		rows, err := o.store.ListHandles(o.idFor(machine))
		if err != nil {
			return nil, nil, false
		}
		known := map[string]container.Handle{}
		rl, ok := o.backendFor(machine).(interface {
			ReconcileLedger(ctx context.Context) ([]map[string]any, error)
		})
		if !ok {
			return rows, known, true // no companion face: empty table = unmanaged verdicts
		}
		rctx, rcancel := context.WithTimeout(ctx, 15*time.Second)
		list, lerr := rl.ReconcileLedger(rctx)
		rcancel()
		if lerr != nil {
			// diagnostic: the failure REASON rides the audit (one round trip
			// pins dial vs parked vs timeout vs transport — live-caught
			// 2026-12-23: verdicts silently skipped while the reason stayed
			// invisible)
			o.auditEvent(o.idFor(machine), "process_event", "reconcile_diag",
				fmt.Sprintf("machine=%s sessions.list failed: %v", machine, lerr))
			return rows, nil, false // daemon unreachable
		}
		for _, r := range list {
			id, _ := r["handle_id"].(string)
			if id == "" {
				continue
			}
			st, _ := r["state"].(string)
			code := -1
			if strings.HasPrefix(st, "exited(") {
				fmt.Sscanf(st, "exited(%d)", &code)
			}
			// verdict vocabulary (operator ruling 2026-12-23): daemon says
			// running → running; ANYTHING ELSE is terminal → dead, judged
			// exit_unknown (exited(N)/signaled(N) keep their real codes).
			// No prefix-matching fall-through: an unrecognized string is
			// never evidence of liveness.
			state := container.HandleRunning
			if st != "running" {
				state = container.HandleDead
			}
			known[id] = container.Handle{ID: id, State: state, ExitCode: code}
		}
		return rows, known, true
	}

	rows, known, ok := pull()
	if !ok {
		// daemon unreachable: restore the honest offline (rows stay
		// offline — NO online flip exists anymore, ruling 2), put the
		// manager back if the caller offers it, retry ONCE; still
		// failing → stay offline
		o.auditEvent(o.idFor(machine), "process_event", "reconcile_skipped", fmt.Sprintf("machine=%s daemon unreachable", machine))
		if redeploy != nil {
			redeploy()
			rows, known, ok = pull()
		}
		if !ok {
			gate.RLock()
			if rows == nil {
				rows, _ = o.store.ListHandles(o.idFor(machine))
			}
			for _, h := range rows {
				if h.ExeEnv == "companion" && (h.State == store.HandleRunning || h.State == store.HandleOffline) {
					_ = o.store.MarkHandleOffline(h.ID)
				}
			}
			gate.RUnlock()
			o.auditEvent(o.idFor(machine), "process_event", "rows_offline",
				fmt.Sprintf("machine %s went offline (companion unreachable after re-deploy) — %d process(es) entered offline: %s",
					machine, len(rows), handleList(rows)))
			return
		}
	}
	o.applyDaemonTruth(o.idFor(machine), machine, rows, known)
}

// applyDaemonTruth is the verdict pass: every non-terminal companion row is
// matched against the daemon's handle table (recognize→its answer is truth;
// unknown→unmanaged→dead exit_unknown).
func (o *Orchestrator) applyDaemonTruth(envID resource.ResourceID, machine string, rows []store.Handle, known map[string]container.Handle) {
	resolved := 0
	for _, h := range rows {
		if h.ExeEnv != "companion" ||
			(h.State != store.HandleRunning && h.State != store.HandleOffline) {
			continue // terminal rows and other axes have nothing to reconcile
		}
		if k, inDaemon := known[h.ID]; inDaemon {
			// daemon knows the row: its answer IS the truth
			if k.State == container.HandleRunning {
				if h.State != store.HandleRunning {
					_ = o.store.MarkHandleRunning(h.ID) // frozen row, process alive
				}
			} else {
				o.flipRowDead(envID, h.ID, k.ExitCode)
				resolved++
			}
			continue
		}
		o.auditEvent(envID, "process_event", "reconcile_verdict",
			fmt.Sprintf("machine=%s handle=%s daemon-unknown → dead(exit_unknown)", machine, h.ID))
		// daemon answered but doesn't recognize the row: UNMANAGED = DEAD
		// (operator ruling: take the companion server's word — no PID
		// probe, no liveness bets; exit_unknown, never a fabricated 0)
		o.flipRowDead(envID, h.ID, -1)
		resolved++
	}
	if resolved > 0 {
		o.auditEvent(envID, "process_event", "parked_wake_reconcile",
			fmt.Sprintf("resolved=%d machine=%s", resolved, machine))
	}
}

// flipRowDead marks a handle dead in the ledger + audit (reconcile tail).
func (o *Orchestrator) flipRowDead(envID resource.ResourceID, handleID string, exitCode int) {
	term := "exit_unknown"
	if exitCode >= 0 {
		term = fmt.Sprintf("exited(%d)", exitCode)
	}
	if exitCode == 137 {
		term = "signaled"
	}
	if err := o.store.MarkHandleDead(handleID, term); err == nil {
		o.auditEvent(envID, "process_event", "parked_wake_reconcile", handleID+" "+term)
	}
}

// osTypeFor reads the machine's OS from its TargetInfo face ("" = unknown,
// posix assumed — matching dialectFor's default).
func (o *Orchestrator) osTypeFor(name string) (bool, string) {
	if be := o.backendFor(name); be != nil {
		if t, ok2 := be.(interface{ TargetInfo() (string, string) }); ok2 {
			_, osType := t.TargetInfo()
			return true, osType
		}
	}
	return false, ""
}

// MachineDisconnect is the machine_disconnect tool face (AD-041): explicit
// park. Works even while busy (ruling 2: the human override may cut);
// work ops on the machine transparently reconnect afterwards (option A).
func (o *Orchestrator) MachineDisconnect(machine string) (map[string]any, error) {
	if o.machineConn == nil {
		return nil, fmt.Errorf("no ssh machines declared (sandbox.yaml machines)")
	}
	declared := false
	for _, n := range o.machineConn.Declared() {
		if n == machine {
			declared = true
			break
		}
	}
	if !declared {
		return nil, fmt.Errorf("machine %q not declared (sandbox.yaml machines; status shows the ssh key)", machine)
	}
	// ledger honesty FIRST (ruling 3): the machine's running rows flip to
	// OFFLINE before the channel drops — from this instant the ledger
	// asserts "truth unavailable", not "running" (nothing can alert on or
	// guard against rows whose state is unknowable)
	envID := o.idFor(machine)
	if n, err := o.store.MarkMachineOffline(envID); err == nil && n > 0 {
		o.auditEvent(envID, "process_event", "rows_offline",
			fmt.Sprintf("machine %s disconnected — %d process(es) entered offline (truth frozen until the next wake): %s",
				machine, n, handleList(mustRows(o.store, envID))))
	}
	if err := o.machineConn.Disconnect(machine); err != nil {
		return nil, err
	}
	o.auditEvent(envID, "", "machine_disconnected", "explicit machine_disconnect")
	return map[string]any{"machine": machine, "state": "disconnected",
		"note": "work ops reconnect transparently (AD-028); machine_connect to re-pin now"}, nil
}

// machineIdlePass parks machines idle beyond the window (AD-041 sweep).
// Busy = LEDGER truth only (operator ruling 1: a machine running async work
// is a busy machine — it must never park, just as it must never enter the
// long-run notify's parked-frozen world): running handle rows and live
// shell sessions exempt the machine (and restart its clock). Blocking work
// is covered twice: the inflight bracket AND the per-machine gate (the
// disconnect takes the machine's W-lock, so it queues behind any op in
// flight and a queued op wakes parked — ruling 2's queue-then-wake).
// Exported for tests.
func (o *Orchestrator) machineIdlePass(ttl time.Duration, now time.Time) int {
	if o.machineConn == nil {
		return 0
	}
	n := 0
	// ONE decision point (operator ruling 2026-12-23, Q1): the scan and the
	// disconnect happen inside the machine's gate — the gate IS the
	// block-new-work lock. TryLock, not Lock (operator follow-up: a long
	// session Send may hold the R-lock for hours; a blocking sweep would
	// wedge the shared heartbeat AND park a genuinely busy machine).
	// TryLock failure = an op is in flight = busy machine = skip; the op's
	// return restarts the idle clock, so the machine re-enters candidacy
	// on a later tick.
	for _, name := range o.machineConn.Declared() {
		gate := o.machineGate(name)
		if !gate.TryLock() {
			continue // op in flight: busy, honest skip (clock restarts on its return)
		}
		func() {
			defer gate.Unlock()
			o.mu.Lock()
			if o.machineInflight[name] > 0 {
				o.mu.Unlock()
				return // blocking op in flight (bracket truth)
			}
			if o.machineHasLiveSessionLocked(name) {
				o.mu.Unlock()
				return // a live session rides the connection — it keeps it
			}
			last, seen := o.machineUsed[name]
			o.mu.Unlock()
			if !seen {
				return // never seeded nor touched (gate: seeded at declaration)
			}
			if now.Sub(last) < ttl {
				return
			}
			// ruling 1 inside the same lock: a RUNNING ledger row is a busy
			// machine — live async work outliving the idle window never
			// parks (the handle spawned before the lock closed the gate, so
			// this read is race-free; a spawn wanting in queues)
			if o.machineRunningHandles(name) > 0 {
				o.machineTouch(name) // busy machine: restart its clock
				return
			}
			// decision made UNDER the same lock that blocks new work: flip
			// rows offline, drop the channel
			envID := o.idFor(name)
			if n2, err := o.store.MarkMachineOffline(envID); err == nil && n2 > 0 {
				o.auditEvent(envID, "process_event", "rows_offline",
					fmt.Sprintf("machine %s idle-disconnected — %d process(es) entered offline (truth frozen until the next wake): %s",
						name, n2, handleList(mustRows(o.store, envID))))
			}
			if err := o.machineConn.Disconnect(name); err != nil {
				// disconnect raced/failed: rows come OUT of offline via a
				// reconcile (the channel is provably still there — daemon
				// reachable), never via the deleted online flip (ruling 2).
				// Own goroutine: we hold the gate's W-lock here; the
				// reconcile takes the same gate.
				go o.reconcileMachineRows(o.sessCtx, name, nil)
				return
			}
			n++
			o.machineTouch(name) // the disconnect IS activity: start the idle clock fresh
			o.auditEvent(o.idFor(name), "", "machine_idle_disconnected",
				fmt.Sprintf("idle_seconds=%d window=%ds (machine_connect to resume; work ops reconnect transparently)", int(now.Sub(o.machineLastUsed(name)).Seconds()), int(ttl.Seconds())))
		}()
	}
	return n
}

// machineLastUsed reads the idle clock (audit detail only).
func (o *Orchestrator) machineLastUsed(name string) time.Time {
	o.mu.Lock()
	defer o.mu.Unlock()
	if t, ok := o.machineUsed[name]; ok {
		return t
	}
	return time.Time{}
}

// machineHasLiveSessionLocked reports whether a non-terminated shell
// session lives on the machine (caller holds o.mu). Such a session keeps
// the machine's connection alive (the idle sweep must not cut under it).
func (o *Orchestrator) machineHasLiveSessionLocked(machine string) bool {
	for _, rec := range o.sessions {
		if rec.s.Env == machine && rec.s.Health() != "terminated" {
			return true
		}
	}
	return false
}

// startMachineIdleSweep ticks the machine idle window (AD-041). 30s cadence.
func (o *Orchestrator) startMachineIdleSweep() {
	if o.machineIdle <= 0 || o.machineConn == nil {
		return
	}
	go func() {
		t := time.NewTicker(o.sweepHeartbeat())
		defer t.Stop()
		lastReconcile := time.Time{}
		for {
			o.machineIdlePass(o.machineIdle, time.Now())
			o.longRunNotifyPass(time.Now())
			// periodic reconcile safety net (live-caught 2026-12-23): verdict
			// triggers are all connection-edge events (connect / bridge-up /
			// work-wake) — a bridge that stays silently dead left rows
			// running forever. Throttled to one pass / 2min, PARKED machines
			// skipped (that state's answer is frozen-truth by design).
			if time.Since(lastReconcile) >= 2*time.Minute {
				lastReconcile = time.Now()
				o.backgroundReconcilePass()
			}
			select {
			case <-o.sessCtx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// longRunNotifyMinGap is the repeat-reminder spacing for the same running
// handle (AD-041 ruling 5): an alert at 30min, then at most one more per
// 30min while the handle keeps running.
const longRunNotifyMinGap = 30 * time.Minute

// backgroundReconcilePass is the MACHINE-level guard (operator ruling 4,
// 2026-12-23): the platform does NOT babysit RUNNING rows — process state
// is the companion's job, and its events bridge (TCP) pushes deaths as
// they happen. What the platform still owes the ledger is channel-honesty:
// a machine whose bridge is DOWN (TCP state, already maintained by the
// client) has no truth path, so its RUNNING rows can't be trusted as
// running — flip them offline (frozen until the next bridge-up/wake, which
// reconciles). No daemon querying at all in this pass: cheap, local,
// throttled by the same 2min as before.
func (o *Orchestrator) backgroundReconcilePass() {
	rows, err := o.store.ListRunningHandles()
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, h := range rows {
		if h.ExeEnv != "companion" {
			continue // docker rows ride container events, not the bridge
		}
		machine := lastSeg(string(h.EnvID))
		if seen[machine] {
			continue
		}
		seen[machine] = true
		// parked machines skip: frozen-truth is that state's ANSWER (ruling 3)
		cs, ok := o.backendFor(machine).(interface{ CompanionState() string })
		if !ok {
			continue
		}
		// vocabulary fix (2026-12-25 prod-test F5): CompanionState answers
		// active|stale|down|parked|absent — there is NO "connected". The
		// old guard compared "connected", matched nothing, and flipped a
		// HEALTHY active machine's running rows offline on every 2min tick
		// (boot+2min rows_offline "(events bridge down)" on a live machine).
		// active/stale = bridge alive, truth pushes (stale only means the
		// handler is in for a deployer swap; the channel still answers).
		switch st := cs.CompanionState(); st {
		case CompanionStateParked, CompanionStateActive, CompanionStateStale:
			continue
		}
		// bridge down/disconnected/reconnecting: running rows unreadable
		envID := o.idFor(machine)
		if n, err := o.store.MarkMachineOffline(envID); err == nil && n > 0 {
			o.auditEvent(envID, "process_event", "rows_offline",
				fmt.Sprintf("machine %s went offline (events bridge down) — %d process(es) entered offline (truth frozen until recovery): %s",
					machine, n, handleList(mustRows(o.store, envID))))
		}
	}
}

// longRunNotifyPass emits one audit event per RUNNING ledger handle that has
// been running ≥30min (spaced ≥30min per handle) — delivered to the agent
// via piggyback on its next call ("you still have work in flight").
// OFFLINE EXEMPTION (ruling 3, 2026-12-23): parked machines' rows are
// flipped to LEDGER OFFLINE at disconnect time — they never appear in the
// running set, so the pass structurally cannot alert about work whose truth
// is frozen ("you cannot warn about work you cannot see"). No parked-state
// probing at all: the pass is pure local ledger.
func (o *Orchestrator) longRunNotifyPass(now time.Time) {
	rows, err := o.store.ListRunningHandles()
	if err != nil {
		return
	}

	o.notifiedMu.Lock()
	defer o.notifiedMu.Unlock()
	for _, h := range rows {
		created, perr := time.Parse(time.RFC3339, h.CreatedAt)
		if perr != nil {
			continue
		}
		runFor := now.Sub(created)
		if runFor < longRunNotifyMinGap {
			continue
		}
		if last, seen := o.notifiedHandles[h.ID]; seen && now.Sub(last) < longRunNotifyMinGap {
			continue
		}
		o.notifiedHandles[h.ID] = now
		o.auditEvent(o.idFor(lastSeg(string(h.EnvID))), "", "handle_long_running",
			fmt.Sprintf("handle_id=%s running_minutes=%d cmd=%q (async_read for the capture tail, async_kill if unwanted)",
				h.ID, int(runFor.Minutes()), tailStr(h.Cmd, 50)))
	}
	// spacing memory GC: drop entries whose handles left the running set
	// (bounded map — the first-cut let it grow forever)
	live := map[string]bool{}
	for _, h := range rows {
		live[h.ID] = true
	}
	for id := range o.notifiedHandles {
		if !live[id] {
			delete(o.notifiedHandles, id)
		}
	}
}

// startCaptureSweep launches the docker-axis capture sweep (task 472d263d,// D-38): boot + every 30min, <work_home>/.outputs/*.log older than the
// retention window is deleted — C-14 exempts running handles' files (a
// zero-output long job must not lose future output; windows cannot unlink
// an open file anyway). C-13: one audit line per sweep pass, counts only.
func (o *Orchestrator) startCaptureSweep() {
	go func() {
		hours := o.captureHours
		if hours <= 0 {
			hours = 24
		}
		t := time.NewTicker(30 * time.Minute)
		defer t.Stop()
		for {
			o.captureSweepPass(hours)
			select {
			case <-o.sessCtx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func (o *Orchestrator) captureSweepPass(hours int) {
	outDir := filepath.Join(o.workHome, ".outputs")
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return // no capture dir yet: nothing to sweep
	}
	cutoff := time.Now().Add(-time.Duration(hours) * time.Hour)
	// C-14: running ledger rows keep their files
	running := map[string]bool{}
	rows, _ := o.store.ListAllHandles()
	for _, h := range rows {
		if h.State == "running" {
			running[h.ID] = true
		}
	}
	deleted := 0
	for _, e := range entries {
		name := e.Name()
		handleID := strings.TrimSuffix(name, ".log")
		if !strings.HasSuffix(name, ".log") || running[handleID] {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		if fi.ModTime().Before(cutoff) {
			if os.Remove(filepath.Join(outDir, name)) == nil {
				deleted++
			}
		}
	}
	if deleted > 0 {
		o.auditEvent(resource.ResourceID("capture-sweep"), "", "capture_sweep",
			fmt.Sprintf("deleted=%d window=%dh", deleted, hours))
	}
}

// reconcileHandles is the D-06 write-ahead closure: running ledger rows are
// the recovery seed. Each is probed against the daemon (exec-inspect truth);
// unknown/dead rows resolve to exit_unknown — honest, never fabricated 0.
func (o *Orchestrator) reconcileHandles(be lifecycleOps) {
	rows, err := o.store.ListRunningHandles()
	if err != nil {
		return // ledger read failure is not a boot failure
	}
	for _, h := range rows {
		// build rows are the C-4 exception: not a process — the honest
		// probe is the tagged image appearing (exec-inspect on a bld- id
		// always answers NotFound: a false oracle). Arm the image watcher;
		// until it fires the row reads stale:true (AsyncList).
		if strings.HasPrefix(h.ID, "bld-") {
			tag := strings.TrimPrefix(h.Cmd, "build ")
			if i := strings.Index(tag, " (dockerfile="); i >= 0 {
				tag = tag[:i]
			}
			if bb, ok := be.(interface {
				ReapBuildByTag(handleID, tag string) bool
			}); ok && bb.ReapBuildByTag(h.ID, tag) {
				o.auditEvent(resource.ResourceID(h.EnvID), "process_event", "reconcile: build reaper re-armed", h.ID)
			}
			continue
		}
		// companion rows route to their machine's daemon truth (D-21: the
		// ledger must never assert a terminal state a live process refutes).
		// Docker rows are NOT probed here: the old launch-exec WaitHandle
		// probe was the false-death oracle (the launch exec finishes at
		// spawn — probing it "resolved" live payloads to exited(0), the
		// pullDockerTruth bug's boot-path twin, found live 2026-12-24).
		// Boot truth for docker rows = the LEDGER-ANCHORED reaper: pid from
		// the row's own PGID (captured at spawn), death-watch re-armed; its
		// verdicts carry the wrapper's real exit code (or honest unknowns).
		if h.ExeEnv == "companion" {
			var resolved bool
			var running bool
			var exitCode int
			mc := o.backendFor(lastSeg(string(h.EnvID)))
			if mc != nil {
				if wh, ok := mc.(interface {
					WaitHandle(ctx context.Context, handleID string) (*container.Handle, error)
				}); ok {
					ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					got, err := wh.WaitHandle(ctx, h.ID)
					cancel()
					if err == nil && got != nil {
						resolved = true
						running = got.State == container.HandleRunning
						exitCode = got.ExitCode
					}
				}
			}
			// unresolved (probe failed / companion absent) is NOT a death
			// fact: leave the row running — the next reconcile or death
			// event resolves it honestly (fabricating exit_unknown for a
			// maybe-live process is the exact lie D-21 bans).
			if resolved && !running {
				term := "exit_unknown"
				if exitCode >= 0 {
					term = fmt.Sprintf("exited(%d)", exitCode)
				}
				_ = o.store.MarkHandleDead(h.ID, term)
				o.auditEvent(resource.ResourceID(h.EnvID), "process_event", "reconcile: handle dead at boot", h.ID+" "+term)
			}
			continue
		}
		// docker exec row: re-arm the ledger-anchored reaper (C-4, L5
		// reattach symmetry) — death-watch resumes with the pid the row
		// carried across the restart.
		if b, ok := o.backend.(interface {
			ReapHandleByID(envID resource.ResourceID, handleID string, pid int) bool
		}); ok && b.ReapHandleByID(h.EnvID, h.ID, h.PGID) {
			o.auditEvent(resource.ResourceID(h.EnvID), "process_event", "reconcile: reaper re-armed", h.ID)
		}
	}
}

// CreateOpts are the agent-visible create parameters (container_create face).
type CreateOpts struct {
	Name  string
	Image string
	// Mode picks the body's PID-1: "" / "exec" = the platform's exec
	// carrier (default); "image" = the Dockerfile's CMD/ENTRYPOINT runs
	// as the body (declarative service bodies).
	Mode string
	Tags map[string]string
}

// Create makes a body. Same-name conflict = the registry's identity rule
// (ErrExists); self-healing is remove + create, not create-with-replace.
func (o *Orchestrator) Create(ctx context.Context, opts CreateOpts) (*resource.Meta, error) {
	if opts.Name == "" {
		return nil, fmt.Errorf("name is required")
	}
	id := resource.NewResourceID(o.tenant, resource.TypeExecEnv, opts.Name)

	// arbitration: create is a lifecycle op on the name (409 not queued).
	// The lock also covers the remove+create self-healing critical section
	// when driven through Remove+Create back-to-back.
	release, lockErr := o.locks.Acquire(id, "create")
	if lockErr != nil {
		return nil, lockErr
	}
	defer release()

	// registry first: duplicate name = identity conflict (name-keyed, AD-021)
	existing, _ := o.store.GetByName(o.tenant, resource.TypeExecEnv, opts.Name)
	if existing != nil && existing.Status != resource.StatusError {
		return nil, &store.ErrExists{ID: id}
	}
	// error state = explicit self-healing precondition: caller may recreate
	// over an error record only after Remove — refuse silent replace here too
	// (keep the two-step discipline explicit)
	if existing != nil && existing.Status == resource.StatusError {
		return nil, fmt.Errorf("%q is in error state: remove first, then create (self-healing is explicit two-step)", opts.Name)
	}

	image := opts.Image
	if image == "" {
		image = DefaultImage
	}
	// body mode: "" normalizes to exec (the carrier). "image" means the
	// Dockerfile's CMD/ENTRYPOINT runs as the body — anything else is a
	// contract error, not a silent fallback (mode drives PID-1 identity:
	// quietly giving the wrong body shape would mislead every later op).
	mode := opts.Mode
	if mode == "" {
		mode = resource.ModeExec
	}
	if mode != resource.ModeExec && mode != resource.ModeImage {
		return nil, fmt.Errorf("mode %q: want %q or %q", mode, resource.ModeExec, resource.ModeImage)
	}
	// self-healing evidence (AD-021): a surviving workdir means this create
	// revives a working scene — the invariant's side effect, more truthful
	// than any registry tombstone
	wd := filepath.Join(o.workHome, opts.Name)
	revived := false
	if ents, err := os.ReadDir(wd); err == nil && len(ents) > 0 {
		revived = true
	}

	spec := resource.ExecEnvSpec{Image: image, Mode: mode, Tags: opts.Tags}
	start := time.Now()

	// write-ahead intent: the registry row lands BEFORE the container does.
	// The database is the single record of what we manage — a crash between
	// intent and action leaves a row we own (reconcile completes or marks it
	// error), never an unclaimed daemon container to guess about.
	if existing != nil {
		if err := o.store.UpdateStatus(existing.ID, resource.StatusCreated); err != nil {
			return nil, err
		}
	} else {
		intent := &resource.Meta{
			ID: id, Type: resource.TypeExecEnv, Backend: o.backendName(),
			Status: resource.StatusCreated, Tags: opts.Tags, Image: image,
			Mode: mode, CreatedAt: time.Now(),
		}
		if err := o.store.PutResource(intent); err != nil {
			return nil, err
		}
	}

	meta, err := o.backend.Create(ctx, opts.Name, spec)
	if err != nil {
		// one retry (NFR-2 compensating path); still failing = error state
		meta, err = o.backend.Create(ctx, opts.Name, spec)
		if err != nil {
			_ = o.store.UpdateStatus(id, resource.StatusError)
			o.emit(id, "error", "create_failed", err.Error())
			return nil, fmt.Errorf("create (after retry): %w", err)
		}
	}
	// identity is the control plane's: the backend never mints its own layer
	meta.ID = id
	meta.Tags = opts.Tags
	meta.Image = image
	meta.Mode = mode
	if err := o.store.UpdateStatus(id, resource.StatusRunning); err != nil {
		return nil, err
	}
	action := "resource_created"
	if revived || existing != nil {
		action = "resource_recreated" // identity revival marker (AD-021)
	}
	o.emitWithDuration(id, action, "", time.Since(start))
	return meta, nil
}

// backendName labels the default route's backend (registry rows need a
// backend label; named ssh machines are labeled by their own adapter).
func (o *Orchestrator) backendName() string {
	if n, ok := o.backend.(interface{ BackendName() string }); ok {
		return n.BackendName()
	}
	return "docker"
}

// ResolveID accepts either a full resource id ("tenant:exec_env:name") or a
// bare name ("name") and returns the canonical id. The name is the address
// of an asset (spec §7.0) — agents think in names.
func (o *Orchestrator) ResolveID(id string) (resource.ResourceID, error) {
	if id == "" {
		return "", fmt.Errorf("empty resource id")
	}
	if strings.Contains(id, ":") {
		return resource.ResourceID(id), nil
	}
	m, err := o.store.GetByName(o.tenant, resource.TypeExecEnv, id)
	if err != nil {
		return "", fmt.Errorf("resource %q not found", id)
	}
	return m.ID, nil
}

// Remove deletes the container; workdir survives unless purge (the name is
// the address of an asset, not the instance's attribute).
func (o *Orchestrator) Remove(ctx context.Context, id string, purge bool) error {
	rid, err := o.ResolveID(id)
	if err != nil {
		return err
	}
	release, lockErr := o.locks.Acquire(rid, "remove")
	if lockErr != nil {
		return lockErr
	}
	defer release()

	start := time.Now()
	if err := o.backend.Remove(ctx, rid, purge); err != nil {
		o.emit(rid, "error", "remove_failed", err.Error())
		return err
	}
	if err := o.store.RemoveResource(rid); err != nil {
		return err
	}
	action := "resource_removed"
	if purge {
		action = "resource_purged"
	}
	o.emitWithDuration(rid, action, "", time.Since(start))
	return nil
}

// ReconcileReport summarizes one startup reconciliation pass (spec §3.1).
type ReconcileReport struct {
	Ours        int      // registry ∩ daemon → bodies we own that exist
	Adopted     int      // registry ∩ daemon → status corrected (stale/created → running)
	MarkedError int      // registry-only → error (wake downgrade chain)
	Unmanaged   []string // daemon-only → NOT ours (registry is the authority): reported, never claimed
}

// Lister is the daemon-truth dependency for reconcile.
type Lister interface {
	ListNames(ctx context.Context) ([]string, error)
}

// Reconcile aligns the registry with daemon reality: adopt, mark error,
// list orphans (收编，不静默删除). Idempotent; never destroys workdirs.
func (o *Orchestrator) Reconcile(ctx context.Context) (*ReconcileReport, error) {
	lister, ok := o.backend.(Lister)
	if !ok {
		return &ReconcileReport{}, nil // backend can't enumerate: nothing to do
	}
	daemonNames, err := lister.ListNames(ctx)
	if err != nil {
		return nil, fmt.Errorf("list daemon containers: %w", err)
	}
	daemon := map[string]bool{}
	for _, n := range daemonNames {
		daemon[n] = true
	}

	report := &ReconcileReport{}
	records, err := o.store.ListResources(resource.TypeExecEnv)
	if err != nil {
		return nil, err
	}
	for _, m := range records {
		name := lastSeg(string(m.ID))
		if daemon[name] {
			// our body exists: in sync = nothing to do (idempotence — the
			// second pass must be a no-op); stale or half-created = correct
			report.Ours++
			if m.Status != resource.StatusRunning {
				_ = o.store.UpdateStatus(m.ID, resource.StatusRunning)
				report.Adopted++
			}
			continue
		}
		// registry-only: the body is gone — wake downgrade chain entry.
		// already-error records are not re-marked (idempotence: the second
		// pass must be a no-op; the agent drives self-healing from here)
		if m.Status != resource.StatusError {
			_ = o.store.UpdateStatus(m.ID, resource.StatusError)
			report.MarkedError++
			o.emit(m.ID, "error", "reconcile_body_lost", "registry record without daemon container")
		}
	}

	// daemon-only: NOT ours. The registry is the single record of what we
	// manage (every body we make lands there before it exists), so a daemon
	// container without a row belongs to someone else — on a shared daemon
	// that is the common case. Report, never claim, never delete.
	for name := range daemon {
		if _, err := o.store.GetByName(o.tenant, resource.TypeExecEnv, name); err == nil {
			continue // already registered — ours
		}
		report.Unmanaged = append(report.Unmanaged, name)
	}
	return report, nil
}

// AcquireLifecycle exposes the arbitration lock for tool-face operations that
// compose lifecycle steps (e.g. the self-healing critical section).
func (o *Orchestrator) AcquireLifecycle(id, holder string) (func(), error) {
	return o.locks.Acquire(resource.ResourceID(id), holder)
}

func (o *Orchestrator) emit(id resource.ResourceID, outcome audit.Outcome, action, detail string) {
	_ = o.audit.Emit(audit.Event{
		Timestamp:  time.Now(),
		Tenant:     o.tenant,
		ResourceID: id,
		Action:     action,
		Outcome:    outcome,
		Detail:     detail,
	})
}

func (o *Orchestrator) emitWithDuration(id resource.ResourceID, action, detail string, d time.Duration) {
	_ = o.audit.Emit(audit.Event{
		Timestamp:  time.Now(),
		Tenant:     o.tenant,
		ResourceID: id,
		Action:     action,
		Outcome:    audit.OutcomeOK,
		DurationMS: d.Milliseconds(),
		Detail:     detail,
	})
}

func lastSeg(id string) string {
	if i := strings.LastIndexByte(id, ':'); i >= 0 {
		return id[i+1:]
	}
	return id
}

// Compile-time check: the orchestrator consumes the backend contract subset.
var _ lifecycleOps = (lifecycleOps)(nil)
var _ = backend.ErrUnsupported{} // keep contract import honest for m3a wiring

// handleList renders the process ids that entered offline for the
// rows_offline audit (operator ruling: the notice must name them).
func handleList(rows []store.Handle) string {
	ids := make([]string, 0, len(rows))
	for _, h := range rows {
		if h.State == store.HandleRunning || h.State == store.HandleOffline {
			ids = append(ids, h.ID)
		}
	}
	if len(ids) == 0 {
		return "(none)"
	}
	return strings.Join(ids, ", ")
}

// mustRows is the post-flip id fetcher for sites without rows in scope.
// Best-effort: an empty list degrades the audit to counts only.
func mustRows(st *store.Store, envID resource.ResourceID) []store.Handle {
	rows, err := st.ListHandles(envID)
	if err != nil {
		return nil
	}
	return rows
}
