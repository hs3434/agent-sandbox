package orchestrator

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/container"
	"github.com/hs3434/agent-sandbox/pkg/file"
	"github.com/hs3434/agent-sandbox/pkg/remote"
	"github.com/hs3434/agent-sandbox/pkg/resource"
	"github.com/hs3434/agent-sandbox/pkg/shell"
	"github.com/hs3434/agent-sandbox/pkg/store"
)

// execFace / fileFace / buildFace are the data-plane contracts the tool face
// drives (contract-only inter-layer traffic — I7). container.Backend and
// remote.Backend both satisfy the relevant subsets; P0 docker is the default
// route, ssh machines route by name (AD-026 machine selector semantics).
type execFace interface {
	Exec(ctx context.Context, id resource.ResourceID, cmd string, opts ...container.ExecOptions) (container.ExecResult, error)
}

// asyncExecFace is the subset that can detach a process (docker only in P0:
// the ssh thin mode is blocking-only by design, AD-026).
type asyncExecFace interface {
	ExecAsync(ctx context.Context, id resource.ResourceID, cmd string) (*container.Handle, error)
	Kill(ctx context.Context, id resource.ResourceID, pid int) error
}

type fileFace interface {
	ReadFile(ctx context.Context, id resource.ResourceID, path string) (string, error)
	WriteFile(ctx context.Context, id resource.ResourceID, path, content string) error
}

type buildFace interface {
	BuildAsync(ctx context.Context, id resource.ResourceID, opts container.BuildOptions) (*container.Handle, string, error)
}

// networkFace reports a body's network address (where others can reach it).
type networkFace interface {
	NetworkInfo(ctx context.Context, id resource.ResourceID) (container.NetAddress, error)
}

// ShellExec runs a command on the default env / named machine. Blocking mode
// returns the full result; async returns a handle (docker only in P0 — ssh
// reports unsupported honestly, AD-026).
func (o *Orchestrator) ShellExec(ctx context.Context, machine, shellID string, async bool, timeoutSecs int, cmd string) (map[string]any, error) {
	if cmd == "" {
		return nil, fmt.Errorf("cmd is required")
	}
	// session mode: run inside a persistent shell (state persists across calls)
	if shellID != "" {
		if async {
			return nil, fmt.Errorf("session exec is blocking-only (the session itself is the persistence)")
		}
		return o.ShellExecInSession(ctx, shellID, cmd, timeoutSecs)
	}
	target := machine
	if target == "" {
		target = o.defaultEnv() // follow-style default: last dwelling op
	}
	if target == "" {
		return nil, fmt.Errorf("no env exists yet — container_create first")
	}

	be := o.backendFor(target)
	ef, ok := be.(execFace)
	if !ok {
		return nil, fmt.Errorf("machine %q does not support exec", target)
	}
	// machine idle bookkeeping (AD-041): work resets the idle clock
	o.machineTouch(target)
	id := o.idFor(target)
	// work gate (ruling 2 queue-then-wake): hold the machine's R-lock for
	// the whole op — the idle sweep's disconnect (W-lock) either waits for
	// us, or we queued behind it and self-heal via wakeForWork downstream.
	// Docker envs share the gate map harmlessly (their disconnects never
	// contend, but exec/family on docker still get uniform bookkeeping).
	gate := o.machineGate(target)
	gate.RLock()
	defer gate.RUnlock()
	if async {
		af, ok := be.(asyncExecFace)
		if !ok {
			// unattended lazy fallback (task e2994cbd, D-42): absent/stale
			// companion on an opted-IN machine → deploy first, retry once.
			// C-19: machines with running handles defer the swap (the reaper
			// needs the old server alive to report their deaths) — deploy is
			// only triggered when nothing is in flight.
			if o.ensureDeploy != nil && o.machineRunningHandles(target) == 0 {
				if derr := o.ensureDeploy(ctx, target, "lazy"); derr != nil {
					return nil, fmt.Errorf("machine %q: companion absent and unattended deploy failed: %w", target, derr)
				}
				af2, ok2 := be.(asyncExecFace)
				if ok2 {
					af = af2
					ok = ok2
				}
			}
		}
		if !ok {
			return nil, fmt.Errorf("machine %q does not support async exec (thin mode is blocking-only; async needs an active companion)", target)
		}
		h, err := af.ExecAsync(ctx, id, cmd)
		if err != nil {
			return nil, err
		}
		// Final ledger guard (ghost-handle lesson): the write-ahead row IS
		// the platform's ability to address this process — an empty id or
		// pgid would be a row nobody can read or kill. Backends now reject
		// malformed spawns upstream; this is the belt under the suspenders.
		// (Locals first: a nil h must not be dereferenced in the error path.)
		var hid string
		var pgid int
		if h != nil {
			hid, pgid = h.ID, h.PGID
		}
		if h == nil || hid == "" || pgid <= 0 {
			return nil, fmt.Errorf("backend returned an unusable handle (id=%q pgid=%d) — refusing to ledger it", hid, pgid)
		}
		// ledger = the platform's record of what we manage (AD-030): a
		// running async process is ours the moment it exists. Write-ahead —
		// if we crash here, the ledger row (created) is the recovery seed.
		// Async busy-ness is LEDGER truth (no counter bracket): the sweep
		// re-checks running rows under the machine's work gate, and a
		// PutHandle failure here can no longer leak a "busy forever" pin
		// (2026-12-23 self-review fix).
		exeEnv := "docker"
		if _, isComp := be.(interface {
			ReconcileLedger(ctx context.Context) ([]map[string]any, error)
		}); isComp {
			exeEnv = "companion" // boot reconcile routes this row to daemon truth (D-21)
		}
		if err := o.store.PutHandle(store.Handle{
			ID: h.ID, EnvID: h.EnvID, PGID: h.PGID, Cmd: h.Cmd,
			State:     store.HandleRunning,
			ExeEnv:    exeEnv,
			CreatedAt: time.Now().UTC().Format(time.RFC3339),
		}); err != nil {
			return nil, fmt.Errorf("ledger write (write-ahead): %w", err)
		}
		ef, isC := be.(interface {
			SetHandleDeadHook(func(handleID string, terminal string))
		})
		if isC {
			ef.SetHandleDeadHook(o.markHandleDead)
		}
		o.auditEvent(id, "tool_call", "shell_exec async", cmd)
		return map[string]any{
			"handle_id": h.ID, "pgid": h.PGID, "state": h.State,
			"note": "output goes where your command redirects it; death arrives via piggyback/status",
		}, nil
	}
	opts := container.ExecOptions{Timeout: time.Duration(timeoutSecs) * time.Second}
	if timeoutSecs <= 0 {
		opts.Timeout = o.execTimeout
	}
	// blocking bracket (AD-041 ruling 2): the idle clock restarts when the
	// command returns — defer so every early return exits honestly
	o.machineBusyEnter(target)
	defer o.machineBusyExit(target)
	res, err := ef.Exec(ctx, id, cmd, opts)
	if err != nil {
		return nil, err
	}
	o.auditEvent(id, "tool_call", "shell_exec", fmt.Sprintf("exit=%d %s", res.ExitCode, firstLine(cmd)))
	out := map[string]any{
		"exit_code": res.ExitCode, "stdout": res.Stdout, "stderr": res.Stderr,
		"duration_ms": res.Duration.Milliseconds(),
	}
	if res.ExitReason != "" {
		out["exit_reason"] = res.ExitReason
		out["hint"] = "expired: rerun with async=true for long tasks"
	}
	o.switchDefault(target) // dwelling op: follow the workbench
	return out, nil
}

// FileRead/Write/Patch/Search route to the target's fileFace (foraging ops —
// no default switching).
func (o *Orchestrator) FileRead(ctx context.Context, machine, path string) (string, error) {
	be, id, err := o.routeFile(machine)
	if err != nil {
		return "", err
	}
	ff, ok := be.(fileFace)
	if !ok {
		return "", fmt.Errorf("machine %q does not support files", machine)
	}
	name := lastSeg(string(id))
	o.machineTouch(name) // idle clock reset (AD-041)
	gate := o.machineGate(name)
	gate.RLock()
	defer gate.RUnlock()
	return ff.ReadFile(ctx, id, path)
}

func (o *Orchestrator) FileWrite(ctx context.Context, machine, path, content string) error {
	be, id, err := o.routeFile(machine)
	if err != nil {
		return err
	}
	ff, ok := be.(fileFace)
	if !ok {
		return fmt.Errorf("machine %q does not support files", machine)
	}
	name := lastSeg(string(id))
	o.machineTouch(name) // idle clock reset (AD-041)
	gate := o.machineGate(name)
	gate.RLock()
	defer gate.RUnlock()
	return ff.WriteFile(ctx, id, path, content)
}

func (o *Orchestrator) FilePatch(ctx context.Context, machine, path, oldS, newS string, all bool) (int, error) {
	text, err := o.FileRead(ctx, machine, path)
	if err != nil {
		return 0, err
	}
	n := strings.Count(text, oldS)
	if n == 0 {
		return 0, fmt.Errorf("old_string not found in %q", path)
	}
	if !all && n > 1 {
		return 0, fmt.Errorf("old_string matches %d times — pass replace_all or narrow it", n)
	}
	updated := strings.Replace(text, oldS, newS, -1)
	if err := o.FileWrite(ctx, machine, path, updated); err != nil {
		return 0, err
	}
	return n, nil
}

// FileSearch runs ripgrep ON THE TARGET (ported from the Python predecessor):
// a host-side walk only ever saw the docker workdir and silently missed every
// remote machine. The target's own rg gives real regex/glob/context semantics
// on both axes.
// searchFace is the builtin-engine contract: companion machines run the
// builtin walker behind the file.search RPC; the docker backend runs the
// search inside the container via exec (2026-12-18: hostPath translation
// retired — the container namespace is the only file truth on both axes).
// The resource id resolves the env on the docker axis; companion machines
// key off the machine itself.
type searchFace interface {
	BuiltinSearch(ctx context.Context, id resource.ResourceID, root, pattern, fileGlob string, limit int) (matches string, diags string, err error)
	BuiltinListFiles(ctx context.Context, id resource.ResourceID, root, fileGlob string, limit int) (matches string, diags string, err error)
}

// FileSearch runs the search ON THE TARGET (ported from the Python
// predecessor's locality rule): companion machines search inside their own
// filesystem via the file.search RPC; the docker axis greps inside the
// container through exec (result lines only cross back).
func (o *Orchestrator) FileSearch(ctx context.Context, p shell.SearchParams, machine string) (*shell.SearchResult, error) {
	if p.Pattern == "" {
		return nil, fmt.Errorf("pattern is required")
	}
	name := o.machineOrDefault(machine)
	be := o.backendFor(name)
	sf, ok := be.(searchFace)
	if !ok {
		return nil, fmt.Errorf("machine %q does not support the builtin search engine", name)
	}
	id := o.idFor(name)
	o.machineTouch(name) // idle clock reset (AD-041; parity with the file family)
	gate := o.machineGate(name)
	gate.RLock()
	defer gate.RUnlock()
	if p.SearchType == "" {
		p.SearchType = "content"
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 50
	}
	fetch := limit + p.Offset
	root := p.Path
	if root == "" {
		root = "."
	}
	var matches, diags string
	var err error
	if p.SearchType == "files" {
		// files mode: the pattern IS the name glob (the rg --files shape)
		g := p.FileGlob
		if g == "" {
			g = p.Pattern
		}
		matches, diags, err = sf.BuiltinListFiles(ctx, id, root, g, fetch)
	} else {
		matches, diags, err = sf.BuiltinSearch(ctx, id, root, p.Pattern, p.FileGlob, fetch)
	}
	if err != nil {
		return nil, err
	}
	lines := splitSearchLines(matches)
	truncated := false
	if len(lines) >= fetch {
		lines = lines[:fetch]
		truncated = true
	}
	if p.Offset > 0 {
		if p.Offset >= len(lines) {
			lines = nil
		} else {
			lines = lines[p.Offset:]
		}
	}
	if len(lines) > limit {
		lines = lines[:limit]
		truncated = true
	}
	out := &shell.SearchResult{
		Matches:     lines,
		Diagnostics: diags,
		Truncated:   truncated,
		Type:        p.SearchType,
		Engine:      "builtin",
	}
	return out, nil
}

// splitSearchLines splits raw match output into lines (the walker returns
// a newline-joined block; empty input → no matches).
func splitSearchLines(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.Split(strings.TrimRight(s, "\n"), "\n")
}

// dialectFor picks the shell dialect of the target's OS.
func (o *Orchestrator) dialectFor(name string) shell.Dialect {
	if be := o.backendFor(name); be != nil {
		if t, ok := be.(interface{ TargetInfo() (string, string) }); ok {
			_, osType := t.TargetInfo()
			return shell.DialectFor(osType)
		}
	}
	return shell.PosixDialect{}
}

// BuildAsync delegates to the docker backend and registers the ledger row
// write-ahead (D-35: a running build is ours the moment it exists). The
// backend's death hook flips terminal state + audit via markHandleDead.
func (o *Orchestrator) BuildAsync(ctx context.Context, envID, tag, dockerfile string) (map[string]any, error) {
	bf, ok := o.backendFor(envID).(buildFace)
	if !ok {
		return nil, fmt.Errorf("machine %q does not support builds (thin mode: use companion, P1)", envID)
	}
	id := o.idFor(envID)
	h, warn, err := bf.BuildAsync(ctx, resource.ResourceID(envID), container.BuildOptions{Tag: tag, Dockerfile: dockerfile})
	if err != nil {
		return nil, err
	}
	// ledger write-ahead (AD-030 shape): the row is the recovery seed
	exeEnv := "docker"
	if err := o.store.PutHandle(store.Handle{
		ID: h.ID, EnvID: h.EnvID, PGID: h.PGID, Cmd: h.Cmd,
		State:     store.HandleRunning,
		ExeEnv:    exeEnv,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return nil, fmt.Errorf("ledger write (write-ahead): %w", err)
	}
	o.auditEvent(id, "tool_call", "container_build async", h.Cmd)
	// build death hook: same plumbing as exec handles (markHandleDead routes
	// bld- terminals to image_built/build_failed audit verbs)
	if ef, isC := bf.(interface {
		SetHandleDeadHook(func(handleID string, terminal string))
	}); isC {
		ef.SetHandleDeadHook(o.markHandleDead)
	}
	res := map[string]any{
		"handle_id": h.ID, "tag": tag, "env": envID, "state": h.State,
		"note": "async build: progress lands in the capture log (async_read); image_built/build_failed arrive via piggyback",
	}
	if warn != "" {
		res["warning"] = warn
	}
	return res, nil
}

// ListImages returns locally available images (create/build selection basis).
func (o *Orchestrator) ListImages(ctx context.Context) ([]string, error) {
	lm, ok := o.backend.(interface {
		ListImages(ctx context.Context) ([]string, error)
	})
	if !ok {
		return nil, fmt.Errorf("image listing not available on this backend")
	}
	imgs, err := lm.ListImages(ctx)
	if err != nil {
		return nil, err
	}
	sort.Strings(imgs)
	return imgs, nil
}

// Status is the full-body read (§4.3): what the registry knows about every
// body we manage, plus the machines we can reach and the current default.
//
// Shape discipline (v3.26): collections are name-keyed maps, the pointer is
// a scalar — `default` names one entry of `envs`, it is not a peer list.
// Everything here is read from the database + live connection facts; nothing
// is guessed.
func (o *Orchestrator) Status(ctx context.Context) (map[string]any, error) {
	envs := map[string]any{}
	records, err := o.store.ListResources(resource.TypeExecEnv)
	if err != nil {
		return nil, err
	}
	for _, m := range records {
		name := lastSeg(string(m.ID))
		// runtime truth reconciliation (§4.3: status must not lie — found
		// live 2026-12-21: docker kill left the registry saying "running"
		// forever, because out-of-band deaths never announce themselves).
		// Only docker-axis rows carry a live container to probe; the ssh
		// axis's registry rows route to the machine adapter (no body).
		// NetworkInfo below already ContainerInspects each row, so the
		// marginal cost of honesty is one extra inspect per row per poll.
		if stater, ok := o.backendFor(name).(interface {
			ContainerState(ctx context.Context, id resource.ResourceID) string
		}); ok {
			switch stater.ContainerState(ctx, m.ID) {
			case "exited":
				if m.Status == resource.StatusRunning {
					_ = o.store.UpdateStatus(m.ID, resource.StatusStopped)
					o.emit(m.ID, "error", "body_died", "out-of-band death observed (docker kill / OOM / host restart): registry running → stopped")
				}
				m.Status = resource.StatusStopped
			case "missing":
				if m.Status == resource.StatusRunning {
					_ = o.store.UpdateStatus(m.ID, resource.StatusError)
					o.emit(m.ID, "error", "body_died", "registry row without a daemon container (out-of-band remove): running → error")
				}
				m.Status = resource.StatusError
			}
		}
		// shallow view (§4.3: status = 全景浅查, inspect = 单资源深查):
		// only what an agent needs to act right now. Identity (id/tenant),
		// backend label and creation time live in resource_inspect.
		row := map[string]any{
			"status":  string(m.Status),
			"image":   m.Image,
			"workdir": o.WorkdirFor(name),
		}
		if len(m.Tags) > 0 {
			row["tags"] = m.Tags
		}
		// network address: where other bodies can reach this one (§13.2)
		if nf, ok := o.backendFor(name).(networkFace); ok {
			if addr, err := nf.NetworkInfo(ctx, m.ID); err == nil {
				row["network"] = map[string]any{
					"name": addr.Network, "ip": addr.IP, "dns": addr.DNS,
				}
			}
		}
		envs[name] = row
	}

	// machines are grouped by axis: the payload names the deployed axes
	// (docker / ssh / ...), not an abstract category.
	axes := map[string]map[string]any{}
	for name, be := range o.backendView() {
		row := map[string]any{}
		if h, ok := be.(interface{ Health() string }); ok {
			row["state"] = h.Health()
		}
		// companion channel L2 state (task e2994cbd, D-44 honesty): the
		// bridge can drop and redial within one status poll — mode flips
		// back before anyone sees the gap, so the raw channel state and
		// its last error ride the row as facts, not inference.
		if c, ok := be.(interface{ CompanionChannel() (string, string) }); ok {
			cs, ce := c.CompanionChannel()
			row["companion_channel"] = cs
			if ce != "" {
				row["companion_channel_err"] = ce
			}
		}
		// machine mode enum (T2, D-01/D-29). Marshal to string HERE — the
		// renderer compares string constants and MachineMode is a distinct
		// type (interface inequality would silently skip every case).
		row["mode"] = string(o.machineMode(name))
		// relative-file anchor disclosure (ssh axis twin of the docker
		// workdir): the companion's ~/.sandboxd/work, ack-delivered at
		// handshake. Omitted until the first handshake (honest absence).
		if cw, ok := be.(interface{ CompanionWorkdir() string }); ok {
			if wd := cw.CompanionWorkdir(); wd != "" {
				row["workdir"] = wd
			}
		}
		axis := "ssh"
		if k, ok := be.(interface{ Axis() string }); ok {
			axis = k.Axis()
		}
		if t, ok := be.(interface{ TargetInfo() (string, string) }); ok {
			addr, osType := t.TargetInfo()
			row["address"] = addr
			row["os"] = osType
		}
		if axes[axis] == nil {
			axes[axis] = map[string]any{}
		}
		axes[axis][name] = row
	}

	// Payload names the deployed axes, not abstract categories (§13.2
	// matrix): "docker" = the docker bodies this instance runs, "ssh" = the
	// ssh targets it can reach. A future axis (k8s/vm) adds its own key
	// instead of overloading these.
	out := map[string]any{
		"docker":  envs,           // collection: body name → body facts
		"default": o.defaultEnv(), // pointer: the name of one body (the workbench)
		"shells":  o.shellsKey(),  // persistent sessions (AD-031 keyed map style; D-34: shell_list absorbed)
	}
	// axis collections: "ssh" always present in P0 (stable schema), a future
	// axis (k8s/vm) adds its own key when it exists.
	for axis, rows := range axes {
		out[axis] = rows
	}
	if _, ok := out["ssh"]; !ok {
		out["ssh"] = map[string]any{}
	}
	return out, nil
}

// shellsKey renders the persistent-session inventory for status (D-34):
// by-name keyed map, action-relevant facts only (created provenance stays out
// per the AD-033 shallow/deep split).
func (o *Orchestrator) shellsKey() map[string]any {
	out := map[string]any{}
	o.mu.Lock()
	defer o.mu.Unlock()
	for id, rec := range o.sessions {
		state := rec.s.Health()
		if rec.s.Busy() {
			state = "busy"
		}
		out[id] = map[string]any{
			"state":   state,
			"env":     rec.s.Env,
			"dialect": rec.s.Dialect.Name(),
			"purpose": rec.purpose,
			// idle seconds since the last command RETURNED (AD-041): the
			// auto-close window an agent can see before it fires
			"idle_seconds": int(time.Since(rec.lastUsed).Seconds()),
		}
	}
	return out
}

// AsyncList is the honest "what did I start and is it alive" surface (D-37):
// ledger rows across all envs + shell session pseudo-rows, docker running
// rows pulled to daemon truth first (the ledger must not assert a live
// process's death — nor a dead process's life). Short TTL cache bounds the
// probe cost when the list is called in bursts.
func (o *Orchestrator) AsyncList() []map[string]any {
	return o.asyncList(true)
}

// AsyncListLive is the default agent-facing view (operator ruling
// 2026-12-24): RUNNING/OFFLINE rows and shell sessions only — the list
// answers "what is running RIGHT NOW" — running processes and live shell
// sessions only (operator refinement 2026-12-24: OFFLINE rows are excluded
// too; a frozen row is machine-level truth, not a live process — status's
// mode/companion_channel owns that axis, and rows_offline events announce
// the transition). Deaths and offline transitions arrive as notifications
// (death events → _events piggyback / the events tool), so nothing
// terminal ever sits in the list. state=all restores the terminal window.
func (o *Orchestrator) AsyncListLive() []map[string]any {
	return o.asyncList(false)
}

func (o *Orchestrator) asyncList(includeTerminal bool) []map[string]any {
	out := make([]map[string]any, 0, 8)
	// session pseudo-rows (shell:<id>) — in-memory registry
	o.mu.Lock()
	for id, rec := range o.sessions {
		state := rec.s.Health()
		if rec.s.Busy() {
			state = "busy"
		}
		out = append(out, map[string]any{
			"handle_id": "shell:" + id,
			"env":       rec.s.Env,
			"cmd":       rec.purpose,
			"state":     state,
			"kind":      "shell",
			"created":   rec.created.UTC().Format(time.RFC3339),
			// idle seconds since the last command returned (AD-041) — the
			// session auto-closes when this exceeds the idle window
			"idle_seconds": int(time.Since(rec.lastUsed).Seconds()),
		})
	}
	o.mu.Unlock()

	rows, err := o.store.ListAllHandles()
	if err != nil {
		return out // ledger unavailable: session rows still answer
	}
	// terminal-window cap (2026-12-24 payload-tax fix): the ledger has no
	// delete path by design (audit/forensics live here), so async_list
	// windows TERMINAL rows — the newest AsyncListTerminalCap kept, older
	// ones counted in `terminal_truncated`. Non-terminal rows (running /
	// offline) are NEVER truncated: they are live assertions or frozen
	// truth, both must be visible.
	now := time.Now()
	terminalKept := 0
	truncated := 0
	// notification-once (operator ruling 2026-12-24): non-running rows
	// surface ONCE in the live view — shown=false → emit + mark shown;
	// re-online (MarkHandleRunning / ClearShown on wake) re-arms them
	var toMark []string
	for i := len(rows) - 1; i >= 0; i-- { // newest first (created_at ASC → walk back)
		h := rows[i]
		nonTerminal := h.State == "running" || h.State == "offline"
		if !includeTerminal && h.State == "offline" {
			// live view: frozen rows surface exactly ONCE (the transition
			// notice), then suppress until the machine wakes again
			if !h.Shown {
				toMark = append(toMark, h.ID)
			} else {
				continue
			}
		}
		if !nonTerminal {
			if !includeTerminal {
				// live view: terminal rows surface exactly ONCE as the
				// death notice, then the event stream takes over
				if h.Shown {
					continue
				}
				toMark = append(toMark, h.ID)
			} else {
				terminalKept++
				if terminalKept > AsyncListTerminalCap {
					truncated++
					continue
				}
			}
		}
		row := map[string]any{
			"handle_id": h.ID, "env": lastSeg(string(h.EnvID)),
			"cmd": tailStr(h.Cmd, 60), "state": h.State,
			"exit_reason": h.ExitReason, "created": h.CreatedAt,
			"backend": h.ExeEnv,
			// capture field (task 472d263d, R3-3): static truth, zero remote
			// stat — exec+companion+build rows capture by default (D-41);
			// shell pseudo-rows keep output in the session buffer instead
			"capture": !strings.HasPrefix(h.ID, "shell"),
		}
		out = append(out, row)
	}
	if truncated > 0 {
		out = append(out, map[string]any{
			"state": "truncated", "terminal_truncated": truncated,
			"note": fmt.Sprintf("%d terminal rows older than the newest %d are withheld (query async_read by handle_id; the ledger retains them)", truncated, AsyncListTerminalCap),
		})
	}
	out = o.withRunningTruth(out, rows, now)
	// Mark the surfaced non-running rows BEFORE filtering: they got their
	// one display; the next call suppresses them (until re-run clears the
	// flag). Best-effort persistence — worst case a row surfaces twice.
	o.store.MarkHandlesShown(toMark)
	// live-only view: RUNNING rows + the just-surfaced once-notices survive
	// (operator refinement: offline rows excluded — a frozen row is
	// machine-level truth, not a running process; status owns that axis).
	// The in-place flip (docker running→dead via pullDockerTruth) keeps its
	// row HERE deliberately: it IS the one-time death notice. Shell
	// sessions keep health states (busy/healthy/degraded are live).
	if !includeTerminal {
		live := out[:0]
		for _, r := range out {
			id, _ := r["handle_id"].(string)
			if st, _ := r["state"].(string); st == "running" || st == "busy" || st == "healthy" || st == "degraded" || noticedSet(toMark, id) {
				live = append(live, r)
			}
		}
		out = live
	}
	return out
}

// noticedSet is a tiny membership helper for the once-notice filter.
func noticedSet(ids []string, id string) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// AsyncListTerminalCap is how many newest TERMINAL rows async_list serves
// (2026-12-24 payload-tax fix). Non-terminal rows bypass the cap.
const AsyncListTerminalCap = 50

// withRunningTruth applies the liveness pulls that used to live inline in
// AsyncList's row loop: docker running rows re-probed (2s TTL cache), build
// rows marked stale-unknown.
func (o *Orchestrator) withRunningTruth(out []map[string]any, rows []store.Handle, now time.Time) []map[string]any {
	for i := len(rows) - 1; i >= 0; i-- {
		h := rows[i]
		if h.State != "running" {
			continue
		}
		// find the emitted row (we just built it above; id match is exact)
		var row map[string]any
		for _, r := range out {
			if r["handle_id"] == h.ID {
				row = r
				break
			}
		}
		if row == nil {
			continue // truncated terminal row or absent: nothing to refresh
		}
		// docker running rows: pull truth before asserting liveness
		if h.ExeEnv == "docker" {
			if o.pullDockerTruth(&h, now) {
				row["state"] = h.State
				row["exit_reason"] = h.ExitReason
			}
		}
		// build rows resurrect-unknown: stale marker (C-4 build exception)
		if strings.HasPrefix(h.ID, "bld-") {
			row["stale"] = true
		}
	}
	return out
}

// pullDockerTruth re-probes one running docker exec row (HandleState's
// pull-truth path, shared shape). Returns true when truth changed the row.
func (o *Orchestrator) pullDockerTruth(h *store.Handle, now time.Time) bool {
	o.mu.Lock()
	cached, ok := o.pullCache[h.ID]
	o.mu.Unlock()
	if ok && now.Sub(cached) < 2*time.Second {
		return false // TTL: burst calls don't multiply probes
	}
	updated := false
	mc := o.backendFor(lastSeg(string(h.EnvID)))
	if mc != nil {
		if wh, ok := mc.(interface {
			WaitHandle(ctx context.Context, handleID string) (*container.Handle, error)
		}); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			got, err := wh.WaitHandle(ctx, h.ID)
			cancel()
			if err == nil && got != nil {
				if got.State != container.HandleRunning {
					h.State = "dead"
					h.ExitReason = fmt.Sprintf("exited(%d)", got.ExitCode)
					_ = o.store.PutHandle(*h)
					updated = true
				}
			}
		}
	}
	o.mu.Lock()
	o.pullCache[h.ID] = now
	o.mu.Unlock()
	return updated
}

// AsyncRead reads one async artifact (D-33): shell sessions answer with a
// snapshot + state aggregation; exec/build ids (grammar-gated, C-1) answer
// with the capture log tail + ledger state; companion rows answer typed
// unsupported. Any filesystem touch happens only after grammar validation.
func (o *Orchestrator) AsyncRead(handleID string) (map[string]any, error) {
	if !store.ValidHandleID(handleID) {
		return nil, fmt.Errorf("bad_handle: %q is not a known handle id shape (async_list for the inventory)", handleID)
	}
	// shell pseudo-handle: session snapshot (non-destructive, C-5)
	if store.IsShellHandle(handleID) {
		id := strings.TrimPrefix(handleID, "shell:")
		o.mu.Lock()
		rec := o.sessions[id]
		o.mu.Unlock()
		if rec == nil {
			return nil, fmt.Errorf("shell %q not found (status shows the shells key)", id)
		}
		state := rec.s.Health()
		if rec.s.Busy() {
			state = "busy"
		}
		return map[string]any{
			"handle_id": handleID, "kind": "shell", "env": rec.s.Env,
			"state": state, "purpose": rec.purpose,
			"residual": rec.s.Snapshot(),
			"note":     "residual_read: non-destructive — re-reads are stable until shell_remove",
		}, nil
	}
	h, err := o.store.GetHandle(handleID)
	if err != nil {
		return nil, fmt.Errorf("handle %q not found (async_list for the inventory)", handleID)
	}
	res := map[string]any{
		"handle_id": handleID, "state": h.State, "exit_reason": h.ExitReason,
		"cmd": h.Cmd, "env": lastSeg(string(h.EnvID)), "backend": h.ExeEnv,
	}
	// companion rows: capture tail via the file.tail RPC (task 472d263d,
	// D-39 — replaces the P1 honest refusal). Failures degrade honestly,
	// never block: the state fields above are already the truth.
	if h.ExeEnv == "companion" {
		mc := o.backendFor(lastSeg(string(h.EnvID)))
		if mc != nil {
			if ft, isFT := mc.(interface {
				FileTail(ctx context.Context, path string, maxBytes int64) ([]byte, error)
			}); isFT {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				data, terr := ft.FileTail(ctx, "out-"+handleID+".log", 64*1024)
				cancel()
				switch {
				case terr != nil:
					res["output"] = ""
					res["output_unavailable"] = "capture read failed: " + terr.Error()
				case len(data) == 0:
					res["output"] = ""
					res["note"] = "zero bytes captured"
				default:
					res["output"] = clipStr(string(file.DecodeText(data)))
				}
			} else {
				res["output"] = ""
				res["output_unavailable"] = "companion channel lacks the tail face (pre-upgrade server)"
			}
		} else {
			res["output"] = ""
			res["output_unavailable"] = "machine channel not connected"
		}
		return res, nil
	}
	// docker exec/build rows: capture log tail (64KB keep-tail, = blocking cap)
	path := filepath.Join(o.workHome, ".outputs", handleID+".log")
	if data, err := os.ReadFile(path); err == nil {
		if len(data) == 0 {
			res["output"] = ""
			res["note"] = "zero bytes captured"
		} else {
			res["output"] = clipStr(string(data))
		}
		if h.State == "running" && strings.HasPrefix(handleID, "bld-") {
			res["stale"] = true
		}
	} else {
		res["output"] = ""
		res["output_unavailable"] = "no capture file (pre-capture launch or capture-plane failure)"
	}
	return res, nil
}

// clipStr truncates keeping the tail (same bound as blocking exec output).
func clipStr(s string) string {
	const maxOut = 64 * 1024
	if len(s) <= maxOut {
		return s
	}
	return s[len(s)-maxOut:]
}

// AsyncKill disposes one async artifact (task 472d263d, D-40 strict
// dispatch). C-1: grammar first — an id that fails the whitelist touches
// nothing. Dispatch: 64hex docker exec → container kill sequence;
// cp-* companion → server kill RPC (mark-before-kill keeps the death
// honest); shell:* → pointer to shell_remove (session teardown is that
// tool's semantics, not kill's); bld-* → typed refusal (a build is not a
// signal-able process). Unknown-but-grammatical ids answer not_found.
// Every branch lands one tool_call audit line (R3-5: disposal attempts
// are traceable, incl. refusals).
func (o *Orchestrator) AsyncKill(ctx context.Context, handleID string) (map[string]any, error) {
	audit := func(action, detail string) {
		o.auditEvent(resource.ResourceID("async:"+handleID), "tool_call", action, detail)
	}
	if !store.ValidHandleID(handleID) {
		audit("async_kill refused", "bad grammar")
		return nil, fmt.Errorf("bad_handle: %q is not a known handle id shape (async_list for the inventory)", handleID)
	}
	// shell pseudo-handle: teardown lives in shell_remove (D-40: no
	// duplicate face)
	if store.IsShellHandle(handleID) {
		audit("async_kill refused", "shell session: use shell_remove")
		return nil, fmt.Errorf("use shell_remove: killing a shell session means tearing it down (shell_remove owns that semantic)")
	}
	// build handles: not a process — nothing to signal (D-40 option B rejected:
	// hiding container removal behind kill is a destructive surprise)
	if strings.HasPrefix(handleID, "bld-") {
		audit("async_kill refused", "build is not a process")
		return nil, fmt.Errorf("build is not a process (cannot be signaled) — wait for completion, or container_remove the env")
	}
	h, err := o.store.GetHandle(handleID)
	if err != nil {
		audit("async_kill refused", "unknown handle")
		return nil, fmt.Errorf("not_found: no ledger row for %q (async_list for the inventory)", handleID)
	}
	if h.State != "running" {
		audit("async_kill idempotent", "already dead: "+h.ExitReason)
		return map[string]any{"handle_id": handleID, "killed": false,
			"state": h.State, "exit_reason": h.ExitReason,
			"note": "already_dead — nothing to signal"}, nil
	}
	if h.ExeEnv != "companion" {
		// docker axis: the asyncExecFace (container-internal TERM→KILL,
		// addressed by the exec's pgid)
		be := o.backendFor(lastSeg(string(h.EnvID)))
		km, isK := be.(asyncExecFace)
		if !isK {
			audit("async_kill refused", "backend lacks the kill face")
			return nil, fmt.Errorf("backend %q lacks the kill face", h.ExeEnv)
		}
		if err := km.Kill(ctx, resource.ResourceID(h.EnvID), h.PGID); err != nil {
			if strings.Contains(err.Error(), "No such exec instance") || strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "is not running") {
				audit("async_kill refused", "docker row gone")
				return nil, fmt.Errorf("not_found: docker exec instance for %q is gone (reaper likely resolved it; async_list for truth)", handleID)
			}
			audit("async_kill failed", err.Error())
			return nil, fmt.Errorf("kill failed: %w", err)
		}
		audit("async_kill", "docker kill dispatched: "+handleID)
		return map[string]any{"handle_id": handleID, "killed": true,
			"note": "TERM→KILL dispatched in-container; async_list/async_read pull the resolved truth"}, nil
	}
	mc := o.backendFor(lastSeg(string(h.EnvID)))
	if mc == nil {
		audit("async_kill refused", "machine channel missing")
		return nil, fmt.Errorf("not_found: machine %q not connected", lastSeg(string(h.EnvID)))
	}
	{
		// companion axis: server kill RPC (handle-addressed; the push flips
		// the ledger to signaled)
		km, ok := mc.(interface {
			Kill(ctx context.Context, id resource.ResourceID, pid int) error
		})
		if !ok {
			audit("async_kill refused", "machine lacks the kill face")
			return nil, fmt.Errorf("machine %q lacks the kill face", lastSeg(string(h.EnvID)))
		}
		if err := km.Kill(ctx, resource.ResourceID(h.EnvID), h.PGID); err != nil {
			// unknown_handle → not_found (R1-11: GC'd rows and grammar-valid
			// garbage must not surface as raw kill failures)
			audit("async_kill failed", err.Error())
			return nil, fmt.Errorf("not_found: companion has no live row for %q (10min row GC may have consumed it; async_list for the inventory)", handleID)
		}
		audit("async_kill", "companion kill dispatched: "+handleID)
		return map[string]any{"handle_id": handleID, "killed": true,
			"note": "death arrives via the companion push (state flips to signaled)"}, nil
	}
}

// tailStr truncates keeping the tail for list rows.
func tailStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// ResurrectBootReapers re-arms the docker-axis reaper for running exec rows
// after a restart (C-4): the companion L5 reattach's docker twin. Dead rows
// flip honest terminal state; live rows go back under death-watch. Build
// rows can't be probed (not a process) — AsyncList marks them stale.
func (o *Orchestrator) ResurrectBootReapers() int {
	rows, err := o.store.ListRunningHandles()
	if err != nil {
		return 0
	}
	n := 0
	for _, h := range rows {
		if h.ExeEnv != "docker" || strings.HasPrefix(h.ID, "bld-") {
			continue // builds are the stale-marked exception; companion has L5
		}
		o.mu.Lock()
		if o.pullCache == nil {
			o.pullCache = map[string]time.Time{}
		}
		o.mu.Unlock()
		if b, ok := o.backendFor(lastSeg(string(h.EnvID))).(interface {
			ReapHandleByID(handleID string) bool
		}); ok && b.ReapHandleByID(h.ID) {
			n++
		}
	}
	return n
}

// HandleState resolves one handle (process_wait surface). Ledger-only is a
// lie while a companion lives: its reaper may have reaped the death after
// our last event pull, so running rows are pulled from daemon truth FIRST
// (D-21: the ledger must not assert a live process's death — nor a dead
// process's life).
func (o *Orchestrator) HandleState(handleID string) (map[string]any, error) {
	h, err := o.store.GetHandle(handleID)
	if err != nil {
		return nil, fmt.Errorf("handle %q: %w", handleID, err)
	}
	if h.State == "running" && h.ExeEnv == "companion" {
		mc := o.backendFor(lastSeg(string(h.EnvID)))
		if mc != nil {
			if wh, ok := mc.(interface {
				WaitHandle(ctx context.Context, handleID string) (*container.Handle, error)
			}); ok {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				got, err := wh.WaitHandle(ctx, h.ID)
				cancel()
				if err != nil {
					// first pull after an idle gap often wakes a dropped
					// bridge (transport err → drop): ONE retry on the fresh
					// dial before trusting the ledger's stale row
					ctx2, cancel2 := context.WithTimeout(context.Background(), 15*time.Second)
					got, err = wh.WaitHandle(ctx2, h.ID)
					cancel2()
				}
				if err == nil && got != nil {
					if got.State == container.HandleRunning {
						h.State = "running"
					} else {
						h.State = "dead"
						h.ExitReason = fmt.Sprintf("exited(%d)", got.ExitCode)
					}
					_ = o.store.PutHandle(*h) // pull-truth lands in the ledger too
				}
				// persistent pull error: ledger stands (honest last-known, D-21)
			}
		}
	}
	out := map[string]any{
		"handle_id":   h.ID,
		"state":       h.State,
		"exit_reason": h.ExitReason,
		"cmd":         h.Cmd,
	}
	return out, nil
}

// MachineMode is the T2 enum: thin = ssh passthrough (managed by operator),
// companion = sandboxd-server protocol peer, degraded = companion expected
// but unreachable. Rendering derives human strings from the enum value —
// the flip logic (W2+) only ever changes the enum, never prose.
type MachineMode string

const (
	ModeThin      MachineMode = "thin"
	ModeCompanion MachineMode = "companion"
	ModeDegraded  MachineMode = "degraded"
)

// machineMode resolves the current mode enum for a machine (T2).
func (o *Orchestrator) machineMode(name string) MachineMode {
	if mc := o.backendFor(name); mc != nil {
		if c, ok := mc.(interface{ CompanionState() string }); ok && c.CompanionState() == "active" {
			return ModeCompanion
		}
	}
	return ModeThin
}

// Inspect is the deep single-resource view (§4.3): identity, provenance,
// timing — everything status deliberately leaves out.
func (o *Orchestrator) Inspect(ctx context.Context, id string, tailLines int) (map[string]any, error) {
	rid, err := o.ResolveID(id)
	if err != nil {
		return nil, err
	}
	m, err := o.store.GetResource(rid)
	if err != nil {
		return nil, err
	}
	name := lastSeg(string(m.ID))
	out := map[string]any{
		"id":         string(m.ID),
		"name":       name,
		"type":       string(m.Type),
		"backend":    m.Backend,
		"status":     string(m.Status),
		"image":      m.Image,
		"mode":       m.Mode, // body PID-1 mode ("" = exec carrier — legacy rows)
		"workdir":    o.WorkdirFor(name),
		"created_at": m.CreatedAt.UTC().Format(time.RFC3339),
	}
	if len(m.Tags) > 0 {
		out["tags"] = m.Tags
	}
	if m.Owner != "" {
		out["owner"] = m.Owner
	}
	if nf, ok := o.backendFor(name).(networkFace); ok {
		if addr, err := nf.NetworkInfo(ctx, rid); err == nil {
			out["network"] = map[string]any{
				"name": addr.Network, "ip": addr.IP, "dns": addr.DNS,
			}
		}
	}
	// logs: the observation half of the death story — body_died tells the
	// agent THAT the body died, the tail tells WHY (PID-1 console output).
	// tailLines=0 skips the read entirely (shallow inspect stays cheap);
	// ssh-axis rows have no container body (the machine adapter doesn't
	// implement the face) → key omitted, honest absence.
	if tailLines > 0 {
		if lf, ok := o.backendFor(name).(interface {
			Logs(ctx context.Context, id resource.ResourceID, tail int) (string, error)
		}); ok {
			if logs, err := lf.Logs(ctx, rid, tailLines); err == nil {
				out["logs"] = logs
			} else {
				out["logs_error"] = err.Error()
			}
		}
	}
	return out, nil
}

// WorkdirFor exposes the invariant (tool responses tell the agent where files
// live). The display uses the host view (§13.1): the agent's paths are names
// inside /workspace, and operators inspecting the docker host see the same
// bytes at this path — in a containerized daemon the daemon-local mountpoint
// would point into the daemon's own namespace, not the shared volume.
func (o *Orchestrator) WorkdirFor(name string) string {
	host := o.workHomeHost
	if host == "" {
		host = o.workHome
	}
	return filepath.Join(host, name)
}

// PathDurable is the D-11 honesty flag: docker axis — durable iff the path
// lives in the bind-mount (workspace; the invariant f(work_home, env_name)
// zone that survives rebuild); ssh axis — the whole machine is durable
// (machine-is-env). Never blocks: pure disclosure.
func (o *Orchestrator) PathDurable(machine, path string) bool {
	name := o.machineOrDefault(machine)
	// remote machine (a backend registered under this name that is not the
	// docker default) = whole machine durable; docker (or a masked hot
	// entry falling back to the docker default) = workspace-zone durability
	be := o.backendFor(name)
	if be != nil && be != o.backend {
		return true
	}
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/workspace") {
		return false
	}
	// resolve .. segments: /workspace/../escape must NOT count (D-28 case)
	resolved := filepath.Clean(p)
	return resolved == "/workspace" || strings.HasPrefix(resolved, "/workspace/")
}

// routing ----------------------------------------------------------------

// machineRunningHandles counts ledger rows in state running for a machine
// (C-19 guard: the lazy swap defers while async work is in flight — the
// old server must stay alive to report those deaths honestly).
func (o *Orchestrator) machineRunningHandles(machine string) int {
	envID := o.idFor(machine)
	rows, err := o.store.ListHandles(envID)
	if err != nil {
		return 0 // ledger unavailable: allow deploy (worst case is honest exit_unknown rows)
	}
	n := 0
	for _, h := range rows {
		if h.State == "running" {
			n++
		}
	}
	return n
}

// backendView merges the boot snapshot with the hot-reload layer (hot
// wins; nil entries mask removed machines). Callers iterate or read-only
// — the map is a fresh merge, safe to range without holding locks.
func (o *Orchestrator) backendView() map[string]any {
	out := make(map[string]any, len(o.backends)+4)
	for k, v := range o.backends {
		out[k] = v
	}
	o.hotMu.Lock()
	for k, v := range o.hotBackends {
		out[k] = v // nil masks
	}
	o.hotMu.Unlock()
	return out
}

func (o *Orchestrator) backendFor(name string) any {
	// hot-reload layer first (ruling 2026-12-23: machines added at runtime
	// must route; a same-name re-declare/removed machine MASKS the boot
	// snapshot — nil = known-but-gone)
	o.hotMu.Lock()
	hot, hotSeen := o.hotBackends[name]
	o.hotMu.Unlock()
	if hotSeen {
		if hot == nil {
			return o.backend // masked: removed/re-declared, default route
		}
		return hot
	}
	if be, ok := o.backends[name]; ok {
		return be
	}
	return o.backend // default route = docker
}

// HotAdd registers a hot-reload machine in the routing view (compose-side
// reloadPass calls it per added/changed machine). Nil value = masked.
func (o *Orchestrator) HotAdd(name string, be any) {
	o.hotMu.Lock()
	defer o.hotMu.Unlock()
	if o.hotBackends == nil {
		o.hotBackends = map[string]any{}
	}
	o.hotBackends[name] = be
}

func (o *Orchestrator) idFor(name string) resource.ResourceID {
	return resource.NewResourceID(o.tenant, resource.TypeExecEnv, name)
}

func (o *Orchestrator) machineOrDefault(machine string) string {
	if machine != "" {
		return machine
	}
	if d := o.defaultEnv(); d != "" {
		return d
	}
	return "default"
}

func (o *Orchestrator) routeFile(machine string) (any, resource.ResourceID, error) {
	name := o.machineOrDefault(machine)
	id := o.idFor(name)
	be := o.backendFor(name)
	return be, id, nil
}

func (o *Orchestrator) defaultEnv() string {
	if o.defaultEnvName != "" {
		return o.defaultEnvName
	}
	// derive from registry: first running env
	records, err := o.store.ListResources(resource.TypeExecEnv)
	if err != nil {
		return ""
	}
	for _, m := range records {
		if m.Status == resource.StatusRunning {
			return lastSeg(string(m.ID))
		}
	}
	if len(records) > 0 {
		return lastSeg(string(records[0].ID))
	}
	return ""
}

func (o *Orchestrator) switchDefault(name string) {
	o.defaultEnvName = name
}

func (o *Orchestrator) auditEvent(id resource.ResourceID, outcome, action, detail string) {
	o.emitWithDuration(id, action, detail, 0)
}

// markHandleDead is the docker backend's death-notification consumer: ledger
// row flips to dead (explicit-only transition) + audit event so the death
// reaches agents via piggyback/status.
func (o *Orchestrator) markHandleDead(handleID string, terminal string) {
	// build outcomes carry their own audit verbs (R-04: image_built/build_failed)
	switch terminal {
	case "exited(0)":
		if h, err := o.store.GetHandle(handleID); err == nil && strings.HasPrefix(h.ID, "bld-") {
			_ = o.store.MarkHandleDead(handleID, terminal)
			o.auditEvent(h.EnvID, "", "image_built", h.Cmd)
			return
		}
	case "build_failed":
		if h, err := o.store.GetHandle(handleID); err == nil && strings.HasPrefix(h.ID, "bld-") {
			_ = o.store.MarkHandleDead(handleID, terminal)
			o.auditEvent(h.EnvID, "", "build_failed", h.Cmd)
			return
		}
	}
	if terminal == "" {
		terminal = "exit_unknown" // the one coercion allowed: absent → unknown, never 0 (D-21)
	}
	if err := o.store.MarkHandleDead(handleID, terminal); err != nil {
		// unknown handle = pre-ledger leftover; the fact is still auditable
		o.auditEvent("", "process_event", "handle dead (unrecorded)", handleID+" "+terminal)
		return
	}
	o.auditEvent("", "process_event", "handle dead", handleID+" "+terminal)
	// async liveness is LEDGER truth (AD-041 revision): no counter to exit —
	// the machine's busy-ness re-derives from running rows on every sweep,
	// so a missed or duplicated death event cannot pin a machine busy.
}

// searchGlob / listFiles: P0 host-side walk for the docker backend (workdir
// is host-visible via the invariant — the one deterministic bridge).

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// ---- persistent shell sessions (marker framing, no PTY) ----

// sessionRecord is one live shell session in the registry.
type sessionRecord struct {
	s        *shell.Session
	purpose  string
	created  time.Time
	lastUsed time.Time // idle-TTL clock (AD-041): refreshed on each exec; a busy session is never swept — the timer waits for idle
}

// ShellNew opens a persistent shell on the target (default env when no
// machine is given) and registers it.
func (o *Orchestrator) ShellNew(ctx context.Context, machine, purpose string) (*SessionInfo, error) {
	// Sessions must outlive the tool call that created them: the transport
	// runs on a process-lifetime context, not the request ctx (whose
	// cancellation would kill the shell the moment shell_new returns).
	_ = ctx
	name := o.machineOrDefault(machine)
	be := o.backendFor(name)
	d := o.dialectFor(name)
	o.machineTouch(name) // a session keeps its machine's connection alive (AD-041)
	gate := o.machineGate(name)
	gate.RLock()
	defer gate.RUnlock()

	var stdin io.WriteCloser
	var stdout io.Reader
	var teardown func()
	var err error
	switch tb := be.(type) {
	case interface {
		OpenSession(context.Context, resource.ResourceID, []string) (io.WriteCloser, io.Reader, func(), error)
	}:
		stdin, stdout, teardown, err = tb.OpenSession(o.sessCtx, o.idFor(name), d.ShellArgs())
	case interface {
		OpenSession(context.Context, string, string) (io.WriteCloser, io.Reader, func(), error)
	}:
		stdin, stdout, teardown, err = tb.OpenSession(o.sessCtx, name, strings.Join(d.ShellArgs(), " "))
	default:
		return nil, fmt.Errorf("machine %q does not support sessions", name)
	}
	if err != nil {
		return nil, err
	}

	id := fmt.Sprintf("sh-%d", time.Now().UnixNano())
	s := shell.NewSession(id, name, d, func(b []byte) error { _, werr := stdin.Write(b); return werr }, stdout, teardown)
	// unexpected death (drain exit without userland Close) → audit event →
	// piggyback delivery (spec D-33 session death awareness), AND the
	// teardown must still run: the ssh child died on its own, and without
	// ecmd.Wait() it lingers as a zombie under this process forever (the
	// Python predecessor leaked 54 over 87 days exactly this way). Close
	// is idempotent (closed flag) and its Kill on a dead pid is a no-op,
	// so the later explicit shell_remove path stays safe.
	s.OnDeath(func(did string) {
		o.auditEvent(resource.ResourceID(name), "process_event", "shell session died", did)
		teardown()
	})
	o.mu.Lock()
	if o.sessions == nil {
		o.sessions = map[string]*sessionRecord{}
	}
	o.sessions[id] = &sessionRecord{s: s, purpose: purpose, created: time.Now(), lastUsed: time.Now()}
	info := &SessionInfo{ID: id, Env: name, Dialect: d.Name(), Purpose: purpose, State: "ready"}
	// Session-cap notice (AD-028 revised: notice-soft, never hard-refuse) —
	// counted HERE, not in the backends: o.sessions is the one authoritative
	// lifecycle registry (covers ssh AND docker paths), and release piggybacks
	// on the existing teardown/death hooks. The cap is a visibility guard
	// against process-tree accumulation (Windows conhost cleanup bug) and
	// agent amnesia — it informs the agent, who decides (spec v3.5: 心智归
	// Agent); refusal would contradict the piggyback awareness stack (v3.17).
	live := 0
	for _, rec := range o.sessions {
		if rec.s.Health() != "terminated" {
			live++
		}
	}
	if live >= remote.DefaultSessionCap {
		info.Notice = fmt.Sprintf(
			"session cap: %d live sessions on %q (guard threshold %d — remote process accumulation risk). Existing: %s. Reuse one via shell_exec(shell_id=…), or shell_remove the idle ones.",
			live, name, remote.DefaultSessionCap, o.sessionIDListLocked())
		o.auditEvent(resource.ResourceID(name), "process_event",
			"session cap threshold reached", fmt.Sprintf("%d live sessions", live))
	}
	o.mu.Unlock()
	return info, nil
}

// sessionIDListLocked lists registered session IDs (caller holds o.mu).
func (o *Orchestrator) sessionIDListLocked() string {
	ids := make([]string, 0, len(o.sessions))
	for id := range o.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return strings.Join(ids, ", ")
}

// SessionInfo is the shell_new / shell_list payload row.
type SessionInfo struct {
	ID      string `json:"id"`
	Env     string `json:"env"`
	Dialect string `json:"dialect"`
	Purpose string `json:"purpose,omitempty"`
	State   string `json:"state"`
	Created string `json:"created"`
	// IdleSeconds = seconds since the last command returned (AD-041): the
	// session auto-closes when this exceeds limits.session_idle_seconds
	// (default 1800). Shown in status shells rows and async_list too.
	IdleSeconds int    `json:"idle_seconds"`
	Notice      string `json:"notice,omitempty"` // soft-cap warning etc. (AD-028 revised: inform, don't refuse)
}

// ShellExecInSession runs one blocking command inside a registered session.
func (o *Orchestrator) ShellExecInSession(ctx context.Context, shellID, cmd string, timeoutSecs int) (map[string]any, error) {
	o.mu.Lock()
	rec := o.sessions[shellID]
	o.mu.Unlock()
	if rec == nil {
		return nil, fmt.Errorf("shell %q not found (status shows the shells key)", shellID)
	}
	o.machineTouch(rec.s.Env) // session activity keeps the machine's idle clock fresh (AD-041)
	gate := o.machineGate(rec.s.Env)
	gate.RLock()
	defer gate.RUnlock()
	out, code, err := rec.s.Send(cmd, time.Duration(timeoutSecs)*time.Second)
	// idle-TTL clock (AD-041): the idle window restarts when the command
	// RETURNS (busy or not — a timed-out command still counts as activity)
	o.mu.Lock()
	rec.lastUsed = time.Now()
	o.mu.Unlock()
	res := map[string]any{
		"shell_id":  shellID,
		"exit_code": code,
		"stdout":    out,
	}
	if err != nil {
		res["note"] = err.Error()
	}
	return res, nil
}

// ShellRemove kills and unregisters a session.
func (o *Orchestrator) ShellRemove(shellID string) bool {
	o.mu.Lock()
	rec := o.sessions[shellID]
	if rec != nil {
		delete(o.sessions, shellID)
	}
	o.mu.Unlock()
	if rec == nil {
		return false
	}
	rec.s.Close()
	return true
}

// ShellList reports the live sessions (registry truth).
func (o *Orchestrator) ShellList() []SessionInfo {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]SessionInfo, 0, len(o.sessions))
	for id, rec := range o.sessions {
		state := rec.s.Health()
		if rec.s.Busy() {
			state = "busy"
		}
		out = append(out, SessionInfo{
			ID: id, Env: rec.s.Env, Dialect: rec.s.Dialect.Name(),
			Purpose: rec.purpose, State: state,
			Created:     rec.created.UTC().Format(time.RFC3339),
			IdleSeconds: int(time.Since(rec.lastUsed).Seconds()),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ---- idle lifecycle sweeps (AD-041) ----

// sessionIdlePass closes sessions idle longer than ttl (busy sessions are
// skipped — the idle clock only runs while the session is non-busy, per
// the AD-041 ruling). Swept sessions disappear from status entirely
// (ruling 4) and leave one audit event for the piggyback (ruling 5).
// Exported for tests; the ticker path is startSessionSweep.
func (o *Orchestrator) sessionIdlePass(ttl time.Duration, now time.Time) int {
	o.mu.Lock()
	victims := make([]*sessionRecord, 0, 1)
	for id, rec := range o.sessions {
		if rec.s.Busy() {
			continue // busy: the idle timer is not running
		}
		if now.Sub(rec.lastUsed) >= ttl {
			victims = append(victims, rec)
			delete(o.sessions, id) // ruling 4: gone from status at once
		}
	}
	o.mu.Unlock()
	for _, rec := range victims {
		rec.s.Close() // idempotent; teardown runs via Close
		o.auditEvent(resource.ResourceID(rec.s.Env), "", "shell_idle_closed",
			fmt.Sprintf("shell_id=%s idle_seconds=%d purpose=%q", rec.s.ID, int(now.Sub(rec.lastUsed).Seconds()), rec.purpose))
	}
	return len(victims)
}

// sweepHeartbeat is the lifecycle ticker cadence (AD-041 revision: config
// surface, default 30s). Shared by every lifecycle pass — one goroutine.
func (o *Orchestrator) sweepHeartbeat() time.Duration {
	if o.sweepInterval > 0 {
		return o.sweepInterval
	}
	return 30 * time.Second
}

// startSessionSweep ticks the session idle TTL (AD-041).
func (o *Orchestrator) startSessionSweep() {
	if o.sessionIdle <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(o.sweepHeartbeat())
		defer t.Stop()
		for {
			o.sessionIdlePass(o.sessionIdle, time.Now())
			select {
			case <-o.sessCtx.Done():
				return
			case <-t.C:
			}
		}
	}()
}
