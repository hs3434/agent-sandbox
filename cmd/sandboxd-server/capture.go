package main

import (
	"io"
	"os"
)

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
		for {
			n, rerr := pr.Read(buf)
			if n > 0 {
				// C-11: write errors drop bytes, drain continues
				_, _ = f.Write(buf[:n])
			}
			if rerr != nil {
				return
			}
		}
	}()
	return pw, pw, func() { _ = pw.Close() }
}
