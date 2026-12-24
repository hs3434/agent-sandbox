package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCaptureDrainCap: a hung command spraying output must not grow the
// capture file without limit — the file caps at 32MB with a visible
// truncation marker, and the drain keeps consuming (C-11: never block the
// child) until EOF.
func TestCaptureDrainCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out-test.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	stdout, _, closer := captureDrain(f)
	unit := strings.Repeat("x", 32*1024) // 32KB per write
	// 40MB total spray: over the cap by design
	for i := 0; i < 1280; i++ {
		if _, err := stdout.Write([]byte(unit)); err != nil {
			t.Fatal(err)
		}
	}
	closer()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 32*1024*1024+200 {
		t.Fatalf("capture file unbounded: %d bytes", len(got))
	}
	if !strings.Contains(string(got), "[truncated at 32MB capture cap]") {
		t.Fatal("truncation marker missing — the file must confess its own loss")
	}
	// content before the cap point must be intact (not zero-filled garbage)
	if !strings.HasPrefix(string(got), "xxxx") {
		t.Fatal("prefix corrupted")
	}
}

// TestCaptureDrainCapUnaligned: writes that do NOT divide the cap evenly
// take the partial-write branch — same contract, different arithmetic.
func TestCaptureDrainCapUnaligned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out-test.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	stdout, _, closer := captureDrain(f)
	unit := strings.Repeat("y", 30000) // 30000 does not divide 32MB
	for i := 0; i < 1200; i++ {        // 36MB total
		if _, err := stdout.Write([]byte(unit)); err != nil {
			t.Fatal(err)
		}
	}
	closer()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 32*1024*1024+200 {
		t.Fatalf("unbounded: %d bytes", len(got))
	}
	if !strings.Contains(string(got), "[truncated at 32MB capture cap]") {
		t.Fatal("marker missing in the partial-write branch")
	}
}
