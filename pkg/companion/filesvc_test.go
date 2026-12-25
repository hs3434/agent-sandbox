package companion

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	must := func(p, c string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must(filepath.Join(root, "a.go"), "package main\n// deploy helper\ndeployTwice()\n")
	must(filepath.Join(root, "b.txt"), "deploy here too\n中文匹配行 deploy\n")
	must(filepath.Join(root, "sub", "c.md"), "# deploy doc\n")
	must(filepath.Join(root, ".git", "config"), "deploy in gitdir — must be skipped\n")
	must(filepath.Join(root, "node_modules", "x.js"), "deploy in nm — skipped\n")
	must(filepath.Join(root, "bin.dat"), "\x00\x01binary\x00skip")
	return root
}

func TestBuiltinSearchBasic(t *testing.T) {
	root := writeTree(t)
	out, diags, err := FileSearch(root, "deploy", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if diags != "" {
		t.Fatalf("diagnostics want empty, got %q", diags)
	}
	if strings.Contains(out, ".git") || strings.Contains(out, "node_modules") {
		t.Fatalf("skip-dirs leaked: %q", out)
	}
	if strings.Contains(out, "bin.dat") {
		t.Fatalf("binary file scanned: %q", out)
	}
	for _, want := range []string{"a.go:2", "b.txt:1", "c.md:1", "中文匹配行"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestBuiltinSearchLimit(t *testing.T) {
	root := writeTree(t)
	out, _, err := FileSearch(root, "deploy", "", 2)
	if err != nil {
		t.Fatal(err)
	}
	got := len(strings.Split(strings.TrimSpace(out), "\n"))
	if got > 2 {
		t.Fatalf("limit respected: got %d lines want <=2:\n%s", got, out)
	}
}

func TestBuiltinSearchGlob(t *testing.T) {
	root := writeTree(t)
	out, _, err := FileSearch(root, "deploy", "*.md", 100)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "c.md") {
		t.Fatalf("glob *.md missed c.md:\n%s", out)
	}
	if strings.Contains(out, "a.go") || strings.Contains(out, "b.txt") {
		t.Fatalf("glob leaked non-md files:\n%s", out)
	}
}

func TestBuiltinListFiles(t *testing.T) {
	root := writeTree(t)
	out, _, err := FileListFiles(root, "*.go", 100)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.go") {
		t.Fatalf("files mode missed a.go:\n%s", out)
	}
	if strings.Contains(out, "b.txt") || strings.Contains(out, "bin.dat") {
		t.Fatalf("files mode leaked non-glob:\n%s", out)
	}
}

func TestBuiltinSearchBadPattern(t *testing.T) {
	_, _, err := FileSearch(os.TempDir(), "([unclosed", "", 10)
	if err == nil {
		t.Fatal("bad pattern must be a typed error, got nil")
	}
}

func TestBuiltinSearchJunctionLoop(t *testing.T) {
	root := t.TempDir()
	inner := filepath.Join(root, "real")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inner, "f.txt"), []byte("needle loop test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// symlink loop: loopdir → root itself (the Application-Data-junction shape)
	if err := os.Symlink(root, filepath.Join(root, "loopdir")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	done := make(chan string, 1)
	go func() {
		out, _, _ := FileSearch(root, "needle", "", 10)
		done <- out
	}()
	select {
	case out := <-done:
		if !strings.Contains(out, "f.txt:1") {
			t.Fatalf("loop guard hid real file:\n%s", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("walker recursed into the symlink loop (junction guard missing)")
	}
}

// TestResolveHomeRel pins the relative-path anchor (the System32 lesson):
// bare names, ./ prefixes, and nested relatives all join the wired base;
// absolute and UNC paths pass through untouched; the anchor is boot-set
// once (SetFileBase) and never consulted from the process cwd.
func TestResolveHomeRel(t *testing.T) {
	base := t.TempDir() // real dir: the FileWrite/FileRead leg below must exist
	orig := fileBase
	t.Cleanup(func() { fileBase = orig })
	SetFileBase(base)

	cases := []struct{ in, want string }{
		{"note.txt", filepath.Join(base, "note.txt")},
		{"./note.txt", filepath.Join(base, "note.txt")},
		{"sub/dir/file.md", filepath.Join(base, "sub", "dir", "file.md")},
		{"/abs/path.txt", "/abs/path.txt"},
		{".", base},
		{`\\server\share\f.txt`, `\\server\share\f.txt`},
	}
	for _, c := range cases {
		if got := resolveHomeRel(c.in); got != c.want {
			t.Errorf("resolveHomeRel(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	// end-to-end: FileWrite with a bare name lands under the base, and
	// FileRead finds it by the same bare name
	if _, err := FileWrite("svc-rel.txt", base64.StdEncoding.EncodeToString([]byte("anchored"))); err != nil {
		t.Fatalf("FileWrite relative: %v", err)
	}
	b64, durable, err := FileRead("svc-rel.txt")
	if err != nil || !durable {
		t.Fatalf("FileRead relative: %v durable=%v", err, durable)
	}
	if dec, derr := base64.StdEncoding.DecodeString(b64); derr != nil || string(dec) != "anchored" {
		t.Fatalf("roundtrip = %q err=%v", dec, derr)
	}
	absWrote := filepath.Join(base, "svc-rel.txt")
	if data, rerr := os.ReadFile(absWrote); rerr != nil || string(data) != "anchored" {
		t.Fatalf("file not anchored under base: %v", rerr)
	}
	os.Remove(absWrote)
}

func TestFileReadOptImage(t *testing.T) {
	dir := t.TempDir()
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, png, 0o644); err != nil {
		t.Fatal(err)
	}
	// text-only contract refuses the binary image (D-08)
	if _, _, err := FileReadOpt(img, false); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Fatalf("FileReadOpt(png,false) err = %v, want binary refusal", err)
	}
	// image-aware read returns the exact bytes base64-encoded
	b64, durable, err := FileReadOpt(img, true)
	if err != nil || !durable {
		t.Fatalf("FileReadOpt(png,true): %v durable=%v", err, durable)
	}
	raw, derr := base64.StdEncoding.DecodeString(b64)
	if derr != nil || string(raw) != string(png) {
		t.Fatalf("image bytes mismatch: %x err=%v", raw, derr)
	}
	// known-but-unsupported image signatures also cross raw so the tool can
	// answer with conversion advice (no transcoding here)
	bmp := []byte{'B', 'M', 0x36, 0, 0, 0, 0, 0, 0, 0, 0x36, 0, 0, 0, 0x28, 0, 0, 0}
	bmpPath := filepath.Join(dir, "legacy.bmp")
	if err := os.WriteFile(bmpPath, bmp, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FileReadOpt(bmpPath, true); err != nil {
		t.Fatalf("FileReadOpt(bmp,true): %v", err)
	}
	// allow_image must not open the door for unrecognized binaries / audio
	bin := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(bin, []byte{0x00, 0x01, 0x02, 0x03}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FileReadOpt(bin, true); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Fatalf("FileReadOpt(unknown binary,true) err = %v, want binary refusal", err)
	}
	wav := filepath.Join(dir, "clip.wav")
	if err := os.WriteFile(wav, []byte("RIFF\x24\x00\x00\x00WAVEfmt "), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FileReadOpt(wav, true); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Fatalf("FileReadOpt(wav,true) err = %v, want binary refusal (audio out of scope)", err)
	}
}
