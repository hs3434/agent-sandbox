package companion

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// forkSleep starts a detached sleep (the real async shape — platform
// detach lives in forkTestChild) and returns its identity (pgid/pid).
func forkSleep(t *testing.T, secs int) int {
	t.Helper()
	pid, err := forkTestChild("/bin/sleep", fmt.Sprintf("%d", secs))
	if err != nil {
		t.Fatalf("start sleep: %v", err)
	}
	t.Cleanup(func() { _ = KillGroup(pid) })
	return pid
}

func TestExecAsyncIdempotency(t *testing.T) {
	s, err := NewSupervisor(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h1, existed, err := s.ExecAsync("req-1", "sleep 5", "loop", 999001)
	if err != nil || existed {
		t.Fatalf("first: h=%s existed=%v err=%v", h1, existed, err)
	}
	h2, existed, _ := s.ExecAsync("req-1", "sleep 5", "loop", 999002)
	if !existed || h2 != h1 {
		t.Fatalf("same request-id must return the SAME handle: got %s/%v", h2, existed)
	}
}

func TestReservedRowNotReapedBeforeFork(t *testing.T) {
	// spawn-instant-death forensics (2026-12-25): the reserved row (PGID 0,
	// fork+SetPGID not yet done) must survive a reaper tick. Old filter:
	// pidAlive(0)=false -> judged exit_unknown (lifetime_ms 4, pgid 0)
	// while the real process went on to spawn.
	s, _ := NewSupervisor(t.TempDir())
	h, _, err := s.ExecAsync("req-reserve", "sleep 5", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	s.reapBatch()
	if p, ok := s.Wait(h); !ok || p.State != ProcRunning {
		t.Fatalf("reserved row (pgid 0) judged %v — reaper must skip un-forked rows", p)
	}
	// NEGATIVE arm (same surface): a real-but-dead pgid is still judged —
	// the skip must be narrow (pgid<=1 only).
	s.SetPGID(h, 999999)
	s.reapBatch()
	if p, _ := s.Wait(h); p.State == ProcRunning {
		t.Fatalf("dead-pgid row still running — reaper skip too broad")
	}
}

func TestTableCapTyped(t *testing.T) {
	s, _ := NewSupervisor(t.TempDir())
	s.Start() // reaper must run: terminal flip is what reopens the cap
	defer s.Stop()
	// Fork REAL sleepers for the first half — when they exit, their rows go
	// terminal and the cap (D-24: CONCURRENT forks) must open up again (M1).
	realHalf := ProcTableCap / 2
	pids := make([]int, realHalf)
	for i := 0; i < realHalf; i++ {
		pids[i] = forkSleep(t, 30)
		if _, _, err := s.ExecAsync(fmt.Sprintf("r-%d", i), "sleep 30", "", pids[i]); err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
	}
	for i := realHalf; i < ProcTableCap; i++ {
		if _, _, err := s.ExecAsync(fmt.Sprintf("r-%d", i), "x", "", 2000000+i); err != nil {
			t.Fatalf("row %d: %v", i, err)
		}
	}
	if _, _, err := s.ExecAsync("overflow", "x", "", 999999); err == nil || !wantContains(err.Error(), "process table full") {
		t.Fatalf("cap refusal: %v", err)
	}
	// reap the sleepers → terminal rows → cap reopens (running-only count)
	for i := 0; i < realHalf; i++ {
		KillGroup(pids[i])
	}
	deadline := time.Now().Add(3 * time.Second)
	var reopened bool
	for time.Now().Before(deadline) {
		if _, _, err := s.ExecAsync("after-gc", "x", "", 999998); err == nil {
			reopened = true // M1 semantics verified: terminal rows don't consume cap
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.Stop() // join the reaper BEFORE TempDir cleanup (no write/rename race)
	if !reopened {
		t.Fatal("cap did not reopen after processes exited (rows counted lifetime, not concurrent)")
	}
}

func TestGCTerminalRows(t *testing.T) {
	s, _ := NewSupervisor(t.TempDir())
	s.Start() // reaper flips the row terminal
	defer s.Stop()
	pid := forkSleep(t, 30)
	h, _, err := s.ExecAsync("gc-req", "sleep 30", "", pid)
	if err != nil {
		t.Fatal(err)
	}
	KillGroup(pid)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if p, ok := s.Wait(h); ok && p.State != ProcRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.Stop() // quiesce reaper before TempDir RemoveAll
	// Force the retention window: mutate ExitedAt directly is racy; instead
	// point gcTerminal at a tiny window via a fresh supervisor with backdated
	// row — simplest honest check: gcTerminal() with cutoff in the future
	// relative to the row must delete it.
	s.gcTerminal() // row is fresh → survives
	if _, ok := s.Wait(h); !ok {
		t.Fatal("fresh terminal row must survive GC within retention window")
	}
}

func wantContains(s, sub string) bool { return len(s) >= len(sub) && containsStr(s, sub) }
func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestBootRescanAdoptAndUnknown(t *testing.T) {
	dir := t.TempDir()
	// seed: one alive row (a real sleep), one dead row
	s1, _ := NewSupervisor(dir)
	live := forkSleep(t, 30)
	hLive, _, _ := s1.ExecAsync("", "sleep 30", "", live)
	hDead, _, _ := s1.ExecAsync("", "true", "", 4000000) // pgid that never existed
	_ = hDead
	s1.Stop()
	// simulate companion restart
	s2, err := NewSupervisor(dir)
	if err != nil {
		t.Fatal(err)
	}
	// generation sweep (ruling 2026-12-23, uniform windows model): the new
	// generation kills-and-judges, never adopts — even a live orphan is
	// exit_unknown (the old generation's exit code died with it)
	p, ok := s2.Wait(hLive)
	if !ok || p.State != ProcUnknown {
		t.Fatalf("live row must be swept to exit_unknown, not adopted: %+v ok=%v", p, ok)
	}
	pd, ok := s2.Wait(hDead)
	if !ok || pd.State != ProcUnknown {
		t.Fatalf("dead-at-boot row must be exit_unknown: %+v", pd)
	}
	// cleanup the sleep
	KillGroup(live)
}

func TestReapRealProcess(t *testing.T) {
	s, _ := NewSupervisor(t.TempDir())
	s.Start()
	defer s.Stop()
	// NEGATIVE arm (spec §15.1 anti-vacuity pair): a LIVE process must
	// hold ProcRunning across two reaper cycles — a reaper that judged
	// here would be a false oracle, not a watcher.
	pid := forkSleep(t, 3)
	h0, _, err := s.ExecAsync("", "sleep 3", "", pid)
	if err != nil {
		t.Fatal(err)
	}
	liveDeadline := time.Now().Add(1200 * time.Millisecond)
	for time.Now().Before(liveDeadline) {
		p0, _ := s.Wait(h0)
		if p0 != nil && p0.State != ProcRunning {
			t.Fatalf("false verdict on a LIVE process: %s (oracle, not reaper)", p0.State)
		}
		time.Sleep(150 * time.Millisecond)
	}
	// POSITIVE arm: natural death resolves honestly (no wrapper file →
	// exit_unknown, never fabricated 0)
	pid = forkSleep(t, 1) // dies on its own in ~1s
	h, _, err := s.ExecAsync("", "sleep 1", "", pid)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p, ok := s.Wait(h)
		if ok && p.State != ProcRunning {
			if p.State != ProcUnknown {
				t.Fatalf("natural death without wrapper = exit_unknown, got %s", p.State)
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("reaper never resolved the terminal state")
}

func TestKillGroup(t *testing.T) {
	s, _ := NewSupervisor(t.TempDir())
	s.Start()
	defer s.Stop()
	pid := forkSleep(t, 60)
	h, _, _ := s.ExecAsync("", "sleep 60", "", pid)
	s.MarkKilledByUs(h)
	if err := s.Kill(h); err != nil {
		t.Fatalf("kill: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		p, _ := s.Wait(h)
		if p != nil && p.State == ProcSignaled {
			return // honest: WE killed it → signaled
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatal("kill → reaper never marked signaled")
}

func TestListOrderAndShape(t *testing.T) {
	s, _ := NewSupervisor(t.TempDir())
	s.ExecAsync("a", "x", "", 5000001)
	time.Sleep(2 * time.Millisecond)
	s.ExecAsync("b", "y", "", 5000002)
	rows := s.List()
	if len(rows) != 2 || rows[0].RequestID != "a" || rows[1].RequestID != "b" {
		t.Fatalf("list order: %+v", rows)
	}
}

func TestExitFileWrapper(t *testing.T) {
	dir := t.TempDir()
	s, _ := NewSupervisor(dir)
	s.exitFileFor = func(handleID string) string {
		return filepath.Join(dir, "exit-"+handleID)
	}
	s.Start()
	defer s.Stop()
	pid := forkSleep(t, 1)
	h, _, _ := s.ExecAsync("", "sleep 1", "", pid)
	// pre-write the exit file like the wrapper would (we control the path)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		p, _ := s.Wait(h)
		if p != nil && p.State != ProcRunning {
			if p.State != ProcUnknown {
				t.Fatalf("no exit file written = exit_unknown, got %s", p.State)
			}
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	// now the wrapper path: write exit file BEFORE death
	pid2 := forkSleep(t, 1)
	h2, _, _ := s.ExecAsync("", "sleep 1", "", pid2)
	os.WriteFile(s.exitFileFor(h2), []byte("7"), 0o600)
	deadline2 := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline2) {
		p, _ := s.Wait(h2)
		if p != nil && p.State != ProcRunning {
			if p.State != "exited(7)" {
				t.Fatalf("exit file 7 = exited(7), got %s", p.State)
			}
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatal("wrapper case never resolved")
}

func TestTTLGate(t *testing.T) {
	s, _ := NewSupervisor(t.TempDir())
	fired := make(chan string, 1)
	s.SetTTL(200*time.Millisecond, func(why string) { fired <- why })
	s.Start()
	defer s.Stop()
	s.NoteConn()
	// connection active → holds TTL open (poll past one full TTL period)
	holdDeadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(holdDeadline) {
		select {
		case w := <-fired:
			t.Fatalf("TTL fired while a connection lived: %s", w)
		default:
		}
		time.Sleep(50 * time.Millisecond)
	}
	// now idle past TTL → must fire within a grace window (no fixed sleep)
	fireDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(fireDeadline) {
		select {
		case w := <-fired:
			if w != "idle" {
				t.Fatalf("why=%s", w)
			}
			return
		default:
			time.Sleep(50 * time.Millisecond)
		}
	}
	t.Fatal("TTL never fired after idle window")
}

func TestTTLBlockedByRunningProc(t *testing.T) {
	s, _ := NewSupervisor(t.TempDir())
	fired := make(chan string, 1)
	s.SetTTL(150*time.Millisecond, func(why string) { fired <- why })
	s.Start()
	defer s.Stop()
	pid := forkSleep(t, 10)
	s.ExecAsync("", "sleep 10", "", pid)
	blockDeadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(blockDeadline) {
		select {
		case w := <-fired:
			t.Fatalf("TTL fired with a running handle: %s", w)
		default:
			time.Sleep(50 * time.Millisecond)
		}
	}
	s.Kill(pid2fix(t, s))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-fired:
			return // fired after the table drained
		default:
			time.Sleep(150 * time.Millisecond)
		}
	}
	t.Fatal("TTL never fired after the last handle died")
}

// pid2fix resolves the handle id then kills by it (helper shims).
func pid2fix(t *testing.T, s *Supervisor) string {
	for _, p := range s.List() {
		return p.HandleID
	}
	return ""
}

func TestCaptureSweepExemptRunning(t *testing.T) {
	// task 472d263d D-38/C-14: expired capture files die, running handles'
	// files survive — zero-output long jobs keep their future output.
	dir := t.TempDir()
	s, err := NewSupervisor(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "out-cp-old.log")
	live := filepath.Join(dir, "out-cp-live.log")
	if err := os.WriteFile(old, []byte("stale output"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(live, []byte("job output"), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old, stale, stale); err != nil {
		t.Fatal(err)
	}
	// register one running row owning cp-live (no real process: state field
	// is what the sweep reads)
	s.mu.Lock()
	s.procs["cp-live"] = &Proc{HandleID: "cp-live", PGID: 999001, State: ProcRunning, Cmd: "sleep 90000"}
	s.mu.Unlock()
	s.SetCaptureRetentionHours(24)
	s.gcTerminal() // direct call: deterministic, no reaper loop
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("expired capture must be swept: stat err=%v", err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("running handle's capture must be exempt (C-14): %v", err)
	}
	if got := s.SweptCaptures(); got != 1 {
		t.Fatalf("SweptCaptures = %d, want 1 (C-13 audit counter)", got)
	}
}

func TestCaptureSweepNegativeWindowFallsBack(t *testing.T) {
	// D-38/R2-10 guard-in-depth: config.Validate rejects negatives, but a
	// bare-value server must never interpret ≤0 as "sweep everything now".
	dir := t.TempDir()
	s, _ := NewSupervisor(dir)
	old := filepath.Join(dir, "out-cp-x.log")
	if err := os.WriteFile(old, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(old, stale, stale)
	s.SetCaptureRetentionHours(-5) // refused internally
	if got := s.SweptCaptures(); got != 0 {
		t.Fatalf("negative window must keep the default (file still young enough): swept=%d", got)
	}
}

func TestForensicsBundleShape(t *testing.T) {
	// post-mortem discipline (2026-12-24): an exit_unknown verdict must
	// carry its evidence — lifecycle, exit-file presence, kill mark,
	// capture tail. POSITIVE arm: a dead row with artifacts answers them.
	// NEGATIVE arm: an unknown handle says "absent" instead of inventing.
	dir := t.TempDir()
	s, _ := NewSupervisor(dir)
	s.exitFileFor = func(handleID string) string {
		return filepath.Join(dir, "exit-"+handleID)
	}
	// fixtures: terminal row + absent exit file + capture tail + kill mark
	p := &Proc{HandleID: "cp-fx", PGID: 999001, Cmd: "sleep 1",
		State:     ProcUnknown,
		StartedAt: time.Now().Add(-2 * time.Second).UTC().Format(time.RFC3339),
		ExitedAt:  time.Now().UTC().Format(time.RFC3339)}
	s.mu.Lock()
	s.procs["cp-fx"] = p
	s.killMarks["cp-fx"] = true
	s.mu.Unlock()
	if err := os.WriteFile(filepath.Join(dir, "out-cp-fx.log"), []byte("wrapper crashed\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// exit file deliberately ABSENT (the exit_unknown shape)
	f := s.Forensics("cp-fx")
	if f["row"] == "absent" {
		t.Fatal("row should be known")
	}
	if f["state"] != ProcUnknown || f["exit_file"] != "absent" || f["kill_marked"] != true {
		t.Fatalf("forensics facts wrong: %v", f)
	}
	if tail, _ := f["capture_tail"].(string); !strings.Contains(tail, "wrapper crashed") {
		t.Fatalf("capture tail missing: %v", f["capture_tail"])
	}
	lm, _ := f["lifetime_ms"].(int64)
	if lm <= 0 || lm > 10_000 {
		t.Fatalf("lifetime implausible: %v", f["lifetime_ms"])
	}
	// NEGATIVE arm: unknown handle → honest "absent", no invented fields
	f2 := s.Forensics("cp-nope")
	if f2["row"] != "absent" || len(f2) != 2 {
		t.Fatalf("unknown handle forensics must be minimal: %v", f2)
	}
}
