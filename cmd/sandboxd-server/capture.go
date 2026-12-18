package main

import (
	"io"
	"os"
)

// captureCap is the per-launch capture-file ceiling (2026-12-18): a hung
// command spraying output could grow out-<handle>.log until the remote
// disk filled. The daemon-side retention sweep bounds disk LIFE; this cap
// bounds per-file SIZE — same problem class as the shell session buffer
// (head+tail 50KB, same day fix), but the capture plane has no head to
// keep: it's a write-only sink, so the honest bound is a hard stop with a
// visible truncation marker in the file itself.
const captureCap = 32 * 1024 * 1024 // 32MB — protocol framing limit's twin

// captureDrain wires one exec_async launch's capture plane (D-41
// default-on): the child writes into an io.Pipe; ONE drain goroutine reads
// it to EOF and lands bytes on the capture file. C-11 drain-for-life:
// write errors (ENOSPC…) drop bytes but NEVER stop the read — a stalled
// reader blocks the child once the OS pipe buffer fills. EOF (the process
// tree released the pipe) closes the file and retires the goroutine.
// Per-launch plumbing, no shared state: concurrent async execs each get
// their own pipe+drain+file.
//
// The returned closer must be called after cmd.Wait() returns (exec.Cmd
// waits for its stdout/stderr copy goroutines, so no writes can race the
// close).
func captureDrain(f *os.File) (stdout, stderr io.Writer, closer func()) {
	pr, pw := io.Pipe()
	go func() {
		defer f.Close() // EOF: capture complete — file lands at last good state
		buf := make([]byte, 32*1024)
		written := 0
		for {
			n, rerr := pr.Read(buf)
			if n > 0 {
				if written >= captureCap {
					continue // over cap: drain forever (C-11), write nothing
				}
				room := captureCap - written
				if n > room {
					// partial write + a marker the reader can see —
					// truncation is a fact about the world, say so
					_, _ = f.Write(buf[:room])
					_, _ = f.Write([]byte("\n[truncated at 32MB capture cap]\n"))
					written = captureCap
					continue
				}
				if _, err := f.Write(buf[:n]); err != nil {
					continue // write error: drop bytes, drain continues (C-11)
				}
				written += n
				if written == captureCap {
					// filled to the byte: truncation happened (or will be
					// invisible — aligned writes would otherwise stop here
					// silently), plant the marker now
					_, _ = f.Write([]byte("\n[truncated at 32MB capture cap]\n"))
				}
			}
			if rerr != nil {
				return
			}
		}
	}()
	return pw, pw, func() { _ = pw.Close() }
}
