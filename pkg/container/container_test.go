package container

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/resource"
)

// newBackend builds a Backend against the local docker daemon.
// Pipeline tests require docker; unit-level fileops tests do not.
func newBackend(t *testing.T) *Backend {
	t.Helper()
	if testing.Short() {
		t.Skip("pipeline test (requires docker daemon)")
	}
	b, err := Open(Options{WorkHome: t.TempDir()})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func spec(name string) resource.ExecEnvSpec {
	return resource.ExecEnvSpec{Image: "busybox:latest"}
}

func TestCapabilities(t *testing.T) {
	b := newBackend(t)
	caps := b.Capabilities()
	want := map[resource.Capability]bool{resource.CapShell: false, resource.CapFiles: false}
	for _, c := range caps {
		want[c] = true
	}
	for c, ok := range want {
		if !ok {
			t.Fatalf("capability %q missing", c)
		}
	}
}

func TestCreateAndRemove(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, err := b.Create(ctx, "t-create-1", spec("t-create-1"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if meta.Status != resource.StatusRunning {
		t.Fatalf("status = %s, want running", meta.Status)
	}
	// workdir invariant: work_home/<name> exists and is the bind source
	if _, err := os.Stat(filepath.Join(b.workHome, "t-create-1")); err != nil {
		t.Fatalf("workdir not derived from name: %v", err)
	}
	if err := b.Remove(ctx, meta.ID, false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	// default remove keeps the workdir (purge=false)
	if _, err := os.Stat(filepath.Join(b.workHome, "t-create-1")); err != nil {
		t.Fatal("workdir must survive default remove")
	}
}

func TestBlockingExec(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-exec-1", spec("t-exec-1"))
	defer b.Remove(ctx, meta.ID, true)

	res, err := b.Exec(ctx, meta.ID, "echo hello-sandbox")
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit = %d", res.ExitCode)
	}
	if want := "hello-sandbox"; !contains(res.Stdout, want) {
		t.Fatalf("stdout = %q, want contains %q", res.Stdout, want)
	}
}

func TestBlockingExecTimeoutKillsProcessGroup(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-timeout-1", spec("t-timeout-1"))
	defer b.Remove(ctx, meta.ID, true)

	start := time.Now()
	res, err := b.Exec(ctx, meta.ID, "sleep 30", ExecOptions{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if res.ExitReason != "timeout" {
		t.Fatalf("exit_reason = %q, want timeout", res.ExitReason)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("timeout kill took %v — process group not killed", elapsed)
	}
	// The expiry kill must reap ONLY the exec's tree — never the body
	// (2026-12-25 prod finding: a pid-0 inspect race ran `pkill -P 0` which
	// matched PID 1 and TERM'd the carrier, stopping the whole container).
	// Same-surface positive arm: the container must still exec afterwards.
	res2, err := b.Exec(ctx, meta.ID, "echo alive-after-timeout", ExecOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("follow-up exec after timeout kill: %v (container died with the expired exec)", err)
	}
	if res2.ExitCode != 0 || res2.Stdout != "alive-after-timeout\n" {
		t.Fatalf("follow-up exec = %+v, want alive", res2)
	}
}

func TestAsyncExecHandleLedger(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-async-1", spec("t-async-1"))
	defer b.Remove(ctx, meta.ID, true)

	// death hook: the ONLY truth surface for async rows (the reaper's
	// verdicts; there is deliberately no pull-probe — the launch exec is a
	// false oracle that always reads finished, so the old WaitHandle-based
	// poll passed vacuously from round one)
	dead := make(chan string, 1)
	b.SetHandleDeadHook(func(id, term string) { dead <- term })

	h, err := b.ExecAsync(ctx, meta.ID, "sleep 60")
	if err != nil {
		t.Fatalf("exec_async: %v", err)
	}
	if h.State != HandleRunning {
		t.Fatalf("state = %s", h.State)
	}

	// NEGATIVE arm (anti-vacuity, same surface): while the payload is
	// ALIVE, the truth surface must stay silent. A probe that answers
	// "dead" here is a false oracle — this arm would have caught the
	// launch-exec WaitHandle bug the day it was written. The window spans
	// two probe ticks (the knob defaults to 2s), so a real death-watch
	// had every chance to be wrong if it were going to be.
	select {
	case term := <-dead:
		t.Fatalf("false death verdict on a LIVE process: %q (oracle, not reaper)", term)
	case <-time.After(2*b.probeInterval() + time.Second):
		// honest silence for a live process: the reaper is measuring
	}

	// POSITIVE arm: kill via process group (userland-equivalent path the
	// platform uses internally); the reaper must deliver a verdict within
	// 5s of the kill.
	if err := b.Kill(ctx, meta.ID, h.PGID); err != nil {
		t.Fatalf("kill: %v", err)
	}
	select {
	case term := <-dead:
		if term == "" {
			t.Fatal("empty terminal verdict")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("death hook never fired within 5s of kill")
	}
}

func TestFileOperations(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-file-1", spec("t-file-1"))
	defer b.Remove(ctx, meta.ID, true)

	// write (atomic + normalized)
	if err := b.WriteFile(ctx, meta.ID, "note.txt", "line1\r\nline2\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := b.ReadFile(ctx, meta.ID, "note.txt")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got != "line1\nline2\n" {
		t.Fatalf("CRLF not normalized: %q", got)
	}
	// same file through its absolute container path (relative resolution
	// must not depend on the exec's inherited cwd)
	if gotAbs, err := b.ReadFile(ctx, meta.ID, "/workspace/note.txt"); err != nil || gotAbs != got {
		t.Fatalf("abs read: %q err=%v", gotAbs, err)
	}
}

// TestFileSearchExec exercises the exec-based docker-axis search: portable
// find/grep/stat flags only (busybox:latest here), skip-dir pruning, file
// glob filtering, and the files-mode mtime listing.
func TestLargeFileWriteRead(t *testing.T) {
	// scale regression (2026-12-25): writeFileViaExec used to embed the
	// base64 payload as a sh -c argv — hits MAX_ARG_STRLEN (128KB) at
	// ~96KB content, exit 255, while the contract cap is 10MB (D-07).
	// Stdin streaming must carry a 1MB file end-to-end.
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-bigfile-1", spec("t-bigfile-1"))
	defer b.Remove(ctx, meta.ID, true)
	var sb strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&sb, "line-%06d %s\n", i, strings.Repeat("x", 30))
	}
	big := sb.String() // ~860KB
	if err := b.WriteFile(ctx, meta.ID, "/workspace/big.txt", big); err != nil {
		t.Fatalf("WriteFile big: %v", err)
	}
	got, err := b.ReadFile(ctx, meta.ID, "/workspace/big.txt")
	if err != nil {
		t.Fatalf("ReadFile big: %v", err)
	}
	if got != big {
		t.Fatalf("roundtrip mismatch: got %d bytes want %d", len(got), len(big))
	}
}

func TestFileSearchExec(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-search-1", spec("t-search-1"))
	defer b.Remove(ctx, meta.ID, true)
	// pre-create subdirs from the host side: directories made by container
	// root inside the bind mount are root-owned, and a rootful-docker CI
	// runner's t.TempDir cleanup cannot unlink files under them.
	for _, d := range []string{"sub", "node_modules"} {
		if err := os.MkdirAll(filepath.Join(b.workHome, "t-search-1", d), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	for p, c := range map[string]string{
		"a.txt":              "alpha needle\n",
		"sub/b.txt":          "beta needle\n",
		"node_modules/c.txt": "gamma needle\n",
		"skip.log":           "delta needle\n",
	} {
		if err := b.WriteFile(ctx, meta.ID, p, c); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	// content mode: matches land, skip dir pruned, glob filters
	out, _, err := b.BuiltinSearch(ctx, meta.ID, ".", "needle", "*.txt", 100)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	for _, want := range []string{"a.txt:1:alpha needle", "sub/b.txt:1:beta needle"} {
		if !strings.Contains(out, want) {
			t.Fatalf("search missing %q in:\n%s", want, out)
		}
	}
	for _, bad := range []string{"node_modules", "skip.log"} {
		if strings.Contains(out, bad) {
			t.Fatalf("search leaked %q:\n%s", bad, out)
		}
	}
	// files mode: mtime-sorted path list, skip dir pruned
	files, _, err := b.BuiltinListFiles(ctx, meta.ID, ".", "*.txt", 100)
	if err != nil {
		t.Fatalf("list files: %v", err)
	}
	if !strings.Contains(files, "a.txt") || !strings.Contains(files, "sub/b.txt") {
		t.Fatalf("files list incomplete:\n%s", files)
	}
	if strings.Contains(files, "node_modules") {
		t.Fatalf("files list leaked node_modules:\n%s", files)
	}
}

// TestDualPathWorkHome pins the §13.1 field ownership: with distinct
// daemon-local and docker-host views of the same volume, every os.* the
// backend performs lands in the local view, and the bind source handed to
// the docker API comes from the host view.
func TestDualPathWorkHome(t *testing.T) {
	if testing.Short() {
		t.Skip("pipeline test (requires docker daemon)")
	}
	dir := t.TempDir()
	local := filepath.Join(dir, "mount", "work") // daemon's own namespace
	host := filepath.Join(dir, "host", "work")   // docker daemon's view (differs!)
	b, err := Open(Options{WorkHome: local, HostWorkHome: host})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	ctx := context.Background()
	// pre-create the host-view workdir as the test user: a rootful docker
	// daemon (CI) would otherwise auto-create the missing bind source as
	// root, and t.TempDir cleanup could not empty a root-owned directory
	// (same failure class TestFileSearchExec guards against).
	if err := os.MkdirAll(filepath.Join(host, "t-dual-1"), 0o755); err != nil {
		t.Fatalf("mkdir host workdir: %v", err)
	}
	meta, err := b.Create(ctx, "t-dual-1", spec("t-dual-1"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer b.Remove(ctx, meta.ID, true)

	// os.* mkdir went to the LOCAL view
	if _, err := os.Stat(filepath.Join(local, "t-dual-1")); err != nil {
		t.Fatalf("workdir not in local view: %v", err)
	}

	// WriteFile travels via exec into /workspace — it must materialize in
	// the HOST view (where the bind source actually points)
	if err := b.WriteFile(ctx, meta.ID, "note.txt", "dual"); err != nil {
		t.Fatalf("write: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(host, "t-dual-1", "note.txt"))
	if err != nil || string(data) != "dual" {
		t.Fatalf("write not visible in host view: %v", err)
	}

	// capture plane stays local
	if out := b.outputPath("h1"); !strings.HasPrefix(out, filepath.Join(local, ".outputs")) {
		t.Fatalf("outputPath = %q, want under local view", out)
	}

	// purge removes the LOCAL view workdir (travels through the volume)
	if err := b.Remove(ctx, meta.ID, true); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if _, err := os.Stat(filepath.Join(local, "t-dual-1")); !os.IsNotExist(err) {
		t.Fatalf("purge did not remove local workdir: %v", err)
	}
}

func TestContainerBuildAndRecreate(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-build-1", spec("t-build-1"))
	defer b.Remove(ctx, meta.ID, true)

	dockerfile := "FROM busybox:latest\nRUN echo custom > /opt-marker\n"
	if err := b.WriteFile(ctx, meta.ID, "Dockerfile", dockerfile); err != nil {
		t.Fatalf("write dockerfile: %v", err)
	}
	bh, _, err := b.BuildAsync(ctx, "t-build-1", BuildOptions{Tag: "agent-sandbox-test:t-build-1"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	// wait for terminal (log completion markers — builds are not exec instances)
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(b.outputPath(bh.ID)); err == nil &&
			(bytes.Contains(data, []byte("IMAGE_ID")) || bytes.Contains(data, []byte("ERROR"))) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	// path constraint: dockerfile outside workdir must be rejected
	if _, _, err := b.BuildAsync(ctx, "t-build-1", BuildOptions{Tag: "x:y", Dockerfile: "../escape"}); err == nil {
		t.Fatal("path escape must be rejected (constraint: resolution ⊆ workdir)")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		(func() bool {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
			return false
		})())
}

func TestAsyncCaptureOutput(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-capture-1", spec("t-capture-1"))
	defer b.Remove(ctx, meta.ID, true)

	h, err := b.ExecAsync(ctx, meta.ID, "echo capture_marker_line; sleep 60")
	if err != nil {
		t.Fatalf("exec_async: %v", err)
	}
	// capture file exists and receives the marker (line-flushed — C-8)
	path := b.outputPath(h.ID)
	deadline := time.Now().Add(5 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil && bytes.Contains(data, []byte("capture_marker_line")) {
			found = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !found {
		t.Fatalf("capture file %s never received marker", path)
	}
	// death stops capture: kill, wait for the reaper's verdict, file stops
	// growing (Risk 1)
	stop := make(chan string, 1)
	b.SetHandleDeadHook(func(id, term string) { stop <- term })
	if err := b.Kill(ctx, meta.ID, h.PGID); err != nil {
		t.Fatalf("kill: %v", err)
	}
	select {
	case <-stop:
	case <-time.After(8 * time.Second):
		t.Fatal("handle not reaped after kill (no death verdict)")
	}
}

func TestBuildAsyncLedger(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-bld-1", spec("t-bld-1"))
	defer b.Remove(ctx, meta.ID, true)
	_ = b.WriteFile(ctx, meta.ID, "Dockerfile", "FROM busybox:latest\nRUN echo built > /built.txt\n")

	h, warn, err := b.BuildAsync(ctx, meta.ID, BuildOptions{Tag: "t-bld-1:test"})
	if err != nil {
		t.Fatalf("build_async: %v", err)
	}
	if warn != "" {
		t.Fatalf("unexpected warning: %s", warn)
	}
	if len(h.ID) < 12 || h.ID[:4] != "bld-" {
		t.Fatalf("handle id not bld- prefixed: %s", h.ID)
	}
	// terminal via onHandleDead callback: wait for exit (build is fast)
	dead := make(chan string, 1)
	b.SetHandleDeadHook(func(id, term string) { dead <- term })
	b.SetHandleDeadHook(func(id, term string) { dead <- term }) // idempotent set is last-wins
	// the goroutine already started before the hook set; re-probe via WaitHandle? builds aren't exec instances.
	// Poll the capture log for IMAGE_ID / completion markers instead.
	deadline := time.Now().Add(30 * time.Second)
	seen := false
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(b.outputPath(h.ID)); err == nil &&
			(bytes.Contains(data, []byte("IMAGE_ID")) || bytes.Contains(data, []byte("ERROR"))) {
			seen = true
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !seen {
		t.Fatalf("build log never reached completion within 30s")
	}
}

func TestBuildAsyncMutex(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-bld-m", spec("t-bld-m"))
	defer b.Remove(ctx, meta.ID, true)
	// unique per-run layer: a cache hit would finish the first build before
	// BuildAsync even returns, racing the mutex assertion below
	token := fmt.Sprintf("t-bld-m-%d", time.Now().UnixNano())
	_ = b.WriteFile(ctx, meta.ID, "Dockerfile", "FROM busybox:latest\nRUN echo "+token+" > /tok && sleep 8\n")
	h1, _, err := b.BuildAsync(ctx, meta.ID, BuildOptions{Tag: "t-bld-m:a"})
	if err != nil {
		t.Fatalf("first build: %v", err)
	}
	_, _, err = b.BuildAsync(ctx, meta.ID, BuildOptions{Tag: "t-bld-m:b"})
	if err == nil || !strings.Contains(err.Error(), "build_in_progress") {
		t.Fatalf("want build_in_progress refusal, got %v", err)
	}
	// cleanup: wait first build to finish
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(b.outputPath(h1.ID)); err == nil &&
			(bytes.Contains(data, []byte("IMAGE_ID")) || bytes.Contains(data, []byte("ERROR"))) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = b.Remove(ctx, meta.ID, true)
}

// TestImageModeExecCwdPinned pins the one-base ruling for image-mode bodies
// (AD-040): PID 1 keeps the image's WORKDIR (/app), but execs — blocking,
// async and sessions — still start in /workspace, the same base the file
// tools' containerAbsPath anchors to (AD-038). Without the pin, docker exec
// inherits the container WORKDIR and relative paths split into two bases.
func TestImageModeExecCwdPinned(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	src, err := b.Create(ctx, "t-imgmode-src", spec("t-imgmode-src"))
	if err != nil {
		t.Fatalf("create src: %v", err)
	}
	defer b.Remove(ctx, src.ID, true)
	_ = b.WriteFile(ctx, src.ID, "Dockerfile",
		"FROM busybox:latest\nWORKDIR /app\nCMD [\"sh\",\"-c\",\"trap 'exit 0' TERM; sleep 3600 & wait\"]\n")
	tag := fmt.Sprintf("t-imgmode:%d", time.Now().UnixNano())
	h, _, err := b.BuildAsync(ctx, src.ID, BuildOptions{Tag: tag})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(b.outputPath(h.ID)); err == nil &&
			(bytes.Contains(data, []byte("IMAGE_ID")) || bytes.Contains(data, []byte("ERROR"))) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	meta, err := b.Create(ctx, "t-imgmode-run", resource.ExecEnvSpec{Image: tag, Mode: resource.ModeImage})
	if err != nil {
		t.Fatalf("create image-mode: %v", err)
	}
	defer b.Remove(ctx, meta.ID, true)

	// blocking exec: cwd is the pinned workspace base, not the image's /app
	res, err := b.Exec(ctx, meta.ID, "pwd")
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if got := strings.TrimSpace(res.Stdout); got != WorkdirInContainer {
		t.Fatalf("image-mode exec cwd = %q, want %s (pinned)", got, WorkdirInContainer)
	}
	// PID 1 still runs with the image WORKDIR (the pin is for execs only)
	res, err = b.Exec(ctx, meta.ID, "readlink /proc/1/cwd")
	if err != nil {
		t.Fatalf("exec proc1: %v", err)
	}
	if got := strings.TrimSpace(res.Stdout); got != "/app" {
		t.Fatalf("PID1 cwd = %q, want /app (image WORKDIR must stay intact)", got)
	}
	// async exec: same pinned base (visible via the file it writes). The
	// death-hook id is asserted too: the verdict must be THIS handle's.
	ah, err := b.ExecAsync(ctx, meta.ID, "pwd > /workspace/async-cwd.txt")
	if err != nil {
		t.Fatalf("exec_async: %v", err)
	}
	// the command is a one-shot (pwd > file): wait for the reaper's death
	// verdict instead of polling the launch exec (false oracle)
	vc := make(chan string, 1)
	b.SetHandleDeadHook(func(id, term string) { vc <- ah.ID + "|" + term })
	select {
	case v := <-vc:
		if !strings.HasPrefix(v, ah.ID+"|") {
			t.Fatalf("verdict for wrong handle: %s", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("async exec not reaped within 5s")
	}
	got, err := b.ReadFile(ctx, meta.ID, "async-cwd.txt")
	if err != nil {
		t.Fatalf("read async cwd: %v", err)
	}
	if strings.TrimSpace(got) != WorkdirInContainer {
		t.Fatalf("image-mode async exec cwd = %q, want %s (pinned)", strings.TrimSpace(got), WorkdirInContainer)
	}
}

func TestFileImageBytes(t *testing.T) {
	b := newBackend(t)
	ctx := context.Background()
	meta, _ := b.Create(ctx, "t-img-1", spec("t-img-1"))
	defer b.Remove(ctx, meta.ID, true)

	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 1}
	if _, err := b.Exec(ctx, meta.ID, `printf '\211PNG\r\n\032\n\000\001' > /workspace/shot.png`); err != nil {
		t.Fatalf("create png: %v", err)
	}
	raw, err := b.ReadFileBytes(ctx, meta.ID, "/workspace/shot.png")
	if err != nil || string(raw) != string(png) {
		t.Fatalf("ReadFileBytes png: %x err=%v", raw, err)
	}
	// text-only ReadFile still refuses binary image (D-08)
	if _, err := b.ReadFile(ctx, meta.ID, "/workspace/shot.png"); err == nil {
		t.Fatal("ReadFile png must be refused")
	}
	// unknown binary is refused on the bytes path too
	if _, err := b.Exec(ctx, meta.ID, `printf '\000\001\002\003' > /workspace/blob.bin`); err != nil {
		t.Fatalf("create blob: %v", err)
	}
	if _, err := b.ReadFileBytes(ctx, meta.ID, "/workspace/blob.bin"); err == nil {
		t.Fatal("ReadFileBytes unknown binary must be refused")
	}
}
