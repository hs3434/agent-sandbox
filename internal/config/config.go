// Package config implements the sandbox.yaml declaration surface (I6: the
// user-configurable layer of every override chain) — machines, work_home
// dual-path (§13.1), DNS network, and limit overrides.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Storage is the sandboxd-side work_home view.
type Storage struct {
	WorkHome string `yaml:"work_home"`
}

// Docker groups docker-specific deployment settings (§13 dual-path + DNS).
type Docker struct {
	WorkHomeHost  string `yaml:"work_home_host"` // docker daemon's host view — bind-mount source ONLY, no os.* traffic
	Network       string `yaml:"network"`        // user-defined bridge (container-name DNS)
	Containerized bool   `yaml:"containerized"`  // sandboxd itself runs in a container
}

// Target mirrors remote.Target for YAML declaration (AD-026: registration is
// declarative, zero tools). Kind names the axis the target lives on — P0 is
// "ssh"; a k8s cluster is also a machine, but a different axis (the status
// payload reports axes: docker / ssh / ...).
type Target struct {
	Kind   string `yaml:"kind,omitempty"` // default: ssh
	Host   string `yaml:"host"`
	Port   int    `yaml:"port,omitempty"`
	User   string `yaml:"user,omitempty"`
	Key    string `yaml:"key,omitempty"`
	OSType string `yaml:"os_type"`

	// CompanionAutoDeploy opts this machine OUT of unattended server
	// deployment (task e2994cbd D-42). Default is ON (the feature-first
	// ruling); declare true to keep a machine human-pinned (the old D-13
	// posture, per-machine).
	CompanionAutoDeploy *bool `yaml:"companion_auto_deploy,omitempty"`
}

// AutoDeploy resolves the knob (nil = ON, the unattended default).
func (t Target) AutoDeploy() bool {
	return t.CompanionAutoDeploy == nil || *t.CompanionAutoDeploy
}

// Axis returns the target's axis name (default "ssh").
func (t Target) Axis() string {
	if t.Kind == "" {
		return "ssh"
	}
	return t.Kind
}

// Limits are the user-configurable overrides (contract defaults live in the
// consuming packages' DEFAULT_* constants — I6 single-hit resolution happens
// in Resolve* methods).
type Limits struct {
	ExecTimeoutSeconds int `yaml:"exec_timeout_seconds,omitempty"`
	// CaptureRetentionHours bounds the capture plane's disk life on both
	// axes (task 472d263d, D-38): files older than this are swept. 0 =
	// default 24h; explicit 0 is unavailable (YAML omitempty can't tell) —
	// use a large value instead; negative is a misconfiguration rejected
	// at Validate ("future cutoff sweeps everything incl. running files").
	CaptureRetentionHours int `yaml:"capture_retention_hours,omitempty"`
	// AuditRetentionDays bounds the audit ledger's life (2026-12-18): rows
	// older than this are pruned (boot + every 30min, same cadence as the
	// capture sweep). 0/absent = KEEP FOREVER — audits are the
	// accountability record, deletion is an explicit operator declaration,
	// never a default. Negative is a misconfiguration rejected at
	// Validate ("a negative window prunes the future").
	AuditRetentionDays int `yaml:"audit_retention_days,omitempty"`
	// SessionIdleSeconds bounds an idle persistent shell session (AD-041):
	// the idle clock starts when the session goes non-busy (a busy session
	// is never swept — the timer waits for idle). 0 = default 1800s;
	// negative rejected at Validate.
	SessionIdleSeconds int `yaml:"session_idle_seconds,omitempty"`
	// MachineIdleSeconds bounds an idle ssh machine connection (AD-041):
	// when no work has touched the machine for this long and nothing is in
	// flight (running handles, live sessions), the daemon drops the
	// transport (thin: ControlMaster exit; companion: bridge closed) and
	// parks it. Work ops transparently reconnect (AD-028 self-heal);
	// machine_connect re-pins explicitly; status NEVER dials. 0 = default
	// 1800s; negative rejected at Validate.
	MachineIdleSeconds int `yaml:"machine_idle_seconds,omitempty"`
}

// ResolveCaptureRetention is the single-hit resolution (I6): user value or
// the 24h contract default. Delivered to the companion axis via the
// handshake field (the server keeps no config file of its own).
func (c *Config) ResolveCaptureRetention() int {
	if c.Limits.CaptureRetentionHours > 0 {
		return c.Limits.CaptureRetentionHours
	}
	return 24
}

// ResolveSessionIdle is the single-hit resolution (I6): user value or the
// 30min contract default. The idle clock runs only while the session is
// non-busy (AD-041 ruling: busy sessions are never swept).
func (c *Config) ResolveSessionIdle() time.Duration {
	if c.Limits.SessionIdleSeconds > 0 {
		return time.Duration(c.Limits.SessionIdleSeconds) * time.Second
	}
	return 1800 * time.Second
}

// ResolveMachineIdle is the single-hit resolution (I6): user value or the
// 30min contract default. Idle dropping never cuts work in flight (AD-041).
func (c *Config) ResolveMachineIdle() time.Duration {
	if c.Limits.MachineIdleSeconds > 0 {
		return time.Duration(c.Limits.MachineIdleSeconds) * time.Second
	}
	return 1800 * time.Second
}

// Config is the whole sandbox.yaml.
type Config struct {
	Storage  Storage           `yaml:"storage"`
	Docker   Docker            `yaml:"docker"`
	Machines map[string]Target `yaml:"machines"`
	Limits   Limits            `yaml:"limits,omitempty"`

	path string
}

// Load parses sandbox.yaml. Missing file is an error (fail-fast posture).
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	cfg.path = path
	return &cfg, nil
}

// ResolveExecTimeout: user override ?: contract default (60s, spec §4.2).
// Single-hit resolution — one expression, no scattered fallbacks (I6.1).
func (c *Config) ResolveExecTimeout() time.Duration {
	if c.Limits.ExecTimeoutSeconds > 0 {
		return time.Duration(c.Limits.ExecTimeoutSeconds) * time.Second
	}
	return 60 * time.Second
}

// Validate enforces deployment invariants before any work starts (§13.1
// fail-fast): containerized deployment without the daemon-side path is a
// configuration error caught at startup, not at first build.
func (c *Config) Validate() error {
	if c.Storage.WorkHome == "" {
		return fmt.Errorf("storage.work_home is required (workdir invariant)")
	}
	if c.Limits.CaptureRetentionHours < 0 {
		return fmt.Errorf("limits.capture_retention_hours: negative retention means a future cutoff — the first sweep would delete every capture including running ones; use 0 for the default or omit for 24h")
	}
	if c.Limits.AuditRetentionDays < 0 {
		return fmt.Errorf("limits.audit_retention_days: negative retention means a future cutoff — the first prune would delete every event incl. today's; omit for keep-forever (the default) or set a positive day count")
	}
	if c.Limits.SessionIdleSeconds < 0 {
		return fmt.Errorf("limits.session_idle_seconds: negative means the timer starts in the past — the first sweep would close every session incl. busy ones; omit for the 30min default or set a positive window")
	}
	if c.Limits.MachineIdleSeconds < 0 {
		return fmt.Errorf("limits.machine_idle_seconds: negative means the timer starts in the past — the first sweep would drop every machine incl. busy ones; omit for the 30min default or set a positive window")
	}
	if c.Docker.Containerized && c.Docker.WorkHomeHost == "" {
		return fmt.Errorf("containerized deployment requires docker.work_home_host " +
			"(daemon must see the host path; §13.1)")
	}
	for name, m := range c.Machines {
		if m.Host == "" {
			return fmt.Errorf("machine %q: host is required", name)
		}
		if m.OSType != "linux" && m.OSType != "windows" {
			return fmt.Errorf("machine %q: os_type must be linux|windows (got %q)", name, m.OSType)
		}
	}
	return nil
}

// HostWorkHome returns the docker daemon's host view of the work home
// (bind-mount source only — §13.1; bare metal: same as storage).
func (c *Config) HostWorkHome() string {
	if c.Docker.WorkHomeHost != "" {
		return c.Docker.WorkHomeHost
	}
	return c.Storage.WorkHome
}
