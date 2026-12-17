package shell

import (
	"strings"
	"io"
	"regexp"
	"testing"
	"time"
)

var frameRe = regexp.MustCompile(`__SB_END_([0-9a-f]+)__`)

// fakeShell answers each framed command with its payload echo + the true
// END marker carrying the requested exit code.
func fakeShell(stdout io.Writer, stdin io.Reader, exit string) {
	b := make([]byte, 8192)
	for {
		n, err := stdin.Read(b)
		if err != nil {
			return
		}
		in := string(b[:n])
		if m := frameRe.FindStringSubmatch(in); m != nil {
			_, _ = stdout.Write([]byte("out-of:" + in[:8] + "\n"))
			_, _ = stdout.Write([]byte("__SB_END_" + m[1] + "__:" + exit + "\n"))
		}
	}
}

// TestSendBlockingCompletesOnMarker: Send returns when the END marker
// arrives, carrying the marker's exit code.
func TestSendBlockingCompletesOnMarker(t *testing.T) {
	pr, pw := io.Pipe()
	sInR, sInW := io.Pipe() // io.Pipe gives (reader, writer): session's stdin
	s := NewSession("t1", "env", PosixDialect{},
		func(p []byte) error { _, err := sInW.Write(p); return err },
		pr, func() {})
	go fakeShell(pw, sInR, "7")

	out, code, err := s.Send("echo hi", 3*time.Second)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if code != 7 {
		t.Fatalf("exit code = %d, want 7", code)
	}
	if out == "" {
		t.Fatal("output is empty")
	}
	// second send: state carried (no busy leak)
	out2, code2, err := s.Send("echo again", 3*time.Second)
	if err != nil {
		t.Fatalf("send2: %v", err)
	}
	if code2 != 7 {
		t.Fatalf("exit code 2 = %d, want 7", code2)
	}
	if out2 == "" {
		t.Fatal("output 2 is empty")
	}
}

// TestSendTimeoutKeepsSessionAlive: expiry is a fact, not a hang; the
// session stays usable afterwards.
func TestSendTimeoutKeepsSessionAlive(t *testing.T) {
	pr, _ := io.Pipe()
	sInR, sInW := io.Pipe()
	// a shell that never answers
	go func() { _, _ = io.Copy(io.Discard, sInR) }()
	s := NewSession("t2", "env", PosixDialect{},
		func(p []byte) error { _, err := sInW.Write(p); return err },
		pr, func() {})
	_, _, err := s.Send("sleep forever", 300*time.Millisecond)
	if err == nil {
		t.Fatal("want a timeout error")
	}
	if s.Busy() {
		t.Fatal("after timeout the session must not report busy forever — pending must clear")
	}
}

// TestSnapshotNonDestructive: re-reads are stable (spec C-5) — a read must
// never clear the residual buffer (the old Read() semantics are gone).
func TestSnapshotNonDestructive(t *testing.T) {
	pr, pw := io.Pipe()
	sInR, sInW := io.Pipe()
	s := NewSession("t-snap", "env", PosixDialect{},
		func(p []byte) error { _, err := sInW.Write(p); return err },
		pr, func() {})
	go fakeShell(pw, sInR, "0")
	_, _, _ = s.Send("echo one", 3*time.Second)
	s.mu.Lock()
	s.storeOutput("residual-a\n") // simulate background output
	s.storeOutput("residual-b\n")
	s.mu.Unlock()
	first := s.Snapshot()
	second := s.Snapshot()
	if first == "" || first != second {
		t.Fatalf("snapshot not stable: %q vs %q", first, second)
	}
}

// TestDeathHookFiresOnDrainExit: unexpected stream death fires the hook
// exactly once; explicit Close does not.
func TestDeathHookFiresOnDrainExit(t *testing.T) {
	pr, pw := io.Pipe()
	s := NewSession("t-death", "env", PosixDialect{},
		func(p []byte) error { return nil },
		pr, func() {})
	fired := make(chan string, 2)
	s.OnDeath(func(id string) { fired <- id })
	pw.Close() // kill the stream: drain exits with EOF
	select {
	case id := <-fired:
		if id != "t-death" {
			t.Fatalf("hook id = %s", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("death hook never fired on stream death")
	}
	// Close path: no second fire
	s.Close()
	select {
	case <-fired:
		t.Fatal("Close must not re-fire the death hook")
	case <-time.After(200 * time.Millisecond):
	}
}

// TestDeathHookTeardownCalled: the death path must invoke the teardown
// func — without it the dead ssh child is never Wait()ed and lingers as
// a zombie under the server process (the Python predecessor's 54-in-87d
// leak). Idempotence: a later explicit Close must not re-run it.
func TestDeathHookTeardownCalled(t *testing.T) {
	pr, pw := io.Pipe()
	teardownCalls := 0
	hookDone := make(chan struct{})
	teardown := func() { teardownCalls++; close(hookDone) }
	s := NewSession("t-teardown", "env", PosixDialect{},
		func(p []byte) error { return nil },
		pr, teardown)
	// the hook mirrors face.go's real one: audit + teardown() called
	// DIRECTLY (not via s.Close — the drain death path already set the
	// closed flag, so Close would no-op; face.go holds the closure)
	s.OnDeath(func(id string) { teardown() })
	pw.Close() // stream dies: drain exits, unexpected death fires hook
	select {
	case <-hookDone: // death hook (and its teardown) completed
	case <-time.After(2 * time.Second):
		t.Fatal("death hook never ran teardown")
	}
	if teardownCalls != 1 {
		t.Fatalf("teardown calls = %d, want exactly 1 (death path must Wait the dead child)", teardownCalls)
	}
	// explicit userland Close afterwards: idempotent, no second teardown
	s.Close()
	if teardownCalls != 1 {
		t.Fatalf("Close after death re-ran teardown (%d calls)", teardownCalls)
	}
}

// TestBoundedOutputUnderFlood: a hung command spraying output must not
// grow the session without limit — head keeps the opening bytes, tail the
// latest, the middle is elided. The Python predecessor shipped this bound
// (head_size/tail_size, 50KB each); this pins the Go parity.
func TestBoundedOutputUnderFlood(t *testing.T) {
	pr, _ := io.Pipe()
	s := NewSession("t-flood", "env", PosixDialect{},
		func(p []byte) error { return nil },
		pr, func() {})
	s.mu.Lock()
	s.pending = "abc" // a command "in flight"
	s.mu.Unlock()
	// 10MB of spray in 32KB chunks — unbounded code would hold all of it.
	unit := strings.Repeat("x", 32*1024)
	for i := 0; i < 320; i++ {
		s.consume(unit)
	}
	s.mu.Lock()
	joined := s.joined()
	s.mu.Unlock()
	if len(joined) > 2*50*1024+200 { // headCap + tailCap + elision marker slack
		t.Fatalf("unbounded output: %d bytes retained", len(joined))
	}
	if !strings.HasPrefix(joined, "xxx") {
		t.Fatal("head lost: opening bytes must be kept")
	}
	if !strings.HasSuffix(joined, "xxx") {
		t.Fatal("tail lost: latest bytes must be kept")
	}
	if !strings.Contains(joined, "[output truncated]") {
		t.Fatal("elision marker missing")
	}
	// head stickiness: content stored BEFORE the head filled must survive
	// any amount of later spray; content stored after (tail land) may be
	// evicted — that is the contract, so assert both sides.
	s2 := NewSession("t-flood2", "env", PosixDialect{},
		func(p []byte) error { return nil },
		pr, func() {})
	s2.mu.Lock()
	s2.pending = "abc"
	s2.storeOutput("HEADMARK\n") // head still empty → sticky forever
	s2.mu.Unlock()
	for i := 0; i < 320; i++ {
		s2.consume(unit)
	}
	s2.mu.Lock()
	joined2 := s2.joined()
	s2.mu.Unlock()
	if !strings.Contains(joined2, "HEADMARK") {
		t.Fatal("early marker evicted — head is not sticky")
	}
	// tail land: a marker stored post-fill gets evicted by later spray
	s.mu.Lock()
	s.storeOutput("TAILMARK\n")
	s.mu.Unlock()
	for i := 0; i < 320; i++ {
		s.consume(unit)
	}
	s.mu.Lock()
	joined3 := s.joined()
	s.mu.Unlock()
	if strings.Contains(joined3, "TAILMARK") {
		t.Fatal("tail-land marker survived 10MB spray — tail is not bounded")
	}
}
