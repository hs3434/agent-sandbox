# Plan — PowerShell async wrapper (powershell-only)

### Wave 1

#### T1: PS wrapper branch in the windows server
**Covers**: D-45
**Files**: cmd/sandboxd-server/proc_windows.go, cmd/sandboxd-server/main.go, cmd/sandboxd-server/proc_unix.go, .gitignore
**Done when**: shellFor answers System32 powershell.exe only (Git Bash probe deleted); exec_async builds the $LASTEXITCODE wrapper writing sig:(N-128)/N to exit-<handle>; unix twin builds; GOOS=windows vet clean.

#### T2: assets rebuild + daemon swap to win
**Covers**: D-45
**Files**: cmd/sandboxd/assets/manifest.json, cmd/sandboxd/assets/sandboxd-server-linux, cmd/sandboxd/assets/sandboxd-server-windows, internal/deploy/deploy.go, internal/deploy/deploy_test.go
**Done when**: build.sh regenerates dual binaries + manifest; deploy classification compares the remote binary sha (binary drift swaps even at same proto — W-T1 regression test); daemon restarted; boot swap chain pushes the new windows server sha; status shows both machines companion-connected.

#### T3: real-machine proof on win (192.168.90.253)
**Covers**: D-45
**Files**: CHANGELOG.md
**Done when**: PS-native async exec returns correct stdout (Write-Output/$env evidence); exit honesty exited(0)/exited(3); async_kill kills the PS tree; capture tail UTF-8 readable.

#### T4: gates + changelog + push
**Covers**: D-45
**Files**: CHANGELOG.md
**Done when**: gos gate all exit 0; CHANGELOG entry passes lint; gos push lands.
