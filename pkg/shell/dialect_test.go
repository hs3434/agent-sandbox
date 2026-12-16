package shell

import (
	"encoding/base64"
	"strings"
	"testing"
)

// TestPowerShellFrameASCII passthrough: pure-ASCII commands keep the
// legacy direct form — no base64 wrapper, no behavior change.
func TestPowerShellFrameASCII(t *testing.T) {
	got := PowerShellDialect{}.FrameCommand("echo hi", "abc")
	if !strings.Contains(got, "echo hi; echo __SB_END_abc__:$LASTEXITCODE") {
		t.Fatalf("ascii frame changed: %q", got)
	}
	if strings.Contains(got, "FromBase64String") {
		t.Fatalf("ascii command must not ride base64: %q", got)
	}
}

// TestPowerShellFrameNonASCII rides base64: the frame must carry the
// command as a base64 literal and rehydrate it as an exact UTF-16 string
// before Invoke-Expression; the marker contract survives both halves.
func TestPowerShellFrameNonASCII(t *testing.T) {
	const cmd = `git commit -m "中文提交"`
	got := PowerShellDialect{}.FrameCommand(cmd, "def")
	if !strings.Contains(got, "FromBase64String('") {
		t.Fatalf("non-ascii frame missing base64 wrapper: %q", got)
	}
	if !strings.Contains(got, "__SB_START_def__") || !strings.Contains(got, "__SB_END_def__:$LASTEXITCODE") {
		t.Fatalf("marker contract broken: %q", got)
	}
	// the base64 payload must decode back to the exact original command
	start := strings.Index(got, "FromBase64String('") + len("FromBase64String('")
	end := strings.Index(got[start:], "')") + start
	decoded, err := base64.StdEncoding.DecodeString(got[start:end])
	if err != nil {
		t.Fatalf("frame payload not valid base64: %v", err)
	}
	if string(decoded) != cmd {
		t.Fatalf("payload round-trip broken: %q != %q", string(decoded), cmd)
	}
}
