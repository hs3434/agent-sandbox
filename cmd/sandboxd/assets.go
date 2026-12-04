package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"runtime"
)

// Embedded companion server binaries + build-time hash manifest (task
// e2994cbd D-42): the daemon IS the distribution channel — one binary
// carries both server platforms, so "binary not found" is a compile-time
// error, never a deploy-time one. Hashes come from manifest.json (written
// by assets/build.sh → gen), computed once at asset build: deploy-time
// verification (C-17) compares remote-side hash against this manifest.

//go:embed assets/sandboxd-server-linux
var serverLinux []byte

//go:embed assets/sandboxd-server-windows
var serverWindows []byte

//go:embed assets/manifest.json
var manifestRaw []byte

type assetEntry struct {
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
}

type assetManifest map[string]assetEntry

var manifest assetManifest

func init() {
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		panic("sandboxd assets: manifest.json corrupt: " + err.Error())
	}
}

// ServerBinary returns the embedded server bytes for the target OS
// ("linux" | "windows") and their build-time sha256.
func ServerBinary(goos string) (data []byte, sha256hex string, err error) {
	name := "sandboxd-server-" + goos
	e, ok := manifest[name]
	if !ok {
		return nil, "", fmt.Errorf("no embedded server for GOOS %q (manifest has %v)", goos, manifestKeys())
	}
	if goos == "linux" {
		return serverLinux, e.SHA256, nil
	}
	return serverWindows, e.SHA256, nil
}

// ServerBinaryForCurrentOS picks by the daemon's own GOOS (the common case:
// deploy to a machine of the same platform as the daemon build — cross
// deploys pass the os explicitly).
func ServerBinaryForCurrentOS() ([]byte, string, error) {
	return ServerBinary(runtime.GOOS)
}

func manifestKeys() []string {
	keys := make([]string, 0, len(manifest))
	for k := range manifest {
		keys = append(keys, k)
	}
	return keys
}
