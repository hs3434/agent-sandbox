// filesvc serves pkg/file semantics over the companion protocol (T9,
// D-01/D-07/D-08/D-09/D-27): read/write with the 10MB cap enforced
// SERVER-side (D-27: a second client cannot bypass), binary detection with
// bounded refusal advice, path freedom (whole machine — the safe-box, not
// a fence), and durability disclosure (companion files survive the daemon).
package companion

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hs3434/agent-sandbox/pkg/file"
)

// FileLimits mirrors pkg/file's contract caps (declared here so the server
// binary need not import pkg/file — one semantic copy, protocol-owned).
const (
	MaxFileBytes = 10 * 1024 * 1024 // 10MB payload ceiling (D-07)
)

// ErrFileTooBig / ErrBinary are typed refusal envelopes (bounded advice,
// D-30: the text itself must not become an attack vector).
func ErrFileTooBig(n int) error {
	return fmt.Errorf("file too big: %d bytes exceeds the %d byte protocol cap "+
		"(10MB base64-inflated); use shell escape for bigger payloads", n, MaxFileBytes)
}

func ErrBinary(path string) error {
	return fmt.Errorf("binary file refused: %s looks binary (NUL in first 8KB); "+
		"reading it would burn agent context for nothing — use shell (strings/head) "+
		"if you truly need a slice", path)
}

// isBinary sniffs NUL bytes in the first 8KB (same rule as pkg/file — the
// two implementations are pinned together by the contract test in T10).
func isBinary(data []byte) bool {
	n := len(data)
	if n > 8192 {
		n = 8192
	}
	for _, b := range data[:n] {
		if b == 0 {
			return true
		}
	}
	return false
}

// resolveHomeRel anchors relative paths to the sandbox workspace root
// (~/.sandboxd/work, set at boot). The server process cwd is whatever the
// launcher happened to use — schtasks tasks default to C:\Windows\System32,
// so a bare "note.txt" used to materialize temp files in a directory the
// serving user cannot write (Access denied errors that looked like a
// permissions bug but were a resolution bug). The workspace anchor matches
// the container axis's containerAbsPath (/workspace) ruling: relative file
// paths have ONE stable base per backend, never a deployment accident.
// Set once at boot, read-only afterwards — no locking needed.
var fileBase = "." // boot-wired by main() (SetFileBase); "." keeps tests honest

// SetFileBase wires the relative-path anchor (boot-time, main only).
func SetFileBase(dir string) {
	if dir != "" {
		fileBase = dir
	}
}

// FileBase returns the wired relative-path anchor (ack disclosure reads it).
func FileBase() string { return fileBase }

func resolveHomeRel(path string) string {
	if path == "" || filepath.IsAbs(path) ||
		strings.HasPrefix(path, `\\`) { // UNC stays absolute
		return filepath.Clean(path)
	}
	// windows drive letters are checked by filepath.IsAbs; git-bash style
	// "/c/..." is NOT a windows abs path — leave it alone (it fails at the
	// OS layer with an honest error, which beats guessing)
	return filepath.Join(fileBase, path)
}

// FileRead loads a whole file, enforces the cap, sniffs binary, decodes
// text (the four-tier normalize ladder lives in pkg/file; over the wire we
// return base64 so encoding survives the transport). Text-only contract:
// binaries (including images) are refused.
func FileRead(path string) (b64 string, durable bool, err error) {
	return FileReadOpt(path, false)
}

// FileReadOpt is the image-aware read: with allowImage a recognized image
// signature (supported or known-but-unsupported, so the tool can answer with
// conversion advice) is returned as base64 bytes; every other binary still
// hits D-08. Text-only callers keep allowImage false.
func FileReadOpt(path string, allowImage bool) (b64 string, durable bool, err error) {
	path = resolveHomeRel(path)
	fi, err := os.Stat(path)
	if err != nil {
		return "", false, fmt.Errorf("stat %s: %w", path, err)
	}
	if fi.Size() > MaxFileBytes {
		return "", false, ErrFileTooBig(int(fi.Size()))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	if len(data) > MaxFileBytes {
		return "", false, ErrFileTooBig(len(data))
	}
	if isBinary(data) && !(allowImage && file.IsImage(data)) {
		return "", false, ErrBinary(path)
	}
	return base64.StdEncoding.EncodeToString(data), true, nil
}

// FileWrite persists atomically (tmp+rename in the target directory — the
// invariant pkg/file's AtomicWrite established, re-done locally because the
// companion binary is its own composition root).
func FileWrite(path, b64Content string) (durable bool, err error) {
	path = resolveHomeRel(path)
	// the workspace anchor may not exist yet (lazy creation — machines
	// never touched by bare-name ops stay clean); CreateTemp fails on a
	// missing dir, so the first relative write brings it up
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return false, fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	data, err := base64.StdEncoding.DecodeString(b64Content)
	if err != nil {
		return false, fmt.Errorf("content decode: %w", err)
	}
	if len(data) > MaxFileBytes {
		return false, ErrFileTooBig(len(data))
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".sb-write-*")
	if err != nil {
		return false, fmt.Errorf("tmp in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after success
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Sync(); err != nil { // durable=true must mean durable (parity with WriteConn)
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	// preserve an existing file's mode; new files get 0644
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return false, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return false, fmt.Errorf("rename to %s: %w", path, err)
	}
	return true, nil
}

// FilePatch applies old→new on the target (the exact orchestrator semantics,
// one implementation served over the protocol): count matches, enforce the
// replace_all disambiguation rule, write back atomically.
func FilePatch(path, oldS, newS string, all bool) (int, error) {
	if oldS == "" {
		return 0, fmt.Errorf("old_string is required")
	}
	path = resolveHomeRel(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	text := string(data)
	n := strings.Count(text, oldS)
	if n == 0 {
		return 0, fmt.Errorf("old_string not found in %q", path)
	}
	if !all && n > 1 {
		return 0, fmt.Errorf("old_string matches %d times — pass replace_all or narrow it", n)
	}
	updated := strings.Replace(text, oldS, newS, -1)
	if _, err := FileWrite(path, base64.StdEncoding.EncodeToString([]byte(updated))); err != nil {
		return 0, err
	}
	return n, nil
}

// FileSearch runs the builtin walker ON THE TARGET inside the daemon
// process (truth T5: the search executes where the files live). The engine
// is carried by the server binary itself (D-46) — no rg/grep dependency,
// no argv to inject, limit/timeout semantics owned in-house. Output is
// raw `path:line:content` match lines (the rg line shape — downstream
// parsers stay valid); diagnostics ride stderr separated by the caller.
// Bounded by the D-27 300s ceiling (armed per request).
// SearchCeiling is the D-27 server-side time cap (the platform's clamp
// mirrors it; a direct protocol client is bounded here too).
const SearchCeiling = 300 * time.Second

func FileSearch(root, pattern, fileGlob string, limit int) (string, string, error) {
	return fileSearchCeiled(context.Background(), resolveHomeRel(root), pattern, fileGlob, limit)
}

// walker tuning knobs (all internal — the protocol clamps limit, the
// ceiling clamps time; these bound memory and useless IO).
const (
	searchMaxFileBytes = 32 << 20                                                     // skip files above 32MB (config dumps, pack files)
	searchBinaryPeek   = 8 << 10                                                      // NUL sniff window (same rule as isBinary)
	searchMaxLine      = 4 << 20                                                      // scanner ceiling per line (minified bundles)
	searchWorkers      = 8                                                            // parallel file scanners (IO-bound trees scale)
	searchSkipDirs     = ".git node_modules __pycache__ .venv venv target dist build" // name skips
)

func fileSearchCeiled(ctx context.Context, root, pattern, fileGlob string, limit int) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, SearchCeiling)
	defer cancel()
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", "", fmt.Errorf("bad pattern: %w", err)
	}
	globRe, err := globToRegexp(fileGlob)
	if err != nil {
		return "", "", fmt.Errorf("bad glob: %w", err)
	}
	skip := map[string]bool{}
	for _, f := range strings.Fields(searchSkipDirs) {
		skip[f] = true
	}

	// enumeration worker pool: a FIXED 16 goroutines walk directories,
	// discovering files into `paths`. The pending-directory list is a
	// mutex-guarded slice, NOT a channel: workers both feed and drain it,
	// and a channel makes them wait on each other — 16 workers blocked on
	// send while none is receiving is a textbook deadlock (observed on a
	// real 177k-entry windows home tree). A slice grows freely, workers
	// never block on it, and shutdown is "queue empty AND no worker busy".
	paths := make(chan string, 256)
	// enumeration worker pool: a FIXED 16 goroutines walk directories,
	// discovering files into `paths`. The pending-directory list is a
	// mutex-guarded slice, NOT a channel: workers both feed and drain it,
	// and a channel makes them wait on each other — 16 workers blocked on
	// send while none is receiving is a textbook deadlock (observed on a
	// real 177k-entry windows home tree). A slice grows freely, workers
	// never block on it, and shutdown is "queue empty AND no worker busy".
	type enumQueue struct {
		mu     sync.Mutex
		cond   *sync.Cond // signalled on: enqueue, active drop
		q      []string
		active int // workers currently mid-ReadDir (holding a directory)
	}

	eq := &enumQueue{}
	eq.cond = sync.NewCond(&eq.mu)
	eq.mu.Lock()
	eq.q = append(eq.q, root)
	eq.mu.Unlock()
	var feedWg sync.WaitGroup
	feedWg.Add(16)
	for w := 0; w < 16; w++ {
		go func() {
			defer feedWg.Done()
			eq.mu.Lock()
			for {
				for len(eq.q) == 0 && eq.active > 0 {
					eq.cond.Wait() // someone is mid-directory; discoveries may land
				}
				if len(eq.q) == 0 {
					eq.mu.Unlock()
					return // queue empty, nothing in flight — enumeration over
				}
				base := eq.q[len(eq.q)-1]
				eq.q = eq.q[:len(eq.q)-1]
				eq.active++
				eq.mu.Unlock()

				entries, err := os.ReadDir(base)
				var local []string
				if err == nil {
					for _, e := range entries {
						if ctx.Err() != nil {
							break
						}
						p := filepath.Join(base, e.Name())
						if e.IsDir() {
							if e.Type()&fs.ModeSymlink != 0 {
								// NTFS junction / dir symlink: walking into
								// it invites the classic loop junctions
								// (Application Data → itself) — unbounded
								// recursion, never enter
								continue
							}
							if skip[e.Name()] {
								continue
							}
							local = append(local, p)
							continue
						}
						if globRe != nil && !globRe.MatchString(e.Name()) {
							continue
						}
						select {
						case paths <- p:
						case <-ctx.Done():
						}
					}
				}

				eq.mu.Lock()
				if len(local) > 0 {
					eq.q = append(eq.q, local...)
				}
				eq.active--
				eq.cond.Broadcast() // discoveries landed / active dropped
				// loop back under the held lock: drain more or exit
			}
		}()
	}
	go func() {
		defer close(paths)
		// the root itself may be a file glob target (single-file search)
		if fi, err := os.Stat(root); err == nil && !fi.IsDir() {
			if globRe == nil || globRe.MatchString(filepath.Base(root)) {
				paths <- root
			}
			return
		}
		// enumeration is over when every worker has exited its loop —
		// that is exactly "queue empty AND nothing in flight"
		feedWg.Wait()
	}()

	var mu sync.Mutex
	var out strings.Builder
	var diags strings.Builder
	total := 0 // global match counter — the limit is the sweep's budget
	var wg sync.WaitGroup
	for w := 0; w < searchWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range paths {
				if ctx.Err() != nil {
					return
				}
				fi, err := os.Stat(p)
				if err != nil || fi.Size() > searchMaxFileBytes {
					continue
				}
				mu.Lock()
				if total >= limit {
					mu.Unlock()
					return // budget spent — another worker's sweep is enough
				}
				mu.Unlock()
				n := scanFile(ctx, p, re, &mu, &out, &total, limit)
				mu.Lock()
				diags.WriteString(n)
				mu.Unlock()
				if ctx.Err() != nil {
					return
				}
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		// ceiling or deadline: deliver what landed (honest partial)
		return strings.TrimSpace(out.String()), diags.String(), nil
	}
	return strings.TrimSpace(out.String()), diags.String(), nil
}

// scanFile streams one text file, appending `path:line:content` matches.
// Returns "" or a diagnostic line (unreadable/binary — never a failure of
// the sweep). The mutex serializes appends; the cap check makes the
// stop racy-but-bounded (at most workers×1 extra matches over limit).
func scanFile(ctx context.Context, p string, re *regexp.Regexp, mu *sync.Mutex, out *strings.Builder, total *int, limit int) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, searchBinaryPeek)
	if hn, _ := f.ReadAt(head, 0); hn > 0 && strings.IndexByte(string(head[:hn]), 0) >= 0 {
		return "" // binary
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	sc := bufio.NewScanner(bufio.NewReader(f))
	sc.Buffer(make([]byte, 0, 64<<10), searchMaxLine)
	lineNo := 0
	fileHits := 0
	var local strings.Builder
	for sc.Scan() {
		lineNo++
		if ctx.Err() != nil {
			return ""
		}
		if fileHits >= limit {
			break // per-file cap: a match-dense file must not own the whole budget
		}
		if re.Match(sc.Bytes()) {
			mu.Lock()
			if *total >= limit { // global budget spent — stop scanning
				mu.Unlock()
				break
			}
			*total++
			mu.Unlock()
			fileHits++
			local.WriteString(p)
			local.WriteByte(':')
			local.WriteString(strconv.Itoa(lineNo))
			local.WriteByte(':')
			local.Write(sc.Bytes())
			local.WriteByte('\n')
		}
	}
	if fileHits == 0 {
		return ""
	}
	mu.Lock()
	if out.Len() < limit*256 { // global cap guard: total match lines stay bounded
		out.WriteString(local.String())
	}
	mu.Unlock()
	return ""
}

// FileListFiles lists files under root whose NAME matches the glob
// (the "files" search_type — D-46: the same walker, name-matching mode).
// Sorted by mtime descending (the rg --sortr=modified shape the tool face
// documented), bounded by limit.
func FileListFiles(root, fileGlob string, limit int) (string, string, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	globRe, err := globToRegexp(fileGlob)
	if err != nil {
		return "", "", fmt.Errorf("bad glob: %w", err)
	}
	type hit struct {
		path string
		mod  int64
	}
	var mu sync.Mutex
	var hits []hit
	skip := map[string]bool{}
	for _, f := range strings.Fields(searchSkipDirs) {
		skip[f] = true
	}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Type()&fs.ModeSymlink != 0 {
				// junction loop guard (see content walker)
				return filepath.SkipDir
			}
			if p != root && skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if globRe != nil && !globRe.MatchString(d.Name()) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		mu.Lock()
		hits = append(hits, hit{p, fi.ModTime().UnixNano()})
		mu.Unlock()
		return nil
	})
	sort.Slice(hits, func(i, j int) bool { return hits[i].mod > hits[j].mod })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	var b strings.Builder
	for _, h := range hits {
		b.WriteString(h.path)
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String()), "", nil
}

// globToRegexp translates a file-glob (`*.go`, `Makefile`, `*.{ts,tsx}`-less
// form: plain suffix or exact name) into a name matcher. Only the shell
// shapes file_search documented survive: exact name, `*.ext`, `*substr*`.
func globToRegexp(g string) (*regexp.Regexp, error) {
	g = strings.TrimSpace(g)
	if g == "" || g == "*" {
		return nil, nil
	}
	var b strings.Builder
	b.WriteString("^")
	if strings.HasPrefix(g, "*") && strings.HasSuffix(g, "*") {
		b.WriteString(".*")
		b.WriteString(regexp.QuoteMeta(strings.Trim(g, "*")))
		b.WriteString(".*$")
	} else if strings.HasPrefix(g, "*") {
		b.WriteString(".*")
		b.WriteString(regexp.QuoteMeta(strings.TrimPrefix(g, "*")))
		b.WriteString("$")
	} else if strings.HasSuffix(g, "*") {
		b.WriteString(regexp.QuoteMeta(strings.TrimSuffix(g, "*")))
		b.WriteString(".*$")
	} else {
		b.WriteString(regexp.QuoteMeta(g))
		b.WriteString("$")
	}
	return regexp.Compile(b.String())
}

// CaptureTailFile reads the last ≤maxBytes bytes of a capture file for the
// file.tail RPC (task 472d263d, D-39): bounded tail-read, never a
// whole-file load — a multi-MB build log streams only its tail off disk.
// No binary refusal here (capture logs are byte streams by definition);
// size is bounded by maxBytes, not by MaxFileBytes.
func CaptureTailFile(path string, maxBytes int64) (b64 string, err error) {
	if maxBytes <= 0 || maxBytes > 64*1024 {
		return "", fmt.Errorf("max_bytes must be 1..65536, got %d", maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	off := fi.Size() - maxBytes
	if off < 0 {
		off = 0
	}
	data := make([]byte, fi.Size()-off)
	if _, err := f.ReadAt(data, off); err != nil && err != io.EOF {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(data), nil
}
