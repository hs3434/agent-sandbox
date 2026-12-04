// Command gen emits the embedded-asset manifest (sha256 + size per server
// binary) as JSON on stdout. Build-time only — the daemon imports the
// manifest values via go:embed of the manifest file itself, so the hash it
// verifies remotely is computed once here, never re-derived at deploy time.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type entry struct {
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
}

func main() {
	dir := filepath.Join("cmd", "sandboxd", "assets")
	out := map[string]entry{}
	for _, name := range []string{"sandboxd-server-linux", "sandboxd-server-windows"} {
		p := filepath.Join(dir, name)
		b, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gen:", err)
			os.Exit(1)
		}
		sum := sha256.Sum256(b)
		out[name] = entry{SHA256: hex.EncodeToString(sum[:]), Size: len(b)}
	}
	enc, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		os.Exit(1)
	}
	fmt.Println(string(enc))
}
