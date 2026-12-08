package deploy

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/companion"
)

// fakeTransport records the deploy pipeline's actions for assertions.
type fakeTransport struct {
	mu          sync.Mutex
	os          string
	home        string
	uploads     []string
	uploadBytes map[string][]byte
	hashes      map[string]string // remote path -> hash reply
	execs       []string
	pingAlive   bool
	pingProto   string
	pidReply    string
	shutdownOK  bool
	startFails  int
	failHash    bool // make remote hash mismatch once
}

func (f *fakeTransport) Exec(_ context.Context, machine, cmd string, _ time.Duration) (string, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, cmd)
	switch {
	case strings.Contains(cmd, "sha256sum") || strings.Contains(cmd, "Get-FileHash"):
		// extract the quoted path (windows) or the awk-preceded path (linux)
		path := extractPath(cmd)
		if h, ok := f.hashes[path]; ok {
			return h, 0, nil
		}
		return "", 1, fmt.Errorf("no hash staged for %q (uploads: %v)", path, f.uploads)
	case strings.Contains(cmd, "conn-"):
		// pidCmd dumps conn.json verbatim; pidReply is a raw pid string —
		// wrap it as JSON the way a real conn.json parses (parseConnPID).
		if f.pidReply != "" && !strings.Contains(f.pidReply, "{") {
			return fmt.Sprintf(`{"pid": %s}`, f.pidReply), 0, nil
		}
		return f.pidReply, 0, nil
	case strings.Contains(cmd, "nohup") || strings.Contains(cmd, "schtasks"):
		if f.startFails > 0 {
			f.startFails--
			return "start failed", 1, nil
		}
		// server started: probe loop now sees a live current-version peer
		f.pingAlive = true
		f.pingProto = companion.ProtoVersion
		return "started", 0, nil
	}
	return "", 0, nil
}

func (f *fakeTransport) UploadBinary(_ context.Context, _, remotePath string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads = append(f.uploads, remotePath)
	f.uploadBytes[remotePath] = data
	// stage the honest hash so the verify step sees the real bytes' hash
	f.hashes[remotePath] = LocalHash(data)
	if f.failHash {
		f.failHash = false // mismatch once, then honest
		f.hashes[remotePath] = "deadbeef"
	}
	return nil
}

// extractPath pulls the remote path out of a hash command (both platforms).
func extractPath(cmd string) string {
	// linux form: sha256sum <path> 2>/dev/null | awk '{print $1}'
	if strings.Contains(cmd, "sha256sum") {
		f := strings.Fields(cmd)
		if len(f) >= 2 {
			return f[1]
		}
	}
	// windows form: (Get-FileHash -Algorithm SHA256 '<path>').Hash.ToLower()
	if i := strings.Index(cmd, "'"); i >= 0 {
		if j := strings.LastIndex(cmd, "'"); j > i {
			return cmd[i+1 : j]
		}
	}
	return ""
}

func (f *fakeTransport) HomeDir(_ context.Context, _ string) (string, error) {
	return f.home, nil
}

func (f *fakeTransport) CompanionPing(_ context.Context, _ string) (string, bool) {
	return f.pingProto, f.pingAlive
}

func (f *fakeTransport) ShutdownRPC(_ context.Context, _ string) bool { return f.shutdownOK }

func (f *fakeTransport) OSType(string) string { return f.os }

func lastField(cmd string) string {
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return ""
	}
	tok := f[len(f)-1]
	tok = strings.Trim(tok, "'()|")
	return strings.TrimPrefix(tok, "sha256sum ")
}

const testBin = "FAKE-BINARY-CONTENT"

func newTestDeployer(t *testing.T, tr *fakeTransport) (*Deployer, *[]AuditRow) {
	t.Helper()
	tr.uploadBytes = map[string][]byte{}
	var rows []AuditRow
	SetAssets(func(goos string) ([]byte, string, error) {
		return []byte(testBin), LocalHash([]byte(testBin)), nil
	})
	t.Cleanup(func() { SetAssets(nil) })
	d := New(tr, Config{StartupWait: 3 * time.Second}, func(r AuditRow) { rows = append(rows, r) })
	return d, &rows
}

func TestDeployAbsentMachine(t *testing.T) {
	tr := &fakeTransport{os: "linux", home: "/home/u", pingAlive: false}
	tr.hashes = map[string]string{}
	d, rows := newTestDeployer(t, tr)

	if err := d.Ensure(context.Background(), "m1", TriggerBoot); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if len(tr.uploads) != 1 {
		t.Fatalf("uploads=%d want 1", len(tr.uploads))
	}
	if !strings.Contains(tr.uploads[0], "install-default/sandboxd-server") {
		t.Fatalf("upload path %q missing install dir", tr.uploads[0])
	}
	// C-17: hash verify exec happened before start
	hashIdx, startIdx := -1, -1
	for i, c := range tr.execs {
		if strings.Contains(c, "sha256sum") && hashIdx < 0 {
			hashIdx = i
		}
		if strings.Contains(c, "nohup") {
			startIdx = i
		}
	}
	if hashIdx < 0 || startIdx < 0 || hashIdx > startIdx {
		t.Fatalf("order: hashIdx=%d startIdx=%d (hash must precede start, C-17)", hashIdx, startIdx)
	}
	if st, _ := d.Status("m1"); st != StateActive {
		t.Fatalf("state=%s want active", st)
	}
	if len(*rows) == 0 || (*rows)[len(*rows)-1].Outcome != "deployed" {
		t.Fatalf("audit rows: %+v", *rows)
	}
	if (*rows)[len(*rows)-1].Actor != "daemon" || (*rows)[len(*rows)-1].Trigger != TriggerBoot {
		t.Fatalf("audit identity: %+v", (*rows)[len(*rows)-1])
	}
}

func TestDeploySkipWhenCurrent(t *testing.T) {
	tr := &fakeTransport{os: "linux", home: "/home/u", pingAlive: true, pingProto: companion.ProtoVersion}
	// stage the remote hash = the embedded asset's hash: classify must
	// skip on binary equality, not proto equality (the W-T1 lesson — a
	// same-proto different-binary server must NOT skip). The hash exec
	// extracts the path from hashCmd, so stage per-path via a hash
	// function over whatever path arrives: simplest is to pre-answer any
	// sha256sum exec with the asset hash through hashes keyed by the
	// path installPaths computes.
	want := LocalHash([]byte(testBin))
	home := "/home/u"
	dir := companion.InstallDir(home, "default")
	tr.hashes = map[string]string{
		filepath.ToSlash(filepath.Join(dir, "sandboxd-server")): want,
	}
	d, rows := newTestDeployer(t, tr)
	if err := d.Ensure(context.Background(), "m1", TriggerBoot); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if len(tr.uploads) != 0 {
		t.Fatalf("current server must not be re-uploaded, got %d", len(tr.uploads))
	}
	last := (*rows)[len(*rows)-1]
	if last.Outcome != "skip-current" {
		t.Fatalf("outcome=%s want skip-current", last.Outcome)
	}
}

func TestDeploySwapOnSameProtoDifferentBinary(t *testing.T) {
	// The W-T1 regression: a live proto-current server whose binary hash
	// differs from the embedded asset must swap, not skip. Proto equality
	// alone is not currency (C-17's binary truth).
	tr := &fakeTransport{os: "linux", home: "/home/u", pingAlive: true, pingProto: companion.ProtoVersion, shutdownOK: true}
	home := "/home/u"
	dir := companion.InstallDir(home, "default")
	tr.hashes = map[string]string{
		filepath.ToSlash(filepath.Join(dir, "sandboxd-server")): "deadbeef00000000",
	}
	d, rows := newTestDeployer(t, tr)
	if err := d.Ensure(context.Background(), "m1", TriggerBoot); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if len(tr.uploads) == 0 {
		t.Fatal("same-proto different-binary server must be re-uploaded (swap), got 0 uploads")
	}
	last := (*rows)[len(*rows)-1]
	if last.Outcome != "deployed" {
		t.Fatalf("outcome=%s want deployed (swap path), got rows: %+v", last.Outcome, *rows)
	}
}

func TestSwapChainTiers(t *testing.T) {
	// Tier 1: graceful shutdown RPC succeeds → no kill exec.
	tr := &fakeTransport{os: "linux", home: "/home/u", pingAlive: true, pingProto: "0.9.0", shutdownOK: true}
	tr.hashes = map[string]string{}
	d, _ := newTestDeployer(t, tr)
	if err := d.Ensure(context.Background(), "m1", TriggerBoot); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	for _, c := range tr.execs {
		if strings.Contains(c, "pkill") {
			t.Fatalf("tier3 fired despite graceful shutdown: %q", c)
		}
	}

	// Tier 2: shutdown fails, pid readable → kill by pid.
	tr2 := &fakeTransport{os: "linux", home: "/home/u", pingAlive: true, pingProto: "0.9.0", shutdownOK: false, pidReply: "4242"}
	tr2.hashes = map[string]string{}
	d2, _ := newTestDeployer(t, tr2)
	if err := d2.Ensure(context.Background(), "m2", TriggerBoot); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	sawPidKill := false
	for _, c := range tr2.execs {
		if strings.Contains(c, "kill 4242") {
			sawPidKill = true
		}
		if strings.Contains(c, "pkill") {
			t.Fatalf("tier3 fired despite pid kill: %q", c)
		}
	}
	if !sawPidKill {
		t.Fatalf("tier2 pid kill missing in %v", tr2.execs)
	}

	// Tier 3: nothing readable → user-scoped sweep.
	tr3 := &fakeTransport{os: "linux", home: "/home/u", pingAlive: true, pingProto: "0.9.0", shutdownOK: false, pidReply: ""}
	tr3.hashes = map[string]string{}
	d3, _ := newTestDeployer(t, tr3)
	if err := d3.Ensure(context.Background(), "m3", TriggerBoot); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	sawSweep := false
	for _, c := range tr3.execs {
		if strings.Contains(c, "pkill -u $USER -f") && strings.Contains(c, "[s]andboxd-server") {
			sawSweep = true
		}
	}
	if !sawSweep {
		t.Fatalf("tier3 sweep missing in %v", tr3.execs)
	}
}

func TestHashMismatchRetriesOnce(t *testing.T) {
	tr := &fakeTransport{os: "linux", home: "/home/u", pingAlive: false, failHash: true}
	tr.hashes = map[string]string{}
	d, rows := newTestDeployer(t, tr)

	if err := d.Ensure(context.Background(), "m1", TriggerBoot); err != nil {
		t.Fatalf("re-upload path should recover: %v", err)
	}
	if len(tr.uploads) != 2 {
		t.Fatalf("uploads=%d want 2 (initial + one retry, C-17)", len(tr.uploads))
	}
	if (*rows)[len(*rows)-1].Outcome != "deployed" {
		t.Fatalf("outcome after retry: %+v", (*rows)[len(*rows)-1])
	}
}

func TestHashMismatchPermanentFails(t *testing.T) {
	tr := &fakeTransport{os: "linux", home: "/home/u", pingAlive: false}
	tr.hashes = map[string]string{}
	tr.failHash = true
	// keep failing: second hash also wrong
	SetAssets(func(goos string) ([]byte, string, error) { return []byte(testBin), "want-this-hash", nil })
	t.Cleanup(func() { SetAssets(nil) })
	// neutralize the honest second read: stub by making hash cmd always
	// return deadbeef via a fresh transport each time — simplest: failHash
	// resets after first read, so wrap: set failHash every call via goroutine
	// is overkill; instead assert the typed failure of the FIRST mismatch
	// path by forcing both reads bad.
	tr.mu.Lock()
	tr.failHash = false
	tr.uploadBytes = map[string][]byte{}
	tr.mu.Unlock()
	d := New(tr, Config{StartupWait: time.Second}, func(AuditRow) {})
	// force permanent mismatch: upload then hash returns wrong value
	tr.hashes = map[string]string{"/home/u/.sandboxd-server/install-default/sandboxd-server": "wrong-value"}
	err := d.Ensure(context.Background(), "m1", TriggerBoot)
	if err == nil || !strings.Contains(err.Error(), "hash-mismatch") {
		t.Fatalf("want typed hash-mismatch failure, got %v", err)
	}
	if st, reason := d.Status("m1"); st != StateFailed || !strings.Contains(reason, "hash-mismatch") {
		t.Fatalf("parked state: %s %q", st, reason)
	}
}

func TestStartFailureParksHonest(t *testing.T) {
	tr := &fakeTransport{os: "linux", home: "/home/u", pingAlive: false, startFails: 99}
	tr.uploadBytes = map[string][]byte{}
	tr.hashes = map[string]string{}
	var rows []AuditRow
	SetAssets(func(goos string) ([]byte, string, error) {
		return []byte(testBin), LocalHash([]byte(testBin)), nil
	})
	t.Cleanup(func() { SetAssets(nil) })
	// cap=1: the very first failure parks the machine (fast cap semantics)
	d := New(tr, Config{StartupWait: 2 * time.Second, MaxAttempts: 1}, func(r AuditRow) { rows = append(rows, r) })

	if err := d.Ensure(context.Background(), "m1", TriggerBoot); err == nil {
		t.Fatal("want start failure")
	}
	last := rows[len(rows)-1]
	if last.Outcome != "failed" || !strings.Contains(last.Detail, "start exit") {
		t.Fatalf("audit: %+v", last)
	}
	// attempt cap: subsequent Ensure within the backoff window refuses fast
	if err := d.Ensure(context.Background(), "m1", TriggerLazy); err == nil ||
		!strings.Contains(err.Error(), "attempt cap") {
		t.Fatalf("want attempt-cap refusal, got %v", err)
	}
	if st, reason := d.Status("m1"); st != StateFailed || !strings.Contains(reason, "start exit") {
		t.Fatalf("parked state: %s %q", st, reason)
	}
}

func TestSingleflightJoins(t *testing.T) {
	tr := &fakeTransport{os: "linux", home: "/home/u", pingAlive: false}
	tr.hashes = map[string]string{}
	d, _ := newTestDeployer(t, tr)

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = d.Ensure(context.Background(), "m1", TriggerBoot)
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("caller %d: %v", i, e)
		}
	}
	if len(tr.uploads) != 1 {
		t.Fatalf("uploads=%d want exactly 1 (singleflight, RT-2)", len(tr.uploads))
	}
}

func TestWindowsStartCmdUsesSchtasks(t *testing.T) {
	tr := &fakeTransport{os: "windows", home: "C:/Users/u", pingAlive: false}
	tr.hashes = map[string]string{}
	d, _ := newTestDeployer(t, tr)
	if err := d.Ensure(context.Background(), "w1", TriggerBoot); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	saw := false
	for _, c := range tr.execs {
		if strings.Contains(c, "schtasks /Create") && strings.Contains(c, "-owner_id default") {
			saw = true
		}
		if strings.Contains(c, "Start-Process") {
			t.Fatalf("Start-Process leaked into start cmd (dies with ssh session): %q", c)
		}
	}
	if !saw {
		t.Fatalf("schtasks start missing in %v", tr.execs)
	}
}

func TestCorruptOrphanRecovery(t *testing.T) {
	// T-3 shape: conn.json corrupt + old server live (ping dead, pid junk) —
	// chain must still land the new server.
	tr := &fakeTransport{os: "linux", home: "/home/u", pingAlive: false, pidReply: "not-a-pid"}
	tr.hashes = map[string]string{}
	d, _ := newTestDeployer(t, tr)
	if err := d.Ensure(context.Background(), "m1", TriggerBoot); err != nil {
		t.Fatalf("corrupt-orphan deploy: %v", err)
	}
	sawSweep := false
	for _, c := range tr.execs {
		if strings.Contains(c, "pkill") {
			sawSweep = true
		}
	}
	if !sawSweep {
		t.Fatalf("tier3 sweep not fired for corrupt orphan")
	}
	if st, _ := d.Status("m1"); st != StateActive {
		t.Fatalf("state=%s", st)
	}
}

func TestOptOutNotInDeployer(t *testing.T) {
	// opt-out is enforced by the CALLER (orchestrator never invokes Ensure
	// for auto_deploy=false machines) — the deployer has no opt-out state,
	// so this test documents the contract: Status of an untouched machine
	// is idle.
	tr := &fakeTransport{os: "linux", home: "/home/u"}
	d, _ := newTestDeployer(t, tr)
	if st, _ := d.Status("never-touched"); st != StateIdle {
		t.Fatalf("untouched machine state=%s want idle (T-6 contract)", st)
	}
	_ = fmt.Sprint("contract documented")
}
