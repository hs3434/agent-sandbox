//go:build windows

package main

import (
	"io"
	"os"
	"os/exec"
	"syscall"

	"github.com/hs3434/agent-sandbox/pkg/companion"
	"golang.org/x/sys/windows"
)

func init() {
	shutdownSignals = []os.Signal{os.Interrupt}
	requestShutdownHook = func() {
		// windows: no self-signal — run the same cleanup inline (conn.json
		// removal lives in main's shutdown func, exposed via the hook set
		// at boot).
		if onShutdownRequest != nil {
			onShutdownRequest()
		}
		os.Exit(0)
	}
}

// onShutdownRequest is main's cleanup func, registered at boot (windows
// only — unix signals itself instead).
var onShutdownRequest func()

// requestShutdown runs the cleanup+exit path (main calls this on the
// shutdown method — windows has no self-signal, unix kills itself).
func requestShutdown() { requestShutdownHook() }

// shellFor returns the async wrapper shell: powershell.exe from System32 —
// the bare-machine default (D-45, user ruling 2026-12-08: the Git Bash path
// is silenced; "not installed by default" was the whole defect). PS ships
// with every windows since 7, so every bare host runs async. Empty = not
// found (Server Core without PS is not a real configuration) → exec_async
// answers unsupported_typed instead of forking blind.
func shellFor() (string, shellKind) {
	const ps = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	if companion.FileExists(ps) {
		return ps, shellPowerShell
	}
	return "", shellNone
}

// forkAsyncChild starts the wrapper shell detached (D-32): windows has no
// setsid/process groups — the child is plain, and postForkChild wraps it in
// a Job Object (kill tree + orphan guard live there). POSIX shells take
// `-c <script>`; powershell takes `-NoProfile -NonInteractive
// -ExecutionPolicy Bypass -Command <script>` (profile loading would run
// user dot-sourcing inside the daemon's children; -NonInteractive keeps a
// hung cmd from waiting on a prompt no one can answer). CREATE_NO_WINDOW:
// the daemon itself is a windowsgui binary (no console), but a fresh
// console-hosted child would still flash one — console-joined children
// keep the desktop clean.
func forkAsyncChild(shell string, kind shellKind, wrapped string, stdout, stderr io.Writer) (*exec.Cmd, error) {
	var pc *exec.Cmd
	if kind == shellPowerShell {
		pc = exec.Command(shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", wrapped)
	} else {
		pc = exec.Command(shell, "-c", wrapped)
	}
	pc.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if stdout != nil {
		// capture plane (D-41): same contract as the unix twin — per-launch
		// pipe into the disk drain, C-11 read-to-EOF semantics.
		pc.Stdout = stdout
		pc.Stderr = stderr
	}
	if err := pc.Start(); err != nil {
		return nil, err
	}
	go func() { _ = pc.Wait() }()
	return pc, nil
}

// postForkChild wraps the child in a fresh Job Object (D-32): kill =
// TerminateJobObject (whole tree), liveness = ActiveProcesses > 0, and
// KILL_ON_JOB_CLOSE means a crashed daemon never leaves orphans.
func postForkChild(pid int) error { return companion.WrapChildInJob(pid) }

// killProcFamily is the supervisor's kill vocabulary (D-32 windows: job
// terminate) — the exec_async half-wrap rollback path uses it too.
func killProcFamily(pid int) error { return companion.KillGroup(pid) }

// registerShutdownHook stores main's cleanup for the windows self-exit
// path (no signals — the hook IS the shutdown).
func registerShutdownHook(fn func()) { onShutdownRequest = fn }
