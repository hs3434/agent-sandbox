package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hs3434/agent-sandbox/internal/deploy"
	"github.com/hs3434/agent-sandbox/internal/mcpserver"
	"github.com/hs3434/agent-sandbox/internal/orchestrator"
	"github.com/hs3434/agent-sandbox/pkg/companion"
	"github.com/hs3434/agent-sandbox/pkg/container"
	"github.com/hs3434/agent-sandbox/pkg/remote"
	"github.com/hs3434/agent-sandbox/pkg/resource"
	"github.com/hs3434/agent-sandbox/pkg/shell"
)

// remoteMachine adapts one named ssh machine to the exec/file faces the
// orchestrator routes to (machine selector semantics, AD-026).
type remoteMachine struct {
	be          *remote.Backend
	name        string
	axis        string                  // the axis this target lives on (P0: ssh)
	cc          *remote.CompanionClient // companion channel (nil = never started)
	autoDeploy  bool                    // D-42: unattended deployment knob (config, default ON)
	deployer    *deploy.Deployer        // per-machine unattended deploy pipeline (nil = opt-out)
	stateMu     sync.Mutex
	cachedState string
	stateAt     time.Time
	seqMu       sync.Mutex
	seq         int64
	deadHook    func(handleID string, terminal string)
}

// StartCompanion attaches the companion channel (T6 mode flip entry) and
// wires the remote-liveness hooks (Q2): the events bridge's own death and
// recovery drive the ledger flips — a remote that goes dark flips its rows
// offline (truth unknowable), a remote that comes back flips them online.
func (m *remoteMachine) StartCompanion(ownerID string) {
	m.cc = m.be.NewCompanionClient(m.name, ownerID)
	m.cc.OnChannelDown(func() {
		if channelDown != nil {
			channelDown(m.name, "events bridge lost (remote offline)")
		}
	})
	m.cc.OnChannelUp(func() {
		if channelUp != nil {
			channelUp(m.name, "events bridge recovered (remote reachable)")
		}
	})
}

// UnparkConnect is the machine_connect path (AD-041): lift the parked
// suspension and dial the companion now (explicit reconnection — the one
// place a parked machine is allowed to wake). Reports the fresh channel
// state; thin machines return their ControlMaster state. Row reconciliation
// for the parked window's missed deaths is the ORCHESTRATOR's job (it owns
// the ledger) — MachineConnect runs it right after this returns active.
func (m *remoteMachine) UnparkConnect(ctx context.Context) (string, error) {
	if m.cc != nil {
		m.cc.Unpark()
	}
	m.InvalidateStateCache()
	if err := m.be.EnsureConnected(m.name); err != nil {
		return m.be.State(m.name), err
	}
	st := "connected"
	if m.cc != nil && m.CompanionState() == orchestrator.CompanionStateActive {
		st = "companion-active"
	}
	return st, nil
}

// Disconnect parks the machine (machine_disconnect + idle sweep, AD-041):
// thin → ControlMaster exit (registration KEPT — unlike the hot-reload
// Disconnect, the machine stays declared; ensureAlive transparently
// reconnects on the next work op); companion → the channel parks (no dials
// from background paths until work or machine_connect). Busy sessions are
// NOT cut: the caller (orchestrator) checks session/handle liveness before
// sweeping; the explicit machine_disconnect tool is the human override that
// may cut.
func (m *remoteMachine) Disconnect() {
	if m.cc != nil {
		m.cc.Park()
	}
	m.be.MasterExit(m.name)
}

// wakeForWork lifts the parked suspension for a WORK op (AD-041 revision,
// operator ruling: parked must self-heal on tool calls — parking exists to
// keep background probes/events from dialing, not to gate work; the thin
// axis already self-healed via ensureAlive, so the companion side converges
// with it). No-op when not parked. Cache invalidated so the CompanionState
// check inside the op re-probes fresh instead of serving the stale parked
// fact for 5s.
var wakeHook func(machine string) // parked→awake transition: offline rows → running (orchestrator-owned, package-level because the per-machine struct is constructed before the orchestrator exists)

// channelDown/channelUp are the REMOTE-liveness flips (Q2 ruling 2026-12-23,
// package-level for the same reason): the events bridge lost/recovered on
// its own — the remote went dark or came back. Orchestrator-owned ledger
// flip (rows_offline at bridge death; bridge-up and work-op wakes trigger
// reconciles), wired once at compose.
var (
	channelDown func(machine, why string)
	channelUp   func(machine, why string)
)

func (m *remoteMachine) wakeForWork() {
	if m.cc != nil && m.cc.Parked() {
		m.cc.Unpark()
		m.InvalidateStateCache()
		if wakeHook != nil {
			wakeHook(m.name) // channel is back: frozen rows become reconcilable
		}
	}
}

// DisconnectForget is the hot-reload path (registration dropped): renamed
// from Disconnect for clarity — this one REMOVES the machine from the
// backend registry (re-declare re-adopts, D-44).
func (m *remoteMachine) DisconnectForget() {
	if m.cc != nil {
		m.cc.Park()
	}
	m.be.Disconnect(m.name)
}

// ---- machineConnAdapter (orchestrator's machine connection face, AD-041) ----

// machineConnAdapter routes MachineConnect/MachineDisconnect/Declared to the
// per-machine adapters (wired once at compose; machines hot-reload under it
// — access goes through the supervisor's lock, the map itself races).
type machineConnAdapter struct {
	sup *machineSupervisor
}

func (a *machineConnAdapter) lookup(machine string) (*remoteMachine, bool) {
	backends := a.sup.view()
	rm, ok := backends[machine]
	return rm, ok && rm != nil
}

func (a *machineConnAdapter) Connect(ctx context.Context, machine string) (string, error) {
	rm, ok := a.lookup(machine)
	if !ok {
		return "", fmt.Errorf("machine %q not declared", machine)
	}
	return rm.UnparkConnect(ctx)
}

func (a *machineConnAdapter) Disconnect(machine string) error {
	rm, ok := a.lookup(machine)
	if !ok {
		return fmt.Errorf("machine %q not declared", machine)
	}
	rm.Disconnect()
	return nil
}

func (a *machineConnAdapter) Declared() []string {
	backends := a.sup.view()
	out := make([]string, 0, len(backends))
	for name := range backends {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ArmDeployer wires the unattended deploy pipeline for this machine
// (task e2994cbd D-42). audit receives one row per install action (C-20).
// autoDeploy=false machines never get a deployer (T-6: untouched = idle).
func (m *remoteMachine) ArmDeployer(audit func(deploy.AuditRow)) {
	if !m.autoDeploy {
		return
	}
	tr := m.be.NewDeployTransport(
		func(machine string) *remote.CompanionClient { return m.cc },
		func(machine string) string { return m.osType() },
	)
	m.deployer = deploy.New(tr, deploy.Config{OwnerID: "default"}, audit)
}

// EnsureDeployed drives this machine to companion-active with the embedded
// build (boot scan and lazy fallback share this; singleflight inside).
// Deploy is WORK (task e2994cbd D-42): it may wake a parked machine —
// the ping probe inside refuses parked, so unpark first (idle-disconnect
// must not deadlock the upgrade chain; the idle clock restarts via the
// sweep's guards).
func (m *remoteMachine) EnsureDeployed(ctx context.Context, trigger deploy.Trigger) error {
	if m.deployer == nil {
		return nil // opt-out: silently a no-op (the knob is the operator's)
	}
	if m.cc != nil && m.cc.Parked() {
		m.cc.Unpark()
	}
	return m.deployer.Ensure(ctx, m.name, trigger)
}

// DeployStatus surfaces the pipeline phase for status rendering.
func (m *remoteMachine) DeployStatus() (deploy.State, string) {
	if m.deployer == nil {
		return deploy.StateIdle, "off" // opt-out marker (T-6 honest thin)
	}
	return m.deployer.Status(m.name)
}

// InvalidateStateCache drops the cached companion probe state (UnparkConnect
// refreshes the fact immediately instead of serving a stale "down" for 5s).
func (m *remoteMachine) InvalidateStateCache() {
	m.stateMu.Lock()
	m.cachedState = ""
	m.stateAt = time.Time{}
	m.stateMu.Unlock()
}

func (m *remoteMachine) osType() string {
	if st, ok := m.be.TargetOf(m.name); ok {
		return st.OSType
	}
	return "linux"
}

// CompanionChannel surfaces the companion client's L2 state + last error
// (status honesty, D-44): bridge drops are transient between polls, but the
// fact they happened is reportable.
func (m *remoteMachine) CompanionChannel() (string, string) {
	if m.cc == nil {
		return "never-started", ""
	}
	return m.cc.State(), m.cc.LastError()
}

// CompanionWorkdir exposes the companion's relative-path anchor
// (~/.sandboxd/work) for the status workdir disclosure. Empty until the
// first handshake — status omits the key then (honest absence, not a guess).
func (m *remoteMachine) CompanionWorkdir() string {
	if m.cc == nil {
		return ""
	}
	return m.cc.Workdir()
}

// CompanionState is the mode-flip probe (face.go machineMode): "active"
// only when a ping round-trip succeeds — never inferred from config.
// Cached 5s: file ops would otherwise pay a full ping round-trip each; a
// dead channel surfaces through the op's own transport error anyway.
// Parked channels answer from cache WITHOUT pinging (AD-041 ruling 3:
// status must never wake a parked machine). A channel that is merely
// disconnected still gets a real probe — the AD-041 first cut refused to
// dial there too, and status then lied forever ("thin" while a healthy
// companion was one dial away); worse, machine_connect's own post-dial
// state refresh reads through this path. The idle sweep does not fight
// this: it never calls CompanionState, and every probe success re-stamps
// the idle clock via the machineTouch in machineConnect's caller — the
// sweep-skip guard (running handles / live sessions / in-flight) is what
// actually protects idle machines from probe storms, not the probe gate.
func (m *remoteMachine) CompanionState() string {
	if m.cc == nil {
		return orchestrator.CompanionStateAbsent
	}
	if m.cc.Parked() {
		return orchestrator.CompanionStateParked
	}
	m.stateMu.Lock()
	if time.Since(m.stateAt) < 5*time.Second && m.cachedState != "" {
		st := m.cachedState
		m.stateMu.Unlock()
		return st
	}
	m.stateMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := m.cc.Call(ctx, "ping", nil)
	st := orchestrator.CompanionStateDown
	if err == nil && res["ok"] == true {
		st = orchestrator.CompanionStateActive
		// version honesty (task e2994cbd): a live server on an old proto is
		// "stale" — the deployer's swap signal, not a healthy active.
		if v, _ := res["proto_version"].(string); v != "" && v != companion.ProtoVersion {
			st = orchestrator.CompanionStateStale
		}
	}
	m.stateMu.Lock()
	m.cachedState = st
	m.stateAt = time.Now()
	m.stateMu.Unlock()
	return st
}

// Axis names the deployed axis (status groups machines by axis).
func (m *remoteMachine) Axis() string {
	if m.axis == "" {
		return "ssh"
	}
	return m.axis
}

// SetHandleDeadHook wires the daemon's death events to the platform ledger
// (the docker twin is Backend.SetHandleDeadHook; here events ride the
// protocol push channel → supervisor.OnDead → this hook).
func (m *remoteMachine) SetHandleDeadHook(fn func(handleID string, terminal string)) {
	m.deadHook = fn
	if m.cc != nil {
		m.cc.OnDead(m.DispatchDead) // daemon pushes → ledger flip (companion twin of docker hook)
	}
}

// DispatchDead is invoked by the server's events handler for each terminal
// row the daemon pushes (state exited(N)/signaled(N)/exit_unknown).
func (m *remoteMachine) DispatchDead(handleID, terminal string) {
	if m.deadHook != nil {
		m.deadHook(handleID, terminal)
	}
}

// nextIntent hands out the per-machine intent sequence (D-19 scoping).
// Process-lifetime monotonic + time-seeded: a restarted sandboxd can never
// re-emit an id the daemon still remembers (cross-boot collision = adopted
// corpse handle).
func (m *remoteMachine) nextIntent() int64 {
	m.seqMu.Lock()
	defer m.seqMu.Unlock()
	if m.seq == 0 {
		m.seq = time.Now().UnixNano()
	}
	m.seq++
	return m.seq
}

// ExecAsync supervises through the companion when active (T11): the handle
// is the companion's, the ledger row is ours — write-ahead before return
// (D-06 both axes, same recovery contract).
func (m *remoteMachine) ExecAsync(ctx context.Context, id resource.ResourceID, cmd string) (*container.Handle, error) {
	m.wakeForWork() // parked machines self-heal on work ops (AD-041 revision)
	if m.cc == nil || m.CompanionState() != orchestrator.CompanionStateActive {
		// unattended lazy fallback (task e2994cbd, D-42): the companion is
		// absent/stale on an opted-IN machine — deploy on demand, then let
		// the fresh server take this exec. Opted-out machines keep the
		// honest thin refusal (T-6). C-19 lives in the orchestrator (the
		// reaper defers swaps while handles run); a direct async call here
		// means the caller is starting NEW work, nothing to defer.
		if m.deployer != nil {
			if err := m.EnsureDeployed(ctx, deploy.TriggerLazy); err == nil {
				// fall through: CompanionState now active
			} else {
				return nil, fmt.Errorf("machine %q: async exec needs an active companion and unattended deploy failed: %w", m.name, err)
			}
		} else {
			return nil, fmt.Errorf("machine %q: async exec needs an active companion (thin mode is blocking-only)", m.name)
		}
	}
	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := m.cc.Call(ctx2, "exec_async", map[string]any{
		"cmd": cmd,
		// m6 idempotency WITHOUT the collision trap: stable within THIS
		// intent (transport retry dedups, D-19), fresh across intents AND
		// boots (boot-scoped seq would re-collide: every restart re-emits
		// :1 and adopts the previous boot's terminal row — a corpse handle).
		"request_id":    fmt.Sprintf("%s:%s:%d", m.name, cmd, m.nextIntent()),
		"owner_machine": m.name,
	})
	if err != nil {
		return nil, fmt.Errorf("companion exec_async: %w", err)
	}
	// Ghost-handle guard (2026-12-18 lesson): a malformed reply (missing
	// handle_id, pgid 0) used to sail through into the write-ahead ledger
	// as an unaddressable row — id "", pgid 0, "running" forever. The
	// companion side rolls its reserved row back on fork failure, so a
	// reply without a usable identity means the reply is broken: refuse
	// here and the ledger stays honest. (Retry is safe: request_id
	// idempotency dedups a companion-side fork that DID succeed — the
	// next call re-adopts its handle instead of forking twice, D-19.)
	hid, _ := res["handle_id"].(string)
	pgidF, _ := res["pgid"].(float64)
	if hid == "" || int(pgidF) <= 0 {
		return nil, fmt.Errorf("companion exec_async: malformed reply (handle_id=%q pgid=%v) — ledger not polluted; retry adopts the real handle", hid, pgidF)
	}
	return &container.Handle{
		ID: hid, EnvID: id, ExecID: hid,
		PGID:  int(pgidF),
		Cmd:   cmd,
		State: container.HandleRunning,
	}, nil
}

// FileTail reads a capture-plane file tail through the companion (task
// 472d263d, D-39 — async_read's companion branch consumer). Path is the
// server-side whitelist key (procs/out-<handle>.log); the server clamps
// and contains (C-15) — this side never widens it.
func (m *remoteMachine) FileTail(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	if m.cc == nil {
		return nil, fmt.Errorf("machine %q: tail needs a companion channel", m.name)
	}
	m.wakeForWork()
	ctx2, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return m.cc.FileTailViaProtocol(ctx2, path, maxBytes)
}

// Kill routes a group kill through the companion (asyncExecFace's second
// member); the supervisor refuses wrong-identity kills (D-05's twin).
func (m *remoteMachine) Kill(ctx context.Context, id resource.ResourceID, pid int) error {
	if m.cc == nil {
		return fmt.Errorf("machine %q: kill needs a companion channel", m.name)
	}
	m.wakeForWork()
	// address by handle (pid is the docker-axis vocabulary); the supervisor
	// accepts pgid-addressed kills for cross-axis symmetry
	ctx2, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := m.cc.Call(ctx2, "kill", map[string]any{"pgid": pid})
	return err
}

// WaitHandle resolves through the companion ledger (sessions.list shaped).
func (m *remoteMachine) WaitHandle(ctx context.Context, handleID string) (*container.Handle, error) {
	if m.cc == nil {
		return &container.Handle{ID: handleID, State: container.HandleDead, ExitCode: -1}, nil
	}
	m.wakeForWork()
	ctx2, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := m.cc.Call(ctx2, "wait", map[string]any{"handle_id": handleID})
	if err != nil {
		return nil, err
	}
	st, _ := res["state"].(string)
	switch {
	case strings.HasPrefix(st, "exited("):
		code := 0
		fmt.Sscanf(st, "exited(%d)", &code)
		return &container.Handle{ID: handleID, State: container.HandleDead, ExitCode: code}, nil
	case st == "signaled" || strings.HasPrefix(st, "signaled("):
		return &container.Handle{ID: handleID, State: container.HandleDead, ExitCode: 137}, nil
	default:
		if st == "running" {
			return &container.Handle{ID: handleID, State: container.HandleRunning}, nil
		}
		return &container.Handle{ID: handleID, State: container.HandleDead, ExitCode: -1}, nil
	}
}

// ReconcileLedger is the L5 reattach data path (D-06 companion half):
// sessions.list is the daemon's truth; the caller (orchestrator) merges it
// into the platform ledger at boot and after reattach.
func (m *remoteMachine) ReconcileLedger(ctx context.Context) ([]map[string]any, error) {
	if m.cc == nil {
		return nil, fmt.Errorf("companion absent on %q", m.name)
	}
	ctx2, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := m.cc.Call(ctx2, "sessions.list", nil)
	if err != nil {
		return nil, err
	}
	raw, _ := res["sessions"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out, nil
}

func (m *remoteMachine) Exec(ctx context.Context, id resource.ResourceID, cmd string, opts ...container.ExecOptions) (container.ExecResult, error) {
	m.wakeForWork() // parked machines self-heal on work ops (AD-041 revision)
	var o container.ExecOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	r, err := m.be.Exec(ctx, m.name, cmd, remote.ExecOptions{Timeout: o.Timeout})
	if err != nil {
		return container.ExecResult{}, err
	}
	// contract shapes are identical by design; convert between package types
	return container.ExecResult{ExitCode: r.ExitCode, Stdout: r.Stdout,
		Stderr: r.Stderr, ExitReason: r.ExitReason, Duration: r.Duration}, nil
}

// ReadFile routes companion-first (protocol path — audit says so, T5 truth)
// with an explicit thin fallback when the channel is down (D-18's heaviest
// op never falls back silently; here the fallback IS the declared tier).
func (m *remoteMachine) ReadFile(ctx context.Context, id resource.ResourceID, path string) (string, error) {
	m.wakeForWork() // parked machines self-heal on work ops (AD-041 revision)
	if m.cc != nil && m.CompanionState() == orchestrator.CompanionStateActive {
		txt, _, err := m.cc.FileReadViaProtocol(ctx, path)
		if err == nil {
			return txt, nil
		}
		if !remote.IsTransportErr(err) {
			// typed policy refusal (binary/cap) — thin would bypass D-08/D-07
			return "", err
		}
		// channel died mid-call: thin fallback is the declared tier
		if txt2, thinErr := m.be.ReadFile(ctx, m.name, path); thinErr == nil {
			return txt2, nil
		}
		return "", err
	}
	return m.be.ReadFile(ctx, m.name, path)
}

// ReadFileBytes is the image-aware twin of ReadFile: companion-first with
// the same typed-refusal / transport-fallback rule.
func (m *remoteMachine) ReadFileBytes(ctx context.Context, id resource.ResourceID, path string) ([]byte, error) {
	m.wakeForWork()
	if m.cc != nil && m.CompanionState() == orchestrator.CompanionStateActive {
		raw, _, err := m.cc.FileReadBytesViaProtocol(ctx, path)
		if err == nil {
			return raw, nil
		}
		if !remote.IsTransportErr(err) {
			return nil, err
		}
		if raw2, thinErr := m.be.ReadFileBytes(ctx, m.name, path); thinErr == nil {
			return raw2, nil
		}
		return nil, err
	}
	return m.be.ReadFileBytes(ctx, m.name, path)
}

func (m *remoteMachine) WriteFile(ctx context.Context, id resource.ResourceID, path, content string) error {
	m.wakeForWork() // parked machines self-heal on work ops (AD-041 revision)
	if m.cc != nil && m.CompanionState() == orchestrator.CompanionStateActive {
		if _, err := m.cc.FileWriteViaProtocol(ctx, path, content); err == nil {
			return nil
		} else if !remote.IsTransportErr(err) {
			// typed cap/policy refusal — thin SFTP would bypass D-07's cap
			return err
		}
	}
	return m.be.WriteFile(ctx, m.name, path, content)
}

// BuiltinSearch routes the builtin engine through the companion (D-46/D-47):
// the walker runs inside the sandboxd-server process — only match lines
// cross the wire. Thin mode (no active companion) answers honestly: the
// engine lives in the server binary, there is no fallback that shells out
// to rg/grep on the target anymore.
func (m *remoteMachine) BuiltinSearch(ctx context.Context, _ resource.ResourceID, root, pattern, fileGlob string, limit int) (string, string, error) {
	m.wakeForWork() // parked machines self-heal on work ops (AD-041 revision)
	if m.cc == nil || m.CompanionState() != orchestrator.CompanionStateActive {
		return "", "", fmt.Errorf("machine %q: builtin search needs an active companion (the engine lives in the server binary)", m.name)
	}
	ctx2, cancel := context.WithTimeout(ctx, 300*time.Second) // D-27 ceiling (server clamps too)
	defer cancel()
	return m.cc.FileSearchViaProtocol(ctx2, remote.FileSearchQuery{
		Root: root, Pattern: pattern, FileGlob: fileGlob, Limit: limit,
	})
}

// BuiltinListFiles is the files-mode twin over the companion RPC.
func (m *remoteMachine) BuiltinListFiles(ctx context.Context, id resource.ResourceID, root, fileGlob string, limit int) (string, string, error) {
	m.wakeForWork() // parked machines self-heal on work ops (AD-041 revision)
	if m.cc == nil || m.CompanionState() != orchestrator.CompanionStateActive {
		return "", "", fmt.Errorf("machine %q: builtin search needs an active companion (the engine lives in the server binary)", m.name)
	}
	ctx2, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()
	return m.cc.FileSearchViaProtocol(ctx2, remote.FileSearchQuery{
		Root: root, FileGlob: fileGlob, Limit: limit, Mode: "files",
	})
}

// OpenSession starts a persistent remote shell (delegates to the backend;
// machine name is already resolved by the orchestrator).
func (m *remoteMachine) OpenSession(ctx context.Context, _ resource.ResourceID, shellCmd []string) (io.WriteCloser, io.Reader, func(), error) {
	m.wakeForWork() // parked machines self-heal on work ops (AD-041 revision)
	// ssh dialect expects the raw shell command; "/bin/sh" works for posix,
	// the PowerShell line for windows
	return m.be.OpenSession(ctx, m.name, strings.Join(shellCmd, " "))
}

// Health reports the real connection state — never a hardcoded "connected"
// (status must not lie: §4.3 connected/disconnected/reconnecting).
func (m *remoteMachine) Health() string { return m.be.State(m.name) }

// TargetInfo exposes the endpoint address and OS type (where to reach it).
func (m *remoteMachine) TargetInfo() (string, string) {
	t, ok := m.be.TargetOf(m.name)
	if !ok {
		return "", ""
	}
	return fmt.Sprintf("%s:%d", t.Host, t.Port), t.OSType
}

// orchestratorFaceAdapter exposes the orchestrator as the mcpserver contract
// (face.go interface) — the single seam between the two internal layers.
type orchestratorFaceAdapter struct{ o *orchestrator.Orchestrator }

func (a orchestratorFaceAdapter) Create(ctx context.Context, opts mcpserver.CreateOpts) (*mcpserver.ResourceMeta, error) {
	m, err := a.o.Create(ctx, orchestrator.CreateOpts(opts))
	if err != nil {
		return nil, err
	}
	return &mcpserver.ResourceMeta{ID: string(m.ID), Status: string(m.Status), Backend: m.Backend, Mode: m.Mode}, nil
}

func (a orchestratorFaceAdapter) Remove(ctx context.Context, id string, purge bool) error {
	return a.o.Remove(ctx, id, purge)
}

func (a orchestratorFaceAdapter) BuildAsync(ctx context.Context, envID, tag, dockerfile string) (map[string]any, error) {
	return a.o.BuildAsync(ctx, envID, tag, dockerfile)
}

func (a orchestratorFaceAdapter) AsyncList() []map[string]any {
	return a.o.AsyncList()
}

func (a orchestratorFaceAdapter) AsyncListLive() []map[string]any {
	return a.o.AsyncListLive()
}

func (a orchestratorFaceAdapter) AsyncRead(handleID string) (map[string]any, error) {
	return a.o.AsyncRead(handleID)
}

func (a orchestratorFaceAdapter) AsyncKill(ctx context.Context, handleID string) (map[string]any, error) {
	return a.o.AsyncKill(ctx, handleID)
}

func (a orchestratorFaceAdapter) ListImages(ctx context.Context) ([]string, error) {
	return a.o.ListImages(ctx)
}

func (a orchestratorFaceAdapter) ShellExec(ctx context.Context, opts mcpserver.ExecOpts, cmd string) (map[string]any, error) {
	return a.o.ShellExec(ctx, opts.Machine, opts.ShellID, opts.Async, opts.Timeout, cmd)
}

func (a orchestratorFaceAdapter) ShellNew(ctx context.Context, machine, purpose string) (*mcpserver.ShellInfo, error) {
	info, err := a.o.ShellNew(ctx, machine, purpose)
	if err != nil {
		return nil, err
	}
	return sessionToFace(info), nil
}

func (a orchestratorFaceAdapter) ShellRemove(shellID string) bool {
	return a.o.ShellRemove(shellID)
}

func (a orchestratorFaceAdapter) MachineConnect(ctx context.Context, machine string) (map[string]any, error) {
	return a.o.MachineConnect(ctx, machine)
}

func (a orchestratorFaceAdapter) MachineDisconnect(machine string) (map[string]any, error) {
	return a.o.MachineDisconnect(machine)
}

func sessionToFace(s *orchestrator.SessionInfo) *mcpserver.ShellInfo {
	return &mcpserver.ShellInfo{ID: s.ID, Env: s.Env, Dialect: s.Dialect,
		Purpose: s.Purpose, State: s.State, Created: s.Created}
}

func (a orchestratorFaceAdapter) FileRead(ctx context.Context, machine, path string) (string, error) {
	return a.o.FileRead(ctx, machine, path)
}

func (a orchestratorFaceAdapter) FileReadBytes(ctx context.Context, machine, path string) ([]byte, error) {
	return a.o.FileReadBytes(ctx, machine, path)
}

func (a orchestratorFaceAdapter) FileWrite(ctx context.Context, machine, path, content string) error {
	return a.o.FileWrite(ctx, machine, path, content)
}

func (a orchestratorFaceAdapter) FilePatch(ctx context.Context, machine, path, oldS, newS string, all bool) (int, error) {
	return a.o.FilePatch(ctx, machine, path, oldS, newS, all)
}

func (a orchestratorFaceAdapter) FileSearch(ctx context.Context, p shell.SearchParams, machine string) (*shell.SearchResult, error) {
	return a.o.FileSearch(ctx, p, machine)
}

func (a orchestratorFaceAdapter) PathDurable(machine, path string) bool {
	return a.o.PathDurable(machine, path)
}

func (a orchestratorFaceAdapter) Status(ctx context.Context) (map[string]any, error) {
	return a.o.Status(ctx)
}

func (a orchestratorFaceAdapter) Inspect(ctx context.Context, id string, tailLines int) (map[string]any, error) {
	return a.o.Inspect(ctx, id, tailLines)
}

func (a orchestratorFaceAdapter) WorkdirFor(name string) string {
	return a.o.WorkdirFor(name)
}

var _ = sort.Strings
var _ = strings.TrimSpace
