package shell

import (
	"strings"
	"testing"
	"time"
)

// TestDrainDecodesGBKOutput: a GBK-emitting windows target (schtasks
// daemon, console codepage 936) sends "原生中文A" as GBK bytes
// d4 ad c9 fa d6 d0 ce c4 41 — the drain must recover the exact text,
// not the string(bytes) mojibake the pre-fix cast produced.
func TestDrainDecodesGBKOutput(t *testing.T) {
	s := NewSession("t-gbk", "m1", PosixDialect{},
		func(b []byte) error { return nil }, strings.NewReader(
			"\xd4\xad\xc9\xfa\xd6\xd0\xce\xc4\x41\r\n__SB_END_1__:0\n"),
		func() {})
	defer s.Close()
	s.mu.Lock()
	s.pending = "1"
	s.mu.Unlock()
	// drain is already running (NewSession starts it); wait for the
	// END marker to close the pending command
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		pending := s.pending
		s.mu.Unlock()
		if pending == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	out := strings.Join(s.LinesForTest(), "\n")
	if !strings.Contains(out, "原生中文A") {
		t.Fatalf("GBK output mangled: %q", out)
	}
}

// LinesForTest exposes accumulated lines (test-only accessor).
func (s *Session) LinesForTest() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lines...)
}
