# Feature-Test Matrix — agent-sandbox P0

> 规则: 每场景/NFR 一行；coverage 格填测试名或 `MANUAL: 理由`；级别 U=契约测试 P=管道集成。
> 注: 表中 `e2e/*.py` 为历史会话脚本（未入库，已不可运行）；当前版本化 e2e 闸门 = `tests/e2e/{full_feature,fault_replay,fuzz_explore}.py`（README 有说明）。
> NFR 行数必须 = 需求 NFR 数（闭环）。随实现逐格填充——空格 = 未验证，不是不存在。

## 场景矩阵

| # | 场景（需求档） | 级别 | 测试 | 状态 |
|---|---|---|---|---|
| 1 | container_create 造身体 ≤10s | U+P | container_test.TestCreateAndRemove（管道实测 1.7s） | ✅ |
| 2 | 同名自愈 workdir 保留 | U | orchestrator_test.TestSelfHealSameNameRecreate（审计含 resource_recreated） | ✅ |
| 3 | shell_exec 阻塞返回/超时杀组 | P | TestBlockingExec + TestBlockingExecTimeoutKillsProcessGroup | ✅ |
| 4 | async 立即返回 + 内核收尸 | P | TestAsyncExecHandleLedger（setsid 容器内 pid + 500ms 探活收尸） | ✅ |
| 5 | file 原子写/编码归一化 | P | TestFileOperations（CRLF→LF 归一化验证；敏感路径警告随 m4 description 承载） | ✅ |
| 6 | 记忆跨唤醒存续 | U | mcpserver_test.TestStateDocRoundtrip（state_get/state_put 单文档往返） | ✅ |
| 7 | 重启对账：校准/标 error/他物不认领 | U | orchestrator_test.TestReconcileConfirmsOursAndMarksDead（daemon-only = unmanaged，幂等二次 no-op） | ✅ |
| 8 | container_build 路径约束/镜像可作基线 | P | TestContainerBuildAndRecreate（../escape 拒绝验证） | ✅ |
| 9 | 注册表 name 键控/重复拒绝 | U | store 测试（已绿） | ✅ |
| 10 | 状态机迁移表/幂等/仲裁锁 | U | lifecycle 测试（已绿） | ✅ |
| 11 | 审计 append/query/指纹化 | U | sqlite 测试（已绿） | ✅ |

## NFR 矩阵（spec §15 十条闭环）

| NFR | 目标 | 级别 | 测试/证据 | 状态 |
|---|---|---|---|---|
| NFR-1 自愈延迟 | <5s | U | TestSelfHealSameNameRecreate（fake 路径逻辑验证；真实镜像缓存计时随 m4 基准） | ✅ 逻辑 |
| NFR-2 自愈 >99% | >99% | U | TestCreateFailureMarksError（重试一次→无僵尸记录） | ✅ 逻辑 |
| NFR-3 放行率 100% | =100% | U | 无命令拦截面（默认放行；规则面 P1 预留；pkg/policy 已按 AD-004 删除） | ✅ 结构 |
| NFR-4 update 接口 =0 | =0 | U | mcpserver_test.TestToolFaceComplete（21 工具枚举断言，无 update 面） | ✅ |
| NFR-5 明文密钥 =0 | =0 | U | sqlite 测试（已绿） | ✅ |
| NFR-6 credential_read =0 | =0 | U | mcpserver_test.TestFaceAuditNFR4And6（面枚举无 credential_read） | ✅ |
| NFR-7 回溯率 100% | =100% | U | query 覆盖测试（已绿） | ✅ |
| NFR-8 无饥饿 | P2 | — | MANUAL: 随配额执行器 | P2 |
| NFR-9 冷启动 p95<10s | <10s | P | TestCreateAndRemove 实测 1.7s（含拉镜像则另计） | ✅ |
| NFR-10 exec p95<500ms | <500ms | P | e2e 冒烟实测 exec 69~102ms（docker exec 直连路径；tests/e2e/full_feature.py 内含 exec 检查） | ✅ 实测 |

## 追加场景（m3b ssh 瘦模式 + m4 工具面）

| # | 场景 | 级别 | 测试 | 状态 |
|---|---|---|---|---|
| 12 | ssh 连接 + 阻塞 exec | P | remote_test.TestConnectAndExec（loopback sshd @39222 实管道） | ✅ |
| 13 | ssh exec 超时强杀 | P | remote_test.TestExecTimeout（Cancel+WaitDelay 关管道，不挂死） | ✅ |
| 14 | ssh SFTP 读写 + 编码归一 | P | remote_test.TestSFTPReadWrite（原子 temp+PosixRename） | ✅ |
| 15 | ssh 连接自愈（僵尸往返探测） | P | remote_test.TestConnectionSelfHealing（nonce 往返挂死→强拆重建） | ✅ |
| 16 | ssh 会话上限 | U | remote_test.TestSessionCap（per-machine 上限 4） | ✅ |
| 17 | ssh 诚实能力面 | U | remote_test.TestHonestCapabilities（瘦模式面不越权宣称） | ✅ |
| 18 | MCP 面完整性 | U | mcpserver_test.TestToolFaceComplete（21 工具 = 7 族齐全） | ✅ |
| 19 | 面审计（NFR-4/6） | U | mcpserver_test.TestFaceAuditNFR4And6 | ✅ |
| 20 | 捎带事件游标（每事件一次） | U | mcpserver_test.TestPiggybackDeliversEachEventOnce | ✅ |
| 21 | 记忆单文档往返 | U | mcpserver_test.TestStateDocRoundtrip | ✅ |
| 22 | 事件游标查询 | U | mcpserver_test.TestEventsCursor | ✅ |
| 23 | 名字→ID 解析（名字是资产地址） | U | orchestrator_test.TestRemoveByName | ✅ |
| 25 | 创建写前意图（先落库再建容器） | U | orchestrator_test.TestCreateWritesIntentBeforeBody（镜像进库，status 可答） | ✅ |
| 26 | 失败创建留 error 行 | U | orchestrator_test.TestCreateFailureLeavesErrorRow（自愈两步法的既决条件） | ✅ |
| 27 | status 结构分层 + 网络地址 | U | orchestrator_test.TestStatusShapeAndContent（集合=按名 map，default=指针，env 行带 network{ip,dns}） | ✅ |
| 28 | ssh machine 真实状态 + 端点地址 | P | e2e：loop=connected / deadbox=disconnected，address=host:port（状态不写死） | ✅ |
| 29 | 浅查/深查分工 | U | orchestrator_test.TestStatusShapeAndContent（status 无 backend/created/id）+ TestInspectIsTheDeepView（inspect 出处齐全） | ✅ |
| 24 | 端到端 stdio 链路 | P | tests/e2e/full_feature.py（21 工具全表面；旧会话脚本 e2e/smoke.py 为历史参考） | ✅ |

## 追加场景（v3.30 持久会话 + 搜索引擎化）

| # | 场景 | 级别 | 测试 | 状态 |
|---|---|---|---|---|
| 30 | marker 分帧（Send 完成 + 退出码回传） | U | shell_test.TestSendBlockingCompletesOnMarker（fake shell，exit 7 透传） | ✅ |
| 31 | 超时是事实不是悬挂（124 + 会话存活） | U | shell_test.TestSendTimeoutKeepsSessionAlive（超时后 pending 清空、可复用） | ✅ |
| 32 | 方言命令形状（posix/powershell） | U | shell_test.TestDialectCommandShapes | ✅ |
| 33 | rg→grep 兜底 + 诊断分离 | U | shell_test.TestSearchFallsBackToGrepWhenRGMissing / TestSearchContentSeparatesDiagnostics 等 7 测 | ✅ |
| 34 | 会话状态跨调用持久（cd/export） | P | e2e/sess_full.py 步 2（docker：`cd /tmp && export` 后 pwd/echo 命中） | ✅ |
| 35 | ssh 目标会话 | P | e2e/sess_full.py 步 5（loop@39222：远端输出 + cd 持久，pkg 层 sshsess.go） | ✅ |
| 36 | 会话生命周期（new/list/remove） | P | e2e/sess_full.py 步 1/4/6/7 | ✅ |
| 37 | async 句柄账本闭环（write-ahead + 死亡 hook） | P | e2e/async_ledger.py（账本行 running→dead "exited (code 0)"） | ✅ |

## P1 companion（v3.31 sandboxd-server）

| # | 场景 | 级别 | 测试 | 状态 |
|---|---|---|---|---|
| 38 | protocol conformance（32MB 帧错 + 10MB 往返 + 100 并发复用一连接 + 握手 fail-closed） | U | protocol_test（6 测：TestHandshakeFailClosed/OversizeLine/TenMBPayload/ConcurrentMultiplexing 等） | ✅ |
| 39 | docker async 三态终态（exited(7)/容器移除→exit_unknown，永不伪装 0） | P | e2e/t7_tristate.py + container golden starttime（TestStatParserGolden 4 例含 adversarial comm） | ✅ |
| 40 | companion 生命周期（discovery 0600/0700 原子写 + token 握手 + 错 token 拒 + owner socket 隔离 + 撕裂文件不崩） | P | e2e/t5_probe.py（7 检查）+ companion_test（6 测） | ✅ |
| 41 | mode 翻转（thin→companion→kill→thin ≤20s，机器不断开） | P | e2e/t6_modeflip.py + gate S1 | ✅ |
| 42 | companion supervisor（256 cap typed 拒 + 幂等同 handle + boot 重扫 adopt/exit_unknown + kill 组 → signaled） | U | supervisor_test（6 测含真 fork/settle） | ✅ |
| 43 | 文件协议化（companion-first 路由 + binary 拒绝 + 10MB cap 拒 + typed 错误不下沉 thin） | P | e2e/t9_probe.py（5 检查） | ✅ |
| 44 | L5 reattach（async handle 存活 kill-9+重启+sandboxd 重启，账本诚实 exit_unknown） | P | e2e/t11_reattach.py（6 步） | ✅ |
| 45 | red-team gate（S1 kill 翻转 / S2 root guard / S3 pin 关闭 / S4 协议幂等 / S5 措辞无安装提示） | P | e2e/t10_gate.sh（5 场景 exit code 门禁） | ✅ |
| 46 | companion exit wrapper（自然死亡=exited(7) 真值；无 wrapper 文件才 exit_unknown） | U+P | supervisor_test.TestExitFileWrapper + daemon 裸协议探针 | ✅ |
| 47 | TTL 门（零连接+空进程表→自退并清 discovery；运行中 handle 否决） | U+P | supervisor_test.TestTTL*（2 测）+ --ttl 3 e2e（veto/retire 双相） | ✅ |
| 48 | file.patch/file.search 协议化 + S6 断连注入（杀 daemon→0.5s 恢复<5s 单元预算，handle 跨重启可寻址） | U+P | filesvc_test（2 测）+ daemon 探针 + e2e/s6_disconnect.py | ✅ |

## 未覆盖

- NFR-8 无饥饿：随配额执行器（P2）
- P1 遗留：iptables 注入场景（T4 truth：需 root netns，环境无权限——S6 用最强故障 kill -9 等价覆盖断连-恢复链路）

## v3.32 补录（AD-037，task 052d6ccc）

| # | 场景 | 级别 | 验证 | 状态 |
|---|---|---|---|---|
| 49 | windows companion 全链路：conn.json（回环自动端口）→ ssh -W 握手 → exec_async echo exited(0) → kill running sleep → killed=true + signaled → 幂等重放 existed=true | U+P | winbuild 192.168.90.253 实测（.gos/archive/2026-11-27-v1.0.0-task-companion-windows-finish-prove/task/052d6ccc/evidence/winbuild-fullround.txt）+ 传输重写后 linux e2e 七探针回归全绿 | ✅ |

原"P1 遗留：windows companion（矩阵钉 thin）"已兑现消除——windows/amd64 进支持矩阵（Job Object + Git Bash sh，D-31/D-32）。

## v3.33 补录（task 2c31180f，async face unification）

| # | 场景 | 级别 | 验证 | 状态 |
|---|---|---|---|---|
| 50 | async_list 统一观察面：exec/build/shell 三文法句柄一表；`bad_handle` 文法拒绝（C-1）；kill 后翻 dead + exit_reason | P | e2e/async_list.py（5 检查） | ✅ |
| 51 | async_read 快照读（C-5 non-destructive）：session timeout exit=124 后 ×2 读稳定；容器内杀会话 → piggyback "shell session died"；remove 前残余可读 | P | e2e/async_read.py（5 检查） | ✅ |
| 52 | build async 全链路（D-35）：`bld-<rand>` 句柄 → async_list 可见 → Step 日志落 capture + image_built 审计；同 env 并发 → `build_in_progress`（C-9）；>100MB 上下文软警告不阻断（D-36） | P | e2e/async_honesty.py（6 检查） | ✅ |
| 53 | C-4 重启语义：SIGKILL sandboxd → boot reaper 复活 exec 行（诚实终态 + 部分输出幸存 + 不二次捕获）；build 行 stale:true（无探活原语，docker build 是 client-driven——daemon 死即 build 断，tag 永不落地，缺席不是死亡事实） | P | e2e/async_boot.py（7 检查） | ✅ |
| 54 | T5 容器删除联动（C-6）：remove 后 running exec 翻 dead、无幻影 running、capture 日志保留 | P | e2e/async_honesty.py 第 6 检查 | ✅ |

windows 注记：daemon 必须 session-detach 启动（lessons.json 既有条目）；async 三工具纯 docker/ledger 面，无 windows 专属路径，GOOS=windows 构建绿即覆盖。

## v3.34 补录（task 472d263d，companion capture + async_kill + retention）

| # | Truth | 类型 | Evidence | 状态 |
|---|---|---|---|---|
| 55 | T-1 捕获面：async 输出型任务零重定向 → async_read 返回真实输出（64KB tail 裁剪）；零字节捕获 `output:""`+`note:zero bytes captured`（区分"没输出"vs"没捕获"） | P | e2e/capture_kill.py（docker 轴）+ winbuild-round.txt（伴生轴） | ✅ |
| 56 | T-2 读稳定性：同句柄重复 async_read 内容一致；运行中读 → 部分输出可见（进度轮询形状） | P | e2e/capture_kill.py 第 5-7 检查 + winbuild T5-2 | ✅ |
| 57 | T-3 async_kill 严格分派（D-40）：docker 实杀翻 dead；shell:* → use shell_remove；bld-* → build is not a process；bad_handle 文法拒绝；未知 64hex/cp-* → typed not_found（GC 行不裸抛）；重复 kill → already_dead 幂等；全分支 tool_call 审计 | P | e2e/capture_kill.py 第 8-15 检查 | ✅ |
| 58 | T-3 signaled 无竞态（R2-7 mark-before-kill）：windows 真机伴生 kill → 死亡事件 `signaled`（Job Object 终止不留 wrapper 痕迹，mark 必须先于信号且覆盖 pgid 寻址路径） | P | winbuild-round.txt T5-3（exit=signaled） | ✅ |
| 59 | T-4 retention 清扫（D-38/C-14）：mtime 过窗捕获文件 boot sweep 删除；running 句柄文件豁免（零输出长任务保留未来输出）；过期后 async_read 诚实降级 output_unavailable；负值配置 Validate 拒启 | P | e2e/capture_kill.py 第 16-19 检查 + pkg/companion 单测（sweep 豁免/负窗回落） | ✅ |
| 60 | T-5 winbuild 真机全链路：伴生轴捕获 + file.tail（containment 白名单）+ async_kill(cp-*) + async_list capture 字段 + 零字节 note，GOOS=windows 双二进制交叉编译 | P | .gos/task/472d263d/evidence/winbuild-round.txt（9 检查全绿） | ✅ |
| 61 | file.tail 服务端钳制（R1-14/C-15）：max_bytes 负/0/超 64KB 拒绝；尾部读 ≤max_bytes；路径 Clean+procs 容器内+精确文件名形状；../ 逃逸拒绝 | P | pkg/companion/filesvc_test.go TestCaptureTailFileClampAndErrors | ✅ |
| 62 | 四探针回归（async_list/read/honesty/boot）exit 0 ×2 复跑稳定 | P | /tmp/opencode/e2e/regress_*.log | ✅ |

windows 注记更新：伴生 server 须 schtasks 会话分离启动（WMI Start-Process 子进程随 ssh 会话退出；schtasks 任务会话独立存活——lessons 增补）。
