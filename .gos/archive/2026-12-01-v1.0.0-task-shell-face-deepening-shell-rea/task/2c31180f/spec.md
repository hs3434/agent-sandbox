# Spec: Async Face Unification — async_list / async_read / build 句柄化 / 会话死亡感知

> **Date**: 2026-11-30 | **Level**: Lv2 | **Status**: Draft

## Goal

把分散的异步观察面统一为一对工具：`async_list`（列出全部异步句柄，取代 process_wait 点查）+ `async_read`（读取任意异步产物的输出与状态：docker exec 句柄的捕获输出、build 句柄的结构化日志、shell 会话伪句柄的缓冲残余）。同时：container_build async 化（返回句柄进账本）、shell_list 删除（状态并入 status）、会话死亡主动感知（drain 退出 → 审计 → 捎带）、build context 大小感知（100MB 软警告）。

## Motivation

- **句柄遗忘陷阱**：`process_wait(handle_id)` 是点查，但没有任何工具能列出 handle_id——Agent 忘了 id，异步进程就永久脱离管理。`Store.ListHandles` 存在但零调用方（死代码）。
- **异步输出黑洞**：`shell_exec async` 的 stdout 被丢弃（"输出去你重定向的地方"），Agent 想看输出只能自己进容器翻文件；`Session.Read()` 写好了但 0 调用方——超时会话的残余输出同样拿不到。
- **build 全盲**：`Backend.Build` 把 Docker 的 JSON 进度流整体吞掉只 grep "error" 字符串，长构建无进度、失败无精确 step，且零审计事件。
- **会话死亡无感知**：drain goroutine 退出只置 `terminated`，Agent 下次 Send 才发现；shell_list 删除后更需要被动通知。
- **spec 判决标准兑现**（AD-020 判决标准沉淀：平台只造 shell 做不到的原语）——"读异步产物"正是 shell 做不到的：输出捕获在 daemon 侧，容器内文件路径 Agent 无从知晓。

## Requirements (R-NN)

- **R-01**: shell face deepening: shell_read tool (wire Read), session death awareness (drain exit → audit → piggyback), shell_list absorbed into status, image_build observability (structured JSON-stream progress, build audit events, tar size warning)（intent 原文；THINK 期间细化为 D-33~D-37）
- **R-02**: `async_list` 工具：无参数，列出全部异步句柄（docker exec + build + 伴生轴），含 handle_id / env / cmd(截断) / state / exit_reason / created_at；`process_wait` 删除
- **R-03**: `async_read(handle_id)` 工具：docker 轴 exec 句柄返回捕获输出（tail 裁剪）+ 状态聚合；build 句柄返回结构化构建日志；shell 会话以 `shell:<id>` 伪句柄返回缓冲残余 + busy/terminated 聚合；伴生轴句柄 typed `output: unsupported`
- **R-04**: `container_build` 返回句柄（write-ahead 进账本），构建日志落宿主侧文件；`image_built` / `build_failed` 审计事件
- **R-05**: build context tar >100MB 时返回警告（报实际大小，不阻断）
- **R-06**: 会话 drain 退出（非 Close 主动拆除）→ 审计事件 → 捎带送达；死亡会话残余输出在 shell_remove 之前保持可读

## Approach

### Selected Approach

三个同心层，共享一套句柄真相：

1. **账本层（已有，微扩）**：handles 表即异步产物登记簿。build 句柄与 exec 句柄同表（build 是 docker daemon 里的真实进程，kill 对它天然失败于"找不到 exec 实例"→ typed 报错，无需 kind 字段；工具面当前不存在 kill 入口——tools.go 注册表已核验）。build 句柄 id 平台生成 `bld-<rand>`（C-2，永不从 tag 派生）。`Store.ListHandles` 增跨 env 变体 `ListAllHandles` 接线为 `Orch.AsyncList()` → `async_list` 工具（合并 `ShellList()` 会话伪行）。伴生轴行已随 boot reconcile 进账本（上一任务落地的诚实账本原则：不收编他物、last-known 不撒谎），天然进列表；重启时 reaper 随 boot 复活（C-4，L5 reattach 的 docker 对称——死了翻诚实终态，活着留守继续死亡瞬间通知；仅 build 行标 stale）。
2. **输出捕获层（docker 轴新增）**：`ExecAsync` 启动后 attach 流**所有权移交**捕获 goroutine（`defer resp.Close()` 从 ExecAsync 函数体移进 goroutine——单读者不变量 C-3：一条连接恰好一个读者），持续读流写宿主侧文件（`work_home/.outputs/<handle_id>.log`，O_APPEND + 行级 flush C-8，与 workdir 资产轴分离）；`Build` async 化走同一落点。`async_read` 读该文件（tail 裁剪 64KB 留尾，与阻塞 exec 上限一致）。sandboxd 重启 = attach 断 = 捕获中断，诚实条款：断点前内容已落盘幸存——`async_read` 返回部分内容 + `capture: interrupted`（E-3：不假装 unavailable 也不假装完整）；ledger 状态照常 pull-truth 收敛。幂等重放（existed=true）不二次捕获（日志文件存在即复用）。
- **C-1 [Critical] handle_id → 宿主文件路径注入约束**：async_read 以 `work_home/.outputs/<handle_id>.log` 构路径，handle_id 是 Agent 可控输入，`../../` 可逃逸。**硬约束（代码执行，非文字纪律）**：exec 句柄 id 必须匹配 `^[0-9a-f]{64}$`（docker exec instance id 天然满足），build 句柄 id 平台生成（见 C-2）；async_read 在**任何文件系统触碰之前**校验文法，且用 `filepath.Base` 构名 + 解析后路径必须位于 `.outputs` 之下的 containment 二次校验。校验失败 = typed `bad_handle`。验证：feature-test-matrix 增注入尝试行（`../../workspace/secret` → `bad_handle`）
- **C-2 [Major] build 句柄 id 平台生成**：build 无原生 id，若从 tag 派生（Agent 可控，如 `foo/../../../evil`）即第二条注入通道。**约束**：build handle id = `bld-<rand>`，永不从 tag/env/dockerfile 派生；tag 只出现在行内 `cmd` 字段
- **C-3 [Critical] 单读者不变量（lessons 攻击向量落地）**：现有 ExecAsync `defer resp.Close()`（backend.go:426）——attach 流在返回时即关闭，捕获 goroutine 根本拿不到流；"或重连"是第二个读者挂一条连接的形状（companion dual-reader EOF 级联死锁的历史教训：一条连接永不允许两个读者）。**约束**：捕获流所有权在 pid 读回完成后移交捕获 goroutine（`defer` 移进 goroutine），一条连接恰好一个读者；reconnect-attach 仅在首个 attach 确认关闭后进行；幂等重放（existed=true）不二次捕获（日志文件已存在即直接复用）
- **C-4 [Major] reaper 随 boot 复活（reattach 对称性）**：伴生轴已有 L5 reattach（boot 时 `sessions.list` 对账收编存活行）——docker 轴对称兑现。**约束**：boot 时遍历账本 running 行（docker 轴），每行复活标准 reaper goroutine（与 ExecAsync 内联的同一份代码，抽公共 `reapHandle` 防漂移）：死了 → 按退出码文件翻诚实终态（exited(N)/signaled(N)/exit_unknown，与日常路径一字不差）；还活着 → reaper 留守，死亡瞬间照常翻账本+审计+捎带（日常同步无缝续上）。**build 行例外**：build 不是进程，无探活原语（kill -0 对 build 无意义）→ build running 行标记 `stale: true`（诚实承认无法探测）；伴生轴行不动（已有 L5 reattach）
- **C-5 [Major] 伪句柄读快照语义**：`Session.Read()` 现实现清空 lines（consume-on-read）——第二次 async_read 对死会话返回空 = Agent 误读"无残余"为事实；且与 Send 超时路径抢 lines 造成输出任意劈分。**约束**：伪句柄读是快照（mu 下拷贝不清），工具 description 声明 `residual_read: non-destructive`；`residual` 语义只在 `shell_remove` 时销毁
- **C-6 [Major] 输出文件生命周期归属**：容器删除时捕获 goroutine 仍持有连接（container removed mid-capture）。**约束**：docker backend 容器 remove 路径联动：该 env 名下 running 句柄翻 `exit_unknown`、捕获 goroutine 退出（attach 流 EOF 自然触发）、日志文件随句柄死亡保留（复盘用，磁盘治理 Out of Scope 已声明）
- **C-7 [Major] 大小警告前置计量**：tarDir 一次性写进内存 buffer——10GB workdir 全量驻留 RSS 后警告才有得发，警告形同虚设。**约束**：构建前零分配预遍历（`filepath.Walk` 累加 regular file size）→ 超限警告写入 build 句柄返回值 → 再 tar（仍然软警告不阻断）
- **C-8 [Major] 构建日志写盘即时性**：SIGKILL/会话死亡（windows WMI 会话分离教训）下 buffered writer 丢尾段。**约束**：日志写 O_APPEND + 行级 flush（无缓冲）；shutdown 钩子尽力 flush，不承诺；重启探针用 SIGKILL 而非仅优雅重启
- **C-9 [Major] 并发 build 仲裁**：同 tag 双 build 在 daemon 侧 last-write-wins 竞态 + 双份 tarDir 内存驻留。**约束**：per-env build 互斥——第二个并发 build 返回 typed `build_in_progress`（不返回句柄）

### Alternatives (Rejected)

- ~~wrapper 加输出重定向（/tmp/.sb-out-<pid>）~~：只覆盖 docker 轴，且容器内文件读取要多一次 exec；attach 流方案输出在宿主侧，读取便宜（但代价见 Risks 1）
- ~~async_read 只管 build/exec 句柄、shell 另走 shell_read~~：两个读工具是认知税（用户裁决：统一 async_read）
- ~~process_wait 保留为点查 + async_list 并存~~：工具面膨胀；list 个位数句柄无性能税（用户裁决：纯列表）
- ~~build 句柄带 kind 字段区分~~：cmd 字段自描述，kill typed 失败已足够诚实（用户裁决）
- ~~.dockerignore 代写~~：Agent 的声明责任，平台只做大小感知警告（用户裁决）

## Design Decisions (D-NN)

### D-33: async_read 统一异步产物读取器

| Option | Premise | Pros | Cons | Activates |
|:--|:--|:--|:--|:--|
| A. 统一 async_read + shell 伪句柄（采纳） | 异步态已统一为 ledger 句柄模型（write-ahead 已在） | 一个工具读所有异步输出；Agent 学一个名词；shell 残余与进程产物同入口 | exec-async 要补输出捕获；shell 伪句柄是新概念 | async_read 工具、Session.Read 接线、工作目录 .outputs/ 落盘布局 |
| B. async_read 只管进程句柄，shell 另走 shell_read | 改动最小 | 名字诚实 | 两个读工具，Agent 要分辨产物类型 | 第二个工具 shell_read 的注册与文档 |
| C. async_read + process_wait 合并为 wait+read | 工具最少 | 名词最少 | wait 的"等"语义被稀释；running 态每次都搬输出 | 无——语义损失不值节省 |

why-not: "B. async_read 只管进程句柄，shell 另走 shell_read" — 两个读工具是认知税（用户裁决统一语义）；"C. async_read + process_wait 合并为 wait+read" — 等待意图与取产物意图是两个动作，合并后 running 态的 wait 每次都得搬输出
recommendation: A — conditional: 伪句柄与"会话不是进程"模型若在 BUILD 中冲突，降级为 B 的 shell 分支，工具名不变。**硬约束**（misuse 攻击落地）：handle_id 文法三选一 `^[0-9a-f]{64}$`（exec）/ `shell:<id>`（会话）/ `bld-<rand>`（build），async_read 在任何文件触碰前校验 + containment 二次校验（C-1）；伪句柄读快照语义 non-destructive（C-5）
deepen: any option — ask for another dig round

### D-34: shell_list 删除，状态并入 status

| Option | Premise | Pros | Cons | Activates |
|:--|:--|:--|:--|:--|
| A. 直接删（采纳） | 单用户项目，无外部消费者；AD-033 浅查/深查分工先例 | 工具面 -1；status 一次全景调用含会话状态 | 习惯破坏（自己的 Agent 提示词要更新） | Orch.Status() 的 shells 键、错误文案改指 status |
| B. 过渡期返回迁移提示 | 温和迁移 | 提示友好 | 死工具占 schema 一版；单用户无第三方 | 一版废弃期后再删的第二次改动 |

why-not: "B. 过渡期返回迁移提示" — 单用户无第三方消费者，过渡期是无消费者的仪式
recommendation: A — conditional: status 的 shells 载荷用按名键控 map（AD-031 风格），created(出处) 不进 status（AD-033 分工，归 async_list 的会话行或 resource_inspect）
deepen: any option — ask for another dig round

### D-35: container_build async 化

| Option | Premise | Pros | Cons | Activates |
|:--|:--|:--|:--|:--|
| A. build 返回句柄 + 日志落盘（采纳） | build 是 docker daemon 真实进程，账本同构；长构建不该阻塞 MCP 调用 | Agent 可 async_read 捞进度/日志；死亡通知走捎带；与 exec 句柄同一套观察语义 | Build 调用链全改（backend→orch→tools）；需管理宿主侧日志文件生命周期 | handles 表 build 行、async_read 日志分支、image_built/build_failed 审计 |
| B. 同步结构化返回（step 日志塞返回值） | build 通常分钟级，改动小 | 无新句柄语义 | 长构建挂死 MCP 调用（60s 工具超时是现实约束）；无渐进可见性 | 无 |

why-not: "B. 同步结构化返回（step 日志塞返回值）" — 60s MCP 工具超时下分钟级构建必然挂死，"等到底"是伪命题（用户裁决 async 化）
recommendation: A — conditional: 日志文件随句柄死亡保留（可复盘），sandboxd 重启后返回部分内容 + `capture: interrupted`（不假装完整，也不假装不可得）；boot reconcile 幽灵行翻 exit_unknown
deepen: any option — ask for another dig round

### D-36: build context 大小感知（100MB 软警告）

| Option | Premise | Pros | Cons | Activates |
|:--|:--|:--|:--|:--|
| A. 100MB 软警告不阻断（采纳） | tarDir 打进内存 buffer，大 context 先拖内存再拖 daemon；但删不删文件是 Agent 的声明责任 | 便宜（构建前零分配预遍历计大小，C-7——警告先于 tar 发出）；不干涉 Agent 工作流 | 警告可能被忽略 | container_build 返回的 warning 字段（含实际大小） |
| B. 硬拒绝 | 保护 daemon | 强制收敛 | 违反"Agent 声明责任"（用户裁决不代劳 .dockerignore）；大 context 有时是合法需求 | 无 |

why-not: "B. 硬拒绝" — 平台不代劳 Agent 的声明责任（.dockerignore 归 Agent），警告给足事实即可
recommendation: A — conditional: 阈值 100MB 写常量；若实测 daemon 侧仍有问题，加配置覆盖而不是提阈值硬顶
deepen: any option — ask for another dig round

### D-37: async_list 纯列表取代 process_wait 点查

| Option | Premise | Pros | Cons | Activates |
|:--|:--|:--|:--|:--|
| A. 纯列表无参数（采纳） | 无任何工具能列出 handle_id——忘了 id 就永久脱离管理；句柄个位数 | 一个动作覆盖"我起了什么、活着吗"；消除遗忘陷阱 | 点查需在列表里找（个位数无税） | async_list 工具、ListHandles 死代码接线、process_wait 删除 |
| B. 列表 + 可选 handle_id 点查 | 点查是高频动作 | 双模式 | 两套语义一套工具；cmd 截断后列表里可能认不出目标 | 无 |

why-not: "B. 列表 + 可选 handle_id 点查" — 工具面纪律：个位数句柄不值得双模式（用户裁决：列表已足够定位）
recommendation: A — conditional: 若未来句柄数上百（配额执行器场景），加 env/machine 过滤参数而非恢复点查
deepen: any option — ask for another dig round

## Scope

### In Scope

- `async_list` 工具（新）：全句柄列表（docker exec / build / 伴生轴 + `shell:<id>` 会话伪行合并），docker 轴 running 行先拉 daemon 真值（pull-truth 同构——账本不断言活进程的死，也不断言死进程的活，短 TTL 缓存防 N 次探针成本）；store 增跨 env `ListAllHandles`（现 `ListHandles` 按 env 签名，store.go:261）
- `async_read` 工具（新）：`<handle_id>` / `shell:<id>` 伪句柄双入口；状态聚合 + 输出（tail 64KB 留尾）；**handle_id 文法校验前置**（C-1：`^[0-9a-f]{64}$` / `shell:<id>` / `bld-<rand>` 三文法，任何文件触碰前校验 + containment 二次校验）
- docker 轴 `ExecAsync` 输出捕获：attach 流所有权移交捕获 goroutine（单读者不变量，C-3）→ `work_home/.outputs/<handle_id>.log`（O_APPEND 行级 flush）
- `container_build` async 化：平台生成 `bld-<rand>` id（C-2）、构建前零分配大小预遍历（C-7）、日志落盘、image_built/build_failed 审计、per-env build 互斥 `build_in_progress`（C-9）；boot 扫描复活 docker 轴 reaper（C-4，reapHandle 公共函数防漂移）——死了翻诚实终态、活着留守；仅 build 行标 `stale`
- build context tar 大小计量 + 100MB 软警告（含实际大小数字，警告先于 tar 发出）
- shell 会话死亡感知：drain 退出回调（区分主动 Close/意外死亡）→ 审计 `process_event` → 捎带
- `shell_list` 删除；`Orch.Status()` 增 shells 键（按名键控）；`shell_exec` 会话未找到的错误文案改指 status
- `process_wait` 删除（async_list 取代）
- 容器 remove 与捕获 goroutine 联动（C-6：running 句柄翻 exit_unknown、goroutine 退出、日志保留）
- 工具 description 同步（MCP schema，含 `residual_read: non-destructive` 声明）；feature-test-matrix 行更新（含注入尝试行 + SIGKILL 重启行 + windows 会话分离启动注记，lessons C-5' 落地）

### Out of Scope

- 伴生轴（sandboxd-server）输出捕获——P1：async_read 对伴生句柄回 typed `output: unsupported`（诚实），补捕获是后续任务
- build 取消——工具面不存在任何 kill 入口（tools.go 注册表已核验：无 kill 工具），故不存在"kill build 句柄"的面；未来任何 kill 入口对 build 句柄 typed 拒绝即可
- 输出文件轮转/清理策略——随句柄死亡保留（C-6 归属已定：容器删除不删日志），磁盘成为问题时再做
- .dockerignore 代写、buildkit 前端参数、多阶段构建辅助——Agent 声明责任
- 事件流多客户端 fan-out（events.after_seq）——单游标现状够用

## Observable Truths

- **T-1**: e2e 探针：`shell_exec async` 起长任务 → `async_list` 能列出该句柄（含 state:"running"）→ `async_read` 能捞到任务已产生的输出 → kill 后 state 翻 dead、exit_reason 到位（全程不依赖预知 handle_id 以外的任何记忆）
- **T-2**: e2e 探针：`shell_new` → 会话内跑 `sleep 30` + timeout 3s 超时 → `async_read("shell:<id>")` 返回 `ready`（超时已清 pending——C-5 快照语义）+ 已积累输出 + **二次读结果一致**（non-destructive 验证）；会话被 docker 端杀掉（容器内 kill 会话 shell 进程）→ 捎带事件含 shell session died → remove 前残余仍可读（快照）
- **T-3**: e2e 探针：`container_build` 返回 `bld-` 句柄 → `async_list` 可见 → 构建完成后 `async_read` 返回含 `Step N/n` 的结构化日志、`image_built` 审计事件入流；workdir 塞 >100MB 文件再 build → 返回值含大小警告（构建前发出）且构建不被阻断；同 tag 第二个并发 build → typed `build_in_progress`
- **T-4**（诚实条款）: e2e 探针：长任务运行中 SIGKILL sandboxd → 重启后 boot reaper 复活：已死行翻诚实终态（非幻影 running）、仍活行留守（死亡后照常捎带）、build 行带 `stale`；`async_read` 返回重启前部分输出（文件在宿主侧幸存，顺手不销毁）；幂等重放（同 request_id）不二次捕获（日志文件不回绕）
- **T-5**（诚实条款）: e2e 探针：容器 remove 时有运行中句柄 → 句柄翻 `exit_unknown`、无 goroutine 泄漏（async_list 无幻影 running 行）、日志文件保留可读

## Red Team Record (Lv2+ mandatory before user approval)

| Round | Perspective | Findings | Dispositions (A/AP/R-with-facts/D) |
|:---|:---|:---|:---|
| 1 | misuse/safety | 5 | M-1 ACCEPT→C-1（文法校验+containment，landed: Approach 硬约束清单）；M-2 ACCEPT→C-2（bld-<rand> 平台 id，landed: C-2）；M-3 ACCEPT→C-5（快照语义，landed: C-5+R-03）；M-4 ACCEPT（T-2 期望值 busy→ready 修正，landed: T-2）；M-5 ACCEPT（R-02 增伪行合并+ListAllHandles，landed: In Scope） |
| 2 | edge/exception | 6 | E-1 ACCEPT→C-4（boot reconcile 翻 exit_unknown，landed: C-4+In Scope）；E-2 ACCEPT→C-9（per-env 互斥，landed: C-9+T-3）；E-3 ACCEPT（interrupted 部分输出替代 unavailable——文件在宿主侧幸存就该给，landed: T-4/Risk 2 修订）；E-4 ACCEPT→C-3（单读者不变量+所有权移交+重放不二次捕获，landed: C-3）；E-5 ACCEPT→C-8（O_APPEND 行级 flush+SIGKILL 探针，landed: C-8+In Scope）；E-6 ACCEPT→C-7（零分配预遍历前置，landed: C-7） |
| 3 | completeness | 5 | C-1(系统性) ACCEPT→本表 landed-at 纪律 + Approach 硬约束清单节（本修复的载体）；C-2 ACCEPT（T-4/T-5 新增，landed: Observable Truths）；C-3 ACCEPT（单读者不变量=E-4 同一落点；Out of Scope 改写为"kill 面不存在"，landed: Out of Scope）；C-4 ACCEPT-PARTIAL（ListAllHandles 落 In Scope；TTL 缓存落 In Scope——pull-truth 每 list 一次而非每句柄）；C-5 ACCEPT（windows 探针会话分离注记，landed: In Scope 末项） |

> Disposition key: ACCEPT(design change landed) / ACCEPT-PARTIAL /
> REJECT(factual counter-evidence cited) / DEFER(to DI-n).
> Verdict line: Round 3 后全部 findings 已落设计正文（landed-at 可 grep），
> 无未决项 → converged。初稿预写 Record 为先盖章后攻击的空转，已废弃重做——
> 本表 disposition 均指向设计正文中的落点。

## Risks

- **Risk 1 — attach 流长期占用**：捕获 goroutine 在进程整个生命周期持有 docker attach 连接；长任务 × 多句柄 = 连接堆积。→ 缓解：goroutine 在句柄死亡（reaper 翻 dead / EOF / C-6 容器删除）后退出并关闭连接；捕获失败不阻塞进程本身（降级为 capture: interrupted，诚实条款复用）；一条连接一个读者（C-3 硬约束）
- **Risk 2 — sandboxd 重启丢输出**：attach 随进程死，重启后运行中句柄的捕获断点即终点。→ 缓解：**部分输出仍在宿主侧文件**（E-3 裁决：返回部分内容 + `capture: interrupted`，不假装 unavailable 也不假装完整）；ledger 状态照常 pull-truth 收敛
- **Risk 3 — 伪句柄与真句柄 id 空间**：`shell:` 前缀若与真实 handle_id 撞名 → 前缀路由先于账本查找，且真实 id 文法（64hex / bld-<rand>）结构上不可能以 `shell:` 开头（C-1 文法即防御）
- **Risk 4 — build 日志文件增长**：构建日志无上限，重复构建堆积。→ 缓解：句柄死亡保留但 async_read tail 64KB 裁剪返回；磁盘治理 Out of Scope（已声明）
- **Risk 5 — boot reaper 复活的探测风暴**：running 行很多时 boot 批量起 goroutine 探测（每 500ms 一次 exec）。→ 缓解：个位数句柄是常态（spec 已声明），reapHandle 复用日常路径代码零新增探测语义；行数上百是 D-37 卡片声明的未来场景（本 spec 内），届时加并发上限而非现在预建
