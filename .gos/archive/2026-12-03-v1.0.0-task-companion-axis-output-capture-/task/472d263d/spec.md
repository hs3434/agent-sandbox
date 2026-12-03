# Spec: companion-axis output capture + async_kill + retention sweep

- **Task**: 472d263d (Lv2)
- **Intent**: companion-axis output capture (server-side stdout/stderr persistence, async_read returns real output via tail-read RPC); `async_kill` tool (grammar-dispatched disposal); capture-file retention sweep (both axes)
- **R-01**: companion async handles answer `async_read` with real captured output (tail-clipped), replacing `output: unsupported`; kill surface exists (`async_kill`); capture files age-swept (24h default) on both axes
- **In Scope**: server-side capture at fork (stdout+stderr → disk file), new `file.tail` RPC (n bytes from end, server-side clamping + path containment), sandboxd read path via companion RPC, `async_kill` MCP tool + grammar dispatch + mark-before-kill fix, retention sweep hooks (sandboxd boot+periodic on `.outputs`, companion gc loop on `out-*.log`), retention knob delivery via handshake field (protocol.Handshake), async_list rows carry `capture: true/false` (true for exec+companion+build data rows, false for shell:*/pseudo rows — static field, zero remote stat), audit `tool_call` line for async_kill (all branches), audit `capture_sweep` summary both axes, `limits.capture_retention_hours` config (int, 24h default, 0=never, negative rejected at Validate), failure semantics (§5: open-fail degrade + drain-for-life), async_list/async_read description updates, schemas.go rows (async_kill included, schema↔registry test pins it)
- **Out of Scope**: docker-axis capture changes (already shipped); session capture (shell:* residual stays session-buffered); build output live streaming (file tail only); pidfd endgame (known prior debt)

## Approach

### 1. Server-side capture (cmd/sandboxd-server)

- fork 时接住 stdout/stderr（`exec.Cmd` 留空即共享 /dev/null → 改为显式 `pc.Stdout = w; pc.Stderr = w`，同一 writer）
- writer = 落盘 goroutine：`procs/out-<handleID>.log`，`O_APPEND|O_CREATE` 逐写 flush（C-8 对称）；reader 循环持续 drain pipe（防写满阻塞子进程），EOF（进程死）即关文件退出
- 文件位置与进程表同目录（`companion.Dir(home)/procs/`），命名 `out-<handleID>.log`——GC 与 sweep 都能按前缀认领
- **默认开、无 opt-out**（D-41）：docker 轴捕获即默认开，两轴对称是硬理由

### 2. `file.tail` RPC（D-39）

- server 新 method：`{"method":"file.tail","params":{"path","max_bytes"}}` → 返回文件末尾 ≤max_bytes 的 b64（文件不存在 = typed `file_error`）
- **路径白名单纪律（R1-12 Major）**：server 侧校验 = `filepath.Clean` 后**必须落在 `procs/` 目录容器内**（containment，非前缀匹配——`out-x/../../..` 逃逸被 Clean+containment 双杀）+ 文件名精确匹配 `out-<handleID>.log` 形状（id 段禁分隔符）——Windows `\` 与 POSIX `/` 一并覆盖
- **max_bytes 边界钳制（R1-14）**：负值/0 → 拒绝 typed；上限 64KB（daemon 只发 64KB 请求，server 再钳一道——既往教训：RPC 边界自防御，不信任调用方）
- 实现：`os.Open` + `Seek(end-max_bytes)`（负偏移即从尾读），不整读不驻内存
- daemon 侧 `CompanionClient.FileTail(ctx, path, maxBytes)` 新方法（对齐 FileReadViaProtocol 形状）
- async_read 捕获行（face.go AsyncRead companion 分支）：`output = clipStr(FileTail(...))`，64KB keep-tail 与 docker 轴同界；RPC 失败 → `output_unavailable` + 原因（诚实降级，不撒谎不阻塞）
- **空捕获语义（R3-4 落地）**：文件存在但零字节 → `output: ""` + `note: zero bytes captured`（区分"没输出"vs"没捕获"——两个不同的诚实答案）

### 3. `async_kill` 工具（D-40 严格分派）

- 注册 `async_kill(handle_id)`（async 族，与 list/read 并列第四格"处置"）；C-1 文法校验复用 `store.ValidHandleID`
- 分派表：
  - `64hex`（docker exec）→ `af.Kill(ctx, id, pgid)`（容器内 TERM→KILL 序列，已有）；句柄不存在（exec-inspect NotFound / 账本无行）→ typed `not_found`（文法对≠存在）
  - `cp-*`（companion）→ server `kill` RPC（handle 寻址，Job Object 树杀；`MarkKilledByUs` 已保证死亡事件 = `signaled`）；**server 侧错误映射**：`unknown_handle`（含 10min 行 GC 后与文法合法的垃圾 id）→ typed `not_found`（不裸抛 kill_failed）
  - `shell:*` → typed 拒绝 `use shell_remove`（拆除会话语义已在，不重复建）
  - `bld-*` → typed 拒绝 `build is not a process (cannot be signaled) — wait for completion or container_remove`
  - 行已 dead → typed `already_dead`（幂等友好，不报错）
- **kill 前置审计（R3-5）**：所有 async_kill 调用（含拒绝/already_dead 分支）发一行 `tool_call` 审计——处置尝试可追溯，死亡 piggyback 只覆盖实杀成功路径
- **kill→mark 竞态修复（R2-7 Major，动 server）**：`MarkKilledByUs(h)` 移到 `sup.Kill(h)` **之前**——SIGKILL 生效即时，500ms reaper tick 可能在 mark 落地前把行解成 `exit_unknown`；先标记后杀才兑现 "signaled" 承诺
- 返回 `{killed: true, handle_id, state}`；kill 后死亡事件照常走既有 piggyback 链（companion push → OnDead hook → 账本翻 `signaled`）

### 4. 保留清扫（D-38）

- 配置：`limits.capture_retention_hours`（daemon YAML，int，默认 24；0 = 永不清——显式选择不代劳；负值 = config.Validate 拒绝启动——"未来时间"意味着首扫全删含活文件）
- **送达伴生侧的通路（R3-1 Block）**：sandboxd→server 握手（protocol.Handshake）加 `capture_retention_hours` 字段——sandboxd 每次 dial 把当前配置值带给 server，server 侧 `RetentionWindow` 从硬编码 const 改为握手携带值（缺省回落 24h，人工裸启 server 亦有合理默认）。一行协议字段，不加配置文件机制
- sandboxd 轴：boot + 每 30min 扫 `<work_home>/.outputs/*.log`，mtime 超窗删除；审计一行 `capture_sweep` 汇总（删了几只），不逐文件刷屏
- companion 轴：`gcTerminal` 同循环扩扫 `out-*.log`（文件 mtime 判龄；**独立于 10min 行 GC**——捕获寿命 ≫ 行寿命，Agent 慢一步回来输出仍在）
- **清扫豁免活句柄（R2-8 Major）**：sweep 前先查账本/进程表 running 句柄集合，其捕获文件跳过——`sleep 90000` 零输出也不误删（POSIX unlink 后写者 fd 仍在→静默丢失；windows open file `os.Remove` 失败→静默 no-op 无界增长，两个平台都不可接受）。mtime 判龄对 dead 文件照旧，零新机制
- 过期后 async_read：文件已删 → `output_unavailable: "capture expired (retention)"`（诚实拒绝，不静默假空）

### 5. 失败语义（R2-9）

- fork 时 `OpenFile` 失败（磁盘满等）：**launch 照常继续**（进程价值 > 输出捕获），捕获降级——`exec.Cmd` 不接 writer，async_read 答 `output_unavailable: "capture open failed"`（同 docker 轴诚实降级形状）
- 写中错误（ENOSPC 等）：reader goroutine **继续 drain 丢弃写**（C-11 不变量：必须读到 EOF 收尾，否则 pipe 满阻塞子进程），文件保持已写部分；async_read 拿到的是截断前内容 + `output_truncated: true` 标记

## Hard Constraints

- **C-1** (承接): async_kill 入口即文法校验，未过校验的 id 零下游触碰
- **C-8** (承接): 捕获写 O_APPEND 逐写 flush——SIGKILL 不丢已写内容
- **C-11 [Major] 捕获 reader 必须持续 drain**：pipe 缓冲满会阻塞子进程——reader goroutine 生命周期 = 进程生命周期，EOF 收尾；绝不允许"先落库后读"
- **C-12 [Major] 捕获文件永不进 workdir 资产轴**：与 docker 轴同规（`.outputs`/`procs` 都是运行面），same-name rebuild/removes 永不触碰捕获
- **C-11 [Major] 捕获 reader 必须持续 drain**：pipe 缓冲满会阻塞子进程——reader goroutine 生命周期 = 进程生命周期，EOF 收尾；**写错误只降级不退出**（drain-for-life，丢弃写但读到底，§5）
- **C-12 [Major] 捕获文件永不进 workdir 资产轴**：与 docker 轴同规（`.outputs`/`procs` 都是运行面），same-name rebuild/removes 永不触碰捕获
- **C-13 [Major] sweep 审计两轴对称**：一次清扫一行 `capture_sweep` audit 汇总（含 companion 轴——清扫计数经既有事件推送通道回传 daemon 落审计；伴生侧自身无审计总线，不代表可以静默删文件）
- **C-14 [Major] sweep 豁免活句柄**：running 句柄的捕获文件跳过清扫（零输出长任务 ≠ 无人认领）；判据 = 账本/进程表 running 集合，非 mtime 猜测
- **C-15 [Minor] file.tail 白名单 = containment 非前缀**：Clean 后必须仍在 procs 目录容器内 + 文件名精确形状，Windows/POSIX 分隔符双覆盖

## Observable Truths

- **T-1**: e2e 探针：companion async 跑输出型任务（echo 数行）→ 不写任何重定向 → `async_read(cp-*)` 返回真实输出（tail 裁剪）——不再 unsupported；空输出任务 → `output: ""` + `note: zero bytes captured`
- **T-2**: e2e 探针：同句柄重复 async_read 稳定（文件未删则内容一致）；任务运行中读 → 迄今输出可见（进度轮询形状）
- **T-3**: e2e 探针：`async_kill` 四分派——docker async 句柄 killed=true + 账本翻 dead；cp-* killed=true + 死亡事件 `signaled` 到 piggyback（mark-before-kill 修复生效，无 exit_unknown 竞态）；`shell:*` typed 拒绝指向 shell_remove；`bld-*` typed 拒绝 build-not-a-process；`bad_handle` 文法拒绝；cp-* 未知句柄 typed `not_found`（GC 行不裸抛）
- **T-4**: e2e 探针：retention——sandboxd 侧把窗口调秒级（int 小时不可分，测试走 companion 侧握手值或临时低值配置）→ sweep 后捕获文件被删 → async_read 答 `capture expired`（诚实拒绝）；**running 句柄捕获文件豁免**（零输出 sleep 跑着不删）；24h 默认下文件存活
- **T-5**: windows 实测（winbuild 复测）：伴生轴捕获 + file.tail + async_kill(cp-*) + sweep 豁免 + retention 送达（握手字段）全链路真机跑通

## Risks

- **Risk 1 — windows 管道语义差异**：Git Bash sh 的 stdout 重定向与 job object 组合可能有缓冲边界怪癖 → 探针先行（T-5 在 windows 上真机验证）；落盘 goroutine 不依赖 shell 行为，读 EOF 即收
- **Risk 2 — file.tail 与既有 file.read 的权限面分叉**：tail 只允许 `procs/out-*.log` 前缀（server 侧白名单），不开任意文件尾读——避免把 capture 面变成通用文件面
- **Risk 3 — sweep 与活捕获的竞态**：running 句柄的捕获文件**豁免清扫**（C-14，判据 = 账本/进程表 running 集合）——`sleep 90000` 零输出也不误删；dead 文件按 mtime 判龄照旧，无写者竞争

## Red Team Record

（subagent 攻击 1 轮 14 findings [1 Block/6 Major/7 Minor] + 自评 3 轮合并；全部 disposition）

| Round | 视角 | Findings | Disposition |
|---|---|---|---|
| R3-1 | completeness | **[Block]** `capture_retention_hours` 无法送达伴生侧——daemon YAML 旋钮，server gcTerminal 零配置（RetentionWindow 硬编码 const，伴生人工启动无配置机制）；"两轴统一 24h"不可达 | ACCEPT → 握手（protocol.Handshake）加 `capture_retention_hours` 字段，sandboxd dial 时携带，server 侧 const 改握手值（裸启回落 24h）——landed §4 |
| R3-2 | completeness | [Major] 伴生轴清扫无审计（C-13 两轴不对称：linux 有 capture_sweep，伴生静默删） | ACCEPT → C-13 升 Major：伴生清扫计数经既有事件推送通道回传 daemon 落审计（landed §Hard Constraints） |
| R3-3 | completeness | [Major] async_list `capture:true/false` 语义未定义（文件存在？非空？running 行？伴生行需要逐行远程 stat——burst list 成本与失败行为未定） | ACCEPT-PARTIAL → 简化：**docker 行 capture 恒 true（捕获恒开），伴生行 capture 恒 true（D-41 默认开）**——字段只区分 shell/bld 两类恒 false 的伪行/非进程行，零远程 stat；landed In Scope |
| R3-4 | completeness | [Minor] 空输出语义只在 Red Team 表里没落 Approach 正文 | ACCEPT → §2 尾部正式落点（landed） |
| R3-5 | completeness | [Minor] async_kill 调用本身无审计（拒绝/already_dead 分支零痕迹） | ACCEPT → kill 前置 `tool_call` 审计，全分支覆盖（landed §3） |
| R3-6 | completeness | [Minor] T-5 windows 缺 sweep 两项平台分歧行为（open file remove / 负值解析） | ACCEPT → T-5 扩覆盖（sweep 豁免 + 握手送达，landed） |
| R2-7 | edge | [Major] kill→mark 竞态：server 先 Kill 后 MarkKilledByUs（main.go:361-365），SIGKILL 即时生效，500ms reaper tick 抢先解成 exit_unknown——违背 signaled 承诺 | ACCEPT → mark-before-kill（server 侧移一行，landed §3） |
| R2-8 | edge | [Major] 静默长任务 defeat mtime sweep：零输出 sleep 90000 的活文件被删——POSIX unlink 后写者 fd 残留静默丢输出；windows remove 失败静默 no-op 无界增长 | ACCEPT → C-14 sweep 豁免活句柄（判据 running 集合非 mtime 猜测，landed §4） |
| R2-9 | edge | [Major] 捕获 open 失败/ENOSPC 语义未定义（launch 失败还是降级？写中错误退出还是继续 drain？） | ACCEPT → 新增 §5：open 失败 = launch 照常 + 捕获降级诚实标注；写中错误 = drain-for-life 丢弃写 + `output_truncated` 标记 |
| R2-10 | edge | [Major] retention_hours 类型/负值未定义（T-4 用 0.0001 但 Limits 惯例 int；负值=未来 cutoff=首扫全删含活文件） | ACCEPT → int + Validate 拒负值；T-4 测试法改写（不走小数，走伴生握手值/临时低值）——landed §4/T-4 |
| R1-11 | misuse | [Major] already_dead 不覆盖 GC 行：伴生行 10min 后被 GC，async_kill(cp-*) → server "handle unknown" 裸抛 kill_failed；文法合法垃圾 id 同洞 | ACCEPT → server 错误映射：unknown_handle → typed `not_found`（landed §3 分派表） |
| R1-12 | misuse | [Major] file.tail 白名单缺遍历/分隔符纪律：前缀匹配过 `out-x/../../..`；windows `\` 与 POSIX `/` 混用绕过 | ACCEPT → C-15：Clean + procs 目录 containment + 文件名精确形状（landed §2） |
| R1-13 | misuse | [Minor] 64hex 文法合法但不存在 → af.Kill 错误形状未定 | ACCEPT → typed `not_found`（landed §3 分派表） |
| R1-14 | misuse | [Minor] file.tail max_bytes 无边界钳制（负值 seek 越界；10GB 整读驻内存违背 D-39） | ACCEPT → server 侧钳制：负/0 拒绝，上限 64KB（既往教训复用，landed §2） |
| 自评 1 | misuse | kill 后 pgid 复用误杀（pid 回收窗口） | REJECT-with-facts — companion kill 走 handle 寻址（server 按 handleID 查行取当前 pgid），不走裸 pid |
| 自评 2 | edge | sandboxd 重启 mid-capture 输出丢失 | REJECT-with-facts — 捕获在 server 侧磁盘，daemon 死不触碰；C-8 flush 保证已写内容完整 |
| 自评 3 | completeness | owner 混淆攻击（错 owner token 连捕获面） | REJECT-with-facts — 单 token 握手 fail-closed（既有握手纪律），capture 面不新增攻击面 |

## Decisions

### D-38 — output capture retention

| Option | Premise | Pros | Cons | Activates |
|:--|:--|:--|:--|:--|
| A. 行 GC 顺带删 | 捕获是行的附属品 | 零新增机制 | 10min 蒸发——比不支持更糟 | 最快最不诚实路径 |
| B. 统一年龄清扫 24h | 捕获是独立运行面产物 | 两轴对称；磁盘有界；诚实 expired | 多一个配置项 | 默认推荐路径 |
| C. LRU 尺寸上限 | 磁盘是硬预算 | 绝对有界 | 不可预测；复杂 | 过度工程 |
| D. 不清 | 平台不代劳 | 零成本 | 静默无界增长 | 仅当磁盘无限 |

why-not: "A. 行 GC 顺带删" — 10min 蒸发让捕获形同虚设；"C. LRU 尺寸上限" — 不确定性换不来比年龄清扫多的任何东西；"D. 不清" — 静默无界增长违背平台诚实纪律

### D-39 — companion capture read shape

| Option | Premise | Pros | Cons | Activates |
|:--|:--|:--|:--|:--|
| A. 整文件读→daemon 裁 | 复用 file.read 不扩协议 | 零协议改动 | 10MB 帧界天花板；整读浪费 | 最小改动路径 |
| B. server 加 file.tail RPC | 捕获是新增面顺手扩协议 | 带宽精确；无上限问题 | 动协议帧；多一个测试面 | 一步到位路径 |
| C. 写时滚动截断 64KB | 存储即上限 | 读永远小 | 丢全量能力；两轴文件形状不一致 | 存储换带宽 |

why-not: "A. 整文件读→daemon 裁" — 编译级日志整读再砍是可预见浪费且 10MB 帧界是隐形天花板；"C. 写时滚动截断 64KB" — 写路径每次写都判断且两轴文件形状不一致

### D-40 — async_kill dispatch

| Option | Premise | Pros | Cons | Activates |
|:--|:--|:--|:--|:--|
| A. 严格分派 + typed 拒绝 | kill 只对真进程存在 | 语义最诚实的闭环 | Agent 多学一个分派规则（拒绝文案自解释） | 推荐路径 |
| B. bld-* → 删容器连带 | kill 语义最宽 | 一个入口走天下 | 毁灭性动作藏在 kill 后面，越权 | 语义污染 |
| C. shell:* 也实杀 | 入口统一 | 少一次报错往返 | 与 shell_remove 重复建面，漂移风险 | 重复面 |

why-not: "B. bld-* → 删容器连带" — kill 语义藏毁灭动作 Agent 无法预期；"C. shell:* 也实杀" — shell_remove 语义完整存在再做一份就是漂移温床

### D-41 — capture default

| Option | Premise | Pros | Cons | Activates |
|:--|:--|:--|:--|:--|
| A. 默认开、无 opt-out | 捕获是 async 面基础设施 | 两轴一致；Agent 零学习成本 | 不想要捕获的进程无法免掉落盘（场景几乎不存在） | 一致性最强路径 |
| B. 默认开 + capture:false opt-out | 给极端场景逃生门 | 理论更灵活 | 为不存在的场景付复杂度 | 过度设计 |
| C. opt-in capture:true | 捕获是可选增强 | server 零开销当不用 | 忘加 = 输出丢——重蹈"忘了就脱离管理"覆辙 | 违背初心路径 |

why-not: "B. 默认开 + capture:false opt-out" — 为不存在的场景付复杂度；"C. opt-in capture:true" — 忘加 = 输出丢，重蹈"忘了就脱离管理"覆辙
