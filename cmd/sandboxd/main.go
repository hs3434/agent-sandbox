// sandboxd is the composition root (I3): the only place concrete backends,
// config, and the MCP face meet. Startup is fail-fast — configuration
// errors abort before any work (§13.1).
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/hs3434/agent-sandbox/internal/config"
	"github.com/hs3434/agent-sandbox/internal/deploy"
	"github.com/hs3434/agent-sandbox/internal/mcpserver"
	"github.com/hs3434/agent-sandbox/internal/orchestrator"
	"github.com/hs3434/agent-sandbox/pkg/audit"
	"github.com/hs3434/agent-sandbox/pkg/container"
	"github.com/hs3434/agent-sandbox/pkg/remote"
	"github.com/hs3434/agent-sandbox/pkg/resource"
	"github.com/hs3434/agent-sandbox/pkg/store"
)

func main() {
	cfgPath := flag.String("config", "sandbox.yaml", "path to sandbox.yaml")
	httpAddr := flag.String("http", "", "serve MCP over streamable HTTP on this addr (e.g. :8011) — default stdio")
	authFile := flag.String("auth", "", "Bearer-token file for -http (one token per line, mode 0600; empty = no auth)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	log.SetFlags(log.Ltime)

	if *showVersion {
		fmt.Printf("sandboxd %s\n", mcpserver.Version)
		os.Exit(0)
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fatal("config: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		fatal("config invalid (fail-fast): %v", err)
	}

	// state + audit stores
	dataDir := filepath.Join(cfg.Storage.WorkHome, ".sandboxd")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		fatal("data dir: %v", err)
	}
	st, err := store.Open(filepath.Join(dataDir, "state.db"))
	if err != nil {
		fatal("store: %v", err)
	}
	defer st.Close()
	sink, err := audit.OpenSQLite(filepath.Join(dataDir, "audit.db"))
	if err != nil {
		fatal("audit: %v", err)
	}
	defer sink.Close()
	bus := audit.NewBus(sink)

	// docker backend (default route)
	// dual-path (§13.1): WorkHome is the daemon's own view (all local file
	// ops travel through the volume mount); HostWorkHome is the docker
	// daemon's host view, used only as bind-mount source.
	dockerBe, err := container.Open(container.Options{
		WorkHome:     cfg.Storage.WorkHome,
		HostWorkHome: cfg.HostWorkHome(),
		Network:      cfg.Docker.Network,
		Tenant:       "default",
		ReaperProbe:  cfg.ResolveReaperProbe(),
	})
	if err != nil {
		// docker-optional daemon (2026-12-17): a containerized daemon with
		// no docker.sock mount (or a host without docker) may still serve
		// the ssh axis — the socket gate is per-axis, not per-daemon. Log
		// loudly and continue with a nil docker backend; docker-axis tool
		// calls answer the honest "docker backend unavailable" instead of
		// the whole daemon refusing to boot.
		log.Printf("docker axis: %v (docker-axis tools disabled; ssh axis unaffected)", err)
		dockerBe = nil
	} else {
		defer dockerBe.Close()
	}

	// ssh machines (declarative, AD-026): connect each on startup
	namedBackends := map[string]*remoteMachine{}
	var seedMachines []string // idle-clock seeding after orchestrator.New (self-review fix: never-used machines must age)
	var remoteBe *remote.Backend
	if len(cfg.Machines) > 0 {
		rb, err := remote.Open()
		if err != nil {
			fatal("remote backend: %v", err)
		}
		remoteBe = rb
		defer remoteBe.Close()
		for name, m := range cfg.Machines {
			t := remote.Target{Name: name, Host: m.Host, Port: m.Port,
				User: m.User, Key: m.Key, OSType: m.OSType}
			if err := remoteBe.Connect(t); err != nil {
				log.Printf("machine %q connect failed (will retry lazily): %v", name, err)
			}
			// AD-041 revision: ControlMaster linger follows the platform's
			// idle window (ssh's timer must never preempt the idle sweep's
			// decision); explicit limits.control_persist_seconds pins it.
			remoteBe.SetControlPersist(name, cfg.ResolveControlPersist(cfg.ResolveMachineIdle()))
			rm := remoteMachine{be: remoteBe, name: name, axis: m.Axis()}
			rm.StartCompanion("default") // D-18 owner id (config surface in T10)
			seedMachines = append(seedMachines, name)
			rm.cc.SetCaptureRetentionHours(cfg.ResolveCaptureRetention()) // D-38 knob delivery (handshake, R3-1)
			rm.autoDeploy = m.AutoDeploy()                                // D-42 per-machine opt-out (nil = ON)
			namedBackends[name] = &rm                                     // pointer: CompanionState has a pointer receiver
		}
	}

	// namedBackendsAsAny satisfies the orchestrator's selector-map type
	// (map[string]any) without re-allocating: same pointers, wider view.
	namedBackendsAsAny := func() map[string]any {
		out := make(map[string]any, len(namedBackends))
		for k, v := range namedBackends {
			out[k] = v
		}
		return out
	}

	// unattended deployment (task e2994cbd D-42): arm the pipeline per
	// machine, then boot-scan in the background — a fresh machine path
	// reaches companion mode without a human scp/pin/paste (T-1).
	deployAudit := func(row deploy.AuditRow) {
		outcome := audit.OutcomeOK
		if row.Outcome == "failed" {
			outcome = audit.Outcome("error")
		}
		_ = bus.Emit(audit.Event{
			Tenant:     "default",
			ResourceID: resource.ResourceID("default:machine:" + row.Machine),
			Action:     "companion_deploy:" + string(row.Trigger),
			Outcome:    outcome,
			Detail: fmt.Sprintf("sha256=%s actor=%s outcome=%s %s",
				row.SHA256[:12], row.Actor, row.Outcome, row.Detail),
		})
	}
	deploy.SetAssets(ServerBinary)
	log.Printf("deploy: armed check — machines=%d", len(namedBackends))
	for name, rm := range namedBackends {
		rm.ArmDeployer(deployAudit)
		if rm.deployer == nil {
			log.Printf("deploy %q: opted out (deployer nil)", name)
			continue // opted out (T-6): deployer stays nil, status honest
		}
		log.Printf("deploy %q: armed (auto=%v)", name, rm.autoDeploy)
		go func(name string, rm *remoteMachine) {
			if err := rm.EnsureDeployed(context.Background(), deploy.TriggerBoot); err != nil {
				log.Printf("deploy %q: %v (lazy fallback armed)", name, err)
			}
		}(name, rm)
	}

	// reconcile: adopt daemon-truth before serving (spec §3.1)
	// machineConnAdapter bridges the orchestrator's connection face to the
	// per-machine remoteMachine adapters (machine_connect/disconnect +
	// idle sweep, AD-041). The supervisor is created first (nil backends
	// map is valid until boot wiring assigns it) so the adapter reads the
	// machine set under the supervisor's lock — hot-reload writes and
	// sweep reads cannot race the map (fatal in Go).
	sup := &machineSupervisor{remoteBe: remoteBe, backends: namedBackends, auditRow: func(deploy.AuditRow) {}}
	mca := &machineConnAdapter{sup: sup}
	orch, err := orchestrator.New(orchestrator.Deps{
		Store:                 st,
		Audit:                 bus,
		Backend:               dockerBackendOrNone(dockerBe),
		Backends:              namedBackendsAsAny(),
		WorkHome:              cfg.Storage.WorkHome,
		WorkHomeHost:          cfg.HostWorkHome(),
		Tenant:                "default",
		ExecTimeout:           cfg.ResolveExecTimeout(),
		CaptureRetentionHours: cfg.ResolveCaptureRetention(),
		AuditRetentionDays:    cfg.Limits.AuditRetentionDays,
		SessionIdle:           cfg.ResolveSessionIdle(),
		MachineIdle:           cfg.ResolveMachineIdle(),
		MachineConn:           mca,
		SweepInterval:         cfg.ResolveSweepInterval(),
		EnsureDeployed: func(ctx context.Context, machine, trigger string) error {
			rm, ok := namedBackends[machine]
			if !ok || rm == nil {
				return fmt.Errorf("machine %q not declared", machine)
			}
			return rm.EnsureDeployed(ctx, deploy.Trigger(trigger))
		},
		ImageLister: func() ([]string, error) {
			if dockerBe == nil {
				return nil, fmt.Errorf("docker axis unavailable (daemon started without docker.sock)")
			}
			return dockerBe.ListImages(context.Background())
		},
	})
	if err != nil {
		fatal("orchestrator: %v", err)
	}
	report, err := orch.Reconcile(context.Background())
	if err != nil {
		log.Printf("reconcile: %v (continuing; orphan handling is advisory)", err)
	} else {
		log.Printf("reconcile: ours=%d corrected=%d markedError=%d unmanaged=%d (not ours — untouched)",
			report.Ours, report.Adopted, report.MarkedError, len(report.Unmanaged))
	}
	// idle-clock seeding (AD-041 self-review fix): from here, every declared
	// machine ages — a machine the agent never touches still gets swept
	// after the idle window ("declared and never used" is the idlest state).
	// Hot-reload seeds its additions in reloadPass the same way.
	for _, name := range seedMachines {
		orch.MachineSeed(name)
	}

	// MCP face
	srv := mcpserver.New(mcpserver.Deps{
		Store:         st,
		Audit:         bus,
		Tenant:        "default",
		Orch:          orchestratorFaceAdapter{orch},
		MediaMaxBytes: cfg.ResolveMediaMaxBytes(),
	})
	log.Printf("sandboxd ready: work_home=%s machines=%d", cfg.Storage.WorkHome, len(cfg.Machines))

	// config hot-reload (SIGHUP): the machine set reconciles in place —
	// the "default answer" of the machine_connect P1 reservation (AD-026).
	// Sessions/handles/docker axis untouched; a broken config keeps the
	// current one in charge.
	// wire the real audit sink + idle-clock seed + wake hook into the
	// supervisor armed above (the early instance exists so the
	// orchestrator's connection face can lock-view the machine set);
	// hot-reload reuses the instance. The wake hook closes ruling 3's
	// ledger loop: a work-op wake (not machine_connect) flips the
	// machine's offline rows back to running — the frozen set must not
	// outlive its parking, or the sweep would later re-park a machine
	// holding live processes.
	sup.auditRow = deployAudit
	sup.seed = orch.MachineSeed
	// routing visibility (review round): hot-reload machines must be
	// routable — HotAdd registers them in the orchestrator's hot layer,
	// HotRemove masks gone names (nil → default docker route until a
	// re-declare re-adds)
	sup.hotAdd = orch.HotAdd
	sup.hotRemove = func(name string) { orch.HotAdd(name, nil) }
	// hot-remove ledger freeze (ruling 3 semantics): a machine leaving the
	// declaration loses its truth path — its RUNNING rows flip offline
	// (frozen until a re-declare wakes + reconciles)
	sup.freeze = func(name string) {
		envID := orch.IDFor(name)
		if n, err := orch.Store().MarkMachineOffline(envID); err == nil && n > 0 {
			orch.AuditEvent(envID, "process_event", "rows_offline",
				fmt.Sprintf("machine %s left the declaration (hot-reload) — %d process(es) entered offline (truth frozen): %s",
					name, n, idList(orch, envID)))
		}
	}
	// wakeHook (ruling 2, 2026-12-23): a work-op wake means RECONCILE —
	// there is no online flip (that asserted running with no evidence).
	// Own goroutine: the hook fires inside a work op holding the machine's
	// gate R-lock, and the reconcile takes the same gate.
	wakeHook = func(machine string) {
		go orch.ReconcileMachine(context.Background(), machine)
	}
	// remote-liveness flips (Q2 ruling): when the events bridge dies on its
	// own the REMENT is offline — flip the machine's rows offline under the
	// work gate (no interleave with the sweep or a reconcile). When the
	// bridge recovers, flip them back — the daemon truth is reachable again
	// (missed death events replay on re-subscribe / next reconcile).
	channelDown = func(machine, why string) {
		gate := orch.MachineGate(machine)
		gate.Lock()
		defer gate.Unlock()
		envID := orch.IDFor(machine)
		if n, err := orch.Store().MarkMachineOffline(envID); err == nil && n > 0 {
			orch.AuditEvent(envID, "process_event", "rows_offline",
				fmt.Sprintf("machine %s went offline (%s) — %d process(es) entered offline: %s",
					machine, why, n, idList(orch, envID)))
		}
	}
	channelUp = func(machine, why string) {
		// bridge-up = daemon reachable = the reconcile's natural trigger
		// (live-caught race: machine_connect's inline reconcile can run
		// BEFORE the bridge recovers — when it finds rows unreachable they
		// stay offline, and THIS is the retry). Own goroutine: fired from
		// the events goroutine, a synchronous call would deadlock on the
		// pump-routed reply.
		go func() {
			orch.ReconcileMachine(context.Background(), machine)
		}()
	}
	startHotReload(*cfgPath, sup)

	ctx := context.Background()
	var runErr error
	if *httpAddr != "" {
		runErr = srv.RunHTTP(ctx, *httpAddr, *authFile)
	} else {
		runErr = srv.Run(ctx)
	}
	if runErr != nil {
		fatal("mcp server: %v", runErr)
	}
}

func fatal(format string, args ...any) {
	log.Printf("FATAL: "+format, args...)
	os.Exit(1)
}

// adapters: concrete backends → orchestrator/mcpserver contracts (the only
// place implementation types meet contract types — I3/I7).

// adapter: container.Backend → orchestrator.lifecycleOps。嵌入暴露全部
// 数据面方法（Exec/ExecAsync/Kill/ReadFile/WriteFile/Build/ListImages），
// 签名直通无转换 — face 断言按能力逐个匹配。
type adapter struct{ *container.Backend }

// dockerBackendOrNone: when the daemon started docker-optional (no
// docker.sock), the orchestrator's Backend must still be non-nil —
// DockerBackend is an interface (lifecycleOps, unexported), so the nil
// case is served by a package-local struct whose two methods answer the
// honest unavailable error. Type inference at the Deps literal does the
// interface conversion.
func dockerBackendOrNone(be *container.Backend) interface {
	Create(ctx context.Context, name string, spec resource.ExecEnvSpec) (*resource.Meta, error)
	Remove(ctx context.Context, id resource.ResourceID, purge bool) error
} {
	if be == nil {
		return nilDockerBackend{}
	}
	return adapter{be}
}

type nilDockerBackend struct{}

func (nilDockerBackend) Create(_ context.Context, _ string, _ resource.ExecEnvSpec) (*resource.Meta, error) {
	return nil, fmt.Errorf("docker axis unavailable (daemon started without docker.sock)")
}

func (nilDockerBackend) Remove(_ context.Context, _ resource.ResourceID, _ bool) error {
	return fmt.Errorf("docker axis unavailable (daemon started without docker.sock)")
}

// idList renders the machine's offline/running handle ids for rows_offline
// audits (operator ruling: name the processes). Best-effort.
func idList(orch *orchestrator.Orchestrator, envID resource.ResourceID) string {
	rows, err := orch.Store().ListHandles(envID)
	if err != nil {
		return "(none)"
	}
	var ids []string
	for _, h := range rows {
		if h.State == "running" || h.State == "offline" {
			ids = append(ids, h.ID)
		}
	}
	if len(ids) == 0 {
		return "(none)"
	}
	return strings.Join(ids, ", ")
}
