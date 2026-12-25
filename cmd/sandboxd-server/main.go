// sandboxd-server is the companion daemon (T5, D-01): the ssh axis's
// resident protocol peer. It serves a loopback TCP listener (D-31) with
// JSON-lines protocol (pkg/contract vocabulary, framing per D-25), admits
// clients by token fail-closed (D-16), refuses root (D-17), and publishes
// its discovery file atomically (D-18). Composition root: exec/file
// supervisors land in T8/T9.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"time"

	"runtime"
	"strings"

	"github.com/hs3434/agent-sandbox/pkg/companion"
	"github.com/hs3434/agent-sandbox/pkg/protocol"
)

// serverState is the per-process wiring (supervisor + push channels).
var (
	sup     *companion.Supervisor
	pushMu  sync.Mutex
	pushers = map[net.Conn]chan map[string]any{} // clients wanting events
)

// shutdownHooks is the per-platform wiring (proc_unix/proc_windows): the
// signal list to watch and the shutdown-request entrypoint.
var (
	shutdownSignals     []os.Signal
	requestShutdownHook = func() {}
)

var procsDir string // supervisor table + capture plane share one dir (C-12: runtime plane, never the workdir)

func main() {
	home := flag.String("home", "", "target user home (default: $HOME)")
	owner := flag.String("owner_id", "default", "owner id — isolates daemons per platform owner (D-18)")
	ttlSecs := flag.Int("ttl", 0, "idle-exit seconds: retire when no connections AND no running handles (0 = never)")
	flag.Parse()

	if *home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			fatal("home: %v", err)
		}
		*home = h
	}

	log.SetFlags(log.Ltime)
	if runtime.GOOS == "windows" {
		// windowsgui subsystem (build.sh: -H windowsgui, the schtasks
		// window-flash fix) has no stdout/stderr — console logging would
		// vanish, and schtasks /TR cannot redirect it either. Log to the
		// discovery dir instead (same place the unix deploy path points
		// its nohup at, via companion.Dir — 0700, per-owner). MUST run
		// after the *home default resolution above: schtasks launches
		// with CWD=System32, so an empty home would scatter the log
		// there (or fatal on it).
		if err := os.MkdirAll(companion.Dir(*home), 0o700); err != nil {
			fatal("log dir: %v", err)
		}
		lf, err := os.OpenFile(
			filepath.Join(companion.Dir(*home), "server.log"),
			os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			fatal("server.log: %v", err)
		}
		defer lf.Close()
		log.SetOutput(lf)
	}

	// D-17 revised (2026-12-17): root is a supported companion form — ssh
	// targets are declared trust domains (sandbox.yaml IS the trust
	// decision), so uid0 logs a notice and serves. The old refusal broke
	// unattended deploy on root targets with an escape hatch (--allow_root)
	// that the deploy path never passed — a dead end, not a guard.
	companion.RootNotice(os.Getuid(), log.Writer())

	// D-20 matrix: unsupported platform pins thin — say so and exit 0 (the
	// absence IS the thin pin; probing learns it from this exit).
	if goos, goarch := companion.Platform(); !companion.Supported(goos, goarch) {
		log.Printf("platform %s/%s not supported — machine stays thin (managed by operator)", goos, goarch)
		os.Exit(0)
	}

	token, err := companion.NewToken()
	if err != nil {
		fatal("token: %v", err)
	}
	// discovery dir before the listener record (0700 — D-16's first gate)
	if err := os.MkdirAll(companion.Dir(*home), 0o700); err != nil {
		fatal("discovery dir: %v", err)
	}
	// D-31 transport: loopback TCP, kernel-assigned port. Never on a
	// non-loopback interface (the bind address IS the security gate —
	// token auth is the second; clients arrive via ssh direct-tcpip).
	ln, err := net.Listen("tcp", companion.BindAddr+":0")
	if err != nil {
		fatal("listen %s: %v", companion.BindAddr, err)
	}

	conn := &companion.Conn{
		Token:        token,
		BindAddr:     companion.BindAddr,
		Port:         ln.Addr().(*net.TCPAddr).Port,
		ProtoVersion: companion.ProtoVersion,
		OwnerID:      *owner,
		Pid:          os.Getpid(),
	}
	if err := companion.WriteConn(*home, conn); err != nil {
		fatal("discovery write: %v", err)
	}

	// supervisor: disk-backed table + reaper loop (T8); events piggyback
	// the death callback (no extra goroutine per handle — D-06 shape)
	// relative file paths anchor to the sandbox workspace root
	// (~/sandboxd — visible, NOT the process cwd: schtasks launches in
	// System32, and a relative file_write used to materialize temp files
	// there and die with Access denied; the container axis pins /workspace
	// the same way — one stable base per backend). Created lazily by the
	// first relative write, not at boot: machines never touched by
	// bare-name ops never grow the dir.
	companion.SetFileBase(companion.WorkDir(*home))
	tableDir := filepath.Join(companion.Dir(*home), "procs")
	procsDir = tableDir // capture plane lands out-<handleID>.log here too
	var errSup error
	sup, errSup = companion.NewSupervisor(tableDir)
	if errSup != nil {
		fatal("supervisor: %v", errSup)
	}
	sup.Start()
	defer sup.Stop()
	// TTL gate (F8): no connections + empty process table past --ttl →
	// graceful self-retirement (vscode-server lifecycle symmetry, D-02).
	// A running handle vetoes; zero-conf machines don't hold a daemon forever.
	if *ttlSecs > 0 {
		sup.SetTTL(time.Duration(*ttlSecs)*time.Second, func(why string) {
			log.Printf("ttl: retiring daemon (%s)", why)
			_ = os.Remove(companion.ConnPath(*home, *owner))
			os.Exit(0)
		})
	}
	sup.OnDead(func(handleID string, terminal string) {
		// post-mortem discipline (2026-12-24): an exit_unknown verdict with
		// no WHY is a standing mystery — log the forensics bundle whenever
		// the honest-unknown verdict fires, so the next incident carries
		// its evidence (lifecycle, exit-file presence, kill mark, capture
		// tail). exited(N)/signaled(N) are understood deaths: no noise.
		if terminal == "exit_unknown" {
			if f := sup.Forensics(handleID); len(f) > 0 {
				if b, err := json.Marshal(f); err == nil {
					log.Printf("forensics: %s", b)
				}
			}
		}
		pushEvent(map[string]any{
			"event": "process.exited", "handle_id": handleID, "terminal": terminal,
		})
	})
	// C-13: the companion has no audit bus — sweep counts piggyback the
	// event channel so the daemon lands the capture_sweep audit line.
	go func() {
		var last int64
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for range t.C {
			if cur := sup.SweptCaptures(); cur != last {
				pushEvent(map[string]any{
					"event": "capture.swept", "deleted_total": cur, "delta": cur - last,
				})
				last = cur
			}
		}
	}()

	cleanup := func() {
		log.Printf("shutdown: closing listener + discovery cleanup")
		ln.Close()
		_ = os.Remove(companion.ConnPath(*home, *owner))
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, shutdownSignals...)

	// graceful-exit kill-all (operator ruling 2026-12-24): the old
	// generation terminates its own children BEFORE exiting, so the next
	// generation's boot sweep judges rows it never has to kill by
	// inherited (recyclable) pids. Windows: job-registry terminates (safe);
	// unix: process-group SIGKILL. Runs before the listener close so an
	// in-flight spawn can't sneak past the sweep.
	go func() {
		<-stop
		sup.KillAllRunning()
		cleanup()
		os.Exit(0)
	}()
	registerShutdownHook(cleanup)

	log.Printf("sandboxd-server ready: proto=%s owner=%s uid=%d addr=%s",
		companion.ProtoVersion, *owner, os.Getuid(), ln.Addr())
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return // listener closed by shutdown path
			}
			log.Printf("accept: %v (continuing)", err)
			continue
		}
		sup.NoteConn()
		go serveConn(c, token)
	}
}

// serveConn runs one client connection: handshake first line fail-closed
// (D-16), then JSON-lines request loop (D-25 framing is protocol-owned).
func serveConn(c net.Conn, token string) {
	defer c.Close()
	br := bufio.NewReaderSize(c, 64*1024)
	h, err := protocol.ReadHandshake(br)
	if err != nil {
		return // malformed/unreadable handshake: drop silently (quiet posture, D-27)
	}
	if h.Token != token {
		// auth failure gets ONE explicit line then the door closes
		_ = protocol.WriteMessage(c, map[string]any{"error": "auth rejected"})
		return
	}
	if h.ProtoVersion != companion.ProtoVersion {
		_ = protocol.WriteMessage(c, map[string]any{
			"error": "proto mismatch", "want": companion.ProtoVersion, "got": h.ProtoVersion})
		return
	}
	// D-38/R3-1: the capture sweep window rides every handshake — install
	// it per-connection so a daemon config change lands on redial.
	sup.SetCaptureRetentionHours(h.CaptureRetentionHours)
	if err := json.NewEncoder(c).Encode(map[string]any{
		"ok": true, "proto_version": companion.ProtoVersion,
		"os": mustOS(), "arch": mustArch(), "owner_id": h.OwnerID,
		// the relative-path anchor rides the ack: the daemon surfaces it
		// as the machine's workdir disclosure (status) without a probe
		"workdir": companion.FileBase(),
	}); err != nil {
		return
	}

	// per-conn SINGLE writer: responses and event pushes serialize through
	// one queue — concurrent WriteMessage on one net.Conn interleaves lines
	// and desyncs the client's reader (the id-mismatch drop we chased).
	outCh := make(chan any, 128)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for v := range outCh {
			if protocol.WriteMessage(c, v) != nil {
				return
			}
		}
	}()

	// events for this connection (opt-in via "events" method)
	evCh := make(chan map[string]any, 64)
	pushMu.Lock()
	pushers[c] = evCh
	pushMu.Unlock()
	defer func() {
		pushMu.Lock()
		delete(pushers, c)
		pushMu.Unlock()
		close(evCh) // M3: release the writer goroutine (one leak per conn otherwise)
	}()
	go func() {
		for ev := range evCh {
			select {
			case outCh <- ev:
			case <-done:
				return
			}
		}
	}()

	for {
		msg, err := protocol.ReadMessage(br)
		if err != nil {
			return
		}
		sup.NoteConn()
		resp := dispatch(msg)
		if _, ok := pushedMethods[msg.Method]; !ok {
			if err := writeOnly(outCh, done, resp); err != nil {
				return
			}
			continue
		}
		// streaming methods (events): the response acks, pushes flow after
		if err := writeOnly(outCh, done, resp); err != nil {
			return
		}
	}
}

// pushedMethods opt a connection into the event fan-out (payloads arrive
// WITHOUT an id — clients must expect interleaved-by-queue lines).
var pushedMethods = map[string]bool{"events": true}

func writeOnly(outCh chan any, done chan struct{}, v any) error {
	select {
	case outCh <- v:
		return nil
	case <-done:
		return fmt.Errorf("conn closing")
	}
}

// pushEvent fans one event out to every connected client (sandboxd only).
func pushEvent(ev map[string]any) {
	pushMu.Lock()
	defer pushMu.Unlock()
	for _, ch := range pushers {
		select {
		case ch <- ev:
		default: // drop on a slow client — events are advisory, requests are truth
		}
	}
}

// shQuote POSIX single-quote for wrapper paths (D-30 quoting contract).
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// psQuote PowerShell single-quote for wrapper paths — the PS single-quoted
// string has exactly one escape: a doubled quote is a literal quote. No
// backslash dance (POSIX `'\”` is a syntax error here).
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// shellKind distinguishes the two wrapper dialects the windows server may
// drive: POSIX sh (Git Bash, the proven path) and powershell (bare-OS
// default, D-45). Unix twins always answer shellPOSIXSh — the exit-code
// contract per kind lives in each platform's shellFor/forkAsyncChild.
type shellKind int

const (
	shellNone       shellKind = iota // no wrapper found — typed refusal stays honest
	shellPOSIXSh                     // Git Bash sh.exe -c (unix: /bin/sh -c)
	shellPowerShell                  // powershell.exe -NoProfile -NonInteractive -Command
)

// ownerFromHandshake extracts the declaring machine (best effort — request
// params carry it; the handshake's owner_id is the fallback).
func ownerFromHandshake(msg *protocol.Message) string {
	if m, ok := msg.Params["owner_machine"].(string); ok && m != "" {
		return m
	}
	return "default"
}

// dispatch resolves one request (method surface grows per wave: T8 exec,
// T9 files). Unknown methods are typed errors, never silence.
func dispatch(msg *protocol.Message) *protocol.Response {
	resp := &protocol.Response{ID: msg.ID}
outer:
	switch msg.Method {
	case "ping":
		resp.Result = map[string]any{"ok": true, "proto_version": companion.ProtoVersion}
	case "events":
		resp.Result = map[string]any{"ok": true, "note": "events will stream on this connection"}
	case "exec_async":
		cmd, _ := msg.Params["cmd"].(string)
		reqID, _ := msg.Params["request_id"].(string)
		if strings.TrimSpace(cmd) == "" {
			resp.Error = &protocol.ProtoError{Code: "bad_request", Message: "cmd required"}
			break
		}
		// reserve the row FIRST (cap + idempotency gates see the allocation);
		// a retry (existed=true) never forks twice — same handle, same pgid
		h, existed, err := sup.ExecAsync(reqID, cmd, ownerFromHandshake(msg), 0)
		if err != nil {
			resp.Error = &protocol.ProtoError{Code: "cap_refused", Message: err.Error()}
			break
		}
		if existed {
			if p, ok := sup.Wait(h); ok {
				resp.Result = map[string]any{"handle_id": h, "existed": true, "pgid": p.PGID}
			} else {
				resp.Result = map[string]any{"handle_id": h, "existed": true, "pgid": 0}
			}
			break
		}
		// fork the detached child here (the daemon owns the children);
		// the supervisor records + reaps. Exit-code wrapper (D-05, docker
		// twin): the leader shell records its own terminal state to a
		// per-handle file — the reaper reads truth the child wrote, so a
		// natural death is exited(N), not exit_unknown. D-32: unix forks
		// setsid'd (kill = -pgid), windows wraps a Job Object post-fork.
		exitPath := sup.ExitFilePath(h)
		shell, shellKind := shellFor()
		var wrapped string
		if shellKind == shellPowerShell {
			// PS-native exit contract (D-45): same file vocabulary the
			// reaper already parses ("7" → exited(7), "sig:9" →
			// signaled(9)). $LASTEXITCODE is the native process exit code;
			// >128 encodes death-by-signal as sig:(N-128), byte-identical
			// to the POSIX branch's vocabulary. UTF-8 console encoding at
			// wrapper start keeps capture logs ASCII-honest (PS 5.1
			// defaults to the OEM codepage — the GBK mojibake lesson,
			// fixed at the source). The contract file carries only
			// digits/sig: — encoding-neutral content. Set-Content without
			// -Encoding on PS 5.1 writes ASCII for pure-ASCII payloads,
			// which the reaper's TrimSpace+digits parse reads fine.
			// D-46 (2026-12-24 forensics finding): the user cmd runs INSIDE
			// a child powershell -Command — `exit 0` as the whole wrapper
			// used to kill the script itself, so the accounting lines
			// below never ran and every exit-bearing command landed
			// exit_unknown with an absent exit file (forensics line
			// 17:54:46 exposed it: lifetime 481ms, exit_file absent). The
			// child's $LASTEXITCODE is the truth; the outer wrapper always
			// survives to write it. 128+ child codes still encode
			// death-by-signal (sig:N-128), byte-identical to the POSIX
			// branch's vocabulary.
			wrapped = fmt.Sprintf(`[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
powershell -NoProfile -Command %s
if ($LASTEXITCODE -eq $null) { $__sb_code = 0 } else { $__sb_code = $LASTEXITCODE }
if ($__sb_code -gt 128) { Set-Content -LiteralPath %s -Value ("sig:" + ($__sb_code - 128)) -NoNewline } else { Set-Content -LiteralPath %s -Value $__sb_code -NoNewline }`, psQuote(cmd), psQuote(exitPath), psQuote(exitPath))
		} else {
			// POSIX branch: retained for the unix twin's shared builder
			// (windows never reaches it after D-45 — shellFor answers PS
			// or nothing). Same D-46 shape: cmd in a subshell so the
			// accounting lines survive an `exit` in the user command.
			wrapped = fmt.Sprintf(`( %s )
__sb_code=$?
if [ $__sb_code -gt 128 ]; then echo "sig:$((__sb_code-128))" > %s; else echo "$__sb_code" > %s; fi`, cmd, shQuote(exitPath), shQuote(exitPath))
		}
		if shell == "" {
			sup.Remove(h) // row without a process is a lie — roll back
			resp.Error = &protocol.ProtoError{Code: "unsupported_typed",
				Message: "no wrapper shell found (needs Git Bash or Windows PowerShell); exec_async stays thin here"}
			break
		}
		// capture plane (D-41 default-on): stdout+stderr land in
		// procs/out-<handleID>.log. Open failure = launch proceeds, capture
		// degrades honestly (§5) — the process is worth more than its output.
		capPath := filepath.Join(procsDir, "out-"+h+".log")
		capFile, capErr := os.OpenFile(capPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		var capStdout, capStderr io.Writer
		var capCloser func()
		if capErr == nil {
			capStdout, capStderr, capCloser = captureDrain(capFile)
		}
		pc, err := forkAsyncChild(shell, shellKind, wrapped, capStdout, capStderr)
		if err != nil {
			if capCloser != nil {
				capCloser() // no child will write: retire the pipe+drain
			}
			sup.Remove(h) // row without a process is a lie — roll back
			resp.Error = &protocol.ProtoError{Code: "fork_failed", Message: err.Error()}
			break
		}
		if err := postForkChild(pc.Process.Pid); err != nil {
			_ = killProcFamily(pc.Process.Pid) // half-wrapped child = kill it now
			sup.Remove(h)
			resp.Error = &protocol.ProtoError{Code: "fork_failed", Message: err.Error()}
			break
		}
		pgid := pc.Process.Pid
		sup.SetPGID(h, pgid)
		resp.Result = map[string]any{"handle_id": h, "existed": existed, "pgid": pgid}
	case "wait":
		h, _ := msg.Params["handle_id"].(string)
		p, ok := sup.Wait(h)
		if !ok {
			resp.Error = &protocol.ProtoError{Code: "unknown_handle", Message: h}
			break
		}
		resp.Result = map[string]any{"handle_id": h, "state": p.State, "cmd": p.Cmd}
	case "kill":
		h, _ := msg.Params["handle_id"].(string)
		pgidF, hasPgid := msg.Params["pgid"].(float64)
		if h == "" && hasPgid {
			// pgid-addressed kill (cross-axis vocabulary)
			if err := sup.KillByPgid(int(pgidF)); err != nil {
				resp.Error = &protocol.ProtoError{Code: "kill_failed", Message: err.Error()}
				break
			}
			resp.Result = map[string]any{"pgid": int(pgidF), "killed": true}
			break
		}
		// mark-before-kill lives inside sup.Kill (R2-7: every kill path
		// marks before the signal — the handler-side pre-mark was
		// pgid-blind); ClearKilledByUs retracts when the kill itself failed.
		if err := sup.Kill(h); err != nil {
			sup.ClearKilledByUs(h) // mark landed but kill failed: retract, a natural death must stay honest
			resp.Error = &protocol.ProtoError{Code: "kill_failed", Message: err.Error()}
			break
		}
		resp.Result = map[string]any{"handle_id": h, "killed": true}
	case "file.read":
		path, _ := msg.Params["path"].(string)
		allowImage, _ := msg.Params["allow_image"].(bool)
		b64, durable, err := companion.FileReadOpt(path, allowImage)
		if err != nil {
			resp.Error = &protocol.ProtoError{Code: "file_error", Message: err.Error()}
			break
		}
		log.Printf("file.read %s durable=%t", path, durable) // trust row (D-27): ops visible, content never logged
		resp.Result = map[string]any{"path": path, "b64": b64, "durable": durable}
	case "file.tail":
		// capture-plane tail read (task 472d263d, D-39). Whitelist =
		// containment, not prefix (C-15): Clean, must stay inside the
		// procs dir, and the file name must be exactly out-<handleID>.log
		// (no separators in the id segment — windows \ and posix / both
		// covered by the shape check). max_bytes clamped SERVER-side
		// (the D-27 lesson repeats: never trust the caller).
		rawPath, _ := msg.Params["path"].(string)
		tailPath := filepath.Clean(rawPath)
		if !filepath.IsAbs(tailPath) {
			// relative = capture-plane relative (the daemon doesn't know
			// this server's home): resolve against procsDir before the
			// containment check
			tailPath = filepath.Join(procsDir, tailPath)
		}
		inProcs := false
		if procsDir != "" {
			rel, rerr := filepath.Rel(procsDir, tailPath)
			if rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
				inProcs = true
			}
		}
		name := filepath.Base(tailPath)
		maxBytesF, _ := msg.Params["max_bytes"].(float64)
		if !inProcs || filepath.Dir(tailPath) != procsDir || !strings.HasPrefix(name, "out-") || !strings.HasSuffix(name, ".log") || strings.ContainsAny(name, `/\`) {
			log.Printf("file.tail refused %q (outside capture plane)", rawPath) // ops visible, content never logged
			resp.Error = &protocol.ProtoError{Code: "file_error", Message: "path is outside the capture plane (out-<handle>.log in procs only)"}
			break
		}
		b64, terr := companion.CaptureTailFile(tailPath, int64(maxBytesF))
		if terr != nil {
			resp.Error = &protocol.ProtoError{Code: "file_error", Message: terr.Error()}
			break
		}
		log.Printf("file.tail %s bytes-clamped=%d", tailPath, int64(maxBytesF)) // trust row: ops visible, content never logged
		resp.Result = map[string]any{"path": tailPath, "b64": b64}
	case "file.write":
		path, _ := msg.Params["path"].(string)
		content, _ := msg.Params["b64"].(string)
		durable, err := companion.FileWrite(path, content)
		if err != nil {
			resp.Error = &protocol.ProtoError{Code: "file_error", Message: err.Error()}
			break
		}
		log.Printf("file.write %s durable=%t", path, durable)
		resp.Result = map[string]any{"path": path, "durable": durable, "written": true}
	case "file.patch":
		path, _ := msg.Params["path"].(string)
		oldS, _ := msg.Params["old"].(string)
		newS, _ := msg.Params["new"].(string)
		all, _ := msg.Params["all"].(bool)
		n, err := companion.FilePatch(path, oldS, newS, all)
		if err != nil {
			resp.Error = &protocol.ProtoError{Code: "file_error", Message: err.Error()}
			break
		}
		log.Printf("file.patch %s n=%d", path, n)
		resp.Result = map[string]any{"path": path, "replacements": n, "durable": true}
	case "file.search":
		root, _ := msg.Params["root"].(string)
		pattern, _ := msg.Params["pattern"].(string)
		fileGlob, _ := msg.Params["glob"].(string)
		limitF, _ := msg.Params["limit"].(float64)
		mode, _ := msg.Params["mode"].(string)
		log.Printf("file.search root=%s pattern=%q glob=%q mode=%s limit=%v", root, pattern, fileGlob, mode, limitF) // ops visible, content never logged (D-27 shape)
		var out, diag string
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			if mode == "files" {
				// files mode: the walker lists names only (pattern is the glob
				// on this path — content matching makes no sense listing files)
				if pattern != "" && fileGlob == "" {
					fileGlob = pattern
				}
				out, diag, err = companion.FileListFiles(root, fileGlob, int(limitF))
			} else {
				out, diag, err = companion.FileSearch(root, pattern, fileGlob, int(limitF))
			}
		}()
		select {
		case <-done:
		case <-time.After(240 * time.Second): // below the 300s ceiling; huge trees (100k+ entries) legitimately take minutes
			// a wedged FS syscall must not hold the dispatch loop (and the
			// connection's whole message stream) hostage — answer honestly
			// with what we know: nothing landed
			log.Printf("file.search TIMEOUT root=%s (walker wedged 240s)", root)
			resp.Result = map[string]any{"matches": "", "diagnostics": "search timed out after 240s (target tree too large or filesystem unresponsive)", "engine": "builtin"}
			break outer
		}
		if err != nil && out == "" {
			resp.Error = &protocol.ProtoError{Code: "search_error", Message: err.Error()}
			break
		}
		log.Printf("file.search done matches_len=%d diag_len=%d err=%v", len(out), len(diag), err)
		resp.Result = map[string]any{"matches": out, "diagnostics": diag, "engine": "builtin"}
	case "sessions.list":
		rows := []map[string]any{}
		for _, p := range sup.List() {
			rows = append(rows, map[string]any{
				"handle_id": p.HandleID, "state": p.State, "cmd": p.Cmd,
				"pgid": p.PGID, "owner_machine": p.OwnerMach,
			})
		}
		resp.Result = map[string]any{"sessions": rows}
	case "shutdown":
		resp.Result = map[string]any{"ok": true}
		log.Printf("shutdown requested by client")
		// kill our children FIRST (ruling 2026-12-24), then the platform
		// cleanup + exit — the deploy swap path lands here on tier1
		sup.KillAllRunning()
		go requestShutdown()
	default:
		resp.Error = &protocol.ProtoError{
			Code:    "unknown_method",
			Message: fmt.Sprintf("method %q not served (proto %s)", msg.Method, companion.ProtoVersion),
		}
	}
	return resp
}

func mustOS() string   { goos, _ := companion.Platform(); return goos }
func mustArch() string { _, a := companion.Platform(); return a }

func fatal(format string, args ...any) {
	log.Printf("FATAL: "+format, args...)
	os.Exit(1)
}
