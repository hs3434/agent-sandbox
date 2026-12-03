package companion

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestFilePatchSemantics(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	os.WriteFile(path, []byte("alpha beta alpha"), 0o644)
	// ambiguity rule (orchestrator parity): >1 match without all → refuse
	if _, err := FilePatch(path, "alpha", "X", false); err == nil {
		t.Fatal("ambiguous patch must refuse without all=true")
	}
	n, err := FilePatch(path, "alpha", "X", true)
	if err != nil || n != 2 {
		t.Fatalf("all patch: n=%d err=%v", n, err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "X beta X" {
		t.Fatalf("content = %q", got)
	}
	// zero matches → typed refusal
	if _, err := FilePatch(path, "zzz", "Y", false); err == nil {
		t.Fatal("zero-match patch must refuse")
	}
}

func TestFileSearchTargetLocal(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("needle here\nother\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.log"), []byte("needle too\n"), 0o644)
	out, diag, err := FileSearch(dir, "needle", "", 50)
	if err != nil {
		t.Fatalf("search: %v diag=%s", err, diag)
	}
	if len(out) < 2 || !contains(out, "a.txt") || !contains(out, "b.log") {
		t.Fatalf("matches = %q", out)
	}
	// glob filter
	out2, _, _ := FileSearch(dir, "needle", "*.txt", 50)
	if contains(out2, "b.log") {
		t.Fatalf("glob leaked: %q", out2)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestCaptureTailFileClampAndErrors(t *testing.T) {
	// task 472d263d D-39/R1-14: server-side boundary clamp — the RPC entry
	// trusts no caller.
	dir := t.TempDir()
	p := filepath.Join(dir, "out-cp-1.log")
	if err := os.WriteFile(p, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := CaptureTailFile(p, 0); err == nil {
		t.Fatal("max_bytes=0 must be refused")
	}
	if _, err := CaptureTailFile(p, -1); err == nil {
		t.Fatal("negative max_bytes must be refused")
	}
	if _, err := CaptureTailFile(p, 64*1024+1); err == nil {
		t.Fatal("over-cap max_bytes must be refused")
	}
	got, err := CaptureTailFile(p, 4)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(got)
	if string(raw) != "6789" {
		t.Fatalf("tail read = %q, want 6789", raw)
	}
	if _, err := CaptureTailFile(filepath.Join(dir, "out-missing.log"), 64); err == nil {
		t.Fatal("missing file must error (typed file_error upstream)")
	}
	// bigger than the window: only the tail comes back
	big := filepath.Join(dir, "out-cp-2.log")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), 70000), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = CaptureTailFile(big, 65536)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = base64.StdEncoding.DecodeString(got)
	if len(raw) != 65536 {
		t.Fatalf("big tail len = %d, want 65536", len(raw))
	}
}
