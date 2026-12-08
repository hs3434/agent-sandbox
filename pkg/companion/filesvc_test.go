package companion

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
