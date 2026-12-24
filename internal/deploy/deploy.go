// Package deploy implements unattended companion deployment (task e2994cbd,
// D-42): the daemon installs and starts its embedded sandboxd-server on a
// declared ssh machine — absent machines get a server, stale ones get
// upgraded, corrupt ones recover. Every action lands an audit row so a
// future trust model backfills from recorded facts (C-20).
//
// Privilege honesty: deploy rides the target machine's own ssh channel
// (C-16) — the same key that already grants arbitrary exec in thin mode.
// No new capability, a new decision-maker (the ruling that opened this task).
package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/companion"
)

// State names the deployer's per-machine phase (status surface).
type State string

const (
	StateIdle      State = "idle"
	StateChecking  State = "checking"
	StateUploading State = "uploading"
	StateVerifying State = "verifying"
	StateStarting  State = "starting"
	StateActive    State = "active"
	StateFailed    State = "failed"
)

// Trigger names why a deploy ran (audit row C-20).
type Trigger string

const (
	TriggerBoot    Trigger = "boot"
	TriggerLazy    Trigger = "lazy"
	TriggerUpgrade Trigger = "upgrade"
)

// AuditRow is one install action (C-20): the evidence trail.
type AuditRow struct {
	Trigger Trigger `json:"trigger"`
	Machine string  `json:"machine"`
	SHA256  string  `json:"sha256"`
	Actor   string  `json:"actor"`
	Outcome string  `json:"outcome"`
	Detail  string  `json:"detail,omitempty"`
	At      string  `json:"at"`
}

// Transport is the machine-facing surface the deployer needs: exec, raw
// SFTP upload (binary-safe, NO text normalization), and the companion
// client for ping/shutdown. Backed by pkg/remote.Backend.
type Transport interface {
	Exec(ctx context.Context, machine, cmd string, timeout time.Duration) (stdout string, exitCode int, err error)
	UploadBinary(ctx context.Context, machine, remotePath string, data []byte) error
	HomeDir(ctx context.Context, machine string) (string, error)
	CompanionPing(ctx context.Context, machine string) (protoVersion string, ok bool)
	ShutdownRPC(ctx context.Context, machine string) bool
	OSType(machine string) string
}

// Config bounds the deployer (spec §3.2.8).
type Config struct {
	OwnerID      string
	ProbeTimeout time.Duration // per-exec budget
	StartupWait  time.Duration // probe loop after start (default 30s)
	MaxAttempts  int           // per-boot cap (default 3)
	BackoffStart time.Duration // 30s
	BackoffMax   time.Duration // 5m
	DeployBudget time.Duration // ceiling for ONE Ensure run and for joiners waiting on it (default 5m; 2026-12-24 wedged-deploy incident)
}

func (c *Config) fill() {
	if c.OwnerID == "" {
		c.OwnerID = "default"
	}
	if c.ProbeTimeout <= 0 {
		c.ProbeTimeout = 20 * time.Second
	}
	if c.StartupWait <= 0 {
		c.StartupWait = 30 * time.Second
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 3
	}
	if c.BackoffStart <= 0 {
		c.BackoffStart = 30 * time.Second
	}
	if c.BackoffMax <= 0 {
		c.BackoffMax = 5 * time.Minute
	}
	if c.DeployBudget <= 0 {
		c.DeployBudget = 5 * time.Minute
	}
}

// Deployer is per-machine singleflight (RT-2): one deploy in flight per
// machine; concurrent demanders join the wait. Attempt cap parks honest
// failure in status — no retry storm.
type Deployer struct {
	mu        sync.Mutex
	transport Transport
	cfg       Config
	states    map[string]*machineDeploy
	audit     func(AuditRow)
}

type machineDeploy struct {
	state      State
	failReason string
	attempts   int
	nextRetry  time.Time
	inFlight   *sync.WaitGroup // singleflight slot (nil = idle)
	joinedErr  error           // the winner's outcome, read by bounded joiners
}

// New creates a deployer; audit receives one row per install action.
func New(t Transport, cfg Config, audit func(AuditRow)) *Deployer {
	cfg.fill()
	return &Deployer{transport: t, cfg: cfg, states: map[string]*machineDeploy{}, audit: audit}
}

// Status reports the deployer's view of one machine ("idle" for unknown).
func (d *Deployer) Status(machine string) (State, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	md, ok := d.states[machine]
	if !ok {
		return StateIdle, ""
	}
	return md.state, md.failReason
}

// Ensure drives the machine to companion-active with the embedded build.
// Singleflight: concurrent callers join the in-flight deploy's wait and
// observe its outcome. Boot-time and lazy callers share this path.
func (d *Deployer) Ensure(ctx context.Context, machine string, trigger Trigger) error {
	d.mu.Lock()
	md, ok := d.states[machine]
	if !ok {
		md = &machineDeploy{state: StateIdle}
		d.states[machine] = md
	}
	if md.inFlight != nil {
		wg := md.inFlight
		d.mu.Unlock()
		// Bounded join (2026-12-24 wedged-deploy incident): an in-flight
		// deploy can take minutes (swap+upload+verify+start+probe), but it
		// must never be an unbounded wait — a wedged winner used to pin
		// every later caller here forever (spawn tool calls hung past the
		// MCP timeout). The joiner gives the winner a full pipeline budget;
		// past that it fails honestly and the retry/backoff ladder governs
		// the next attempt.
		joined := make(chan error, 1)
		go func() { wg.Wait(); joined <- md.joinedErr }()
		select {
		case err := <-joined:
			d.mu.Lock()
			defer d.mu.Unlock()
			if md.state == StateActive && err == nil {
				return nil
			}
			return fmt.Errorf("deploy %q: joined failed run: %s", machine, md.failReason)
		case <-time.After(d.cfg.DeployBudget):
			d.mu.Lock()
			defer d.mu.Unlock()
			return fmt.Errorf("deploy %q: joined run exceeded budget %v (in flight), retry later", machine, d.cfg.DeployBudget)
		}
	}
	if md.attempts >= d.cfg.MaxAttempts && time.Now().Before(md.nextRetry) {
		defer d.mu.Unlock()
		return fmt.Errorf("deploy %q: attempt cap reached (%d), parked until %s: %s",
			machine, md.attempts, md.nextRetry.Format(time.Kitchen), md.failReason)
	}
	wg := &sync.WaitGroup{}
	wg.Add(1)
	md.inFlight = wg
	md.attempts++
	md.state = StateChecking
	md.failReason = ""
	d.mu.Unlock()

	// The run gets a hard ceiling even when the caller passed a
	// context.Background() (the boot armer does): transport layers have
	// their own timeouts now (masterUp hard kill, probe budgets), but the
	// ceiling is the belt — a wedged transport can never wedge the slot
	// forever again (2026-12-24 incident).
	runCtx, runCancel := context.WithTimeout(ctx, d.cfg.DeployBudget)
	defer runCancel()
	err := d.run(runCtx, machine, trigger, md)
	md.joinedErr = err

	d.mu.Lock()
	md.inFlight = nil
	if err != nil {
		md.state = StateFailed
		md.failReason = err.Error()
		backoff := d.cfg.BackoffStart << (md.attempts - 1) // 30s, 1m, 2m...
		if backoff > d.cfg.BackoffMax {
			backoff = d.cfg.BackoffMax
		}
		md.nextRetry = time.Now().Add(backoff)
	} else {
		md.state = StateActive
	}
	d.mu.Unlock()
	wg.Done()
	return err
}

// run is the serial pipeline: classify → (swap) → upload → verify → start → probe.
func (d *Deployer) run(ctx context.Context, machine string, trigger Trigger, md *machineDeploy) error {
	osName := d.transport.OSType(machine)
	if osName == "" {
		osName = "linux"
	}
	data, wantHash, err := serverAsset(osName)
	if err != nil {
		return d.fail(machine, trigger, wantHash, "asset: "+err.Error())
	}
	remoteBin, home, err := d.installPaths(ctx, machine, osName)
	if err != nil {
		return d.fail(machine, trigger, wantHash, "paths: "+err.Error())
	}
	log.Printf("deploy %q: paths resolved bin=%s home=%s", machine, remoteBin, home)

	// Classify: is a server already there, and is it CURRENT?
	// Currency is the binary's real sha256 (C-17 vocabulary), not the
	// protocol version: a live proto-1.0.0 server with a different binary
	// (new wrapper, new logic — same wire contract) must still swap. The
	// first cut compared proto only and a same-proto upgrade sat skipped
	// forever (W-T1, powershell task): the audit row even logged the WANT
	// hash as if it were the remote's.
	proto, alive := d.transport.CompanionPing(ctx, machine)
	if alive {
		remoteHash := ""
		if hout, hexit, herr := d.transport.Exec(ctx, machine, hashCmd(osName, remoteBin), d.cfg.ProbeTimeout); herr == nil && hexit == 0 {
			remoteHash = firstHashToken(hout)
		}
		if remoteHash == wantHash {
			d.audit(AuditRow{Trigger: trigger, Machine: machine, SHA256: wantHash, Actor: "daemon", Outcome: "skip-current", At: now()})
			return nil // already current — nothing to do
		}
		// live but OLD (proto mismatch OR binary drift): swap window
		// (spec §3.2.3, D-43 chain)
		if err := d.swapOut(ctx, machine); err != nil {
			return d.fail(machine, trigger, wantHash, "swap: "+err.Error())
		}
		detail := "binary drift"
		if proto != companion.ProtoVersion {
			detail = "proto " + proto + " -> " + companion.ProtoVersion
		}
		d.audit(AuditRow{Trigger: TriggerUpgrade, Machine: machine, SHA256: wantHash, Actor: "daemon", Outcome: "old-stopped", Detail: detail, At: now()})
	} else {
		// dead/absent: still clear any orphan holding the port (corrupt
		// discovery + live process, T-3's shape) — chain tolerates nothing
		// to kill.
		_ = d.swapOut(ctx, machine)
	}

	// Upload (C-18: sftpWrite is already tmp+rename — binary-safe path).
	// Windows: a freshly killed exe's file handle lingers briefly — one
	// grace-and-retry keeps the swap honest instead of parking on a lock
	// the OS is about to release (win real-machine round, task e2994cbd).
	md.state = StateUploading
	if err := d.transport.UploadBinary(ctx, machine, remoteBin, data); err != nil {
		if osName == "windows" {
			time.Sleep(3 * time.Second)
			err = d.transport.UploadBinary(ctx, machine, remoteBin, data)
		}
		if err != nil {
			return d.fail(machine, trigger, wantHash, "upload: "+err.Error())
		}
	}

	// Verify remote-side hash (C-17: local hash alone is not trust).
	md.state = StateVerifying
	got, exit, err := d.transport.Exec(ctx, machine, hashCmd(osName, remoteBin), d.cfg.ProbeTimeout)
	if err != nil {
		return d.fail(machine, trigger, wantHash, "hash-exec: "+err.Error())
	}
	if exit != 0 {
		return d.fail(machine, trigger, wantHash, fmt.Sprintf("hash-exit %d: %s", exit, clip(got)))
	}
	gotHash := firstHashToken(got)
	if gotHash != wantHash {
		// one re-upload, then typed failure
		if err := d.transport.UploadBinary(ctx, machine, remoteBin, data); err != nil {
			return d.fail(machine, trigger, wantHash, "reupload: "+err.Error())
		}
		got, exit, err = d.transport.Exec(ctx, machine, hashCmd(osName, remoteBin), d.cfg.ProbeTimeout)
		if err != nil || exit != 0 || firstHashToken(got) != wantHash {
			return d.fail(machine, trigger, wantHash, fmt.Sprintf("hash-mismatch want %s got %s", short(wantHash), short(firstHashToken(got))))
		}
	}

	// Start session-detached (platform-specific start command).
	md.state = StateStarting
	startCmd := startCmd(osName, home, d.cfg.OwnerID, remoteBin)
	sout, exit, err := d.transport.Exec(ctx, machine, startCmd, d.cfg.ProbeTimeout)
	if err != nil || exit != 0 {
		return d.fail(machine, trigger, wantHash, fmt.Sprintf("start exit=%d err=%v out=%s", exit, err, clip(sout)))
	}

	// Probe until ping ok + version match (≤ StartupWait).
	deadline := time.Now().Add(d.cfg.StartupWait)
	for time.Now().Before(deadline) {
		time.Sleep(1500 * time.Millisecond)
		if proto, ok := d.transport.CompanionPing(ctx, machine); ok && proto == companion.ProtoVersion {
			d.audit(AuditRow{Trigger: trigger, Machine: machine, SHA256: wantHash, Actor: "daemon", Outcome: "deployed", Detail: "proto " + companion.ProtoVersion, At: now()})
			return nil
		}
	}
	return d.fail(machine, trigger, wantHash, "startup-probe timeout")
}

// swapOut is the D-43 chain: graceful shutdown RPC → conn.json pid kill →
// user-scoped kill. Every tier tolerates the previous one having succeeded
// already (nothing to kill is fine).
func (d *Deployer) swapOut(ctx context.Context, machine string) error {
	osName := d.transport.OSType(machine)
	if osName == "" {
		osName = "linux"
	}
	// Tier 1: graceful through the live channel.
	if d.transport.ShutdownRPC(ctx, machine) {
		log.Printf("deploy %q: swap tier1 graceful shutdown ok", machine)
		time.Sleep(1 * time.Second)
		return nil
	}
	log.Printf("deploy %q: swap tier1 failed, trying tier2 (conn.json pid)", machine)
	// Tier 2: pid from conn.json (discovery may name a live server the
	// channel can't reach — transport dead, process alive). The pid kill
	// is NOT trusted as done (win real-machine lesson, task e2994cbd:
	// conn.json can lag the actual listener — a second server holds the
	// exe lock and the upload rename dies). After the pid kill, verify
	// NO sandboxd-server process remains; any survivor drops to tier 3.
	home, err := d.transport.HomeDir(ctx, machine)
	if err == nil && home != "" {
		connPath := companion.ConnPath(home, d.cfg.OwnerID)
		out, exit, err := d.transport.Exec(ctx, machine, pidCmd(osName, connPath), d.cfg.ProbeTimeout)
		if err == nil && exit == 0 {
			if pid := parseConnPID(out); pid != "" {
				log.Printf("deploy %q: swap tier2 killing pid %s", machine, pid)
				kill := fmt.Sprintf("kill %s 2>/dev/null || true", pid)
				if osName == "windows" {
					kill = fmt.Sprintf("taskkill /PID %s /F", pid)
				}
				_, _, _ = d.transport.Exec(ctx, machine, kill, d.cfg.ProbeTimeout)
				time.Sleep(1 * time.Second)
				if !anyServerProcess(ctx, machine, osName, d) {
					return nil
				}
				log.Printf("deploy %q: swap tier2 pid %s down but server processes remain — falling to tier3", machine, pid)
			} else {
				log.Printf("deploy %q: swap tier2 no pid in conn.json — falling to tier3", machine)
			}
		}
	}
	// Tier 3: user-scoped sweep (RT-5 caveat: matches every owner's server
	// of THIS ssh user; fires only when the pid is unknowable or the pid
	// kill didn't land). The bracket trick `[s]andboxd-server` keeps pkill
	// from matching its own command line (the sh -c wrapper carries the
	// pattern verbatim — a plain pattern killed the executing shell itself,
	// severing the exec before the sweep finished — deploy e2e lesson).
	kill := "pkill -u $USER -f '[s]andboxd-server' 2>/dev/null || true"
	if osName == "windows" {
		kill = "taskkill /IM sandboxd-server.exe /F"
	}
	_, _, _ = d.transport.Exec(ctx, machine, kill, d.cfg.ProbeTimeout)
	time.Sleep(2 * time.Second) // port release
	return nil
}

func (d *Deployer) installPaths(ctx context.Context, machine, osName string) (remoteBin, home string, err error) {
	home, err = d.transport.HomeDir(ctx, machine)
	if err != nil {
		return "", "", err
	}
	installDir := companion.InstallDir(home, d.cfg.OwnerID)
	name := "sandboxd-server"
	if osName == "windows" {
		name = "sandboxd-server.exe"
	}
	return filepath.ToSlash(filepath.Join(installDir, name)), home, nil
}

func (d *Deployer) fail(machine string, trigger Trigger, hash, reason string) error {
	d.audit(AuditRow{Trigger: trigger, Machine: machine, SHA256: hash, Actor: "daemon", Outcome: "failed", Detail: reason, At: now()})
	return fmt.Errorf("deploy %q: %s", machine, reason)
}

// hashCmd renders the remote hash command per platform.
func hashCmd(osName, path string) string {
	if osName == "windows" {
		return fmt.Sprintf(`(Get-FileHash -Algorithm SHA256 '%s').Hash.ToLower()`, path)
	}
	return "sha256sum " + path + " 2>/dev/null | awk '{print $1}'"
}

// pidCmd dumps conn.json verbatim — the pid is parsed client-side (JSON
// in Go). The earlier sed-extractor returned empty output through the
// daemon's mux+quote stack while the same command worked over a direct
// ssh (deploy e2e, task e2994cbd): parse locally, ship less syntax.
func pidCmd(osName, connPath string) string {
	if osName == "windows" {
		return "type " + connPath
	}
	return "cat " + connPath + " 2>/dev/null"
}

// startCmd renders the session-detached start per platform (D-30 quoting;
// windows uses schtasks per the verified lesson: Start-Process children die
// with the ssh session, schtasks task sessions survive).
func startCmd(osName, home, ownerID, remoteBin string) string {
	installDir := companion.InstallDir(home, ownerID)
	if osName == "windows" {
		// schtasks: create (overwrite) + run, session-detached (verified
		// lesson: Start-Process children die with the ssh session, schtasks
		// task sessions survive). PowerShell stdin-script syntax: `;`
		// sequencer and $null casts — the cmd.exe shapes (>nul, `&`
		// sequencing) fail to parse in PS 5.1 and the whole chain died
		// silently (win real-machine round, task e2994cbd).
		task := "sbxd-server"
		exe := strings.ReplaceAll(remoteBin, "/", "\\")
		// The exe is a windowsgui-subsystem binary (build.sh: -H windowsgui
		// — the schtasks window-flash fix): no console to flash, and no
		// stdout to redirect, so /TR stays bare. Keepalive = /SC MINUTE;
		// scheduler retries are invisible now (previously EVERY retry of a
		// dead daemon popped a fresh console window on the user's desktop).
		return fmt.Sprintf(
			`schtasks /Delete /TN %s /F 2>$null; schtasks /Create /TN %s /TR "%s -owner_id %s" /SC MINUTE /F | Out-Null; schtasks /Run /TN %s | Out-Null; Write-Output started`,
			task, task, exe, ownerID, task)
	}
	_ = installDir
	// chmod first: SFTP lands 0600, no exec bit (deploy e2e lesson); log
	// into the shared daemon dir (install dir is 0700 but owned by same user)
	return fmt.Sprintf("chmod 755 %s && nohup %s -owner_id %s >> %s/server.log 2>&1 & echo started",
		remoteBin, remoteBin, ownerID, companion.Dir(home))
}

func serverAsset(osName string) ([]byte, string, error) {
	// wired by the daemon package (assets.go) via SetAssets; keeps deploy
	// decoupled from the sandboxd main package for tests.
	assetMu.Lock()
	defer assetMu.Unlock()
	if assetFn == nil {
		return nil, "", fmt.Errorf("assets not wired (SetAssets)")
	}
	return assetFn(osName)
}

var (
	assetMu sync.Mutex
	assetFn func(goos string) ([]byte, string, error)
)

// SetAssets wires the embedded-binary accessor (called by cmd/sandboxd).
func SetAssets(fn func(goos string) ([]byte, string, error)) {
	assetMu.Lock()
	defer assetMu.Unlock()
	assetFn = fn
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func firstHashToken(s string) string {
	f := strings.Fields(strings.TrimSpace(strings.ToLower(s)))
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// pidStillAlive checks a pid's liveness on the machine (deploy observability).
func pidStillAlive(ctx context.Context, machine, osName, pid string, d *Deployer) bool {
	cmd := "kill -0 " + pid + " 2>/dev/null && echo alive || echo dead"
	out, exit, err := d.transport.Exec(ctx, machine, cmd, d.cfg.ProbeTimeout)
	if err != nil || exit != 0 {
		return false
	}
	return strings.Contains(out, "alive")
}

// anyServerProcess reports whether ANY sandboxd-server process remains on
// the machine — the tier2 exit gate (the conn.json pid can lag reality).
func anyServerProcess(ctx context.Context, machine, osName string, d *Deployer) bool {
	cmd := "pgrep -f '[s]andboxd-server' 2>/dev/null"
	if osName == "windows" {
		cmd = `powershell -NoProfile -Command "if (Get-Process sandboxd-server -ErrorAction SilentlyContinue) { Write-Output yes } else { Write-Output no }"`
	}
	out, exit, err := d.transport.Exec(ctx, machine, cmd, d.cfg.ProbeTimeout)
	if err != nil || exit != 0 {
		return false // probe failed: assume clear, tier3 sweep will catch strays
	}
	if osName == "windows" {
		return strings.Contains(strings.ToLower(out), "yes")
	}
	return strings.TrimSpace(out) != ""
}

// parseConnPID extracts the pid from a dumped conn.json (client-side).
func parseConnPID(dump string) string {
	var conn struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(dump)), &conn) != nil || conn.PID <= 0 {
		return ""
	}
	return fmt.Sprintf("%d", conn.PID)
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

// LocalHash is exposed for tests: hash bytes the way the manifest does.
func LocalHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
