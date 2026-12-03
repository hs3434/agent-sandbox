# Plan: companion-axis output capture + async_kill + retention sweep

- **Task**: 472d263d (Lv2)
- **Covers**: R-01, D-38, D-39, D-40, D-41 (T-1..T-5 truths)
- **Constraint notes**: C-1 grammar gate on async_kill entry; C-8 O_APPEND flush; C-11 drain-for-life; C-12 capture files stay off the asset axis; C-13 two-axis sweep audit symmetry; C-14 running-handle sweep exemption; C-15 file.tail containment whitelist

## Wave 1 (server-side: capture + tail RPC + mark-before-kill)

#### T1: server-side capture at fork
- **Covers**: D-41, R-01
- **Files**: cmd/sandboxd-server/main.go, cmd/sandboxd-server/proc_windows.go, cmd/sandboxd-server/proc_unix.go, cmd/sandboxd-server/capture.go
- **Read first**: exec_async fork block (main.go:318-341), forkAsyncChild (proc_windows.go:36, proc_unix.go:25)
- **Approach**: fork 时 pc.Stdout/pc.Stderr 接同一 writer（io.Pipe 或 os.Pipe + 落盘 goroutine）；写 `procs/out-<handleID>.log`（O_APPEND|O_CREATE 逐写 flush）；reader goroutine 持续 drain 到 EOF（写错误丢弃写继续 drain——C-11）；OpenFile 失败 = launch 照常 + 捕获降级（§5）
- **Done**: `go build ./cmd/sandboxd-server` + GOOS=windows 构建；单元测：fork 后 echo 输出落文件

#### T2: file.tail RPC + max_bytes clamp + containment whitelist
- **Covers**: D-39, R-01
- **Files**: cmd/sandboxd-server/main.go, pkg/remote/companion_client.go, pkg/companion/companion.go, pkg/companion/filesvc.go, pkg/companion/filesvc_test.go, pkg/protocol/protocol.go
- **Read first**: file.read handler (main.go:367), FileReadViaProtocol (companion_client.go:477)
- **Approach**: 新 method `file.tail{path,max_bytes}`：路径 Clean+procs 容器内+文件名精确 `out-<handleID>.log` 形状（C-15）；max_bytes 负/0 拒绝、上限 64KB（server 侧钳制）；`Seek(end-max_bytes)` 尾读 b64 回；daemon 侧 `CompanionClient.FileTail` 对齐 FileReadViaProtocol 形状
- **Done**: `go build ./...`；单测：白名单逃逸拒绝（../、绝对路径、\\ 分隔符）、钳制、尾读正确

#### T3: mark-before-kill (server)
- **Covers**: D-40
- **Files**: cmd/sandboxd-server/main.go
- **Read first**: kill handler (main.go:349-366)
- **Approach**: `MarkKilledByUs(h)` 移到 `sup.Kill(h)` 之前——修 500ms reaper tick 竞态（R2-7）
- **Done**: `go build`；单测或 e2e 覆盖（T-3 探针断言 signaled 非 exit_unknown）

## Wave 2 (daemon-side: read path + kill tool + retention)

#### T4: async_read companion capture branch
- **Covers**: D-39, R-01
- **Files**: internal/orchestrator/face.go, internal/mcpserver/server.go, internal/mcpserver/schemas.go
- **Read first**: AsyncRead (face.go:477), toolAsyncRead (tools.go:185)
- **Approach**: companion 分支替换 `output: unsupported` → `FileTail(procs/out-<id>.log, 64KB)` → clipStr；空文件 `output:""+note:zero bytes captured`；RPC 失败 `output_unavailable+原因`；async_read description 更新（去 "capture lands P1"）；async_list 行加 `capture` 静态字段（exec/companion/build=true，shell:false）
- **Done**: `go test ./internal/...`；单测覆盖三分支（正常/空/降级）

#### T5: async_kill tool
- **Covers**: D-40, R-01
- **Files**: internal/mcpserver/tools.go, internal/mcpserver/server.go, internal/mcpserver/schemas.go, internal/mcpserver/face.go, internal/mcpserver/mcpserver_test.go, internal/orchestrator/face.go, cmd/sandboxd/adapters.go
- **Read first**: ValidHandleID (handleid.go:21), asyncExecFace (face.go:29), remoteMachine.Kill (adapters.go:141)
- **Approach**: 注册 `async_kill(handle_id)`；文法校验（C-1）后分派：64hex→af.Kill(pgid)（NotFound→not_found）；cp-*→server kill RPC（unknown_handle→not_found）；shell:*→typed use-shell_remove；bld-*→typed build-not-a-process；已死→already_dead；全分支发 `tool_call` 审计；schemas.go 加行+覆盖测试
- **Done**: `go test ./internal/mcpserver`；want 列表更新（19 工具）

#### T6: retention sweep both axes
- **Covers**: D-38, R-01
- **Files**: internal/config/config.go, internal/orchestrator/orchestrator.go, pkg/companion/supervisor.go, pkg/companion/supervisor_test.go, pkg/protocol/protocol.go, pkg/remote/companion_client.go, cmd/sandboxd-server/main.go, cmd/sandboxd/main.go, CHANGELOG.md
- **Read first**: Limits struct (config.go:50), gcTerminal (supervisor.go:138), Handshake struct (protocol.go:45), reconcileHandles (orchestrator.go:109)
- **Approach**: `limits.capture_retention_hours` int（Validate 拒负）；Handshake 加 `capture_retention_hours` 字段（sandboxd dial 带值，server 落到 supervisor，RetentionWindow const→字段值缺省 24h）；sandboxd boot+30min 周期扫 `.outputs/*.log`（mtime+running 豁免 C-14）+ `capture_sweep` 审计一行；companion gcTerminal 扩扫 `out-*.log`（同豁免）+ 清扫计数经事件推送回 daemon 落审计（C-13）
- **Done**: `go test ./...`；单测：豁免、过期删、负值拒

## Wave 3 (e2e + matrix)

#### T7: e2e probes T1-T4 + matrix rows
- **Covers**: R-01, D-38, D-39, D-40, D-41 (T-1..T-4)
- **Files**: .gos/task/472d263d/evidence/, design/3-verification/feature-test-matrix.md, /tmp/opencode/e2e/capture_kill.py
- **Read first**: /tmp/opencode/e2e/async_honesty.py (probe template), spec Observable Truths
- **Approach**: 单探针 capture_kill.py——T-1 捕获实读（含零字节）；T-2 重复读稳定+运行中轮询；T-3 kill 四分派（docker/cp-/shell:/bld-）+bad_handle+未知 cp-* not_found+signaled 到 piggyback；T-4 retention 秒级窗（伴生握手低值）过期诚实+running 豁免；matrix v3.34 行
- **Done**: 探针 exit 0 ×2 复跑；evidence 落 .gos/task/472d263d/evidence/

#### T8: winbuild 真机复测 (T-5)
- **Covers**: D-38, D-39, D-40, D-41 (T-5)
- **Files**: .gos/task/472d263d/evidence/winbuild-round.txt
- **Read first**: lessons.json windows session-detach 条目
- **Approach**: 交叉编译 sandboxd+server → scp winbuild → WMI 分离启动 → capture/tail/kill/sweep-豁免/握手送达全链路真机探针 → evidence 落盘
- **Done**: winbuild-round.txt 全绿记录

- **Total**: 8 tasks, 3 waves
