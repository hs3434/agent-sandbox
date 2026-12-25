// Package remote implements the ssh thin-mode backend (P0 transition rope,
// design-spec-v3 §10.0, AD-028): machines are declarative (sandbox.yaml),
// exec is blocking-only, files go over SFTP, and the connection layer
// self-heals via the ControlMaster trio hardened with round-trip probes.
//
// Honest limitations (thin mode, by design): no async exec (no kernel
// reaping without the companion — architecture debt waits for P1), no
// builds (daemon visibility), no snapshots. Windows handling: PowerShell
// via stdin-script mode, codepage mapping inherited from sandbox-mcp.
package remote

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/file"
	"github.com/hs3434/agent-sandbox/pkg/resource"
)

// Declared defaults (I6 declaration surface).
const (
	DefaultExecTimeout = 60 * time.Second
	DefaultProbeTO     = 5 * time.Second  // round-trip zombie probe
	DefaultConnectTO   = 15 * time.Second // master (re)build
	// DefaultControlPersist is the ControlMaster linger when no per-machine
	// value is set (AD-041 revision: the compose root always derives it from
	// machine_idle_seconds — the master must never self-destruct before the
	// platform's idle window; this constant is only the fallback).
	DefaultControlPersist = 1800
	DefaultSessionCap     = 4     // per-machine concurrent sessions (notice-soft, enforced in orchestrator)
	defaultCodepage       = "936" // GBK — Chinese Windows fallback (Python parity)
)

// Declared errors (I2: caller-enumerable).
// Target is one declarative machine (sandbox.yaml SSHTarget shape, AD-026).
type Target struct {
	Name   string `yaml:"name"`
	Host   string `yaml:"host"`
	Port   int    `yaml:"port,omitempty"`
	User   string `yaml:"user,omitempty"`
	Key    string `yaml:"key,omitempty"`
	OSType string `yaml:"os_type"` // linux | windows
}

// ExecOptions tunes a blocking exec.
type ExecOptions struct {
	Timeout time.Duration
}

// ExecResult is the blocking-exec result (same shape as the docker backend —
// the tool face sees one contract, OS differences are internalized).
type ExecResult struct {
	ExitCode   int
	Stdout     string
	Stderr     string
	ExitReason string
	Duration   time.Duration
}

// machineState is one connected machine: master socket + encoding info +
// session counter.
type machineState struct {
	target         Target
	socketPath     string
	state          string // connected | disconnected | reconnecting (§4.3)
	controlPersist int    // ControlMaster linger seconds (AD-041 revision: derived from the idle window, never shorter than it unless pinned)
	mu             sync.Mutex
}

// Backend is the ssh thin-mode data-plane implementation.
type Backend struct {
	mu       sync.Mutex
	machines map[string]*machineState
	sockDir  string
}

// Open prepares the backend (socket dir etc.).
func Open() (*Backend, error) {
	sockDir, err := os.MkdirTemp("", "agent-sandbox-ssh-*")
	if err != nil {
		return nil, err
	}
	return &Backend{machines: map[string]*machineState{}, sockDir: sockDir}, nil
}

func (b *Backend) Close() error {
	// tear down all masters
	b.mu.Lock()
	states := make([]*machineState, 0, len(b.machines))
	for _, st := range b.machines {
		states = append(states, st)
	}
	b.mu.Unlock()
	for _, st := range states {
		_ = b.masterExit(st)
	}
	return os.RemoveAll(b.sockDir)
}

// Capabilities honestly declares thin-mode limits (no snapshot — ssh machines
// have no body semantics; spec §10 honest declaration).
func (b *Backend) Capabilities() []resource.Capability {
	return []resource.Capability{resource.CapShell, resource.CapFiles}
}

// SetControlPersist records the per-machine ControlMaster linger (AD-041
// revision, operator ruling: ControlPersist must never fire before the
// platform's machineUsed idle window — the idle sweep is the only
// authorized early executioner). Called at declaration wiring with
// config.ResolveControlPersist(machineIdle); Connect must happen after.
func (b *Backend) SetControlPersist(name string, secs int) {
	b.mu.Lock()
	st := b.machines[name]
	b.mu.Unlock()
	if st == nil {
		return
	}
	if secs <= 0 {
		secs = DefaultControlPersist
	}
	st.mu.Lock()
	st.controlPersist = secs
	st.mu.Unlock()
}

// Connect registers + builds the ControlMaster for a declared machine.
func (b *Backend) Connect(t Target) error {
	if t.Name == "" || t.Host == "" {
		return fmt.Errorf("target name and host are required")
	}
	if t.Port == 0 {
		t.Port = 22
	}
	socket := filepath.Join(b.sockDir, t.Name+".sock")
	st := &machineState{target: t, socketPath: socket, state: "disconnected", controlPersist: DefaultControlPersist}
	b.mu.Lock()
	b.machines[t.Name] = st
	b.mu.Unlock()
	if err := b.masterUp(st); err != nil {
		return err
	}
	st.mu.Lock()
	st.state = "connected"
	st.mu.Unlock()
	return nil
}

// State reports the machine's connection state (§4.3: connected /
// disconnected / reconnecting). Unknown machine → disconnected.
func (b *Backend) State(name string) string {
	b.mu.Lock()
	st := b.machines[name]
	b.mu.Unlock()
	if st == nil {
		return "disconnected"
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.state == "" {
		return "disconnected"
	}
	return st.state
}

// TargetOf returns the declared target (host/port/os) for a machine.
func (b *Backend) TargetOf(name string) (Target, bool) {
	b.mu.Lock()
	st := b.machines[name]
	b.mu.Unlock()
	if st == nil {
		return Target{}, false
	}
	return st.target, true
}

// Disconnect tears down one machine's master and drops it from the
// registry (config hot-reload path): sessions/async handles already
// bound to it fail honestly (machine unknown), the same as a machine
// declared-then-removed across a daemon restart. The companion side is
// NOT touched — ~/.sandboxd-server stays on the remote home; a re-declare
// re-adopts it (probe→adopt, D-44).
func (b *Backend) Disconnect(name string) {
	b.mu.Lock()
	st := b.machines[name]
	delete(b.machines, name)
	b.mu.Unlock()
	if st != nil {
		_ = b.masterExit(st)
	}
}

// MasterExit drops the ControlMaster but KEEPS the machine registered
// (machine_disconnect + idle sweep, AD-041): the next work op transparently
// rebuilds via ensureAlive (AD-028 self-heal), sessions/handles on this
// machine stay addressable in the orchestrator registry. Unknown machine →
// no-op (idempotent).
func (b *Backend) MasterExit(name string) {
	b.mu.Lock()
	st := b.machines[name]
	b.mu.Unlock()
	if st == nil {
		return
	}
	_ = b.masterExit(st)
	setMachineState(st, "disconnected")
}

// EnsureConnected brings the machine's master up WITHOUT a probe round-trip
// (machine_connect path, AD-041): masterUp cleans any stale socket first,
// so this is also the explicit repair after a zombie probe would have
// failed. Idempotent for an already-live master (masterUp exits the old
// one and builds fresh — the probe-honesty tradeoff of -O check does not
// apply here: this is an explicit connect, not a lazy heal).
func (b *Backend) EnsureConnected(name string) error {
	b.mu.Lock()
	st, ok := b.machines[name]
	b.mu.Unlock()
	if !ok {
		return fmt.Errorf("machine %q not declared (sandbox.yaml machines)", name)
	}
	if err := b.masterUp(st); err != nil {
		setMachineState(st, "disconnected")
		return err
	}
	setMachineState(st, "connected")
	return nil
}

// masterUp builds/rebuilds the ControlMaster (transparent rebuild path).
// ControlPersist is the per-machine linger recorded via SetControlPersist
// (defaults to DefaultControlPersist; the compose root derives it from
// machine_idle_seconds so ssh's own timer can never preempt the platform's
// idle decision — operator ruling 2026-12-23).
func (b *Backend) masterUp(st *machineState) error {
	_ = b.masterExit(st) // clean any stale socket
	st.mu.Lock()
	persist := st.controlPersist
	st.mu.Unlock()
	if persist <= 0 {
		persist = DefaultControlPersist
	}
	args := []string{
		"-M", "-S", st.socketPath,
		"-o", fmt.Sprintf("ControlPersist=%ds", persist),
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "BatchMode=yes",
		"-o", fmt.Sprintf("ConnectTimeout=%d", int(DefaultConnectTO.Seconds())),
		"-N", "-f",
		"-p", fmt.Sprintf("%d", st.target.Port),
	}
	if st.target.Key != "" {
		args = append(args, "-i", st.target.Key)
	}
	addr := st.target.Host
	if st.target.User != "" {
		addr = st.target.User + "@" + st.target.Host
	}
	args = append(args, addr)
	// Hard budget (2026-12-24 wedged-deploy incident): ConnectTimeout only
	// bounds the TCP handshake — an sshd that accepts and then never sends
	// its banner hangs `ssh -M -N -f` FOREVER (observed live: the boot
	// deploy goroutine wedged here, the singleflight slot never released,
	// and every later spawn queued behind wg.Wait() indefinitely). The
	// master build gets the connect budget ×2 and a hard kill on expiry.
	ctx, cancel := context.WithTimeout(context.Background(), 2*DefaultConnectTO)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("master up %q: %w: %s", st.target.Name, err, tailStr(string(out), 300))
	}
	return nil
}

func (b *Backend) masterExit(st *machineState) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-S", st.socketPath, "-O", "exit",
		st.target.Host)
	return cmd.Run()
}

// probe is the AD-028 zombie check: a real round trip through the master.
// `-O check` only proves the socket file exists — zombies pass it and hang
// every new channel. echo nonce with a hard timeout is the honest probe.
func (b *Backend) probe(st *machineState) error {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultProbeTO)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-S", st.socketPath,
		"-o", "BatchMode=yes", st.target.Host, "echo probe-ok")
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("probe: %w", err)
	}
	if !strings.Contains(string(out), "probe-ok") {
		return fmt.Errorf("probe: unexpected output %q", tailStr(string(out), 100))
	}
	return nil
}

// ensureAlive implements the trio: probe → (zombie? force-exit + rebuild) →
// probe again → fail visibly (machine stays registered, status disconnected).
func (b *Backend) ensureAlive(st *machineState) error {
	if err := b.probe(st); err == nil {
		return nil
	}
	// zombie or dead: force teardown + fresh master, then re-probe
	setMachineState(st, "reconnecting")
	_ = b.masterExit(st)
	if err := b.masterUp(st); err != nil {
		setMachineState(st, "disconnected")
		return fmt.Errorf("machine %q disconnected (rebuild failed): %w", st.target.Name, err)
	}
	if err := b.probe(st); err != nil {
		setMachineState(st, "disconnected")
		return fmt.Errorf("machine %q disconnected (probe failed after rebuild): %w", st.target.Name, err)
	}
	setMachineState(st, "connected")
	return nil
}

// setMachineState records the connection state (§4.3 vocabulary).
func setMachineState(st *machineState, s string) {
	st.mu.Lock()
	st.state = s
	st.mu.Unlock()
}

// sshBaseArgs assembles the multiplexed ssh command line for exec.
func (b *Backend) sshBaseArgs(st *machineState) []string {
	args := []string{"-S", st.socketPath, "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null"}
	if st.target.Key != "" {
		args = append(args, "-i", st.target.Key)
	}
	args = append(args, "-p", fmt.Sprintf("%d", st.target.Port))
	addr := st.target.Host
	if st.target.User != "" {
		addr = st.target.User + "@" + st.target.Host
	}
	return append(args, addr)
}

// Exec runs a blocking command (thin mode's only exec mode — async reports
// unsupported; the architecture gap waits for the companion, P1).
func (b *Backend) Exec(ctx context.Context, machine, cmd string, opts ...ExecOptions) (ExecResult, error) {
	cfg := ExecOptions{Timeout: DefaultExecTimeout}
	if len(opts) > 0 && opts[0].Timeout > 0 {
		cfg = opts[0]
	}
	b.mu.Lock()
	st, ok := b.machines[machine]
	b.mu.Unlock()
	if !ok {
		return ExecResult{}, fmt.Errorf("machine %q not declared (sandbox.yaml machines)", machine)
	}
	if err := b.ensureAlive(st); err != nil {
		return ExecResult{}, err
	}

	var sh string
	windowsMode := st.target.OSType == "windows"
	if windowsMode {
		// PowerShell stdin-script mode: no PTY interference (Python parity).
		// The script rides stdin — appending it as an argv element makes
		// powershell treat it as a positional parameter and print the usage
		// banner as stdout (win real-machine round, task e2994cbd: every
		// deploy exec read usage text as command output).
		sh = "powershell.exe -NoLogo -NoProfile -Command -"
	} else {
		sh = "/bin/sh -c"
	}
	sshCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	var wrapped string
	if windowsMode {
		wrapped = sh
	} else {
		wrapped = sh + " " + shellQuotePOSIX(cmd)
	}
	ecmd := exec.CommandContext(sshCtx, "ssh", append(b.sshBaseArgs(st), wrapped)...)
	ecmd.Cancel = func() error { return ecmd.Process.Kill() } // hard kill on expiry
	ecmd.WaitDelay = 2 * time.Second                          // close pipes even if ssh lingers
	if windowsMode {
		// Encoding hardening (sandbox-mcp lesson): the stdin script is
		// decoded by PowerShell with the console's active codepage, so
		// non-ASCII command text rides as base64 and is rehydrated inside
		// PowerShell as an exact UTF-16 string — see shell.PowerShell
		// FrameCommand. Output decodes with the four-level detector
		// instead of assuming raw bytes are ASCII.
		inner := cmd
		if !strings.HasPrefix(cmd, "$__sb_cmd") {
			b64 := base64.StdEncoding.EncodeToString([]byte(cmd))
			inner = fmt.Sprintf(`[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s')) | Invoke-Expression`, b64)
		}
		ecmd.Stdin = strings.NewReader(inner + "\nexit\n")
	}
	var out, errBuf bytes.Buffer
	ecmd.Stdout = &out
	ecmd.Stderr = &errBuf
	start := time.Now()
	runErr := ecmd.Run()
	// Both platforms decode through the four-level detector (posix-enc
	// probe, 2026-12-17): UTF-8 output — the overwhelming Linux case —
	// passes through byte-exact (the detector sniffs, never transcodes
	// valid UTF-8), while legacy GBK-emitting tools (Chinese-market CLIs,
	// logs aimed at Windows clients) recover exact text instead of
	// mojibake from a bare string() cast. Symmetry with the windows branch.
	stdoutText := string(file.DecodeText(out.Bytes()))
	res := ExecResult{
		Stdout:   clipStr(stdoutText),
		Stderr:   clipStr(errBuf.String()),
		Duration: time.Since(start),
	}
	if ctxErr := sshCtx.Err(); ctxErr == context.DeadlineExceeded {
		res.ExitReason = "timeout"
		return res, nil // deterministic expiry is a fact, not an error
	}
	if exitErr, ok := runErr.(*exec.ExitError); ok {
		res.ExitCode = exitErr.ExitCode()
	} else if runErr != nil {
		return res, fmt.Errorf("ssh exec: %w", runErr)
	}
	return res, nil
}

// ReadFile reads via SFTP (byte stream — no encoding issues, thin-mode tier ✅).
// Text-only contract: any binary (including images) is refused (D-08).
func (b *Backend) ReadFile(ctx context.Context, machine, path string) (string, error) {
	data, err := b.sftpRead(ctx, machine, path)
	if err != nil {
		return "", err
	}
	if len(data) > file.MaxFileBytes {
		return "", fmt.Errorf("read %q: %d bytes exceeds the %d MB file cap (D-07)", path, len(data), file.MaxFileBytes/(1024*1024))
	}
	if file.IsBinary(data) {
		return "", file.ErrBinary
	}
	return string(file.DecodeText(data)), nil
}

// ReadFileBytes is the thin-mode image-aware raw read: text and recognized
// image signatures pass; any other binary is refused per D-08.
func (b *Backend) ReadFileBytes(ctx context.Context, machine, path string) ([]byte, error) {
	data, err := b.sftpRead(ctx, machine, path)
	if err != nil {
		return nil, err
	}
	if len(data) > file.MaxFileBytes {
		return nil, fmt.Errorf("read %q: %d bytes exceeds the %d MB file cap (D-07)", path, len(data), file.MaxFileBytes/(1024*1024))
	}
	if file.IsBinary(data) && !file.IsImage(data) {
		return nil, file.ErrBinary
	}
	return data, nil
}

// WriteFile writes atomically via SFTP (temp + rename), content normalized.
func (b *Backend) WriteFile(ctx context.Context, machine, path, content string) error {
	return b.sftpWrite(ctx, machine, path, file.Normalize(content))
}

// zombieForTest force-corrupts the master socket state (test-only hook for
// the self-healing path).
func (b *Backend) zombieForTest(machine string) {
	b.mu.Lock()
	st := b.machines[machine]
	b.mu.Unlock()
	if st != nil {
		_ = b.masterExit(st) // master gone; backend still believes it's healthy
	}
}

func shellQuotePOSIX(s string) string {
	// POSIX single-quote escape: close the quoted run, escape a literal
	// quote, reopen — '\'' is the portable form. The previous shape
	// (`\'"'"'\'`) emitted a stray backslash that corrupted embedded
	// quotes (awk '{print $1}' became unquoted and the hash probe died
	// with exit 2 — found by the deploy e2e, task e2994cbd).
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func clipStr(s string) string {
	const maxOut = 64 * 1024
	if len(s) <= maxOut {
		return s
	}
	return s[len(s)-maxOut:]
}

func tailStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func u16le(b []byte) []uint16 {
	out := make([]uint16, len(b)/2)
	for i := range out {
		out[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return out
}

// OpenSession starts a persistent remote shell (ssh host sh / powershell -)
// and returns its pipes. Same marker framing contract as the docker path.
func (b *Backend) OpenSession(ctx context.Context, machine, shellCmd string) (io.WriteCloser, io.Reader, func(), error) {
	b.mu.Lock()
	st, ok := b.machines[machine]
	b.mu.Unlock()
	if !ok {
		return nil, nil, nil, fmt.Errorf("machine %q not declared (sandbox.yaml machines)", machine)
	}
	if err := b.ensureAlive(st); err != nil {
		return nil, nil, nil, err
	}
	if shellCmd == "" {
		if st.target.OSType == "windows" {
			shellCmd = "powershell.exe -NoLogo -NoProfile -Command -"
		} else {
			shellCmd = "/bin/sh"
		}
	}
	ecmd := exec.CommandContext(ctx, "ssh", append(b.sshBaseArgs(st), shellCmd)...)
	ecmd.Cancel = func() error { return ecmd.Process.Kill() }
	ecmd.WaitDelay = 2 * time.Second
	stdin, err := ecmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("session stdin: %w", err)
	}
	stdout, err := ecmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("session stdout: %w", err)
	}
	ecmd.Stderr = ecmd.Stdout // merge: marker framing tolerates either stream
	if err := ecmd.Start(); err != nil {
		return nil, nil, nil, fmt.Errorf("session start: %w", err)
	}
	teardown := func() {
		_ = stdin.Close()
		_ = ecmd.Process.Kill()
		_ = ecmd.Wait()
	}
	return stdin, stdout, teardown, nil
}
