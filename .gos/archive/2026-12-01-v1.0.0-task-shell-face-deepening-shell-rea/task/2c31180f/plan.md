# Plan: async face unification — async_list / async_read / build handles / session death

> Based on spec: `.gos/task/2c31180f/spec.md`.
> Layers bottom-up: store → container backend (capture + build) → shell session →
> orchestrator → MCP tools. Waves respect that order; TDD per task (RED→GREEN).

## Decision Inventory

- [x] D-33: async_read unified reader → T2, T3, T4, T5
- [x] D-34: shell_list deleted, sessions into status → T6
- [x] D-35: container_build async → T3, T4
- [x] D-36: 100MB soft warning → T3
- [x] D-37: async_list pure list → T2, T6

## Execution Waves

### Wave 1 (foundations: store + capture layer)

#### T1: ListAllHandles + grammar validation helpers
- **Covers**: D-37, D-33, R-02, R-03
- **Files**: pkg/store/store.go, pkg/store/store_test.go
- **Read first**: pkg/store/store.go (ListHandles at :261, handles schema at :83)
- **Approach**: add `ListAllHandles() ([]Handle, error)` (cross-env; existing
  per-env ListHandles untouched); add `ValidHandleID(id string) bool` in a new
  `pkg/store/handleid.go` implementing the three grammars (`^[0-9a-f]{64}$`,
  `^shell:[0-9]+$`, `^bld-[0-9a-z]{8,}$`) — C-1 gate used by async_read later.
- **Done when**: `grep -n "func (s \*Store) ListAllHandles" pkg/store/store.go`
  matches AND `go test ./pkg/store` exits 0 AND store_test covers ListAllHandles
  + all three grammar accepts + reject cases (path traversal, empty, prefix)
- **Depends on**: none

#### T2: exec-async output capture (attach ownership transfer, single reader)
- **Covers**: D-33
- **Files**: pkg/container/backend.go, pkg/container/backend_test.go
- **Read first**: pkg/container/backend.go ExecAsync (:400, reaper goroutine +
  `defer resp.Close()` at :426), OpenSession (:815 for attach patterns)
- **Approach**: extract reaper into `func (b *Backend) reapHandle(h *Handle,
  name string, pid int, starttime string)`; ExecAsync launches a capture
  goroutine that OWNS the attach conn (the `defer resp.Close()` moves into the
  goroutine — C-3 single reader); capture writes O_APPEND line-flushed to
  `<workHome>/.outputs/<handle_id>.log` (C-8); reapHandle gains a done-channel
  so capture exits when the handle dies (Risk 1); idempotent replay (existed)
  path never re-attaches capture — file exists → reuse (C-3/R2-3).
- **Done when**: `grep -n "func (b \*Backend) reapHandle" pkg/container/backend.go`
  matches AND `go test ./pkg/container` exits 0 AND backend_test covers:
  capture file receives output, capture stops after death, replay-no-second-
  capture. `go build ./...` + `GOOS=windows go build ./pkg/container` exit 0.
- **Depends on**: none

### Wave 2 (build async + orchestrator surface)

#### T3: container_build async — bld- handle, pre-pass warning, mutex, audit
- **Covers**: D-35, D-36
- **Files**: pkg/container/backend.go, pkg/container/backend_test.go, internal/orchestrator/face.go
- **Read first**: pkg/container/backend.go Build (:761), tarDir in
  pkg/container/fileops.go, internal/orchestrator/face.go Build (:225)
- **Approach**: zero-alloc `contextSize(dir)` pre-pass (filepath.Walk sum of
  regular files, C-7) → >100MB warning string returned with handle; Build
  becomes `BuildAsync(ctx, id, opts) (*Handle, warning string, err error)`:
  platform id `bld-<rand>` (C-2), per-env build mutex → typed
  `build_in_progress` (C-9), JSON-stream reader goroutine writes structured
  log lines (step/error/aux) to `.outputs/<id>.log` with same capture
  lifecycle as T2, on stream error → `build_failed` audit + handle dead with
  exit_reason, on success → `image_built` audit + tag recorded in row cmd.
  Orchestrator `Build` gains auditEvent emission for both outcomes.
- **Done when**: `grep -n "bld-" pkg/container/backend.go` matches AND
  `grep -n "image_built" internal/orchestrator/face.go` matches AND
  `go test ./pkg/container ./internal/orchestrator` exits 0; test covers:
  warning on >threshold (inject small threshold), mutex second-call refusal,
  build_failed audit on bad Dockerfile, image_built on success.
- **Depends on**: T2

#### T4: Orch.AsyncList + Orch.AsyncRead (pull-truth, snapshot session read, death audit)
- **Covers**: D-37, D-33
- **Files**: internal/orchestrator/face.go, internal/orchestrator/orchestrator_test.go
- **Read first**: internal/orchestrator/face.go (HandleState :337 pull-truth
  shape, ShellExecInSession :608, ShellList :643, auditEvent :517),
  pkg/shell/session.go (Read :177, Busy :211, drain :60)
- **Approach**: `AsyncList()` = ListAllHandles + ShellList merged as
  `shell:<id>` pseudo-rows + docker running-row pull-truth (reuse HandleState's
  probe, short TTL cache — C-4/C-4'); `AsyncRead(id)` routes: shell: prefix →
  session snapshot (new `Session.Snapshot() string` — copy under mu, NO clear,
  C-5) + state busy/ready/terminated; exec/build id → grammar check then
  `.outputs` file tail 64KB (clip helper) + ledger state; companion rows →
  typed `output: unsupported`. Boot reaper resurrection in `Reconcile` (C-4):
  docker running rows get reapHandle re-armed; build rows marked stale. New
  `Session.OnDeath(func(id string))` hook — drain exit (non-Close path) fires
  orchestrator callback → `auditEvent("", "process_event", "shell session
  died", id)` → piggyback.
- **Done when**: `grep -n "func (o \*Orchestrator) AsyncList" internal/orchestrator/face.go`
  matches AND `grep -n "func (o \*Orchestrator) AsyncRead" internal/orchestrator/face.go`
  matches AND `grep -n "shell session died" internal/orchestrator/face.go`
  matches AND `go test ./internal/orchestrator ./pkg/shell` exits 0; tests
  cover: snapshot-read idempotent, death hook fires once, grammar reject →
  typed bad_handle, stale marking on boot scan.
- **Depends on**: T1, T2, T3

### Wave 3 (MCP tool face + removals)

#### T5: async_list / async_read tools; delete process_wait
- **Covers**: D-37, D-33, R-02, R-03
- **Files**: internal/mcpserver/tools.go, internal/mcpserver/face.go, internal/mcpserver/mcpserver_test.go
- **Read first**: internal/mcpserver/tools.go registry (:18) + toolProcessWait
  (:189), face.go handler map
- **Approach**: register `async_list` (no args → Orch.AsyncList) and
  `async_read` (handle_id arg → Orch.AsyncRead; descriptions carry
  `residual_read: non-destructive`); delete toolProcessWait + registration.
- **Done when**: `grep -n '"async_list"' internal/mcpserver/tools.go` matches
  AND `grep -n '"async_read"' internal/mcpserver/tools.go` matches AND
  `grep -c "process_wait" internal/mcpserver/tools.go` returns 0 AND
  `go test ./internal/mcpserver` exits 0
- **Depends on**: T4

#### T6: status shells key; delete shell_list; fix error copy
- **Covers**: D-34, R-01
- **Files**: internal/orchestrator/face.go, internal/mcpserver/tools.go, internal/orchestrator/orchestrator_test.go
- **Read first**: internal/orchestrator/face.go Status (:557+) + ShellList (:643),
  tools.go toolShellList (:176), ShellExecInSession error copy (:613)
- **Approach**: Status payload gains `shells` keyed map (id → {state, purpose,
  env, dialect} — AD-031 style; no created); delete toolShellList +
  ShellList()'s tool wiring (method stays, used by AsyncList merge); error
  copy "shell_list for the inventory" → "status shows the shells key".
- **Done when**: `grep -c "shell_list" internal/mcpserver/tools.go` returns 0
  AND `grep -n '"shells"' internal/orchestrator/face.go` matches AND
  `go test ./internal/mcpserver ./internal/orchestrator` exits 0
- **Depends on**: T4, T5

### Wave 4 (e2e probes + matrix)

#### T7: e2e probes T1-T5 + feature-test-matrix rows
- **Covers**: R-01, R-02, R-03, R-04, R-05, R-06 (observable truths T1-T5)
- **Files**: .gos/task/2c31180f/evidence/t1_probe.out, .gos/task/2c31180f/evidence/t2_probe.out, .gos/task/2c31180f/evidence/t3t5_probe.out, .gos/task/2c31180f/evidence/t4_probe.out, design/3-verification/feature-test-matrix.md
- **Read first**: /tmp/opencode/e2e/t11_reattach.py (daemon boot pattern),
  spec Observable Truths
- **Approach**: async_list.py = T1 (exec async → list → read → kill);
  async_read.py = T2 (session timeout → snapshot read ×2 → in-container kill →
  piggyback died → residual readable); async_honesty.py = T3 (build handle,
  step log, size warning, build_in_progress) + T4/T5 (SIGKILL restart stale +
  partial output; container remove exit_unknown). Matrix rows for new tools +
  honesty clauses + windows session-detach note.
- **Done when**: all three probes exit 0 against a live daemon AND matrix
  contains "async_list" AND "async_read" rows
- **Depends on**: T5, T6

## Verification Plan (maps to observable truths)

- T1 truth ← async_list.py
- T2 truth ← async_read.py
- T3 truth ← async_honesty.py (build section)
- T4 truth ← async_honesty.py (restart section)
- T5 truth ← async_honesty.py (container-remove section)
