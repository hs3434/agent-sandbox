// Package container implements the docker backend: the P0 execution body
// (design-spec-v3 §10, AD-027 container family).
//
// Contract surface: Backend struct with Create/Remove/Exec/ExecAsync/Kill/
// ReapHandleByID/ReadFile/WriteFile/Build/Capabilities — process truth is
// the death-watch reaper's alone (SetHandleDeadHook carries its verdicts);
// there is deliberately NO pull-probe for async rows (the launch exec
// instance finishes at spawn and is a false oracle — see ReapHandleByID).
// Same-name recreate
// (self-healing) is orchestration-layer logic; this package provides the
// primitives. workdir invariant lives here: work_home/<name> is the only
// bind-mount, giving the daemon a stable host path (spec §7.0).
package container

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"

	"github.com/hs3434/agent-sandbox/pkg/file"
	"github.com/hs3434/agent-sandbox/pkg/resource"
)

// Declared defaults (I6 declaration surface; sandbox.yaml overrides land in m4).
const (
	DefaultExecTimeout = 60 * time.Second
	DefaultStopTimeout = 3 // seconds, graceful stop window (backstop; PID 1 traps SIGTERM → ~0.3s; images that ignore TERM burn this bounded window, down from 10s)
	WorkdirInContainer = "/workspace"
)

// Handle states for async exec (spec §4.2).
const (
	HandleRunning = "running"
	HandleDead    = "dead"
)

// Handle is one async process record (pgid == container exec PID inside the
// container namespace; process-group kill runs pkill -g inside the container).
type Handle struct {
	ID       string
	EnvID    resource.ResourceID
	ExecID   string // docker exec instance id
	PGID     int    // pid inside container namespace
	Cmd      string
	State    string
	ExitCode int
}

// Options configures the docker backend.
type Options struct {
	// WorkHome is the daemon's own view of the work home: every local
	// filesystem operation (workdir mkdir, purge RemoveAll, .outputs
	// capture) happens here — in a containerized daemon this is the path
	// the volume is mounted at (§13.1).
	WorkHome string // workdir = WorkHome/<name> (invariant)
	// HostWorkHome is the docker daemon's host view of the same work home:
	// used solely as the bind-mount source string handed to the docker API.
	// Empty = WorkHome (bare-metal deployment, one namespace).
	HostWorkHome string
	Network      string // optional user-defined bridge (DNS network, §13.2)
	Tenant       string // resource identity tenant (default: "local")
	// ReaperProbe is the death-watch cadence for async processes (I6 layer
	// 1, operator ruling 2026-12-24: default relaxed 500ms → 2s — probe
	// execs cost ~1-3% core per async process at 500ms for a death-notice
	// latency nobody needs). 0 = the reaper's own contract default.
	ReaperProbe time.Duration
}

// Backend is the docker data-plane implementation.
type Backend struct {
	cli          *client.Client
	workHome     string // daemon-local view: all os.* traffic
	hostWorkHome string // docker-API view: bind sources only
	tenant       string
	network      string
	reaperProbe  time.Duration // death-watch cadence (0 = contract default, see ReaperProbeDefault)
	hookMu       sync.RWMutex  // guards onHandleDead (set once at wiring, read on every async completion)
	onHandleDead func(handleID string, terminal string)
}

// Open connects to the local docker daemon.
func Open(opts Options) (*Backend, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("docker client: %w", err)
	}
	if _, err := cli.Ping(context.Background()); err != nil {
		cli.Close()
		return nil, fmt.Errorf("docker daemon unreachable: %w", err)
	}
	if opts.WorkHome == "" {
		cli.Close()
		return nil, fmt.Errorf("work_home is required (workdir invariant)")
	}
	if err := os.MkdirAll(opts.WorkHome, 0o755); err != nil {
		cli.Close()
		return nil, fmt.Errorf("work_home mkdir: %w", err)
	}
	tenant := opts.Tenant
	if tenant == "" {
		tenant = "local"
	}
	hostWorkHome := opts.HostWorkHome
	if hostWorkHome == "" {
		hostWorkHome = opts.WorkHome
	}
	return &Backend{cli: cli, workHome: opts.WorkHome, hostWorkHome: hostWorkHome, network: opts.Network, tenant: tenant, reaperProbe: opts.ReaperProbe}, nil
}

func (b *Backend) Close() error { return b.cli.Close() }

// Client exposes the docker client (tests and probes only).
func (b *Backend) Client() *client.Client { return b.cli }

// Capabilities declares what this backend guarantees (platform primitives only).
func (b *Backend) Capabilities() []resource.Capability {
	return []resource.Capability{resource.CapShell, resource.CapFiles}
}

func workdirFor(workHome, name string) string {
	return filepath.Join(workHome, name)
}

// Create runs a container from spec with the workdir bind-mount. The image is
// pulled when absent (cold-start path, NFR-9).
func (b *Backend) Create(ctx context.Context, name string, spec resource.ExecEnvSpec) (*resource.Meta, error) {
	img := spec.Image
	if img == "" {
		return nil, fmt.Errorf("image is required")
	}
	if err := b.ensureImage(ctx, img); err != nil {
		return nil, err
	}
	if b.network != "" {
		if err := b.ensureNetwork(ctx, b.network); err != nil {
			return nil, err
		}
	}
	// The workdir is created in the daemon-local namespace (it travels to
	// the docker host through the volume mount); the bind source handed to
	// the docker API is the daemon's host view of the same directory (§13.1).
	wd := workdirFor(b.workHome, name)
	if err := os.MkdirAll(wd, 0o755); err != nil {
		return nil, fmt.Errorf("workdir mkdir: %w", err)
	}
	cfg := &container.Config{
		Image: img,
		Tty:   false,
	}
	if spec.Mode == resource.ModeImage {
		// image mode: no Cmd AND no WorkingDir override — docker falls
		// back to the image's own CMD/ENTRYPOINT and WORKDIR. The
		// Dockerfile decides what the body runs AND where; a declarative
		// service IS the body. inspect tail=N reads its console;
		// body_died is the service crashing.
		// (First cut overrode WorkingDir unconditionally: the image's
		// WORKDIR /app was silently rewritten to /workspace and CMD
		// ["python","server.py"] died with "can't open file" — caught by
		// the live round, PID-1 evidence in docker inspect.)
	} else {
		// exec mode (default): keep the container alive without a real
		// workload — a sleeping shell the agent's execs attach around.
		// PID 1 must honour SIGTERM — `sleep infinity` ignores it, so
		// every stop burned the full grace window (60s) before SIGKILL.
		// The exec carrier also pins the workspace: relative paths anchor
		// to /workspace (containerAbsPath ruling).
		cfg.Cmd = []string{"sh", "-c", "trap 'exit 0' TERM; sleep infinity & wait"}
		cfg.WorkingDir = WorkdirInContainer
	}
	hostCfg := &container.HostConfig{
		Binds: []string{workdirFor(b.hostWorkHome, name) + ":" + WorkdirInContainer},
	}
	if b.network != "" {
		hostCfg.NetworkMode = container.NetworkMode(b.network)
	}
	body, err := b.cli.ContainerCreate(ctx, cfg, hostCfg, nil, nil, name)
	if err != nil {
		return nil, fmt.Errorf("container create: %w", err)
	}
	if err := b.cli.ContainerStart(ctx, body.ID, container.StartOptions{}); err != nil {
		return nil, fmt.Errorf("container start: %w", err)
	}
	return &resource.Meta{
		ID:        resource.NewResourceID(b.tenant, resource.TypeExecEnv, name),
		Type:      resource.TypeExecEnv,
		Backend:   "docker",
		Status:    resource.StatusRunning,
		CreatedAt: time.Now(),
	}, nil
}

func (b *Backend) ensureImage(ctx context.Context, img string) error {
	if _, _, err := b.cli.ImageInspectWithRaw(ctx, img); err == nil {
		return nil // cache hit (NFR-1/9 fast path)
	}
	rc, err := b.cli.ImagePull(ctx, img, image.PullOptions{})
	if err != nil {
		return fmt.Errorf("image pull %q: %w", img, err)
	}
	defer rc.Close()
	io.Copy(io.Discard, rc) // drain; errors surface at first use
	return nil
}

// NetAddress is a body's address on its backend network (§13.2): the
// user-defined bridge it lives on, its IP there, and the DNS name other
// bodies use to reach it (container name = DNS name on a user-defined
// bridge).
type NetAddress struct {
	Network string // user-defined bridge name ("" = daemon default bridge)
	IP      string
	DNS     string
}

// NetworkInfo reports the body's network address. Honest failure: an
// unreachable container is an error, not an empty address.
func (b *Backend) NetworkInfo(ctx context.Context, id resource.ResourceID) (NetAddress, error) {
	name := b.containerName(id)
	insp, err := b.cli.ContainerInspect(ctx, name)
	if err != nil {
		return NetAddress{}, fmt.Errorf("inspect %q: %w", name, err)
	}
	addr := NetAddress{Network: b.network, DNS: name}
	for _, n := range insp.NetworkSettings.Networks {
		addr.IP = n.IPAddress
		if addr.Network == "" {
			addr.Network = n.NetworkID
		}
		break
	}
	return addr, nil
}

// ListNames exposes daemon container names for reconcile (registry × daemon
// comparison, spec §3.1). This is the FULL daemon list, unfiltered: no
// ownership label exists and none is needed — the registry is the sole
// ownership record (AD-030, write-ahead intent rows), so containers
// without a row are reported Unmanaged (never claimed, never deleted).
// Consequence: two daemons over one docker host never fight — each ledger
// is a sovereign domain; the other's containers (and the host's unrelated
// mysql/xray/...) all land in the Unmanaged report as noise, not hazard.
func (b *Backend) ListNames(ctx context.Context) ([]string, error) {
	list, err := b.cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		return nil, fmt.Errorf("container list: %w", err)
	}
	var out []string
	for _, c := range list {
		for _, n := range c.Names {
			out = append(out, strings.TrimPrefix(n, "/"))
		}
	}
	return out, nil
}

// ListImages enumerates locally available images (container_images tool —
// the selection basis for create/build).
func (b *Backend) ListImages(ctx context.Context) ([]string, error) {
	list, err := b.cli.ImageList(ctx, image.ListOptions{All: false})
	if err != nil {
		return nil, fmt.Errorf("image list: %w", err)
	}
	var out []string
	for _, img := range list {
		out = append(out, img.RepoTags...)
	}
	return out, nil
}

func (b *Backend) ensureNetwork(ctx context.Context, name string) error {
	if _, err := b.cli.NetworkInspect(ctx, name, network.InspectOptions{}); err == nil {
		return nil
	}
	_, err := b.cli.NetworkCreate(ctx, name, network.CreateOptions{})
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return fmt.Errorf("network create %q: %w", name, err)
	}
	return nil
}

func (b *Backend) containerName(id resource.ResourceID) string {
	parts := strings.SplitN(string(id), ":", 3)
	return parts[len(parts)-1]
}

// Remove deletes the container. The workdir is kept unless purge — the name
// is the address of an asset, not the instance's attribute (spec §7.0).
func (b *Backend) Remove(ctx context.Context, id resource.ResourceID, purge bool) error {
	name := b.containerName(id)
	timeout := DefaultStopTimeout
	if err := b.cli.ContainerStop(ctx, name, container.StopOptions{Timeout: &timeout}); err != nil {
		// already gone is fine — idempotent removal
		if !isNotFound(err) {
			return fmt.Errorf("container stop: %w", err)
		}
	}
	if err := b.cli.ContainerRemove(ctx, name, container.RemoveOptions{Force: true}); err != nil && !isNotFound(err) {
		return fmt.Errorf("container remove: %w", err)
	}
	if purge {
		// daemon-local namespace: the RemoveAll travels through the volume
		// mount, so it reaches the same bytes the docker host sees (§13.1)
		return os.RemoveAll(workdirFor(b.workHome, name))
	}
	return nil
}

func isNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "No such")
}

// ExecOptions tunes a blocking exec.
type ExecOptions struct {
	Timeout time.Duration // default DefaultExecTimeout; expiry kills the process group
}

// ExecResult is the unified blocking-exec result (spec §4.2: output in the
// return value; timeout is a deterministic fact, never a hang).
type ExecResult struct {
	ExitCode   int
	Stdout     string
	Stderr     string
	ExitReason string // "" | "timeout"
	Duration   time.Duration
}

// Exec runs a command to completion (blocking mode).
func (b *Backend) Exec(ctx context.Context, id resource.ResourceID, cmd string, opts ...ExecOptions) (ExecResult, error) {
	cfg := ExecOptions{Timeout: DefaultExecTimeout}
	if len(opts) > 0 {
		if opts[0].Timeout > 0 {
			cfg = opts[0]
		}
	}
	execCfg := container.ExecOptions{
		Cmd:          []string{"/bin/sh", "-c", cmd},
		AttachStdout: true,
		AttachStderr: true,
		// cwd pinned: relative paths mean /workspace (containerAbsPath),
		// same base the file tools anchor to — never inherit the image's
		// WORKDIR (image mode would otherwise run in /app while file ops
		// resolve /workspace/...: two relative bases in one body).
		WorkingDir: WorkdirInContainer,
	}
	attach, err := b.cli.ContainerExecCreate(ctx, b.containerName(id), execCfg)
	if err != nil {
		return ExecResult{}, fmt.Errorf("exec create: %w", err)
	}
	start := time.Now()
	resp, err := b.cli.ContainerExecAttach(ctx, attach.ID, container.ExecAttachOptions{})
	if err != nil {
		return ExecResult{}, fmt.Errorf("exec attach: %w", err)
	}
	defer resp.Close()

	var outBuf, errBuf bytes.Buffer
	done := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(&outBuf, &errBuf, resp.Reader)
		done <- err
	}()

	timer := time.NewTimer(cfg.Timeout)
	defer timer.Stop()
	var timedOut bool
	var execPid int
	// fetch the exec's own pid so expiry can kill exactly this command
	// tree. pid 0 is NOT "nothing": `pkill -P 0` matches every process
	// whose parent is 0 (PID 1 in the container) and `kill 0` signals the
	// caller's whole process group — observed live (2026-12-25
	// full-feature prod test): ContainerExecInspect can report Pid=0 right
	// after attach while the exec is still starting, the "timeout kill"
	// then TERM'd PID 1 (the body carrier traps TERM → exit 0) and the
	// WHOLE CONTAINER stopped. Resolve lazily (re-inspect at expiry) and
	// NEVER run the kill with a non-positive pid.
	fetchExecPid := func() int {
		if insp, err := b.cli.ContainerExecInspect(ctx, attach.ID); err == nil {
			return insp.Pid
		}
		return 0
	}
	execPid = fetchExecPid()
	select {
	case <-done:
	case <-timer.C:
		timedOut = true
		if execPid <= 0 {
			execPid = fetchExecPid()
		}
		if execPid > 0 {
			// deterministic expiry (spec §4.2): kill the exec pid and its
			// whole process tree via pkill -T (parent-tree), fallback plain
			// pid kill. docker exec has no process-group semantics; the
			// honest equivalent is "kill this exec's pid + its children".
			killCmd := fmt.Sprintf("pkill -TERM -P %d 2>/dev/null; kill -TERM %d 2>/dev/null; sleep 0.2; pkill -KILL -P %d 2>/dev/null; kill -KILL %d 2>/dev/null; true",
				execPid, execPid, execPid, execPid)
			killCfg := container.ExecOptions{Cmd: []string{"/bin/sh", "-c", killCmd},
				AttachStdout: false, AttachStderr: false, Detach: true}
			if k, err := b.cli.ContainerExecCreate(ctx, b.containerName(id), killCfg); err == nil {
				_ = b.cli.ContainerExecStart(ctx, k.ID, container.ExecStartOptions{Detach: true})
			}
		}
		// force-close the attach stream so <-done unblocks even if the
		// container-side stream lingers
		resp.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}

	insp, err := b.cli.ContainerExecInspect(ctx, attach.ID)
	if err != nil {
		return ExecResult{}, fmt.Errorf("exec inspect: %w", err)
	}
	res := ExecResult{
		ExitCode: insp.ExitCode,
		Stdout:   clip(outBuf.String()),
		Stderr:   clip(errBuf.String()),
		Duration: time.Since(start),
	}
	if timedOut {
		res.ExitReason = "timeout"
	}
	return res, nil
}

// ExecAsync starts a detached process inside the container and returns a
// handle immediately (spec §4.2 async mode).
//
// pid 语义（实现注记）：docker exec inspect 汇报的 Pid 是**宿主命名空间** pid，
// 不能用于容器内 kill。解法：命令包一层 setsid——`setsid sh -c <cmd> & echo $!`
// 由我们自己的 exec 读回**容器内** pid，Kill 用它精确打击。setsid 让命令自成
// 进程组（对齐 spec §4.2 语义，杀组 = 杀这个 pid）。
func (b *Backend) ExecAsync(ctx context.Context, id resource.ResourceID, cmd string) (*Handle, error) {
	name := b.containerName(id)
	// 读回容器内 pid：setsid 起独立会话，$! 是 setsid 后台进程的 pid
	// exit-code wrapper (D-05): the wrapper records the terminal state to
	// /tmp/.sb-exit-$$ (its own pid = the pid we capture below). Shipped via
	// base64 so cmd's quotes can never break the outer quoting (the heredoc
	// variant mangled on any cmd containing single quotes — golden-tested).
	// payload stdout+stderr divert to /tmp/.sb-out-<pid> (capture source):
	// docker exec streams carry only the exec's own I/O — the setsid'd child
	// is detached from the launch exec, so without this in-wrap redirect the
	// async output is unreachable (root cause of the empty-capture probe).
	// $$ at wrap-authoring time is literal "$$" in the file → the shell
	// expands it to the wrap's own pid when the script RUNS — same pid the
	// exit file uses, so the capture tail knows where to look.
	wrap := fmt.Sprintf("#!/bin/sh\nexec > /tmp/.sb-out-$$ 2>&1\n%s\ncode=$?\n"+
		"if [ $code -gt 128 ]; then echo \"sig:$((code-128))\" > /tmp/.sb-exit-$$; "+
		"else echo \"$code\" > /tmp/.sb-exit-$$; fi\n", cmd)
	b64 := base64.StdEncoding.EncodeToString([]byte(wrap))
	pidCmd := fmt.Sprintf(`setsid /bin/sh -c 'echo %s | base64 -d > /tmp/.sb-wrap.sh && `+
		`chmod +x /tmp/.sb-wrap.sh && exec /tmp/.sb-wrap.sh' & echo $!`, b64)
	execCfg := container.ExecOptions{
		Cmd:          []string{"/bin/sh", "-c", pidCmd},
		AttachStdout: true,
		AttachStderr: true,
		// cwd pinned to the workspace base (same rule as blocking Exec)
		WorkingDir: WorkdirInContainer,
	}
	attach, err := b.cli.ContainerExecCreate(ctx, name, execCfg)
	if err != nil {
		return nil, fmt.Errorf("exec create: %w", err)
	}
	resp, err := b.cli.ContainerExecAttach(ctx, attach.ID, container.ExecAttachOptions{})
	if err != nil {
		return nil, fmt.Errorf("exec attach: %w", err)
	}
	var pidBuf bytes.Buffer
	_, _ = stdcopy.StdCopy(&pidBuf, &pidBuf, resp.Reader)
	resp.Close() // launch stream ends when its sh -c exits (one-shot exec)
	insp, err := b.cli.ContainerExecInspect(ctx, attach.ID)
	if err != nil {
		return nil, fmt.Errorf("exec inspect: %w", err)
	}
	if insp.ExitCode != 0 {
		return nil, fmt.Errorf("async launch failed (exit %d)", insp.ExitCode)
	}
	innerPid := parseInnerPid(pidBuf.String())
	if innerPid <= 1 {
		return nil, fmt.Errorf("async launch: could not read container pid (got %q)", tail(pidBuf.String(), 100))
	}
	// identity anchor (D-05): /proc/<pid>/stat field 22 (starttime) — pid
	// reuse detection. Split AFTER the last ')' : comm may contain spaces
	// and parentheses (golden-tested).
	starttime := b.readStarttime(name, innerPid)
	// reaper: batch-probe pattern (D-06 shape, per-handle for the docker
	// axis today — the companion supervisor generalizes it in T8). Probe
	// cadence is limits.reaper_probe_ms (default 2s, operator ruling).
	h := &Handle{
		ID:     attach.ID,
		EnvID:  id,
		ExecID: attach.ID,
		PGID:   innerPid,
		Cmd:    cmd,
		State:  HandleRunning,
	}
	// output capture (spec D-33): a dedicated tail -F exec streams the
	// wrapper's redirect file to the host-side .outputs log. Single reader
	// per conn (C-3); O_APPEND line-flushed writes (C-8) survive sandboxd
	// restarts; capture dies with the handle (Risk 1).
	outputPath := b.outputPath(attach.ID)
	outFile := fmt.Sprintf("/tmp/.sb-out-%d", innerPid)
	captureDone := b.captureTail(name, outFile, outputPath)
	b.reapHandle(h, name, innerPid, starttime, captureDone)
	return h, nil
}

// outputPath is the host-side capture file for an async artifact (spec
// D-33: work_home/.outputs/<id>.log — runtime plane, kept off the workdir
// asset axis so same-name rebuilds never touch it).
func (b *Backend) outputPath(handleID string) string {
	return filepath.Join(b.workHome, ".outputs", handleID+".log")
}

// captureTail attaches a `tail -F <containerFile>` exec and streams its
// output into outputPath until the stream ends (tail killed with the handle
// family / conn close). The wrapper diverts payload stdout+stderr to the
// container file — exec streams carry only their own I/O, so this is the
// bridge from container text to the host-side capture plane. Exactly one
// reader on this conn (C-3). Line-flushed writes (C-8).
func (b *Backend) captureTail(name, containerFile, outputPath string) <-chan struct{} {
	done := make(chan struct{})
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		close(done) // no capture plane: honest absence, exec unaffected
		return done
	}
	f, err := os.OpenFile(outputPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		close(done)
		return done
	}
	tailCfg := container.ExecOptions{
		Cmd:          []string{"/bin/sh", "-c", fmt.Sprintf("tail -F %s 2>/dev/null", shellQuote(containerFile))},
		AttachStdout: true,
		AttachStderr: true,
	}
	go func() {
		defer close(done)
		defer f.Close()
		cctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cid, err := b.cli.ContainerExecCreate(cctx, name, tailCfg)
		if err != nil {
			return // capture unavailable: honest absence (graceful degradation)
		}
		tresp, err := b.cli.ContainerExecAttach(cctx, cid.ID, container.ExecAttachOptions{})
		if err != nil {
			return
		}
		// tail is not in the child's process group, so Kill's pkill -P misses
		// it: the stream dies when the container falls (tail exits on EOF) or
		// the exec conn closes with the handle's reaper path. Bounded by the
		// container's own lifetime — no leak beyond it (Risk 1 mitigated).
		// the tail exec stream is docker-multiplexed — demux via StdCopy into
		// a flush-on-write wrapper (raw Read leaked frame headers; plain
		// bufio sat unflushed because StdCopy buffers internally and tail -F
		// never EOFs to trigger its flush)
		fw := &flushWriter{f: f}
		_, _ = stdcopy.StdCopy(fw, fw, tresp.Reader)
		fw.flush()
	}()
	return done
}

// flushWriter writes through to the capture file and flushes immediately —
// line-granular durability without bufio's buffering contract mismatch with
// stdcopy (C-8: SIGKILL keeps whole lines).
type flushWriter struct {
	f *os.File
}

func (w *flushWriter) Write(p []byte) (int, error) {
	n, err := w.f.Write(p)
	if n > 0 {
		_ = w.f.Sync()
	}
	return n, err
}

func (w *flushWriter) flush() { _ = w.f.Sync() }

// reapHandle probes a running handle at reaperProbe cadence until it dies,
// then fires the death hook. Shared by ExecAsync and the boot reaper
// resurrection (C-4): one code path, zero semantic drift. captureDone
// (nullable) bounds the capture goroutine's lifetime.
// ReaperProbeDefault is the docker-axis death-watch cadence (operator
// ruling 2026-12-24): 500ms relaxed to 2s — a probe exec per async process
// per tick costs ~1-3% core at 500ms, and async death-notice latency is
// not latency-critical. Configurable via limits.reaper_probe_ms (I6).
const ReaperProbeDefault = 2 * time.Second

func (b *Backend) probeInterval() time.Duration {
	if b.reaperProbe > 0 {
		return b.reaperProbe
	}
	return ReaperProbeDefault
}

func (b *Backend) reapHandle(h *Handle, name string, innerPid int, starttime string, captureDone <-chan struct{}) {
	exitFile := fmt.Sprintf("/tmp/.sb-exit-%d", innerPid)
	go func() {
		if captureDone != nil {
			defer func() {
				<-captureDone // drain: let capture flush before we report death
			}()
		}
		poll := time.NewTicker(b.probeInterval())
		defer poll.Stop()
		probe := fmt.Sprintf("kill -0 %d 2>/dev/null && echo alive || echo dead; cat %s 2>/dev/null || echo __NOEXIT__",
			innerPid, shellQuote(exitFile))
		// grace window for a racing wrapper write, expressed in TIME not
		// ticks (the probe interval is configurable — tick-count semantics
		// would scale the window with it)
		graceTicks := 0
		graceTicksMax := max(1, int((3*time.Second)/b.probeInterval()))
		for range poll.C {
			pctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			r, err := b.execSimple(pctx, name, probe)
			cancel()
			if err != nil {
				// body-level death facts (2026-12-24 live find: docker kill
				// leaves the container EXITED, not removed — exec create
				// then fails with "is not running", which is NOT a
				// "No such" 404; the old isNotFound-only check spun the
				// reaper forever and pinned the row running):
				//   - "No such container"   → body removed (rm -f / --rm)
				//   - "is not running"      → body exited in place
				// Both mean the payload cannot be alive: honest unknown
				// (D-21) — the wrapper file died with the container, so
				// the real exit code is unreachable.
				if isNotFound(err) || strings.Contains(err.Error(), "is not running") {
					if fn := b.handleDeadHook(); fn != nil {
						fn(h.ID, "exit_unknown")
					}
					return
				}
				continue // transient exec failure is not a death fact
			}
			alive := strings.Contains(r, "alive")
			exitOut := "__NOEXIT__"
			for _, ln := range strings.Split(strings.TrimSpace(r), "\n") {
				ln = strings.TrimSpace(ln)
				if ln != "alive" && ln != "dead" && ln != "" {
					exitOut = ln
				}
			}
			if alive {
				// pid reuse check: a reused pid has a different starttime
				if starttime != "" {
					if now := b.readStarttime(name, innerPid); now != starttime {
						alive = false // identity drifted: the original is gone
					}
				}
				if alive {
					graceTicks = 0
					continue
				}
			}
			// dead (or identity drifted): resolve the terminal state honestly (D-21)
			term := terminalFromExitOut(exitOut)
			if term == "" {
				graceTicks++
				if graceTicks < graceTicksMax { // time-based grace, not tick-count
					continue
				}
				term = "exit_unknown" // dead ≥ grace with no code — honest fact
			}
			if fn := b.handleDeadHook(); fn != nil {
				fn(h.ID, term)
			}
			return
		}
	}()
}

// ReapHandleByID re-arms the death-watch reaper for a running async row
// after a platform restart (C-4 boot resurrection; L5 reattach's docker
// twin). The pid anchor comes from the LEDGER ROW (PGID = the container-
// namespace pid captured at spawn); starttime is re-read now — the old
// inspect gate probed the LAUNCH exec instance, which finishes at spawn
// and says nothing about the detached payload (a false oracle that made
// this method permanently return false; found live 2026-12-24).
// Returns false when the pid anchor is unusable: the row stays running
// and unwatched until the next boot reconcile (honest last-known).
func (b *Backend) ReapHandleByID(envID resource.ResourceID, handleID string, pid int) bool {
	if pid <= 1 {
		return false
	}
	name := b.containerName(envID)
	// starttime may race the payload's death (read fails → ""): reapHandle
	// still resolves it — kill -0 answers dead and the wrapper exit file
	// persists in the container, so the real code lands.
	starttime := b.readStarttime(name, pid)
	h := &Handle{ID: handleID, EnvID: envID, ExecID: handleID, PGID: pid, State: HandleRunning}
	b.reapHandle(h, name, pid, starttime, nil)
	return true
}

// ReapBuildByTag arms the build-row reaper (C-4): the tagged image
// appearing = image_built. Builds have no exit code — absence is never a
// death fact (stale stays honest). Caller (orchestrator boot loop) owns the
// ledger row and recovers the tag from Cmd.
func (b *Backend) ReapBuildByTag(handleID, tag string) bool {
	if tag == "" {
		return false
	}
	go b.watchBuildImage(handleID, tag)
	return true
}

// watchBuildImage polls image-inspect for a resurrected build row: the
// tagged image appearing = image_built. Build rows have no exit code —
// absence is never a death fact (C-4: stale stays honest).
func (b *Backend) watchBuildImage(handleID, tag string) {
	poll := time.NewTicker(3 * time.Second)
	defer poll.Stop()
	for range poll.C {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _, err := b.cli.ImageInspectWithRaw(ctx, tag)
		cancel()
		if err == nil {
			if fn := b.handleDeadHook(); fn != nil {
				fn(handleID, "exited(0)")
			}
			return
		}
	}
}

// readStarttime reads /proc/<pid>/stat field 22. Empty string = unresolvable
// (older kernels/odd namespaces) — the reaper then falls back to kill -0
// alone rather than lying about identity.
func (b *Backend) readStarttime(name string, pid int) string {
	return b.readStarttimeFallback(name, pid)
}

func (b *Backend) readStarttimeFallback(name string, pid int) string {
	out, err := b.execSimple(context.Background(), name, fmt.Sprintf("cat /proc/%d/stat 2>/dev/null", pid))
	if err != nil {
		return ""
	}
	idx := strings.LastIndex(out, ")")
	if idx < 0 {
		return ""
	}
	fields := strings.Fields(out[idx+1:])
	// fields[0] is state (field 3); starttime is field 22 → offset 19 here
	if len(fields) >= 20 {
		return fields[19]
	}
	return ""
}

func isDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(s) > 0
}

// terminalFromExitOut maps the wrapper file's content to a D-21 terminal
// state: "N" → exited(N); "-N"/"sig:N" → signaled; "__NOEXIT__" → "" (grace).
func terminalFromExitOut(exitOut string) string {
	exitOut = strings.TrimSpace(exitOut)
	if exitOut == "" || exitOut == "__NOEXIT__" {
		return ""
	}
	if strings.HasPrefix(exitOut, "sig:") {
		return "signaled(" + strings.TrimPrefix(exitOut, "sig:") + ")"
	}
	if isDigits(exitOut) {
		return "exited(" + exitOut + ")"
	}
	return "exit_unknown"
}

// SetHandleDeadHook registers the death-notification callback the orchestrator
// installs (audit event + piggyback delivery); terminal is the D-21 tri-state
// ("exited(N)" | "signaled(N)" | "exit_unknown"); nil = fire-and-forget.
// Guarded by hookMu: completion goroutines read the hook concurrently with
// test/daemon wiring (race-detector finding in TestBuildAsyncLedger).
func (b *Backend) SetHandleDeadHook(fn func(handleID string, terminal string)) {
	b.hookMu.Lock()
	b.onHandleDead = fn
	b.hookMu.Unlock()
}

// handleDeadHook snapshots the current callback (nil-safe).
func (b *Backend) handleDeadHook() func(handleID string, terminal string) {
	b.hookMu.RLock()
	fn := b.onHandleDead
	b.hookMu.RUnlock()
	return fn
}

// execSimple runs a short command and returns trimmed stdout (internal probe
// path; not the contract surface).
// containerAbsPath resolves a workdir-relative path into its absolute
// container-namespace path (/workspace/...). Absolute paths pass through
// cleaned. Resolution never consults the daemon filesystem — the exec
// track is the only engine and must not depend on the exec's inherited cwd.
func containerAbsPath(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = WorkdirInContainer + "/" + p
	}
	return path.Clean(p)
}

// execSimple runs a short command and returns trimmed stdout (internal probe
// path; not the contract surface).
func (b *Backend) execSimple(ctx context.Context, name, cmd string) (string, error) {
	execCfg := container.ExecOptions{
		Cmd:          []string{"/bin/sh", "-c", cmd},
		AttachStdout: true,
		WorkingDir:   WorkdirInContainer,
	}
	attach, err := b.cli.ContainerExecCreate(ctx, name, execCfg)
	if err != nil {
		return "", err
	}
	resp, err := b.cli.ContainerExecAttach(ctx, attach.ID, container.ExecAttachOptions{})
	if err != nil {
		return "", err
	}
	defer resp.Close()
	var out bytes.Buffer
	_, _ = stdcopy.StdCopy(&out, &out, resp.Reader)
	insp, err := b.cli.ContainerExecInspect(ctx, attach.ID)
	if err != nil {
		return "", err
	}
	if insp.ExitCode != 0 {
		return out.String(), fmt.Errorf("exit %d", insp.ExitCode)
	}
	return out.String(), nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func parseInnerPid(out string) int {
	out = strings.TrimSpace(out)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		n := 0
		if _, err := fmt.Sscanf(line, "%d", &n); err == nil && n > 1 {
			return n
		}
	}
	return -1
}

// Kill terminates an async process by container-namespace pid (from the
// handle). TERM then KILL; children die with the session leader's group.
func (b *Backend) Kill(ctx context.Context, id resource.ResourceID, pid int) error {
	_, err := b.Exec(ctx, id, fmt.Sprintf("kill -TERM -%[1]d 2>/dev/null; kill -TERM %[1]d 2>/dev/null; sleep 0.3; kill -KILL -%[1]d 2>/dev/null; kill -KILL %[1]d 2>/dev/null; true", pid),
		ExecOptions{Timeout: 5 * time.Second})
	return err
}

// ErrBinary is returned when file_read hits a binary file (D-08): honest
// refusal with bounded advice — the agent has the shell escape hatch.
// Image bytes take the raw ReadFileBytes path; text-only ReadFile still
// refuses every binary.
var ErrBinary = file.ErrBinary

// ErrContainerStopped is returned when file ops target a stopped container
// (D-22): explicit error, never a silent auto-start (start is the agent's
// chosen action via shell_exec or container lifecycle).
var ErrContainerStopped = fmt.Errorf("container_stopped: file operations need a running container; start it explicitly first")

// readFileRawViaExec reads any container-namespace path through exec (D-10).
// base64 is the binary-safe bridge; the size cap is checked inside the
// container before base64 runs so an oversized file never crosses the exec
// pipe (D-07).
func (b *Backend) readFileRawViaExec(ctx context.Context, name, path string) ([]byte, error) {
	path = containerAbsPath(path)
	cmd := fmt.Sprintf("if [ ! -f %[1]s ]; then echo __NOFILE__; else s=$(wc -c < %[1]s); if [ \"$s\" -gt %[2]d ]; then echo __TOOBIG__:$s; else base64 %[1]s | tr -d '\n'; fi; fi",
		shellQuote(path), file.MaxFileBytes)
	out, err := b.execSimple(ctx, name, cmd)
	if err != nil {
		return nil, fmt.Errorf("exec read %q: %w", path, err)
	}
	out = strings.TrimSpace(out)
	if strings.HasPrefix(out, "__NOFILE__") {
		return nil, fmt.Errorf("read %q: not a regular file", path)
	}
	if strings.HasPrefix(out, "__TOOBIG__:") {
		return nil, fmt.Errorf("read %q: %s exceeds the %d MB file cap (D-07)", path, strings.TrimPrefix(out, "__TOOBIG__:"), file.MaxFileBytes/(1024*1024))
	}
	raw, err := base64.StdEncoding.DecodeString(out)
	if err != nil {
		return nil, fmt.Errorf("read %q: decode: %w", path, err)
	}
	if len(raw) > file.MaxFileBytes {
		return nil, fmt.Errorf("read %q: %d bytes exceeds the %d MB file cap (D-07)", path, len(raw), file.MaxFileBytes/(1024*1024))
	}
	return raw, nil
}

// readFileViaExec is the text-only wrapper retained for internal callers
// (e.g. Dockerfile presence checks): binary refused, text normalized.
func (b *Backend) readFileViaExec(ctx context.Context, name, path string) (string, error) {
	raw, err := b.readFileRawViaExec(ctx, name, path)
	if err != nil {
		return "", err
	}
	if file.IsBinary(raw) {
		return "", ErrBinary
	}
	return string(file.DecodeText(raw)), nil
}

// writeFileViaExec writes any container-namespace path through exec:
// content streams as base64 over exec STDIN, staged to a same-dir temp then
// mv (atomic overwrite, same as the companion axis).
//
// Stdin feed, not a command argument (2026-12-25 scale finding): the old
// `echo <b64> | base64 -d` embedded the payload in the sh -c argv, which
// hits the kernel's 128KB per-argument limit (MAX_ARG_STRLEN) at ~96KB of
// content — writes above that failed with exit 255 while the contract cap
// is 10MB (D-07).
func (b *Backend) writeFileViaExec(ctx context.Context, name, path, content string) error {
	if len(content) > file.MaxFileBytes {
		return fmt.Errorf("content exceeds the %d MB file cap (D-07)", file.MaxFileBytes/(1024*1024))
	}
	path = containerAbsPath(path)
	b64 := base64.StdEncoding.EncodeToString(file.Normalize(content))
	dir := filepath.ToSlash(filepath.Dir(path))
	tmp := path + ".tmp-write"
	cmd := fmt.Sprintf("mkdir -p %s && base64 -d > %s && mv %s %s",
		shellQuote(dir), shellQuote(tmp), shellQuote(tmp), shellQuote(path))
	execCfg := container.ExecOptions{
		Cmd:          []string{"/bin/sh", "-c", cmd},
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		WorkingDir:   WorkdirInContainer,
	}
	attach, err := b.cli.ContainerExecCreate(ctx, name, execCfg)
	if err != nil {
		return fmt.Errorf("exec write %q: %w", path, err)
	}
	resp, err := b.cli.ContainerExecAttach(ctx, attach.ID, container.ExecAttachOptions{})
	if err != nil {
		return fmt.Errorf("exec write %q: %w", path, err)
	}
	defer resp.Close()
	// feed stdin in a goroutine while draining output — a big payload fills
	// the socket buffer and would deadlock if the reader weren't running
	werr := make(chan error, 1)
	go func() {
		if _, e := io.WriteString(resp.Conn, b64); e != nil {
			werr <- e
			return
		}
		werr <- resp.CloseWrite()
	}()
	var out bytes.Buffer
	_, _ = stdcopy.StdCopy(&out, &out, resp.Reader)
	if e := <-werr; e != nil {
		return fmt.Errorf("exec write %q: stdin: %w", path, e)
	}
	insp, err := b.cli.ContainerExecInspect(ctx, attach.ID)
	if err != nil {
		return fmt.Errorf("exec write %q: %w", path, err)
	}
	if insp.ExitCode != 0 {
		return fmt.Errorf("exec write %q: exit %d %s", path, insp.ExitCode, strings.TrimSpace(out.String()))
	}
	return nil
}

// searchViaExec runs the builtin search semantics inside the container
// through exec (the docker-axis twin of the companion's file.search).
// Portable across busybox and GNU userland: find + grep + stat only with
// flags both implement (find -prune / -exec ... +, grep -HnE, stat -c).
// Output shapes stay identical to the companion walker: content mode is
// `path:line:content` lines, files mode is bare paths sorted mtime desc.
func (b *Backend) searchViaExec(ctx context.Context, name, root, pattern, fileGlob string, limit int, filesMode bool) (string, string, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if root == "" {
		root = "."
	}
	root = containerAbsPath(root)
	skip := ".git node_modules __pycache__ .venv venv target dist build"
	prune := skipPruneClause(skip)
	if filesMode {
		// name match: find -name handles the exact / *.ext / *substr* shapes.
		// mtime sort via stat (busybox find has no -printf).
		glob := fileGlob
		if glob == "" || glob == "*" {
			glob = "*"
		}
		cmd := fmt.Sprintf(
			"find %s -type d \\( %s \\) -prune -o -type f -name %s -exec stat -c '%%Y %%n' {} + 2>/dev/null | sort -rn | head -%d | cut -d' ' -f2-",
			shellQuote(root), prune, shellQuote(glob), limit,
		)
		out, err := b.execSimple(ctx, name, cmd)
		if err != nil && strings.TrimSpace(out) == "" {
			return "", "", fmt.Errorf("exec files-search: %w", err)
		}
		return strings.TrimSpace(out), "", nil
	}
	// content mode: find prunes the skip dirs (grep --exclude-dir is GNU-only),
	// grep -HnE prints path:line:content and one POSIX-compatible exit code
	// (0 match, 1 no match, >1 error) per batch; the pipeline's exit status
	// is head's, so a no-match sweep is silent success.
	globClause := ""
	if fileGlob != "" && fileGlob != "*" {
		globClause = " -name " + shellQuote(fileGlob)
	}
	cmd := fmt.Sprintf(
		"find %s -type d \\( %s \\) -prune -o -type f%s -exec grep -HnE -e %s {} + 2>/dev/null | head -%d",
		shellQuote(root), prune, globClause, shellQuote(pattern), limit,
	)
	out, err := b.execSimple(ctx, name, cmd)
	if err != nil && strings.TrimSpace(out) == "" {
		// find itself fails on a missing root (exit nonzero, stderr muted):
		// surface the honest failure instead of silently returning no matches.
		return "", "", fmt.Errorf("exec search: %w", err)
	}
	return strings.TrimSpace(out), "", nil
}

// skipPruneClause renders the skip-dir list as a find prune predicate.
func skipPruneClause(skip string) string {
	parts := make([]string, 0, 8)
	for _, d := range strings.Fields(skip) {
		parts = append(parts, "-name "+shellQuote(d))
	}
	return strings.Join(parts, " -o ")
}

// ContainerState reports the daemon's live truth for one body (§4.3 status
// honesty): "running", "exited", or "missing" when docker has no such
// container (带外 remove). The registry can lag reality — docker kill, OOM,
// host reboots never announce themselves — so status reconciles against
// this before speaking.
func (b *Backend) ContainerState(ctx context.Context, id resource.ResourceID) string {
	insp, err := b.cli.ContainerInspect(ctx, b.containerName(id))
	if err != nil {
		return "missing"
	}
	if insp.State == nil || !insp.State.Running {
		return "exited"
	}
	return "running"
}

// Logs returns the PID-1 console output (the container log driver's view)
// for one body — the observation half of the death story: status says the
// body died (body_died), inspect tail answers WHY. stdout/stderr are
// demultiplexed via stdcopy into one stream; tail bounds the return to the
// last N lines (0 = whole log, bounded by the driver).
func (b *Backend) Logs(ctx context.Context, id resource.ResourceID, tail int) (string, error) {
	name := b.containerName(id)
	opts := container.LogsOptions{ShowStdout: true, ShowStderr: true}
	if tail > 0 {
		opts.Tail = fmt.Sprintf("%d", tail)
	}
	resp, err := b.cli.ContainerLogs(ctx, name, opts)
	if err != nil {
		return "", fmt.Errorf("logs %q: %w", name, err)
	}
	defer resp.Close()
	var out bytes.Buffer
	// TTY-less containers (everything this platform creates) multiplex
	// stdout/stderr with frame headers — demux into one stream.
	_, _ = stdcopy.StdCopy(&out, &out, resp)
	return out.String(), nil
}

// ensureRunning guards file ops against stopped containers (D-22).
func (b *Backend) ensureRunning(ctx context.Context, name string) error {
	insp, err := b.cli.ContainerInspect(ctx, name)
	if err != nil {
		return fmt.Errorf("inspect %q: %w", name, err)
	}
	if insp.State == nil || !insp.State.Running {
		return ErrContainerStopped
	}
	return nil
}

// ReadFile reads a file inside the container — ONE engine, the container
// namespace is the only truth (2026-12-18: the host fast path is retired).
// The old bind-mount translation answered from the daemon's own filesystem;
// containerized deployments (daemon itself in a container, §13.1) silently
// diverged — writes landed in the daemon's overlay ("written: true" while
// the target container saw nothing), reads served shadow copies. One path,
// one truth: base64 over exec. Binary content is refused with bounded
// advice (D-08).
func (b *Backend) ReadFile(ctx context.Context, id resource.ResourceID, path string) (string, error) {
	name := b.containerName(id)
	if err := b.ensureRunning(ctx, name); err != nil {
		return "", err
	}
	return b.readFileViaExec(ctx, name, path)
}

// ReadFileBytes is the image-aware raw read used by file_read: text and
// recognized image bytes (supported or known-but-unsupported, for the
// tool's advice path) pass; any other binary still hits D-08.
func (b *Backend) ReadFileBytes(ctx context.Context, id resource.ResourceID, path string) ([]byte, error) {
	name := b.containerName(id)
	if err := b.ensureRunning(ctx, name); err != nil {
		return nil, err
	}
	raw, err := b.readFileRawViaExec(ctx, name, path)
	if err != nil {
		return nil, err
	}
	if file.IsBinary(raw) && !file.IsImage(raw) {
		return nil, ErrBinary
	}
	return raw, nil
}

// WriteFile writes a file inside the container — the exec track only
// (mirrors ReadFile's single-engine ruling). Content normalized to UTF-8
// LF no BOM; staged to a same-dir temp then mv (atomicity preserved).
func (b *Backend) WriteFile(ctx context.Context, id resource.ResourceID, path, content string) error {
	name := b.containerName(id)
	if err := b.ensureRunning(ctx, name); err != nil {
		return err
	}
	return b.writeFileViaExec(ctx, name, path, content)
}

// BuiltinSearch runs the search ON THE TARGET (truth T5, the companion
// axis ruling generalized): grep runs inside the container through exec,
// only match lines cross back. The host-side walker is retired with the
// host fast path — a bind mount is a transport detail, never the file
// truth for a namespace the daemon doesn't share.
func (b *Backend) BuiltinSearch(ctx context.Context, id resource.ResourceID, root, pattern, fileGlob string, limit int) (string, string, error) {
	name := b.containerName(id)
	if err := b.ensureRunning(ctx, name); err != nil {
		return "", "", err
	}
	return b.searchViaExec(ctx, name, root, pattern, fileGlob, limit, false)
}

// BuiltinListFiles is the files-mode twin (D-46): same engine, name match.
func (b *Backend) BuiltinListFiles(ctx context.Context, id resource.ResourceID, root, fileGlob string, limit int) (string, string, error) {
	name := b.containerName(id)
	if err := b.ensureRunning(ctx, name); err != nil {
		return "", "", err
	}
	return b.searchViaExec(ctx, name, root, "", fileGlob, limit, true)
}

// BuildOptions tunes container_build.
type BuildOptions struct {
	Tag        string // required — explicit tags prevent collision (AD-023)
	Dockerfile string // workdir-relative, default "Dockerfile"
}

// buildMu serializes builds per env (C-9): same-tag double build races at
// the daemon (last-write-wins) and double-buffers the context in memory.
var buildMu sync.Map // container name -> *sync.Mutex

// randBldID generates the platform-owned build handle id (C-2): never
// derived from tag/env/dockerfile (agent-controlled) — injection channel.
func randBldID() string {
	var b [6]byte
	if _, err := crand.Read(b[:]); err != nil {
		return fmt.Sprintf("bld-%d", time.Now().UnixNano())
	}
	return "bld-" + hex.EncodeToString(b[:])
}

// BuildAsync builds an image from a Dockerfile inside the container's
// workdir and returns a ledger handle immediately (spec D-35): the build
// runs in a background goroutine streaming the daemon's JSON progress to
// the host-side capture log; terminal state fires image_built/build_failed
// audit via the same death-hook plumbing as exec handles.
// The build context is pulled FROM the target through CopyFromContainer
// (docker's own tar stream) — the container namespace stays the only truth
// (2026-12-18: the host-side tarDir walk retired with the host fast path;
// containerized daemons cannot see the bind-mount source, and pretending
// otherwise built images from ghost contexts).
func (b *Backend) BuildAsync(ctx context.Context, id resource.ResourceID, opts BuildOptions) (*Handle, string, error) {
	if opts.Tag == "" {
		return nil, "", fmt.Errorf("tag is required (explicit tags prevent collision)")
	}
	name := b.containerName(id)
	dfRel := opts.Dockerfile
	if dfRel == "" {
		dfRel = "Dockerfile"
	}
	if err := b.ensureRunning(ctx, name); err != nil {
		return nil, "", fmt.Errorf("build source %q: %w", name, err)
	}
	// dockerfile presence check is namespace-truthful (exec, not host stat)
	if _, err := b.readFileViaExec(ctx, name, dfRel); err != nil {
		return nil, "", fmt.Errorf("dockerfile_missing: %q not found in the container workdir", dfRel)
	}

	// per-env build mutex (C-9): second concurrent build = typed refusal
	muAny, _ := buildMu.LoadOrStore(name, &sync.Mutex{})
	mu := muAny.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, "", fmt.Errorf("build_in_progress: env %q already has a build running (wait for it before rebuilding)", name)
	}

	h := &Handle{
		ID:    randBldID(),
		EnvID: id,
		PGID:  0, // builds have no killable pid (not a process we can signal)
		Cmd:   fmt.Sprintf("build %s (dockerfile=%s)", opts.Tag, dfRel),
		State: HandleRunning,
	}
	outputPath := b.outputPath(h.ID)
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		mu.Unlock()
		return nil, "", fmt.Errorf("capture plane: %w", err)
	}

	// pull the whole workdir as the build context (docker's native tar).
	// CopyFromContainer prefixes every entry with the base dir name
	// ("workspace/Dockerfile") — stripTarPrefix re-emits them at the
	// context root, the shape ImageBuild expects.
	rawTar, _, err := b.cli.CopyFromContainer(ctx, name, WorkdirInContainer)
	if err != nil {
		mu.Unlock()
		return nil, "", fmt.Errorf("build context pull: %w", err)
	}
	ctxTar := stripTarPrefix(rawTar, filepath.Base(WorkdirInContainer))
	// NOTE: ownership of both streams transfers to the build goroutine —
	// closing on return would hand ImageBuild a dead stream (the goroutine
	// outlives this function by design, D-35).

	// detached ctx: the build outlives the MCP tool call that started it —
	// the request-scoped ctx cancels the moment container_build returns
	// ("context canceled" in the capture log was exactly this).
	bctx := context.Background()
	go func() {
		defer mu.Unlock()
		f, ferr := os.OpenFile(outputPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if ferr != nil {
			if fn := b.handleDeadHook(); fn != nil {
				fn(h.ID, "exit_unknown")
			}
			return
		}
		defer f.Close()
		defer rawTar.Close() // consumed here — the stream's only reader lives in this goroutine
		resp, berr := b.cli.ImageBuild(bctx, ctxTar, types.ImageBuildOptions{
			Tags:       []string{opts.Tag},
			Dockerfile: filepath.ToSlash(dfRel),
		})
		if berr != nil {
			fmt.Fprintf(f, "ERROR: %v\n", berr)
			if fn := b.handleDeadHook(); fn != nil {
				fn(h.ID, "build_failed")
			}
			return
		}
		defer resp.Body.Close()
		// structured progress: Docker's JSON message stream ({stream,error,aux})
		dec := json.NewDecoder(resp.Body)
		failed := false
		for {
			var m map[string]any
			if err := dec.Decode(&m); err != nil {
				break // stream end or malformed tail — progress already logged
			}
			if ln, ok := m["stream"].(string); ok {
				fmt.Fprint(f, ln)
			}
			if e, ok := m["error"].(string); ok {
				fmt.Fprintf(f, "ERROR: %s\n", e)
				failed = true
			}
			if aux, ok := m["aux"].(map[string]any); ok {
				if id, ok := aux["ID"].(string); ok {
					fmt.Fprintf(f, "IMAGE_ID: %s\n", id)
				}
			}
		}
		f.Sync()
		if fn := b.handleDeadHook(); fn != nil {
			if failed {
				fn(h.ID, "build_failed")
			} else {
				fn(h.ID, "exited(0)")
			}
		}
	}()
	return h, "", nil
}

// clip truncates output keeping the tail (spec §4.2: 截断留尾).
func clip(s string) string {
	const maxOut = 64 * 1024
	if len(s) <= maxOut {
		return s
	}
	return s[len(s)-maxOut:]
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// OpenSession starts a persistent shell inside the container (one exec with
// AttachStdin) and returns its pipes. The caller frames commands with
// pkg/shell markers; the session's cwd/exports persist across commands.
func (b *Backend) OpenSession(ctx context.Context, id resource.ResourceID, shellCmd []string) (io.WriteCloser, io.Reader, func(), error) {
	if len(shellCmd) == 0 {
		shellCmd = []string{"/bin/sh"}
	}
	execCfg := container.ExecOptions{
		Cmd:          shellCmd,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		// cwd pinned to the workspace base (same rule as one-shot exec)
		WorkingDir: WorkdirInContainer,
	}
	attach, err := b.cli.ContainerExecCreate(ctx, b.containerName(id), execCfg)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("session exec create: %w", err)
	}
	resp, err := b.cli.ContainerExecAttach(ctx, attach.ID, container.ExecAttachOptions{})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("session exec attach: %w", err)
	}
	// docker multiplexes stdout/stderr on one stream when Tty=false — unwrap
	// so the drain goroutine sees pure payload
	pr, pw := io.Pipe()
	go func() {
		_, _ = stdcopy.StdCopy(pw, pw, resp.Reader)
		pw.Close()
	}()
	stdin := &stdinWriter{conn: resp.Conn}
	teardown := func() {
		resp.Close()
	}
	return stdin, pr, teardown, nil
}

// stdinWriter is the exec connection's write half as io.WriteCloser.
type stdinWriter struct {
	conn net.Conn
}

func (w *stdinWriter) Write(p []byte) (int, error) { return w.conn.Write(p) }
func (w *stdinWriter) Close() error                { return w.conn.Close() }
