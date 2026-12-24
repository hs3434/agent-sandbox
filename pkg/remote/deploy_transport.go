package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hs3434/agent-sandbox/internal/deploy"
	"github.com/hs3434/agent-sandbox/pkg/companion"
	"github.com/hs3434/agent-sandbox/pkg/file"
)

// --- deploy.Transport surface (task e2994cbd D-42) -------------------------
// These adapters expose the pieces the deployer needs over the SAME ssh
// channel thin mode already uses (C-16: no new credential, no new channel).

// ExecRaw runs a command and returns (stdout, exitCode, err) with an explicit
// timeout — the deployer's per-action budget (spec §3.2.8).
func (b *Backend) ExecRaw(ctx context.Context, machine, cmd string, timeout time.Duration) (string, int, error) {
	res, err := b.Exec(ctx, machine, cmd, ExecOptions{Timeout: timeout})
	if err != nil {
		return "", -1, err
	}
	return res.Stdout, res.ExitCode, nil
}

// UploadBinary writes raw bytes via SFTP WITHOUT text normalization
// (binary-safe): file.Normalize would corrupt any 0x0D byte in an ELF/PE
// image. sftpWrite itself is tmp+PosixRename (C-18 atomic staging).
func (b *Backend) UploadBinary(ctx context.Context, machine, remotePath string, data []byte) error {
	return b.sftpWrite(ctx, machine, remotePath, data)
}

// CompanionPing rounds the ping RPC through the companion client and
// returns the server's self-reported proto version. ok=false when the
// channel is down (transport error or negative ack).
// ONLY the parked hard-state refuses to dial (AD-041): the deployer's
// startup probe IS a legitimate wake (boot scan / lazy fallback / upgrade
// are work — they own reconnection), and "disconnected" is just the
// not-currently-connected fact, not a do-not-disturb sign. The first cut
// of this gate also refused on disconnected, which deadlocked every
// deploy: tier1 shut the old server down (conn dies → disconnected), the
// fresh server came up, and the probe then refused to dial the very thing
// it was probing for — "startup-probe timeout" forever, machine stuck
// thin. Parked machines (machine_disconnect / idle sweep) still refuse:
// the sweep's whole point is that background probes don't wake them;
// work-driven wakes go through EnsureDeployed, which unparks first.
func (c *CompanionClient) PingVersion(ctx context.Context) (string, bool) {
	if c.Parked() {
		return "", false
	}
	res, err := c.Call(ctx, "ping", nil)
	if err != nil || res["ok"] != true {
		return "", false
	}
	v, _ := res["proto_version"].(string)
	return v, true
}

// Shutdown asks the companion to exit gracefully (the D-43 chain's tier 1).
// Returns false when the channel is dead — the caller falls through tiers.
func (c *CompanionClient) Shutdown(ctx context.Context) bool {
	ctx2, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := c.Call(ctx2, "shutdown", nil)
	return err == nil
}

// deployTransport adapts one Backend + CompanionClient to deploy.Transport.
type deployTransport struct {
	b       *Backend
	ccOf    func(machine string) *CompanionClient
	osOf    func(machine string) string
	probeTo time.Duration
}

func (t *deployTransport) Exec(ctx context.Context, machine, cmd string, timeout time.Duration) (string, int, error) {
	return t.b.ExecRaw(ctx, machine, cmd, timeout)
}

func (t *deployTransport) UploadBinary(ctx context.Context, machine, remotePath string, data []byte) error {
	return t.b.UploadBinary(ctx, machine, remotePath, data)
}

func (t *deployTransport) HomeDir(ctx context.Context, machine string) (string, error) {
	// hard ceiling: the exec below has its own timeout, but the master
	// rebuild chain (ensureAlive) can stack retries — this ctx bound makes
	// the deployer honest about WHERE it is stuck (fail fast, park, retry).
	hctx, cancel := context.WithTimeout(ctx, t.probeTo+10*time.Second)
	defer cancel()
	type res struct {
		out  string
		exit int
		err  error
	}
	done := make(chan res, 1)
	go func() {
		var cmd string
		if t.osOf(machine) == "windows" {
			// the windows exec channel is a powershell stdin-script (no
			// PTY interference) — cmd.exe %VAR% syntax arrives unexpanded,
			// the PS env drive is the honest form (win real-machine round,
			// task e2994cbd: %USERPROFILE% echoed back verbatim).
			cmd = "Write-Output $env:USERPROFILE"
		} else {
			cmd = "echo $HOME"
		}
		out, exit, err := t.b.ExecRaw(hctx, machine, cmd, t.probeTo)
		done <- res{out, exit, err}
	}()
	select {
	case r := <-done:
		if r.err != nil || r.exit != 0 {
			return "", fmt.Errorf("home probe: exit=%d err=%v out=%q", r.exit, r.err, strings.TrimSpace(r.out))
		}
		home := strings.TrimSpace(strings.Trim(strings.TrimSpace(r.out), "\r"))
		// a usage banner or prompt noise means the probe shape is wrong —
		// refuse rather than build install paths on garbage
		if t.osOf(machine) == "windows" && (home == "" || strings.Contains(home, " ") || !strings.Contains(home, ":\\")) {
			return "", fmt.Errorf("home probe returned non-path %q", home)
		}
		return home, nil
	case <-hctx.Done():
		return "", fmt.Errorf("home probe: hard ceiling %v exceeded (machine exec wedged)", t.probeTo+10*time.Second)
	}
}

func (t *deployTransport) CompanionPing(ctx context.Context, machine string) (string, bool) {
	cc := t.ccOf(machine)
	if cc == nil {
		return "", false
	}
	// Short ceiling (2026-12-24 wedged-deploy incident, refined): a ping
	// through a half-dead transport used to dial-retry until the WHOLE run
	// budget burned (5min per attempt — the swap that would have fixed the
	// transport never got its turn). A ping is a probe: it must fail fast
	// so the pipeline advances to the repair tiers. ShutdownRPC already
	// wraps at 10s; ping gets the same shape.
	ctx2, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return cc.PingVersion(ctx2)
}

func (t *deployTransport) ShutdownRPC(ctx context.Context, machine string) bool {
	cc := t.ccOf(machine)
	if cc == nil {
		return false
	}
	return cc.Shutdown(ctx)
}

func (t *deployTransport) OSType(machine string) string { return t.osOf(machine) }

// NewDeployTransport wires the deployer's transport view of the backend.
// ccOf resolves the per-machine companion client (nil when the machine has
// no channel — absent machines ping false by construction).
func (b *Backend) NewDeployTransport(ccOf func(machine string) *CompanionClient, osOf func(machine string) string) deploy.Transport {
	return &deployTransport{b: b, ccOf: ccOf, osOf: osOf, probeTo: 20 * time.Second}
}

// connPID reads the discovery file over the thin channel and returns the
// recorded server pid ("" when unreadable — corrupt discovery is the T-3
// shape the tier chain exists for).
func (b *Backend) connPID(ctx context.Context, machine, connPath string, timeout time.Duration) string {
	out, exit, err := b.ExecRaw(ctx, machine,
		"cat "+connPath+" 2>/dev/null", timeout)
	if err != nil || exit != 0 {
		return ""
	}
	var conn struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal([]byte(file.Normalize(out)), &conn) != nil || conn.PID <= 0 {
		return ""
	}
	return fmt.Sprintf("%d", conn.PID)
}

var _ = companion.ProtoVersion // referenced by deployer via assets; keep import honest
