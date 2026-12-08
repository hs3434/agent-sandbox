# Plan — Unattended Companion Deployment + Transport Injection

> Spec: .gos/task/e2994cbd/spec.md (D-42/D-43/D-44, C-16..C-20, T-1..T-6)
> R-01: daemon self-deploys sandboxd-server over existing ssh channel.

## Wave 1 — deploy pipeline (server-side pieces + embed)

### Task 1: embed assets + deployer core (D-42)
- **Covers**: D-42, R-01
- **Files**: cmd/sandboxd/assets.go, cmd/sandboxd/assets/ (build output), internal/deploy/deploy.go, internal/deploy/deploy_test.go, Makefile
- **Read first**: pkg/companion/bootstrap.go (ClassifyFrom/ComputeSHA256 reuse), pkg/remote/backend.go (SFTP WriteFile, exec), pkg/companion/companion.go (ProtoVersion)
- **Done when**: `go:embed` carries linux+windows server binaries with build-time sha256 struct; `deployer.Deploy(ctx, machine)` exists with singleflight + states idle→checking→uploading→verifying→starting→active|failed(reason); unit tests: staging-rename path (C-18), hash verify gate (C-17), attempt cap (§3.2.8); `go test ./internal/deploy/` green.

### Task 2: version probe + swap chain (D-43)
- **Covers**: D-43, D-42
- **Files**: cmd/sandboxd/adapters.go, pkg/remote/companion_client.go, internal/deploy/cleanup.go, internal/deploy/cleanup_test.go
- **Read first**: adapters.go CompanionState (5s cache), companion_client.go ping path, cmd/sandboxd-server/main.go shutdown case
- **Done when**: CompanionState distinguishes stale (ping ok + proto_version != local) from active; cleanup chain implements shutdown RPC → conn.json pid kill → user-scoped pkill/taskkill with 3s port-release wait; unit tests cover the three tiers + windows cmdline shape; `go build ./...` + `GOOS=windows go build ./...` green.

## Wave 2 — trigger wiring + e2e truths

### Task 3: boot scan + lazy fallback + opt-out (D-42, C-19)
- **Covers**: D-42, C-19
- **Files**: cmd/sandboxd/main.go, internal/orchestrator/orchestrator.go, internal/orchestrator/face.go, internal/config/config.go, internal/deploy/deploy.go
- **Read first**: main.go machine-connect loop (StartCompanion site), orchestrator.go startCaptureSweep (background goroutine pattern), config.go limits section
- **Done when**: boot scan deploys per machine in background (no boot delay); async exec on absent/stale machine triggers deploy + one retry (deferred while running handles exist, C-19); `companion_auto_deploy: false` per machine skips deployer; status shows deploy state (deploy: active|failed(reason)|off); audit rows land per action (C-20: trigger/machine/sha256/actor=outcome); all unit tests green.

### Task 4: transport injection probe (D-44, T-4)
- **Covers**: D-44
- **Files**: /tmp/opencode/e2e/t12_bridgekill.py (probe only, no production code)
- **Read first**: pkg/remote/companion_client.go dialConn (ssh -W cmdline shape), e2e/capture_kill.py (MCP harness pattern)
- **Done when**: probe kills the local ssh -W bridge mid-async-exec via cmdline match; asserts error carries handle_id, status disconnected ≤15s, reconnect <5s, handle waitable with honest terminal; exit 0.

## Wave 3 — real-machine prove + close

### Task 5: winbuild real-machine unattended round (D-42/D-43, T-1/T-2/T-3)
- **Covers**: D-42, D-43, T-1, T-2, T-3
- **Files**: /tmp/opencode/e2e/win_unattended.py, .gos/task/e2994cbd/evidence/winbuild-unattended.txt
- **Read first**: /tmp/opencode/e2e/win_start2.sh (schtasks lesson), winbuild ssh opts (192.168.90.253, key ~/.ssh/windows_rsa), spec §3.2
- **Done when**: probe deletes remote server binary + discovery, boots local daemon (new build with deployer), asserts companion mode ≤60s (T-1); stages an old-proto server (bump-down build or edited conn.json version) and asserts swap to current proto_version (T-2); corrupts conn.json + leaves server running, asserts recovery to refreshed 0600 (T-3); evidence file with PASS_COUNT summary line; exit 0.

### Task 6: linux e2e truths + matrix/changelog close (R-01)
- **Covers**: T-1..T-6 (linux side), R-01
- **Files**: /tmp/opencode/e2e/unattended.py, design/3-verification/feature-test-matrix.md, CHANGELOG.md
- **Read first**: e2e/capture_kill.py summary-line pattern (PASS_COUNT= for gate replay), feature-test-matrix.md v3.34 tail
- **Done when**: linux probe covers absent-deploy (T-1), swap (T-2), corrupt-orphan (T-3), lazy+cap (T-5), opt-out (T-6) exit 0 with PASS_COUNT line; matrix v3.35 rows appended; CHANGELOG bullet (trace refs D-42, D-43, D-44, R-01); full `go test ./...` green + gofmt/vet clean + GOOS=windows build.

## Verification hooks (for VERIFY stage)

- gos truth verify --replay per truth: T-1..T-3/T-5/T-6 → unattended.py or win_unattended.py; T-4 → t12_bridgekill.py
- gos gate all exit 0 before SHIP
