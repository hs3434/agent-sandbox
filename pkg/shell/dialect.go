// Package shell holds the shell-facing primitives the tool face drives:
// command dialects (POSIX vs PowerShell) and persistent sessions with
// marker framing.
//
// The designs here are ported from the Python predecessor (sandbox-mcp).
// Search once ran ripgrep on the target — D-46 replaced that with the
// companion-internal walker (pkg/companion), leaving this package the
// SearchParams/SearchResult vocabulary and the session frame.
package shell

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// SearchParams are the file_search inputs (ported from the Python design).
type SearchParams struct {
	Pattern     string
	Path        string
	SearchType  string // "content" (default) | "files"
	FileGlob    string
	Limit       int
	Offset      int
	OutputMode  string // "content" | "files_only" | "count"
	Context     int
	TimeoutSecs int // per-command timeout; 0 = engine default (60s), ceiling 300s (D-27)
}

// SearchResult is the file_search payload.
type SearchResult struct {
	Matches     []string `json:"matches"`
	Diagnostics string   `json:"diagnostics,omitempty"`
	Truncated   bool     `json:"truncated"`
	Type        string   `json:"type"`   // content | files
	Engine      string   `json:"engine"` // builtin (the companion-internal walker, D-46)
}

// Dialect is the OS-specific shell surface. Two implementations: POSIX
// (linux) and PowerShell (windows).
type Dialect interface {
	// Name identifies the dialect ("posix" / "powershell").
	Name() string
	// ShellArgs are the argv that starts a persistent session shell.
	ShellArgs() []string
	// FrameCommand wraps a command so its completion (and exit code) is
	// announced by a unique marker on stdout.
	FrameCommand(cmd, marker string) string
}

// PosixDialect is bash/sh on linux (and macOS).
type PosixDialect struct{}

func (PosixDialect) Name() string { return "posix" }

func (PosixDialect) ShellArgs() []string { return []string{"sh"} }

// FrameCommand prints the marker and the exit status after the command:
//
//	<cmd>; printf '__SB_END_<marker>__:%s\n' "$?"
//
// The drain loop watches for the marker; the number after ':' is the exit code.
func (PosixDialect) FrameCommand(cmd, marker string) string {
	return fmt.Sprintf("%s; printf '__SB_END_%s__:%%s\\n' \"$?\"", cmd, marker)
}

// PowerShellDialect is windows (PowerShell in stdin-script mode — no PTY,
// AD-028).
type PowerShellDialect struct{}

func (PowerShellDialect) Name() string { return "powershell" }

func (PowerShellDialect) ShellArgs() []string {
	return []string{"powershell", "-NoProfile", "-NonInteractive", "-Command", "-"}
}

// FrameCommand announces completion with the marker and $LASTEXITCODE.
//
// Windows encoding hardening (sandbox-mcp lesson, 2026-12): the stdin
// script channel decodes bytes with the console's active codepage (GBK 936
// on Chinese Windows), so a UTF-8 command text with non-ASCII characters
// is mojibake before it ever runs. The command therefore travels as
// base64 — encoding-neutral over every byte channel — and is rehydrated
// inside PowerShell as an exact UTF-16 string before Invoke-Expression.
// ASCII commands keep the legacy direct form (no behavior change).
func (PowerShellDialect) FrameCommand(cmd, marker string) string {
	if isASCII(cmd) {
		return fmt.Sprintf("%s; echo __SB_END_%s__:$LASTEXITCODE", cmd, marker)
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(cmd))
	return fmt.Sprintf(
		`$__sb_cmd = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s')); echo __SB_START_%s__; Invoke-Expression $__sb_cmd; echo __SB_END_%s__:$LASTEXITCODE`,
		b64, marker, marker)
}

// isASCII reports whether s is pure ASCII (bytes < 0x80).
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// DialectFor picks the dialect from an OS type ("linux"/"windows").
func DialectFor(osType string) Dialect {
	if strings.EqualFold(osType, "windows") {
		return PowerShellDialect{}
	}
	return PosixDialect{}
}

// Quote is the exported quoting contract (D-30): any command we PRINT in
// advice/install instructions must survive a human paste. POSIX dialect.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellQuote single-quotes for POSIX shells.
func shellQuote(s string) string {
	return Quote(s)
}

// psQuote single-quotes for PowerShell (doubles internal quotes).
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
