package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadFull(t *testing.T) {
	yaml := `
storage:
  work_home: /srv/work_home
docker:
  work_home_host: /srv/agent-sandbox/work_home
  network: agent-sandbox
machines:
  build-1:
    host: 192.168.1.20
    user: deploy
    key: ~/.ssh/id_ed25519
    os_type: linux
  win-1:
    host: 192.168.1.30
    user: admin
    os_type: windows
limits:
  exec_timeout_seconds: 120
`
	p := filepath.Join(t.TempDir(), "sandbox.yaml")
	os.WriteFile(p, []byte(yaml), 0o644)
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Storage.WorkHome != "/srv/work_home" {
		t.Fatalf("work_home = %q", cfg.Storage.WorkHome)
	}
	if cfg.Docker.WorkHomeHost != "/srv/agent-sandbox/work_home" {
		t.Fatalf("work_home_host = %q", cfg.Docker.WorkHomeHost)
	}
	if cfg.Docker.Network != "agent-sandbox" {
		t.Fatalf("network = %q", cfg.Docker.Network)
	}
	if len(cfg.Machines) != 2 {
		t.Fatalf("machines = %d", len(cfg.Machines))
	}
	m := cfg.Machines["build-1"]
	if m.Host != "192.168.1.20" || m.OSType != "linux" {
		t.Fatalf("build-1 = %+v", m)
	}
	// I6: declared default, override applied
	if cfg.Limits.ExecTimeoutSeconds != 120 {
		t.Fatalf("exec_timeout = %d", cfg.Limits.ExecTimeoutSeconds)
	}
}

func TestDeclaredDefaults(t *testing.T) {
	// I6 chain: user-configurable ? contract defaults ? implementation fallback
	cfg := &Config{}
	if got := cfg.ResolveExecTimeout(); got != 60*time.Second {
		t.Fatalf("default exec timeout = %v, want 60s", got)
	}
	cfg.Limits.ExecTimeoutSeconds = 300
	if got := cfg.ResolveExecTimeout(); got != 300*time.Second {
		t.Fatalf("override ignored: %v", got)
	}
	if cfg.Storage.WorkHome != "" {
		t.Fatal("zero value must be empty")
	}
}

func TestFailFastContainerizedWithoutHostPath(t *testing.T) {
	// §13.1: containerized deployment + missing work_home_host = refuse to start
	cfg := &Config{Storage: Storage{WorkHome: "/work_home"}, Docker: Docker{}}
	cfg.Docker.Containerized = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("containerized without work_home_host must fail fast")
	}
	cfg.Docker.WorkHomeHost = "/srv/work_home"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid containerized config rejected: %v", err)
	}
}

func TestValidateBareMetal(t *testing.T) {
	cfg := &Config{Storage: Storage{WorkHome: "/srv/work_home"}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("bare metal (single path) must pass: %v", err)
	}
	// missing work_home anywhere = fail
	cfg2 := &Config{}
	if err := cfg2.Validate(); err == nil {
		t.Fatal("missing work_home must fail")
	}
}

// TestValidateAuditRetentionNegative: a negative audit window prunes the
// future — rejected at startup, mirroring the capture retention rule.
// ---- AD-041 revision knobs: control_persist / sweep_interval ----

func TestResolveControlPersistFollowsIdleWindow(t *testing.T) {
	// default: follows the idle window (never dies before the sweep decides)
	c := &Config{}
	if got := c.ResolveControlPersist(1800 * time.Second); got != 1800 {
		t.Fatalf("ResolveControlPersist(default) = %d, want 1800 (follows machine_idle)", got)
	}
	// small idle window: 60s floor (a master needs some linger to be useful)
	if got := c.ResolveControlPersist(10 * time.Second); got != 60 {
		t.Fatalf("ResolveControlPersist(10s idle) = %d, want 60 (floor)", got)
	}
	// explicit pin wins (weak machine wants shorter)
	c.Limits.ControlPersistSeconds = 60
	if got := c.ResolveControlPersist(1800 * time.Second); got != 60 {
		t.Fatalf("ResolveControlPersist(pinned 60) = %d, want 60", got)
	}
}

func TestValidateNewIdleKnobs(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) *Config {
		path := filepath.Join(dir, "sandbox.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	for _, tc := range []struct {
		key   string
		value int
	}{
		{"session_idle_seconds", -1},
		{"machine_idle_seconds", -5},
		{"control_persist_seconds", -3},
		{"sweep_interval_seconds", -2},
	} {
		body := fmt.Sprintf("storage:\n  work_home: %s\nlimits:\n  %s: %d\n", dir, tc.key, tc.value)
		if err := write(body).Validate(); err == nil {
			t.Fatalf("negative %s must be rejected at Validate", tc.key)
		}
	}
	// sweep interval resolution: default 30s, positive value respected
	c := write(fmt.Sprintf("storage:\n  work_home: %s\nlimits:\n  sweep_interval_seconds: 5\n", dir))
	if got := c.ResolveSweepInterval(); got != 5*time.Second {
		t.Fatalf("ResolveSweepInterval(5) = %v, want 5s", got)
	}
	if got := (&Config{}).ResolveSweepInterval(); got != 30*time.Second {
		t.Fatalf("ResolveSweepInterval(default) = %v, want 30s", got)
	}
}

func TestValidateAuditRetentionNegative(t *testing.T) {
	c := &Config{Storage: Storage{WorkHome: "/srv/work_home"}}
	c.Limits.AuditRetentionDays = -1
	if err := c.Validate(); err == nil {
		t.Fatal("negative audit_retention_days must be rejected")
	}
}

func TestMediaMaxBytesConfig(t *testing.T) {
	c := &Config{}
	if got := c.ResolveMediaMaxBytes(); got != 8*1024*1024 {
		t.Fatalf("ResolveMediaMaxBytes(default) = %d, want 8MB", got)
	}
	c.Limits.MediaMaxBytes = 12345
	if got := c.ResolveMediaMaxBytes(); got != 12345 {
		t.Fatalf("ResolveMediaMaxBytes(override) = %d, want 12345", got)
	}
	bad := &Config{Storage: Storage{WorkHome: "/srv/work_home"}, Limits: Limits{MediaMaxBytes: -1}}
	if err := bad.Validate(); err == nil {
		t.Fatal("negative media_max_bytes must be rejected")
	}
}
