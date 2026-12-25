# Design Spec v3 — Agent 操作现实的支点（原"Sandbox 平台"）

> 状态：v3.30 — 2026-11-25，**P0 施工基线**
> 修订：v3.1 恢复边界 = 本地态；v3.2 capability = 平台原语、用例中立；v3.3 spec 即预留；v3.4 第一性重定位（赋能操作，身体/手/支点）+ 快照策略（标准镜像优先）；v3.5 身体自治（心智归 Agent）；v3.6 状态文档归本体（MCP 直连，记手的状态）；v3.7 commit 快照暂缓 + baseline=镜像引用 + 句柄持久化 + 凭证同钟；v3.8 status 工具（本体感觉与记忆分离）；v3.9 记忆键去 session 化；v3.10 记忆 = 单文档无键；v3.11 Agent 自建凭证归属澄清；v3.12 凭证子系统降级 P2；v3.13 奥卡姆清扫（P0 零快照存储）；v3.14 远程伴生服务（协议对话 + 断线五层）；v3.15 身体事件流（拉模式）；v3.16 description 指引；v3.17 响应捎带通知；v3.18 进程手收缩；v3.19 大落盘：shell_exec 双模式（async 并入）、revert 出局（不变量+键控兑现自愈）、image_build 诞生、workdir 双路径部署、DNS 网络、跟随式默认、env 元工具出局、ssh 瘦模式最小过渡、backend 双轴矩阵；v3.20 Python 对照终审：生命周期动词回归（sleep/wake）、machine 参数退场、控制面重启对账、sudo 管道注记、file 族底层特性三抄（原子写/归一化/敏感路径警告）；v3.21 scheme 再审：sleep/wake 移除（上下文税，随配额执行器 P1 回归）、image_list 补缺、machine 参数回归（P0 含 ssh——注册走配置声明）、policy/snapshot/set_default 挪 P2 + machine_list 并入 status + machine_connect 条件触发；v3.22 族重排：docker 专属面归位（container 族 4 工具以被操作物命名）、resource_inspect 并入 sense 族、companion 远程操控预留撤销；v3.23 ssh 连接自愈：ControlMaster 三件套 + 僵尸往返探测 + 会话卫生（§10.0.1，AD-028）；v3.24 P0 收口：收编所有权证据（workdir 门）、捎带事件游标（每事件一次）、身份分层（tenant:exec_env:name，名字是资产地址）（AD-029）；v3.25 所有权归位：**数据库是"我们管什么"的唯一记录**——创建先写意图（write-ahead）、对账不再收编（daemon-only = 他物，只报不动）、镜像进库（status 可全量回答）（AD-030）；v3.26 status 结构分层：集合用按名键控 map、`default` 是指针不是同级清单、网络地址入面（env 的 IP/DNS + machine 的 host:port）、machine 状态取真值（不再写死 connected）（AD-031）；v3.27 载荷按轴命名：status 用 `docker` / `ssh` 键（部署轴）而非抽象类目 `envs` / `machines`，配置侧机器声明加 `kind`（默认 ssh）（AD-032）；v3.28 浅查/深查分工：status 只留"动手当下要用的"（status/image/workdir/network），身份与出处（id/backend/created_at/tags）下沉到 resource_inspect（AD-033）；v3.29 拆除提速：容器 PID 1 改为处理 SIGTERM（`sleep infinity` 忽略信号 → 每次 stop 等满 60s 优雅窗口），测试套件 372s → 9s（AD-034）；v3.30 持久会话 + 搜索引擎化：shell_new/remove/list 三工具 + shell_exec 会话路由（marker 分帧，无 PTY）、file_search 走目标机 rg→grep 兜底、async 句柄账本闭环（write-ahead + 死亡 hook）（AD-035）；v3.31 companion 落地：sandboxd-server 二进制 + pkg/protocol 契约 + supervisor 账本 + companion client mode 翻转 + 文件协议化 + L5 reattach（AD-036）；v3.32 windows 收口：回环 TCP 传输（内核自动端口 + ssh -W 原生桥，nc 依赖移除）+ Job Object 进程模型（Git Bash sh 包装，孤儿防护）+ windows/amd64 进矩阵（AD-037）；v3.33 单引擎双视图：宿主直写轨道废除（文件操作全走 exec/协议，container_build 上下文 CopyFromContainer 拉取）+ §13.1 改语义（work_home 双视图按消费者分工：sandboxd 本地 os.* / docker bind source，WorkdirFor 展示用宿主视图）（AD-038）；v3.33 裁定：shell_exec 无隐式默认会话（smp-parity 有意豁免，持久状态 = 显式 shell_new + shell_id，description 携带 recipe）（AD-039）；v3.34 身体模式：container_create mode=image——Dockerfile 的 CMD/ENTRYPOINT 即身体（exec 载体保持默认），exec 三入口 WorkingDir 钉死 /workspace，PID-1 信号纪律归镜像作者（AD-040）；v3.35 空闲生命周期：会话空闲 TTL（busy 免疫、回收即消失）+ 机器空闲断开（守卫链 + status 永不唤醒 + companion Park 硬状态）+ machine_connect/disconnect 工具（19→21）+ 透明惰性重连（AD-041）；v3.36+ 运行时裁定链见各节内"修订"条目（㊰–㊸：单连接/机器级守卫/
  全称词表/换代清扫/热移除冻结/一次性通知/reaper 2s/is-not-running/
  假死 oracle 三连拔/钩子构造期接线）
> 依据：云厂商资源管理哲学（AWS/Azure/GCP/阿里云/腾讯云收敛）+ Agent 执行场景分析
> 核心哲学：
> 1. **第一性 = 赋能操作**：给 AI 身体（执行环境）和手（操作原语），让 AI 像人一样操作现实
> 2. **能力释放 + 自愈兜底**：不拦命令（拦截 = 废了手）；恢复优先是为**防止自我崩溃**（自愈），非防外敌
> 3. 一切皆资源，治理统一，操作分化（capability 声明）
> 4. 控制面/数据面分离
> 5. 执行环境不可变（update = 重建，与回滚天然一致）
> 6. 恢复按"状态可重建成本"分层：快照 / 版本化 / 注入
> 7. 凭证最小暴露：永不落快照、结构上不存在 read
> 8. 审计 = 复盘工具（Agent 自省），不仅是合规记录
> 9. 配额 = 保活机制（防单任务饿死系统），非能力限制

## 0. 第一性：AI 操作现实的支点

本项目的意义 = 作为 **AI 操作现实的支点**。给 AI 一个**身体**（执行环境——可存在、
可操作、可自愈）和**手**（操作原语——shell/file/container），让 AI 像人一样在
各平台开发、操作系统。

- **支点**：AI 作用于现实的着力点。支点本身不多做，但它让 AI 的能力有了施展之处
- **身体**：exec_env —— 可操作、可恢复、可审计的躯壳
- **手**：capability —— 操作原语，每只手诚实声明它能做什么（容器有 shell、物理机无快照）
- **恢复与安全是次优先级**：本质是为更好更安全地操作、**防止自我崩溃**（自愈），
  不是为了隔离/防御——那属于"沙箱"框架的命题，不是本项目的
- **心智归 Agent（AD-008）**：进程管理、睡眠/唤醒、自状态文档由 Agent 自主决定——
  平台只管身体的持久性与事实，不替 Agent 记忆、不替 Agent 决策

> 与"沙箱"的关系：传统 sandbox = 拦截、限制（笼子，防外敌）。本项目不用这个框架——
> 身体框架下，Agent 是**主体**而非威胁，安全命题是"自愈"而非"防御"。
> 仓库名 `agent-sandbox` 保留（生态语境准确：E2B/Daytona 同义）；品牌名另定（见内部文档）。

## 1. 总体分层

```
控制面（MCP API + 资源模型 + 治理）→ 编排层（生命周期/恢复/归属）→ 数据面（本地执行器 / 远程伴生服务）
                                                                        ↑ 协议对话（§10.0）
```

- 控制面/数据面分离：Agent 只见资源模型，不见底层实现
- 编排层承载跨资源治理：恢复调度、配额、任务归属
- 数据面只做执行 + 上报（结果、指标、状态事件）；远程目标由伴生服务（Go 静态
  二进制）承载数据面语义——本地/远端同构程序，协议对话而非隧道透传（§10.0）

## 2. 资源模型

### 2.1 资源标识

```
resource_id = "{tenant}:{type}:{name}"
例: hu:exec_env:rnaseq-worker-01 / hu:policy:net-default / hu:credential:db-password / hu:snapshot:before-deg
```

### 2.2 资源类型注册表（P0 仅 exec_env 有消费者；"一切皆资源"统一在数据层——
注册表/ID 语法/审计——不在动词层；P1 起 policy 等以兄弟工具分化，见 AD-022）

| type | capabilities | 生命周期 | 恢复机制 | 阶段 |
|---|---|---|---|---|
| exec_env | shell/files（capability = 平台原语，见 §10） | 运行面状态机 | wake/同名重建/workdir 不变量 | **P0** |
| policy | rule 读改写 | 配置版本化 | 版本化回滚 | P1 |
| credential | inject/recycle | 注入↔回收 | 重新注入 | P2 |
| snapshot | 只读元数据 | 创建→保留→轮转 | —（本身即恢复手段） | P1 |

### 2.3 元数据（共享）

```yaml
resource_id, type, capabilities, backend, status,
tags: {tenant, project, purpose},
created_at, owner(任务标识，客户端语义)
```

limits（cpu/memory/pids）属于 exec_env 的创建规格（ExecEnvSpec，不可变），
不在共享元数据层——policy/quota 类资源没有 limits 语义。

## 3. 生命周期状态机

### 3.1 执行环境（运行面）

```
created → starting → running → stopping → stopped → removing → removed
                     └→ error（超时/失败，可重试或重建）
```
- 迁移幂等（重复调用同状态）
- 超时驱动：starting 30s / stopping 60s
- **睡眠/唤醒（AD-008 哲学保留，工具面 P1 回归 AD-026）**：sleep = graceful stop
  （stopped，容器可写层保留，文件系统原样）；wake = start **续用**（非重建，进程不
  复活）——比同名重建（自愈）便宜的日常续用通道。P0 无配额执行器（睡眠省执行时长
  无消费者）且 ssh 物理机无"睡机器"语义（docker backend 专属）——动词随配额执行器
  P1 回归；P0 生命周期迁移由平台内部驱动（docker backend 自愈重建走 stop 路径）
- **唤醒失败降级链**：容器丢失（宿主重启/docker prune）→ wake 报错 → 自动走重建链
  （标准镜像 + workdir 不变量自动重挂 + 自状态文档仍在（MCP 直连，见 §4.1）——降级不失忆）
- 策略时限默认仅计 running（睡眠不烧执行时长，占磁盘；磁盘配额 P1）
- 无 update：改镜像 = 同名重建（不可变基础设施，见 §7.2 自愈语义）
- **并发仲裁（P0 必需）**：每个 exec_env 持有编排层互斥锁——同一时刻只允许一个生命周期
  迁移或自愈重建在途；第二个操作立即拒绝（409 conflict，非排队）。自愈重建（remove +
  同名 create）视为一个临界区。锁随 removed 释放；error 状态持有锁直到显式重建
- **控制面重启对账（reconcile，v3.20——继承 sandbox-mcp _reattach_existing）**：
  sandboxd 重启 ≠ 身体丢失——容器还在 daemon 里跑，注册表有记录，缺的只是桥接。
  启动时对账：SQLite 注册表 × daemon 实际容器逐个比对——① 双方在 → 重新接管
  （重建句柄桥，状态从容器事实校准）；② 注册表有/daemon 无 → 标 error（走唤醒
  降级链/自愈）；③ daemon 有/注册表无 → **不是我们的**（注册表是我们管什么的唯一
  记录：创建时先写意图再落容器，中间崩溃留下的是我们的行，不是无主的容器；
  无行的 daemon 容器 = 共享 daemon 上的他物，只报告、不认领、不删除）。
  对账是幂等只读 + 必要的状态修正，永不销毁 workdir
  （v3.25，AD-030：**取消收编**——v3.24 的 workdir 证据门是补丁（仍需"猜"谁是我们的），
  用户裁示"数据库记了就完事"：注册表是权威，收编机制整体退役）

### 3.2 配置（版本化）
```
created(v1) → modified(v2) → ... → revert(v1) 生成新版本
```
### 3.3 凭证

```
injected → active → recycled（任务结束）/ expired（超时兜底）
```

- expired = 防泄漏兜底：注入后任务死亡无人回收时，平台强制失效。TTL 与任务时限
  **同钟**（累计 running，不含睡眠）——墙钟会让睡眠期间凭证悄悄过期，wake 后撞上
  失效的手。凭证是次要优先级（赋能第一）：此机制 P1 落地，P0 只留状态常量

## 4. 控制面工具清单（MCP）

**P0（21 个工具 / 7 族，全部有真实消费者；description 直接写全使用说明——工具面
已薄到无需渐进发现，env 元工具出局 AD-023。machine 注册走 sandbox.yaml 配置声明
（零专用工具，Python 版同构）；machine_connect/disconnect 随 AD-041 进 P0）**：

**container 族（4）**——容器的一生（**docker backend 专属**，AD-027：ssh machine 上
调用返回 ErrUnsupported——capability 未声明；名字以被操作物命名，backend 是实现细节）：
container_create(name, {image?, tags?})            —— 造容器/同名自愈（见 §7.2）
container_remove(id?, {purge?=false})              —— 移除（默认保留 workdir，purge 才删）
container_build(tag, {dockerfile?})                —— 声明→标准镜像（见 §7.4）
container_images()                                 —— 可用镜像清单（create/build 的选型依据）

**shell 族（3）**：
shell_exec(cmd, {shell_id?, machine?, timeout?=60, async?=false})   —— 双模式执行（见 §4.2）
shell_new / shell_remove                           —— 会话管理（复用 cd/venv 状态用；shell_list 已被 status 的 shells 键吸收，D-34）

**async 族（3）**——句柄账本观察 / 处置面：
async_list({state?})                               —— 列出 async 产物（默认 live-only：running + 一次性通知；state:"all" 恢复终态窗口 50 + terminal_truncated）
async_read(handle_id)                              —— 读一个句柄的捕获尾（64-hex docker / cp- companion / bld- 构建 / shell:<id> 会话伪行）
async_kill(handle_id)                              —— 严格分派处置（docker TERM→KILL / companion job-tree / shell:* 拒用 shell_remove / bld-* 非进程拒绝 / already_dead 幂等 / not_found）

**machine 族（2，AD-041）**：
machine_connect(machine)                           —— 显式重连 / 预热（unpark + 重建传输）
machine_disconnect(machine)                        —— 显式断开（busy 也可切；thin master exit / companion park）

**file 族（4，探取型）**：
file_read / file_write / file_patch / file_search  —— 结构化文件操作（原子写 + 编码归一化 + 敏感路径警告；file_read 对 PNG/JPEG/GIF/WebP 按魔数嗅探返回 MCP image 内容块 + 元数据文本块，其它已知图片格式给转换建议，其余二进制仍按 D-08 拒绝；上限 limits.media_max_bytes 默认 8MB）

**sense 族（3，只读观察：全景/回放/单查）**：
status()                                           —— 本体感觉快照（见 §4.3）
events(after_seq)                                  —— 事件流回放（见 §4.4）
resource_inspect(id?)                              —— 单资源深查（缺省 = 默认 env）

**memory 族（2）**：
state_get() / state_put(doc)                       —— 记忆文档（单文档无键，见 §4.1）

**P1**：lifecycle 睡眠动词（env_sleep/env_wake——随配额执行器回归，docker backend
专属语义，AD-026 移除记录）；commit 快照评估（machine_connect/disconnect 已随
AD-041 进 P0；伴生服务模式已落地，proto 1.3.0）
**P2**：policy_set / policy_get / policy_versions（网络策略，随多租户治理）；
snapshot_*（workdir 轴，随多 backend）；credential_inject / credential_recycle
（无 read，见 §9）；metrics；vm/k8s backend

### 4.0 跟随式默认（走到哪，停到哪）

```
切换（驻留型）：container_create / shell_exec / shell_new（显式带 machine 参数时切 machine 默认）
不切（探取型）：file_* 全族、resource_inspect——拿一下东西不算换工作台
初始：首个 container_create；确认：status.default（唯一确认源）
省略 machine/env 参数 = 打默认
description 注明规则与漂移性（"默认 = 你最后一次驻留操作的目标，status 可确认"）
```

### 4.0.1 sudo/提权注记（v3.20，AD-020 的用户侧兑现）

ssh 场景提权不依赖 PTY 交互（Python 版从未解决 PTY 答 prompt，Windows UAC 根本不可
PTY 驱动）——shell_exec description 携带指引：

```
需要 stdin 的程序用管道预先喂：echo 'PW' | sudo -S apt install foo
多次提权先缓存凭证：echo 'PW' | sudo -S -v && sudo cmd1 && sudo cmd2
（sudo timestamp 默认 15min）管道来自 bash 内建，不进 ps 明文；密码属
Agent 自建凭证（userland，AD-013），平台审计不承诺脱敏
```

### 4.0.2 Windows 原生 exe 编码边界（2026-12-16，win-build 实测定案·二次修订）

**数据层无损坏**：git for Windows 收到 UTF-16 argv 后内部正确转 UTF-8 存储。
win-build 字节级实测（对象原始字节经 `cmd /c` 重定向采集）：PS argv、
cmd /c 转发、`CreateProcessW` 直连、`-F` 读 UTF-8 文件，四个通道的
`git commit -m "中文"` 对象库字节全部为干净 UTF-8。早期"对象库存 `?`"
的判定系读回方法缺陷（`git log` 输出经 PowerShell 字符串管道时按控制台
代码页 GBK 解码，未映射字节变 `?`——污染发生在观察链，不在数据链）。
初版矩阵作废，以此为准。

**唯一的真实边界是显示层**：原生 exe 往管道输出 UTF-8 字节，PowerShell
用 `[Console]::OutputEncoding`（GBK 936）解码成字符串——`git log` 中文
显示乱码，字节本身完好。设置 OutputEncoding 无法修复（解码发生在
PowerShell 捕获原生 stdout 的固定路径上）。

Agent 操作指引（Windows 机器）：
- 含非 ASCII 的 commit 消息**直接提交即可**，数据无损；唯一注意：
  消息文件用无 BOM UTF-8（`Set-Content -Encoding UTF8` 在 PS 5.1 带
  BOM，`git -F` 会把 BOM 存进消息——用 `[IO.File]::WriteAllText` 或
  file_write 通道）
- 查看原生 exe 的非 ASCII 输出：重定向到文件（`cmd /c "git log > f.txt"`
  或 `Out-File -Encoding UTF8`）再 `file_read`——字节是干净的，只绕开
  显示层解码
- ASCII 命令与输出不受任何影响

### 4.1 自状态文档（Agent 的记忆，AD-008）

**记录的是手的状态，不是 workdir 的状态**。workdir 是 Agent 随时切换、可多开的视角
（对人：打开一个文件夹就是一个 workdir；对 Agent 同理）——不是本体的锚点。状态文档
记录 Agent **握持的手 = 当前连接的机器/容器集合**（在此容器跑测试、在那台远程机
部署……）。

载体：**MCP 直连**（`state_get` / `state_put`），平台侧持久化（SQLite，**单文档**）。
不落 workdir——workdir 换了文档不换；wake 一发生即可读，无需等 workdir 重挂。

**单文档，无键（v3.10 终态）**：这个实例的记忆就这一份——记事本本来就是一本，不是
一堆散页。`state_get()` / `state_put(doc)` 无键无参，锚点 = 实例本身（零信息量，忘不了）。
（演进：v3.9 匿名 KV → v3.10 单文档。KV 的两个死穴——多 key 无真实需求（单机单用户
没有分文档场景，违反 AD-004；文档内自由分节即可）；key 遗忘 = 自指死锁（记忆的锚点
存在记忆里，忘 key 即失忆，`state_list` 也救不了——平台不解释键认不出主记忆）。
**锚点必须零信息量**：实例物理身份 > 客户端记的字符串。）

- **首次 = 空白纸即引导（v3.10）**：`state_get()` 在文档从未写过时返回空白模板
  （含一句"活体事实调 status"、勿存秘密警告）。**不携带 env 清单/网络位置等会腐烂的
  事实**（v3.5-3.7 曾计划播种全量身体事实，但平台承诺不改写文档 ⇒ 播种即过时；
  活体事实改由 status 实时供给，见 §4.3）
- **维护**：Agent 自己读、自己写——记任务上下文、哪些进程应该在跑、下一步计划；
  这是唤醒后自我定位的依据
- **边界：自叙记忆 ≠ 治理真相**。文档可以记错、可以过时；治理真相在 status / 审计
  事件流 / `resource_inspect` 实时查询。平台不校验文档内容（否则它就成了第二个需要审计
  的对象）
- **秘密卫生（诚实条款）**：文档是明文存储且平台不校验——引导警告"勿存秘密"；
  凭证走注入/回收通道，不走记忆通道（次要优先级但一致性要保）
- **唤醒闭环 = 感觉 + 记忆对账（v3.8）**：wake → status（身体真况）+ state_get
  （我的记忆）→ 对账差异（记忆里该跑的进程 status 里是 dead？）→ 修正决策（重启）
  → 干活。如同人睡醒：先感觉身体，再回忆计划，不符则修正

### 4.3 status（本体感觉：一次调用看全身，v3.8 新增）

**只读聚合，零新状态**：从注册表/句柄表/策略引擎实时计算，无独立存储、无写路径。

返回：**结构分层**（v3.26，AD-031）——集合与指针不同层：

```
{
  "docker":  { "<name>": { status, image, workdir, network{name,ip,dns} } },
  "ssh":     { "<name>": { state, address, os } },
  "default": "<name>",          // 指针：docker 里某一项的名字，不是第三张清单
  "_events": [ ... ]            // 捎带（游标去重）
}
```

- **浅查 / 深查分工**（v3.28，AD-033）：status 只回答"当下动手要用的"——身体活着吗、
  什么镜像、文件在哪、别人怎么找到它；**身份与出处**（id/tenant、backend、
  created_at、tags、owner）属深查，归 `resource_inspect`：
  `{ id, name, type, backend, status, image, workdir, created_at, tags?, owner?, network }`
  ——全景不重复单资源细节，Agent 按需再深查一次（§4.3 分工：先 status 后按需 inspect）

- **键 = 部署轴**（v3.27，AD-032）：载荷报的是**这台实例实际部署了什么轴**，
  不是抽象类目——`docker` 是 docker 身体，`ssh` 是可达的 ssh 目标；将来 k8s/vm
  轴落地时各加自己的键（`k8s: {...}`），而不是把 docker/ssh 撑成杂物袋。
  配置侧保持声明的通用性（`machines:` + `kind:`，默认 ssh）——k8s 集群也是 machine，
  只是另一个轴

- **集合 = 按名键控 map**：envs / machines 各自的键就是资产地址（名字）——Agent 按名
  直取，不必扫数组；类型上（object）即与 `default`（标量指针）区分开，不再是"三张
  平级清单"
- **指针单值**：`default` 只指向 envs 中的一项（跟随式默认的唯一确认源，§4.0）
- **网络地址**：env 行带 `network{name,ip,dns}`（docker bridge 上的地址，容器名即
  DNS 名，§13.2）；machine 行带 `address`（host:port）+ `os`
- **状态诚实**：machine 的 `state` 取真实连接态（connected/disconnected/
  reconnecting），连接失败不得报 connected
- 其余事实（进程句柄 alive/dead、capability、凭证在场元数据（非值）、网络位置
  内网|外网）随实现逐项入面；machines 不设专门工具（v3.21 AD-026）——status 全景已含

- 与 §4.1 分工：**status = 本体感觉（永远真，平台算）**，**state doc = 记忆（可过时，
  Agent 写）**——status 是 state doc 的活体校准源
- 与 `resource_inspect` 关系：inspect = 单资源深查；status = 实例全景浅查。
  Agent 日常先 status 后按需 inspect，一次调用免多次往返
- 作用域：P0 单用户单实例 = 全实例即全景；P2 治理身份（§11 三层 Subject）落地时
  按 Subject 过滤——治理元数据不等于会话管理，届时也不引入 session 概念
- **唤醒降级链不失忆**：容器丢失走重建时，状态文档在平台侧 SQLite 键值存续——
  身体可以换，记忆不丢（比 v3.5 的 workdir 方案更早可用：先有感觉，再有身体）

### 4.2 shell_exec 双模式（v3.19 终态；v3.33 补默认会话裁定）

**阻塞模式（async=false，默认）**：发命令、等到底、拿结果。
- shell_id 有 = 会话内跑（复用 cd/venv）；无 = 一次性 shell
- **无隐式默认会话（v3.33 裁定，AD-039）**：不带 shell_id 的调用永远是一次性
  exec——与 Python 前作（sandbox-mcp 隐式 per-machine 默认会话）**刻意不齐**。
  持久状态的 recipe 是显式的：先 `shell_new`，之后每次调用带 `shell_id`
  （`cd` / `source venv` 的状态留在会话里）。description 携带此指引
- timeout 默认 60s；到点 = 杀进程组 → 返回 `{exit_reason:"timeout", 部分输出}`
  （确定性事实，不挂死；想跑更久 = async，语义自洽）
- 返回 `{exit_code, output(合并流，上限截断留尾), duration}`
- 输出**在返回值里**（同步）；无转 waiting 态、无轮询、无缓冲——阻塞执行就该笨

**异步模式（async=true）**：立即返回，进程后台跑，活过 shell 会话。
- **拒绝 shell_id**（错误提示）——async 一律新 bash，命令须自足
  （要环境就写进命令行：`cd /app && source .venv/bin/activate && exec npm start > server.log 2>&1`）
- 实现（linux）：`bash -c "exec " + cmd` + `SysProcAttr{Setsid: true}`——bash exec
  变身使 `Process.Pid` 精确 = 命令自身 pid；setsid 使其自成进程组
- 死活判定 = **内核收尸**（`cmd.Wait()` goroutine，非轮询探活——pid 复用风险为零，
  退出瞬间事件递送）→ 死亡事件进审计流 → 捎带送达
- 返回 `{handle_id, pgid, state:"running"}`；输出 Agent 自管重定向（异步输出落文件）
- 杀：Agent `shell_exec("kill -- -<pgid>")`（userland 命令，平台不造 signal 工具）

**句柄账本（数据，非工具）**：`handle → {pgid, cmd, state, exit_reason, env_id}`
持久化 SQLite（控制面重启不丢）；容器停止 → 全组标 dead（不静默清理）；
捎带与 status 只读消费。~~process_list/logs/signal~~ 已砍（AD-020）：观察干预归
shell（tail/ps/kill），"我起了什么"归 state doc。

**OS 分叉的内部化**：进程组 kill（linux pgid / windows taskkill /T）、setsid 语义、
shell 方言差异——全部是**伴生服务的内部实现分支**，协议层统一暴露
`exec/kill(handle)/wait` 语义，OS 无关（P1 伴生兑现；P0 ssh 瘦模式见 §10.0 分级）。

### 4.4 身体事件流——拉模式订阅，平台不向 Agent 脑内推消息（v3.15，AD-017）

**问题**：MCP 工具面原为纯拉（轮询 status），Agent 对"进程死了/env 崩了/
断线了"的感知延迟 = 轮询间隔，长任务需自起轮询循环。MCP 协议虽有 server → client
notification 能力，但**客户端支持度参差**（推了可能无人收），且推送的接收方是 Agent
的 context window——推 10 条通知 = 往上下文塞 10 条消息，打扰权应留在 Agent 手里。

**决策：拉模式订阅（events 增量游标 + 长操作阻塞等待），零协议依赖**：

| 机制 | 语义 | 已验证先例 |
|---|---|---|
| `events(after_seq)` | audit 流窄化视图（身体相关事件：进程死亡/env 状态迁移/断线重连），`after_seq` 增量拉取 = 游标订阅，一次调用拿到"自上次以来发生了什么"（省略/0 = TAIL：最新 200 条；追平无新事件时回显调用方 cursor、不前进——2026-12-25） | audit_query（已设计）+ sandbox-mcp `audit_query`（已上线） |

- **不新增事件源**：events 读的就是 §6 审计流（P0 四类事件天然覆盖），只是给 Agent
  一个窄化的增量读通道——审计是治理真相，events 是身体的感官回放
- **与 MCP 原生 notification 的关系**：不使用。MCP resources/subscribe 生态未成熟，
  推送打扰不可控；若未来客户端生态普遍支持且出现真实需求，再评估（与 §12 WebSocket
  同一批）
- **与"心智归 Agent"一致**：平台不往 Agent 脑内塞消息；Agent 决定何时看，一看即得
  （感知权 = 拉模式；心智主权 = 不被打扰）

**description 内嵌拉取指引（v3.16）**——四家客户端源码实证（opencode/dsh/hermes/
Claude Desktop）后确认：唯一被普遍消费的通知通道是 `tools/list_changed`，其余通知
类型无处理器/stub/静默丢弃。与其适配各运行时的通知路径，不如利用 MCP 协议的
**100% 可达面**：工具 description 必然注入模型上下文——把拉取习惯写进状态敏感工具
的 description，等于把"订阅"编码进 Agent 的本能，零基础设施、全客户端一致。

- **只写状态敏感工具**（不烧不必要的 token）：`shell_*` / `file_*`（machine 可能
  断线）、`state_get`（唤醒后第一个调用，配对 events）
- **description 模板**（一行，中英随实现）：`Before operating, check events(after_seq)
  for body changes since your last check (process death, disconnection, state
  transitions).`
- **与错误内嵌指引互补**：description 负责"事前习惯"（主动拉），错误 hint 负责
  "事中发现"（v3.14 L3 立即失败错误已内嵌 reconnect 指引）——两面合成完整感知路径
- **模型依从性诚实条款**：description 指引不保证 100% 依从（instruction following
  中等敏感）——它提高拉取概率但不担保；可靠性兜底仍是 L3 立即失败 + shell_exec 阻塞语义（等待即感知），
  指引是增强不是依赖
- **token 成本边界**：只在 4 类状态敏感工具加一行（约 +40 tokens/工具面），不全量
  加（11 工具全加 = 行为与上下文双重浪费）

**响应捎带通知（piggyback，v3.17）——感知的终态**：Agent 调用任何 MCP 工具时，
服务端在**响应里附带**滞留的身体事件（自上次投递以来的进程死亡/状态迁移/断线重连）。
拉取动作被吸收进既有调用——Agent 零新增成本、零协议依赖、全客户端一致（工具响应
是第二个 100% 可达面，第一个是 description）。

| 通道 | 语义 | 游标 |
|---|---|---|
| 响应捎带（自动） | 每次工具响应附带 pending events（无则省略字段 = 零开销） | 平台内维护**投递水位**（delivery watermark），Agent 无需传参；语义 = **每事件每会话只投递一次**（已投递的不重放，v3.24，AD-029：v3.17 原表述"附带滞留事件"未定义去重，实测按"最近 N 条"取会重放全部历史） |
| `events(after_seq)`（手动） | 显式拉取，可回看任意时点 | Agent 自管游标 |

- **水位是连接层状态，不是会话建模**：per-connection 的投递水位由传输事实维护
  （连接 = 传输事实，非心智概念，不违反 v3.9 边界）；P0 单客户端无并发问题
- **payload 防淹没**：积压事件 > N 条时压缩为摘要行 + 提示"events(after_seq) 看详情"
  ——单次响应不被事件流淹没，context window 不被撑爆
- **description 指引降级为辅助**（v3.16 → v3.17）：捎带保证"必然送达"，指引只服务
  "主动回看历史"场景——从"必须养成的习惯"降为"可选的深度查询入口"，description
  文案相应改写
- **打扰权不变**：仍是拉模式变体——拉取时机由 Agent 的调用节奏决定（它选择何时
  调工具），平台只是把"响应"这个必然存在的事实变厚了一点；Agent 不看就不占额外
  轮次，看了就即时知晓
- **三通道合成的感知栈**：捎带（必然、即时、零成本）→ shell_exec 阻塞返回（等待即感知，
  结果或超时确定送达）→ events 回看（任意时点）→ description 指引（主动习惯）。
  可靠性不再依赖任何单一通道的依从性

## 5. 权限与策略模型

```
策略 = 主体 × 资源 × 动作 × 条件
主体: tenant → task → agent session（三层）
默认放行 + 显式收紧（recovery-first 兼容）；default deny 仅用于 credential_read 结构性禁用
```

## 6. 审计子系统

事件模型：{id, ts, tenant, subject, resource_id, action, outcome, duration_ms, detail(脱敏)}
类型（按引入阶段分组，勿预建无消费者的事件类型）：
- P0：tool_call / resource_created / **resource_recreated**（自愈语义标记）/
  resource_removed / error
- P1：snapshot_created / snapshot_restored / policy_change / policy_blocked
- P2：network_decision / credential_injected / credential_recycled（file_op 归入
  tool_call 的 detail，不单列——文件操作经 shell/file 工具即 tool_call）
脱敏：秘密值存 sha256 指纹，明文永不落库
用途：Agent 复盘（自省决策链）、任务失败定位、安全追溯

## 7. 快照子系统

### 7.0 两轴恢复模型（env / workdir 正交）

exec_env 的可恢复状态拆为两个**正交轴**，各有独立快照流与保留策略：

```
exec_env
├── env 态（镜像层 + 容器层/VM 磁盘） → env 恢复：wake 续用（日常）+ 标准镜像重建（兜底）
└── workdir（/workspace 挂载卷）      → workdir 快照（文件级，去重存储）
```

**env 恢复策略（v3.7 简化）——声明式真相，命令式快照暂缓**：

| 恢复通道 | 机制 | 时机 | 代价 |
|---|---|---|---|
| wake 续用（日常） | start 复用容器可写层（非重建，进程不复活） | 环境没坏，只是睡醒 | 最便宜，文件系统原样 |
| 标准镜像重建（兜底） | 从 Dockerfile 构建的标准镜像 `run` | 环境坏了 / 容器丢失 | 快（镜像缓存）、可复现、可审计 |
| commit 快照（暂缓） | 先 stop 再 commit → run from tag | P1 评估：增量状态频繁且不值得 Docker 化时 | 慢、不可复现、独立快照流复杂度 |

- **增量状态的正向工作流 = 写进 Dockerfile**：Agent 装了镜像之外的依赖且需要保留，
  修正声明（Dockerfile）而非快照运行时——环境的**声明式真相**在 Dockerfile，
  与"执行环境不可变"哲学一致
- **时间宽容**：恢复的正确性优先于速度，NFR-1 的自愈重建延迟只约束"标准镜像重建"
  路径（见 §15）

**workdir 不变量（v3.19 升格，自愈的机制基础）**：

```
workdir = f(work_home, env_name)      —— 名字即地址
```

- 宿主机路径由 env 名派生（`work_home/<name>/` → 容器 `/workspace`，唯一 bind-mount）
- **同名 create = 同一工作现场**：容器实例可生可灭，目录随名字永续——恢复不是动作，
  是命名系统的副作用
- remove 默认保留目录（purge 才删）——名字是资产的地址，不是实例的属性
- **三角色同 inode**：Agent（容器内 /workspace）、sandboxd（daemon 本地视图，
  volume 挂载点 work_home/<name>）、daemon（宿主视图 work_home_host/<name>）
  各用自己的名字指同一份文件——bind-mount 是唯一保证三视图同 inode 的机制
  （overlay 无稳定翻译）——**workdir 是容器世界与宿主机世界之间唯一的确定桥**；
  container_build 的路径校验（§7.4）由此而来
- 跨节点约束（P2）：docker volume 本机绑定；多节点时 workdir 后端换网络卷，P0 单机无此问题

两轴恢复矩阵（v3.19 语义更新）：

| 故障模式 | 恢复动作 | 机制 |
|---|---|---|
| 环境坏、数据好（最常见） | remove + 同名 create（自愈），workdir 不变量自动保留 | 标准镜像 + 不变量 |
| 数据坏、环境好 | workdir 快照恢复（P1）/ git 检出 | workdir 快照轴 |
| 都坏 | 自愈 + workdir 快照恢复 | 上两者组合 |

**恢复边界 = 本地态**（哲学条款）：恢复只覆盖本地状态（容器层/文件系统/工作目录）。
对外部世界的副作用——服务端状态（会话/账号/风控）、支付、git push——结构性不可恢复，
其可观测性与管控由审计（network_decision / audit_query）与网络策略承担。
docker 沙箱同理（外部交互占比小而已）。

### 7.1 模型（P1——随 workdir 快照轴落地，P0 无快照存储）

> v3.13 标注：env commit 快照已裁（AD-009）、baseline = 镜像引用（零存储）、
> workdir 快照轴 P1——P0 没有任何快照存储，本节是 P1 的设计留档。

{id, resource_id, name, created_at, type: manual|auto, scope: workdir, size_bytes, backend_specific, status}

- ~~scope=full / full_pair_id~~（降 P1+ 评估：env 轴快照不存在后"成对打"结构上不可能，
  仅当 env commit 快照 P1 回归且出现真实需求时重启——勿增实体）
- ~~type: baseline~~（baseline := 标准镜像引用，不是快照记录，见 §7.3）
- ~~excluded: credential_ids~~（凭证 P2；workdir 永不在 env 快照内的约束保留）

### 7.2 自愈 = 同名重建（v3.19，revert 工具出局 AD-021）

**revert 之死**：其全部实质承诺已由两个更基础的结构兑现——
① **workdir 不变量**（§7.0）：`workdir = f(work_home, env_name)`，名字即地址，
重建自动回到工作现场；② **注册表 name 键控**：同名 create = 同一身份复活（审计连续）。

**身份记法（v3.24，AD-029）**：资源 ID 统一为 `tenant:exec_env:name`
（例 `default:exec_env:dev-2`）——**tenant 是控制面的一层，backend 不得另造一层**
（曾在 backend 造 `local:`、控制面造 `default:`，双份身份 = 注册表查不到 = 撞名）；
工具层同时接受**裸名字**（`dev-2`）与全 ID，内部统一解析为 canonical ID——
名字是资产的地址，Agent 手里只有名字。
剩余差异仅为审计事件类型（`resource_recreated`），不值一个独立工具 + 五步流程 + 补偿链章节。

**自愈流程（Agent 视角两步）**：

```
1. container_remove("dev-2")       （或它已处于 error 态）
2. container_create(name="dev-2", image=<版本>)   —— 同名！
   → workdir 自动 = work_home/dev-2/   （不变量保证，目录还在原地）
   → 身份延续（键控）、审计标记 resource_recreated（自愈语义）
```

一句话给 Agent：**拆了重搭，东西还在原地；换镜像版本 = 拆了重搭时给新镜像**。

**实现内部（平台侧，Agent 不可见）**：create 同名命中已存在记录 → 复活路径
（跳过重复注册、审计标 recreated、锁临界区覆盖 kill-旧容器 + run-新容器）。

**失败处理（原补偿链的归宿）**：重建失败重试一次 → 仍失败 → 环境标 error，
保留 workdir（不变量下结构上不可能被销毁）供人工排查。error 态锁保持到显式重建。

### 7.3 策略（按可重建成本分层保留）

| scope | 存储 | 保留 | 触发 |
|---|---|---|---|
| env | 标准镜像（Dockerfile） | 标准镜像由 Dockerfile 版本管 | 手动 snapshot 调用（env 轴快照暂缓，见下） |
| workdir | 文件级去重（chunk hash） | N=20 轮转（便宜可高频） | 手动 + git 仓库可选 auto-stash（P1 优化） |
| ~~full~~ | ~~env+workdir 成对~~ | — | ~~已砍（v3.13）——env 轴快照不存在后"成对"结构上不可能~~ |

**baseline := 标准镜像引用（v3.7 简化）**：标准镜像优先后，创建时 env == 标准镜像，
自动 baseline 的 commit 快照是零信息量复制——baseline 直接定义为标准镜像引用
（零拷贝零成本），自愈兜底 = 从标准镜像重建。
**commit 快照暂缓（v3.7 裁剪）**：引入独立快照流（stop/commit/tag/轮转）复杂度不匹配
当下收益——P0 的 env 轴恢复 = wake 续用 + 同名重建两档；Agent 在 env 内装了
镜像之外的增量依赖且需要保留时，正向工作流是**写进 Dockerfile → container_build（§7.4）**
（声明式真相），同名重建自然携带。commit 快照留作 P1 评估项。

### 7.4 container_build——声明式工作流的执行手（v3.19 新增）

**存在理由**：AD-007 说"增量状态的正向工作流 = 写进 Dockerfile"，但没有
"Dockerfile → 镜像"的工具，链路断一环——container_build 补上，标准镜像 =
container_build 产物，§7.3"标准镜像由 Dockerfile 版本管"由此有了执行机制。

```
container_build(tag, {dockerfile?="Dockerfile"})
  路径解析：dockerfile 相对默认 env 的 workdir
  约束：解析结果 ⊆ workdir —— 物理事实（上下文从目标容器拉取，
        workdir 之外的路径无容器内真值），非任意限制
  拒绝 inline content —— Dockerfile 必须是 workdir 里的文件（可审计）
  产物：该 env 的新标准镜像 → 下次同名重建的新基线
  错误：bad_path / dockerfile_missing / build_failed（附 daemon 输出尾部）
```

**声明式自愈闭环**：`file_write(Dockerfile) → container_build(tag) → remove + 同名
create(image=tag)`——改声明、造基线、拆重搭，三步换新身体不丢工作。

**实现注记（v3.33 修订——单引擎，无路径换算）**：构建上下文从目标容器经
CopyFromContainer 拉取（tar 流去掉 workspace/ 前缀喂 daemon），Dockerfile 在
workdir 的存在性检查走目标 exec——daemon 从不需要宿主路径上的任何 os.* 视角。
（v3.19 原设计的"平台换算宿主路径喂 daemon"已废除：换算函数只对"sandboxd 能
直接看见宿主文件系统"的裸机形态成立，容器化部署（§13.1）中它指向 daemon 容器
自己的 overlay——生产实锤的 written=true/durable=true 假阳性即源于此。）

## 8. 配置子系统（P1 起逐步引入）

网络策略（allow_domains/allow_cidr/deny_patterns，默认 deny 内网）——P1
命令策略（默认不拦任何命令——能力释放）——P0 结构存在（默认空），规则面 P1
限额定义（cpu/memory/pids/带宽——保活语义）——P1（随配额执行）
时限（任务最大时长）——P1（与凭证 expired 同钟机制）
全部走版本化恢复通道

## 9. 凭证子系统（P2 预留，P0 无消费者）

> v3.12 降级：逐层拆解后 P0/P1 无真实消费者——快照隔离的触发条件是**快照出境**
> （导出/跨机迁移/平台流转，P2）；无 read 的消费者是不信任 Agent 的多租户（P2）；
> recycle/expired 的消费者是长期任务轮换（P1尾~P2）。资源类型与状态常量保留
> （§2.2/§3.3），本节语义全部留档，代码随第一个真实消费者引入（AD-004）。

inject：读取 secret 源 → 注入环境 → 记录元数据（值脱敏）
recycle：清除环境变量 → 撤销 token → 状态 recycled
快照隔离（出境检疫）：快照离开平台边界（导出/迁移）前 detach 凭证，恢复后 re-inject
——本地快照不出境，无需检疫
边界：credential_read 结构上不存在

**Agent 自建凭证（v3.11 澄清）**：Agent 在环境内自己获取/创建的凭证
（`gh auth login` 的 token、自生成 ssh key）是 **userland 数据**——平台未经手
即不归平台通道管，结构性保证（无 read/不落平台快照）只覆盖平台注入物。存放按
生命周期意图自选：

| 意图 | 位置 | 语义 |
|---|---|---|
| 仅本次运行期 | env 层（容器文件系统） | 回滚即逝——本来就要临时 |
| 跨 env 重建存活 | workdir（资产轴） | 同名重建不丢（不变量），与代码同为资产 |
| 记住存在（非值） | 记忆文档记元数据（路径/用途/过期） | 秘密卫生条款覆盖 |

上交通道（P2 评估）：credential 资源已有 C/D（§2.2），可定义
`credential_register(value)` 让 Agent 把自建凭证上交平台通道，换取 recycle/
防泄漏兜底——语义预留不预建（AD-004）。平台不扫描 userland 内容来拦截自建
凭证（内容治理越界）；NFR-5 的承诺范围相应收窄为平台通道（见 §15）。

**MCP 入口认证（≠ 凭证子系统）**：凭证子系统是"Agent 用钥匙开环境的锁"，
入口认证是"谁的客户端能连上 sandboxd"——门锁不属于钥匙柜。P0 单机：unix socket
本机监听 = 天然门禁（无需 token）；HTTP 监听时要求 static token（sandbox.yaml
配置）。多租户认证是 P2 治理身份（§11）的范畴。

## 10. 数据面（Backend 契约）

**backend × OS 双轴矩阵（v3.19）**——backend = 传输/托管方式，OS = 目标系统，正交：

| | Linux | Windows | Android |
|---|---|---|---|
| **docker** | ✅ P0（本机容器） | ⚠️ P1 评估（Windows 容器/Docker Desktop） | ❌ 无原生 Docker |
| **ssh**（瘦模式过渡） | ✅ P0 | ✅ P0（最小过渡，见分级） | ⚠️ Termux 能跑非主流 |
| **companion**（伴生，终态） | ✅ P1 | ✅ P1（Go 跨编译，OS 差异内部化） | ✅ P1（**伴生架构的决定性用例**——瘦客户端在安卓不可用：无原生 Docker、shell 非标配） |
| vm/k8s | — | — | — P2 评估 |

```python
class Backend(ABC):
    capabilities: set[str]
    create/start/stop/remove
    exec(cmd, async?) / read_file / write_file
    kill(handle) / wait(handle)                      # OS 差异内部化（v3.19）
    snapshot(scope) / restore(ref)                   # P1（workdir 轴）
    metrics()                                        # P2
    health()                                         # 连接健康（v3.14）
```

### 10.0 远程伴生服务（remote companion，v3.14 架构第一公民）

**背景**：sandbox-mcp（Python 前身）的远程模式 = 瘦客户端——SSH 隧道透传 PTY，
所有健壮性逻辑（Windows 代码页、GBK 编码、PowerShell 管道模式无 Ctrl-C）都要本地端
逐平台适配，**异构在客户端这一端，永远追不完**。

**决策（vscode Remote-SSH 语义）**：连接远程时部署**伴生服务**——Go 静态自包含
二进制（一次编译，Linux/Windows/Android 直接运行），之后本地 sandboxd 与远端伴生服务做
**协议对话**而非隧道透传。健壮性由两端**同构程序**共同保证：编码/信号/PTY/进程
语义在协议层对齐，异构被伴生进程封装。

- **Go 静态二进制是采纳前提**：伴生服务必须"一次编译、scp 过去直接跑"——解释型
  语言（Python 需远端装解释器/依赖）不可行，这是本项目选择 Go 的架构级理由
- **会话与连接解耦（tmux 语义）**：shell/进程会话挂在伴生服务下、不挂在 SSH 连接上
  ——断线 = 遥控器没信号，远端会话存活；重连自动接管（见断线协议）
- **信任模型（默认半自动）**：伴生二进制 scp 至远端 + 打印启动命令，**人工确认执行**
  （部署常驻 daemon 信任门槛高）；全自动模式（vscode 式，连接即部署）为配置开关，
  默认关
- **功能继承声明**：PTY 持久会话、原子文件写、审计查询、敏感路径警告——继承
  sandbox-mcp v0.3 已验证设计，不重新发明

**瘦模式分级（P0 过渡，v3.19 修正）**——伴生未就绪时 ssh 是**最小过渡绳索**：

| 能力 | P0 瘦模式 | 说明 |
|---|---|---|
| connect + shell_exec 阻塞 | ✅ | 唯一核心承诺（Linux bash PTY / Windows PowerShell） |
| file_* | ✅ 完整 | 走 SFTP 子系统——字节流无编码问题 |
| **编码适配（代码页探测/GBK）** | ✅ **直接抄** | Python 版已有（encoding_utils + powershell_provider 语义）——代码债便宜就还 |
| **原子写 + UTF-8 LF no BOM 归一化 + 敏感路径警告** | ✅ **直接抄** | file_operations.py + safety.py 语义——纯函数孤立易移植，docker/ssh 两 backend 通用 |
| **sudo 提权** | ✅ 管道模式 | `echo PW \| sudo -S`（§4.0.1）——非交互，不依赖 PTY 答 prompt（Python 版也从未解决它） |
| **连接自愈（ControlMaster 语义 + 往返探测）** | ✅ 直接抄 + 加固 | Python 版 ControlMaster 三件套（见 §10.0.1）；Go 加固：往返探测防僵尸 master——比 Python 版的 `-O check` 多一步诚实 |
| async=true | ❌ 报错"unsupported, use companion (P1)" | 进程账本/收尸是架构缺口（无伴生无内核收尸），非代码量问题 |
| container_build | ❌ P1 伴生 | 需 daemon 的构建流式回传——瘦模式只有 shell 透传，等终态 |
| 进程账本/断线五层 | ❌ | 架构债，必须等终态 |

**搬运原则：代码债便宜就还（孤立函数，伴生来了直接删）；架构债必须等终态**
（长在会话/账本/协议的骨头里，重造 = 重新踩坑）。

### 10.0.1 ssh 连接自愈——ControlMaster 三件套 + 僵尸探测（v3.22，AD-028）

P0 瘦模式的连接层自愈（继承 Python 版已验证设计 + 一处关键加固）：

**三件套（Python 版 `_ensure_alive`/ControlMaster 语义）**：
1. **连接复用**：`ssh -M -S <socket> -o ControlPersist=300`——master 后台保活 5 分钟，
   后续操作多路复用，不重复握手（瞬时网络抖动无感）
2. **操作前探活**：每次操作前检查 master 死活；死 → 用声明配置透明重建——调用方
   不见 stale 连接；**机器注册永不摘除**（重连失败 = disconnected 状态，status 可见）
3. **显式重连**：status 提示 Agent 可触发（machine 层的 wake 投影）

**加固：往返探测替代 `-O check`（AD-028 核心）**——`-O check` 只证 socket 文件活着，
不证 master 可用。僵尸 master（网络半开/sshd 半死/Windows conhost 会话泄漏把
server 侧拖坏）的症状：check 通过但**新 channel 打开挂死**——Python 版对此无解。

```
每次操作前：走 master 跑 echo <nonce>，5s 超时
  ├─ 通 → 健康，执行操作
  ├─ 挂/超时 → 僵尸 master：-O exit 强拆 + socket 清理 + 全新 master 重建
  │            （重建仍失败 → machine 标 disconnected，操作报明确错误）
  └─ 连接不存在 → 正常惰性重建
```

**会话卫生（Windows 经验，Python 版 powershell_provider 已验证）**：
- PowerShell 会话用 `-File -` stdin 脚本模式（无 PTY 干扰）+ `-NoLogo -NoProfile`
- **console 状态隔离是 ssh 协议原生的**：每 session channel 独立 conhost/PTY 实例，
  一个 PowerShell 会话改 OutputEncoding/chcp 不污染其他 channel——多路复用 socket
  只传字节不带 console 状态
- **per-machine 并发会话软上限（默认 4，通知式）**：防 Windows OpenSSH conhost 清理 bug 的
  进程树堆积（server 侧病了症状像"socket 污染"——新会话全挂），也防 Agent 失忆开满屏；
  **到达阈值不拒绝**（拒绝与感知栈 v3.17 相悖——护栏是让 Agent 看见，不是替 Agent 决定，
  v3.5 心智归 Agent），shell_new 正常返回但 SessionInfo.notice 附带警告（live 数/阈值/
  既有会话 ID/reuse 或 remove 指引）+ audit 事件经 piggyback 送达；计数在 orchestrator
  层（o.sessions 是唯一权威注册表，覆盖 ssh+docker 两轴），terminated 会话不计入
- **每操作硬超时**：channel 打开挂死不拖死工具调用

**边界（诚实条款）**：这是连接层自愈，不是断线五层——无主动心跳（L1）、无会话
解耦（L4：SSH 死时远端 shell 进程仍全灭）、重连是惰性的（下次操作时才发生）。
瘦模式自愈到"瞬时抖动透明 + 僵尸可自清 + 永久断线可见"为止，五层等伴生。

**断线协议（五层，v3.14）**——瘦模式的结构性缺陷（SSH 死 = 一切死，Agent 只能用
试错发现故障）在伴生架构下获得完整解法：

| 层 | 机制 | 瘦模式能否做到 |
|---|---|---|
| L1 探测 | sandboxd 对伴生服务心跳 ping（间隔 5s，3 次失败判断线） | ❌ 只能被动等操作失败 |
| L2 表达 | machine 状态：`connected / disconnected / reconnecting`，status 一眼看穿 | ❌ 无连接状态概念 |
| L3 反馈 | disconnected 时 exec/写文件**立即失败**（明确错误："machine disconnected, awaiting reconnect"），不挂超时 | ⚠️ 只能做本层 |
| L4 解耦 | 会话存活于伴生服务，断线不杀会话（远端进程/PTY 原样） | ❌ SSH 死即 SIGHUP 全灭 |
| L5 自愈 | sandboxd 自动重连握手，成功后会话原样找回，Agent 无感 | ❌ |

Agent 体验：从"不断尝试开新 powershell 试错"变为"status 瞥一眼 → disconnected →
等自愈或按错误指引行动"。

### 10.0.2 空闲生命周期——会话 TTL + 机器空闲断开（v3.35，AD-041）

连接是资源，不是状态：弱机（vps04 类）连接数有限，ControlMaster 与 companion 桥
不该无限期挂着。裁定（6 条，操作者拍板）：

1. **会话空闲 TTL**：`limits.session_idle_seconds`（默认 1800s）。空闲钟从**命令
   返回**起算（`lastUsed` 在 Send 返回后刷新）；**busy 会话永不回收**——计时器
   只在非 busy 时走。回收 = Close + 从注册表删除 + audit `shell_idle_closed`
   （piggyback 送达）。**回收后会话从 status 彻底消失**（不存在"terminated 幽灵行"）
2. **机器空闲断开**：`limits.machine_idle_seconds`（默认 1800s）。跳过守卫（按序）：
   in-flight 工作（busyEnter/Exit 括号，阻塞 exec + async 句柄）→ 存活 shell 会话
   （会话活着 = 连接被占用）→ running 账本行（guard 后刷新其空闲钟）。空闲钟在
   **工作返回时重启**（busy 期间不计时）。断开动作：thin → `ssh -O exit`
   （注册保留）；companion → 通道 Park（见下）。audit `machine_idle_disconnected`
   经 piggyback 送达
3. **companion 不主动探测**：Park 是硬状态——`ensureConnected` 拒拨（typed
   parked error）、`runEvents` 停轮（unparked 信号唤醒）、ping 探测与部署探测
   （PingVersion）一律回缓存事实不拨号。**status 永不唤醒机器**——曾有的
   "status → CompanionState → ping → 拨号"路径是空闲断开的死敌（每次轮询都把
   连接顶活）；缓存 miss + 通道 down 时直接回缓存/down，不再探测。断线后的
   伴生服务器进程不动（账本行照常累积，重连 probe→adopt 找回，D-44）。
   附带硬化：runEvents 重连 2s 死循环改指数退避（2s→…→60s 封顶）——否则断网
   时每 2s 一轮 ssh 连打弱机
4. **状态可见性**（ruling 4）：回收的会话从 status 消失；断开的机器在 status
   的 ssh 轴显示 `parked`/`disconnected` + mode_detail（"work ops reconnect
   transparently; machine_connect to resume now"）；status shells 行带
   `idle_seconds`，async_list 会话伪行同理
5. **通知**（ruling 5）：三类清扫/提醒事件都走 audit → piggyback（拉模式感知栈
   v3.17，不推送）：会话回收、机器空闲断开、**长运行句柄提醒**——RUNNING 账本行
   ≥30min 时在下一次调用捎带 `handle_long_running`（同一句柄重复提醒间隔
   ≥30min；纯本地账本检查，绝不探测/唤醒机器——句柄的机器被 parked 期间照常按
   账本报告，重连后由死亡事件纠正；句柄终结即清提醒记忆）
6. **重连语义 = 方案 A（透明惰性重连）**：工作操作命中已断开机器时走既有
   AD-028 自愈路径（ensureAlive probe→重建 / ensureConnected 拨号）无感恢复；
   **parked 同样在工作调用时自愈**（AD-041 修订，2026-12-23 操作者裁定：parked
   的价值在挡住后台探测/事件循环的重拨流量，不在门禁工作——thin 轴本来就自愈，
   companion 轴的 wakeForWork 在每个工作入口先 unpark，两轴收敛）；
   `machine_connect(name)` 显式预热/重连（unpark + master 重建，立即回
   state）；`machine_disconnect(name)` 显式断开（busy 也可切——人的override；
   companion park + thin master exit，注册保留）。工具面 19 → 21（7 族），
   spec §4 的 machine_connect/disconnect 条件触发项兑现，触发条件 = 空闲
   断开机制落地

**配置面（AD-041 修订，2026-12-23：可配置尽可配置）**：

| 键 | 默认 | 语义 |
|---|---|---|
| `limits.session_idle_seconds` | 1800 | 会话空闲 TTL（busy 免疫） |
| `limits.machine_idle_seconds` | 1800 | 机器空闲断开窗口 |
| `limits.control_persist_seconds` | 跟随 machine_idle | **ControlMaster 留守 ≥ 空闲窗口**——ssh 自己的定时器绝不抢先于平台的空闲裁定（裁定：idle sweep 是唯一合法的提前行刑人）；显式正值可钉死（弱机可短）；负值 Validate 拒绝；60s 下限 |
| `limits.sweep_interval_seconds` | 30 | 生命周期心跳（会话 TTL / 机器空闲 / 长运行提醒三 pass 共用一个 goroutine 一套节拍）；刚到期对象的回收延迟 ≤ 一个间隔 |
| `limits.media_max_bytes` | 8388608 | `file_read` 内联图片（MCP image 块）上限；超过按上限拒绝并提示缩放/转换；大于 10MB 文件契约上限时按 10MB 夹取 |

**不当行为边界**：machine_disconnect 不杀远端伴生服务器进程（它是部署资产，
生命周期归 deployer）；会话 TTL 不斩 busy 命令（超时归 shell_exec 的 timeout）；
空闲清扫不碰 docker 轴（容器生命周期归 container 族，idle 概念只属连接）。

| Backend | capabilities | snapshot 实现 | 隔离级别 | 适用 |
|---|---|---|---|---|
| docker | shell/files/snapshot | wake 续用 + 标准镜像重建（commit 快照 P1 评估） | 容器（共享内核） | 默认：开发/执行，秒级启停 |
| ssh | shell/files（P0 瘦模式 / P1 伴生，见 §10.0） | 无（诚实声明） | 无（复用既有主机） | 接入既有物理机/远程开发机；瘦模式 = P0 过渡绳索 |
| vm (future) | shell/files/snapshot | libvirt/qemu 外部快照（VM 级 CoW）或存储层快照（qcow2 内部快照/切片） | 硬件级虚拟化（独立内核） | 需要内核隔离/不同 OS/系统级实验（内核模块、网络栈、多发行版矩阵） |
| k8s (future) | shell/files/snapshot | Pod 重建 + PVC 快照 | 容器编排（多节点） | 平台托管形态：多节点调度、PVC 原生两轴快照 |

**vm 与 docker 的选型语义**：默认 docker（快、轻、秒级自愈重建）；当任务需要**独立内核**
（内核模块/驱动实验、安全研究、跨 OS 矩阵——Ubuntu/macOS-Windows via VM）时 vm backend
提供硬件级隔离。快照语义对齐两轴模型：VM 磁盘镜像外部快照（CoW 层）= env 轴，
挂载的共享目录/云盘 = workdir 轴。启动秒级→分钟级的代价由隔离收益换。

**capability = 平台保证的原语，不是软件清单（v3.2 修订）**：
- 沙箱 = 开发/执行环境的通用底座，**对用例中立**：爬虫、浏览器、数据库都是环境里
  跑的程序（userland），不是平台概念，设计语言不为其开口子
- capability 只声明**运行时本身提供**的能力（shell/files/snapshot）；
  应用软件是用户镜像内的自由——平台不承诺、不预装、不背书
- 把任何应用软件声明为 capability 是空头承诺：自定义镜像无法保证其存在，capability 即谎报
- 执行环境不可变哲学的一致推论：环境内容 = 镜像（用户选） + 运行时保证（平台声明），
  两者边界不容缝合
- Capability 为开放字符串类型：未来专用 backend（承诺不同运行时形态）可自定义声明

错误模型：{code, message, retryable, detail} + 统一超时

## 11. 多 Agent / 多任务 / 多租户

三层身份：tenant（边界）→ task（资源归属）→ agent session（操作主体）
配额：tenant 级总量 + task 级单任务上限（保活）
隔离：网络（per-task 命名空间）、文件（容器天然）、凭证（per-task 作用域）
审计：事件带 task/tenant 标签

## 12. 可观测

审计事件流 + metrics（docker stats 时间序列，P2）。WebSocket 遥测推送降为评估项
（P0/P1 Agent 轮询 status 已覆盖状态感知；推送仅当出现"事件延迟敏感"的真实场景——
勿增实体）。

计量预留：核心只负责发审计/指标事件流；计量与计费是事件流的下游消费者，不属于开源核心
（接缝设计见 §14.1，代码随平台层动工引入）。计量单位与定价属商业策略，见内部文档。


## 13. 部署形态

单进程 MCP server（stdio/unix socket/HTTP）+ sandbox.yaml 配置 + SQLite（审计/注册表/记忆/句柄）+ 文件系统（快照/工作目录存储）

入口认证（门锁，见 §9）：stdio/unix socket = 本机天然门禁；HTTP = static token（sandbox.yaml）。多租户认证 P2。

### 13.1 work_home 双视图（容器化部署硬约束，v3.19 立；v3.33 改语义）

sandboxd 自身可能跑在容器里（经 socket/HTTP 对接 daemon）——同一份 work_home
在两个进程视野里路径不同。**v3.33 语义修订（单引擎 + 双视图）**：两个路径是
*同一份数据的两个视图*，按消费者分工，任何一方都不做跨视图文件操作：

```yaml
storage:
  work_home: /work_home                    # sandboxd 视角（volume 挂载点）
docker:
  work_home_host: /srv/agent-sandbox/work_home   # docker daemon 视角（宿主）
  network: "agent-sandbox"                 # env 互联：容器名 DNS（见下）
```

- **路径分工（v3.33 钉死）**：
  - `storage.work_home`（sandboxd 本地视图）——sandboxd 进程的**全部** os.*
    操作：workdir mkdir、purge RemoveAll、.outputs 捕获读写、revive 探测、
    capture sweep、state/audit 存储
  - `docker.work_home_host`（docker 宿主视图）——**仅**作为 bind-mount source
    字符串喂给 docker API，无任何 os.* 流量
  - `WorkdirFor` 展示（工具响应告诉 Agent 文件在哪）用宿主视图——运维者在
    docker 宿主上找得到那些字节；Agent 视角永远是容器内 /workspace
- 不变量全式：`env_name → sandboxd 路径 storage.work_home/<name>`（本地操作），
  `env_name → 宿主路径 docker.work_home_host/<name>`（bind source）——
  两路径同一 inode（部署时 volume 绑定保证）
- **v3.19 原语义（"sandboxd 直读直写宿主路径"，D-09/D-10 双轨）已废除**：
  容器化部署中宿主路径对 sandboxd 不可见——直写落到 daemon 容器自己的
  overlay（written=true durable=true 假阳性，目标容器什么都没看到；purge 与
  capture 同理静默失效），生产实锤。文件操作只走 exec/协议（单引擎），路径
  归一化在 Go 侧完成（containerAbsPath → /workspace/...，exec WorkingDir 钉死），
  不依赖 exec 继承 cwd
- **启动 fail-fast 校验**：检测到容器内部署 + work_home_host 缺失 → 拒绝启动
  （配置错误拦在所有工作之前）；可选自检：inspect 自身 Mounts 与声明比对
- 裸机部署：两视图合一（HostWorkHome 缺省回落 WorkHome），配置无感

### 13.2 DNS 网络（env 互联，v3.19——继承 sandbox-mcp auto_network）

- 管理的全部 env 加入 user-defined bridge 网络（首次 create 时 daemon 侧自动建）
- **容器名即主机名**：Agent 在 dev-2 里 `curl http://build-1:8000` 直接通，零配置发现
- **不开宿主端口映射**（继承 Python 版立场：暴露宿主端口会破坏沙箱网络隔离）——
  env 间访问走容器网络；port_expose 接缝（P1）另有评估
- 文件跨 env 传输：小文件走 file_*（指明目标 env 路径），大文件走 DNS 网络 +
  userland 传输（`http.server` + `curl`）——**不设共享目录机制**（backend 专属 +
  shell 可代 + 双路径税，AD-023 否决；admin god-mode 容器同批否决）

## 14. 开源核心与平台层边界

```
开源核心（本仓库，AGPL-3.0）
  资源模型 / 编排 / backend / 快照 / 策略 / 审计 / metrics
  单进程 + SQLite + sandbox.yaml；tenant 固定为 default，token 认证
        │  唯一接缝：计量事件流（audit + metrics）
        ▼
平台层（独立部署，商业形态）
  用户系统（注册/登录/tenant 供给）+ 用量账本 + 计费 + tenant 级配额执行
```

- 三层身份（tenant/task/session）的**模型**留在核心；身份的**供给**（注册、付费、租户开通）属于平台层
- 核心不感知计费：`tenant` 字段在开源形态为常量，平台形态由平台层填充——同一套代码两种形态
- AGPL-3.0 已保证托管 SaaS 场景的修改开源约束，与 open-core 策略一致

### 14.1 平台层接缝清单（spec 即预留）

> v3.3 修订：接缝设计只保留在 spec 层面，代码不预建零消费者抽象。
> 平台层动工时按本表引入对应代码接缝（依赖单向：平台 → 核心）。

| 接缝 | 设计位置 | 开源形态 | 平台形态 |
|---|---|---|---|
| 三层身份模型 | `resource.Subject`（贯穿 Meta.Owner / audit Subject 字段） | 常量 "default" 字符串 | 平台层引入 Subject 类型，填充真实 tenant/task/session |
| 事件流扇出 | `audit.Bus` 扩展 Subscriber | Sink 直连 | 平台层插入计量/计费 Subscriber |
| 计量载荷 | `audit.Event.Metering` 字段 | 不计量 | 用量计数 + 单位（exec_seconds/snapshot_bytes） |
| 租户配额执行 | `policy.TenantQuota` 接口 | 无配额执行 | 平台层实现扣费/限额 |
| 契约包可见性 | `pkg/`（已就位） | 同进程直连 | 平台层作为独立 module 导入 |

契约在 `pkg/`、装配在 `cmd/`、平台层未来经 Go module 跨仓库导入契约并注入实现——依赖单向（平台 → 核心），无循环。

---

## P0 施工清单（对照 spec 的实现顺序）

| 里程碑 | 内容 | 对应章节 |
|---|---|---|
| P0-m1 ✅ | 资源模型 + backend 契约 + 快照/策略/审计骨架（纯契约，零死代码） | §2 §10 |
| P0-m2 ✅ | SQLite 审计 sink + 注册表（name 键控）+ 状态机（含并发仲裁锁）+ 句柄账本 | §3 §6 §13 |
| P0-m3a ✅ | docker×linux backend：container_create(同名自愈)/shell_exec 双模式/file/container_build | §4 §7 §10 |
| P0-m3b ✅ | ssh×linux + ssh×windows（瘦模式最小过渡：配置声明注册/阻塞 exec/file_*（SFTP）/编码层抄） | §4 §10.0 |
| P0-m4 ✅ | sandbox.yaml 配置装配（双路径/DNS 网络）+ MCP server（21 工具 / 7 族） | §4 §13 |

P1：**伴生服务**（替换瘦模式——sandboxd-lite 二进制 + 断线五层 + async/账本在远程启用，
§10.0——P1 第一个硬仗；覆盖 linux/windows/android 三 OS）+ machine_connect/disconnect
（**条件触发**：仅当"任务中途接入陌生主机"场景真实出现；配置声明 + 热加载是默认答案；
machine_list 不设——status 全景已含机器状态，AD-026）+ lifecycle 睡眠动词
（env_sleep/env_wake，随配额执行器，AD-026）+ 审计脱敏 + workdir 快照轴 +
commit 快照评估 + docker×windows 容器评估
P2：三层身份 + policy_* + snapshot_* + credential + metrics + vm/k8s backend 评估

验证矩阵（`docs/verification/feature-test-matrix.md`）在 P0-m3 首个可运行 backend
落地后建立——0 代码阶段无矩阵可写，预造空转。测试层级约定沿用 U/UI/P/D/M
（P0 无 UI/设备，主要 U 契约测试 + P 管道级集成）。

---

## 15. 可测量 NFR（哲学 → metric 对照）

定性哲学翻译为可测量 NFR（没有 metric 的原则是口号，不是需求）：

| ID | 哲学（定性） | 可测量 NFR | 目标值 | 测量方式 |
|---|---|---|---|---|
| NFR-1 | 恢复优先 | 自愈重建延迟（同名 create 路径） | p95 < 5s（镜像缓存命中） | 重建流程计时 |
| NFR-2 | 恢复优先 | 自愈成功率 | > 99%（镜像兜底后） | 重建失败分支计数 |
| NFR-3 | 能力释放 | 命令默认放行率 | = 100%（命令策略默认空） | policy.Decision 采样 |
| NFR-4 | 执行环境不可变 | update 接口数 | = 0（改配置 = 重建） | API 面审计 |
| NFR-5 | 凭证最小暴露 | 平台通道快照中明文密钥数 | = 0（范围 = 平台注入物；Agent 自建 userland 凭证不在平台承诺内，见 §9） | 快照载荷脱敏校验 |
| NFR-6 | 凭证最小暴露 | credential_read 工具数 | = 0（结构性禁用） | 工具面审计 |
| NFR-7 | 审计 = 复盘 | 事件可回溯率 | = 100%（脱敏后） | audit Query 覆盖 |
| NFR-8 | 配额 = 保活 | 单任务超限不影响其他任务 | 无饥饿（P2 验证——配额执行器随治理身份） | 配额测试 |
| NFR-9 | 赋能操作 | env 冷启动延迟（create→running） | p95 < 10s（标准镜像有缓存） | create 流程计时 |
| NFR-10 | 赋能操作 | exec 往返延迟（同步 shell） | p95 < 500ms | exec 计时 |

P0 阶段只强制可测的（自愈/放行/不可变/冷启动/exec——凭证条随子系统 P2 落地）；
其余随 P1/P2 落地。

---

## 15.1 测试纪律（反空转配对）

**空转测试 = 只有正臂的测试**：断言在"恒真"条件下也通过，测试从未测量。
本项目已发生两起实案（2026-12-24 审计发现）——launch-exec 假 oracle 的
三个 poll 测试从第一轮起空转通过（探秒退的发射 exec，首轮就"看到"
dead），持续两个月才被全项目审计暴露。纪律：

1. **静默即正确的断言，正臂必须配同面反臂**——死亡通知、超时、抑制、
   GC、去重这类"没消息 = 好"的测试，负状态必须触发同一条断言路径并
   断言其不作为。反臂走别的面（另一个钩子/另一个 API）不算——空转的
   根因是判别器与被测物脱钩，反臂必须踩**同一个判别器**。
2. **反臂时间窗对齐被测机制的节拍**——对探测周期 2s 的 reaper，
   "100ms 无判决"是恒真负例。负窗按机制旋钮取（如 `2×probeInterval+1s`），
   永远盖过一个真实周期，不给假 oracle "只是还没 tick" 的借口。
3. **新真值面落地时，先写反臂再写正臂**——判别器接上被测物的第一刻
   就该被反状态拷问过；事后审计是兜底，不是设计。
4. **测试暴露问题，设计做决定**——正反配对当天暴露 oracle，但处置
   仍是删除假面（可测性不为假真值面辩护）。

样例：`pkg/container/container_test.go TestAsyncExecHandleLedger`
（反臂 = 活进程两个探测周期零判决；正臂 = kill 后 5s 内判决落地）。

---

## 16. 决策记录（AD-NN）

> 架构记录结果，决策记录取舍。为什么不用 X 的答案必须在仓库里，不在记忆里。

### AD-001: recovery-first（恢复优先）而非拦截式沙箱

- 状态: Accepted
- 背景: 沙箱传统靠拦截命令（default deny）保证安全，但拦截削弱 Agent 能力，且拦截清单永远追不上工具演进
- 备选方案:
  - 拦截式（default deny + 白名单）: 拒绝 — 白名单维护成本随工具增长，且误伤合法操作
  - 纯隔离不恢复: 拒绝 — 隔离防外部，防不住 Agent 自己把环境搞坏
- 决策: 不拦任何命令（能力最大化），安全靠「环境基线 + 随时回滚」兜底
- 影响: 核心承诺是「赋能操作」（见 AD-006 第一性重定位）；策略模型默认放行 + 显式收紧；恢复机制是自愈支撑（见 AD-002）
- 日期: 2026-08-19

### AD-002: 两轴恢复模型（env / workdir 正交）

- 状态: Accepted
- 背景: 若 env 与 workdir 打同一个快照，revert 环境会把 Agent 的新工作成果一起回滚掉
- 备选方案:
  - 单轴快照（env+workdir 同快照）: 拒绝 — revert 即丢工作，「环境是牛、工作目录是资产」被违反
  - workdir 无快照、只靠 git: 拒绝 — 非代码内容（数据集/输出）无 git，且 git 不是平台责任
- 决策: env 与 workdir 两个正交恢复轴，各有独立快照流与保留策略；env revert 重挂原 workdir 卷
- 影响: 引入 scope: env|workdir|full；保留策略分层（env N=5 / workdir N=20 / full N=2）；恢复边界 = 本地态（外部副作用不可恢复，走审计）
  （**后随 v3.7/v3.13 演化**：env 轴 commit 快照暂缓、baseline=镜像引用、full 成对结构
  上不可能已砍——正交性保留，"各有独立快照流"收缩为 workdir 单轴 P1）
- 日期: 2026-11-20

### AD-003: capability = 平台原语，非软件清单（含 browser 删除）

- 状态: Accepted
- 背景: 曾把 browser 列为独立 exec_env 类型，后降为 docker capability，最终删除
- 备选方案:
  - browser 独立 backend: 拒绝 — 浏览器状态一半在服务端（会话/风控），revert 无法复现外部状态，recovery-first 结构性不成立
  - browser 作为 docker capability: 拒绝 — chromium 是应用软件，自定义镜像无法保证其存在，声明即谎报
- 决策: capability 只声明运行时本身提供的原语（shell/files/snapshot）；应用软件是用户镜像内的自由，平台不承诺不背书
- 影响: CapBrowser 删除；设计语言对用例中立（爬虫/浏览器/数据库都是 userland 程序）；P2 减负
- 日期: 2026-11-20

### AD-004: 文档领先代码（spec documents, code follows demand）

- 状态: Accepted
- 背景: 早期把平台层接缝（Subject/TenantQuota/Metering）预建进代码，审计发现 42% 死代码
- 备选方案:
  - 代码预建接缝（接口先行）: 拒绝 — 零消费者抽象 = 死代码，接口缺实现反馈会漂移
  - 文档即预留（spec 记录设计、代码随需实现）: 采纳
- 决策: 接缝设计只保留在 spec（§14.1），平台层动工时按表引入代码接缝
- 影响: **文档与代码存在有意漂移** —— 状态机（spec 8 态 vs 代码 3 态）、事件类型（12 类 vs 2 类）、快照 scope（3 种 vs 仅 env）—— 是「spec 为完整设计、代码为 P0 最小实现」的有意偏差，非缺陷；由本节统一声明，不逐处另立 AD
  （**漂移随实现收敛**：状态机 8 态已随 P0-m2 落地，事件类型随 m2 落地 4 类——
  漂移是过程不是常态，代码追上声明即消项）
- 日期: 2026-11-23

### AD-005: open-core 边界（开源核心 + 私有平台层）

- 状态: Accepted
- 背景: 平台化（计费/用户系统）与开源核心需切分，避免商业策略进公开仓库
- 备选方案:
  - 全开源（平台层也 AGPL）: 拒绝 — 竞品可自部署完整平台
  - 全私有（延迟开源）: 拒绝 — 失去公开定位与生态窗口，且核心工作本就可公开
- 决策: 开源核心（AGPL）+ 私有平台层（独立私有仓库）；接缝 = 计量事件流；依赖单向（平台 → 核心）
- 影响: pkg/ 契约可跨模块导入；docs/business/ 本地私有不入库；platform 分支只推私有 remote
- 日期: 2026-11-20

### AD-006: 第一性重定位——赋能操作（身体/手/支点）而非沙箱（隔离/防御）

- 状态: Accepted
- 背景: 原定位"沙箱平台"把 recovery-first 当核心哲学，陷入与 E2B/Daytona 的隔离红海；
  且"恢复优先"无法回答恶意 Agent 的安全命题（回滚恢复不了外部副作用），叙事自相矛盾
- 备选方案:
  - 沙箱框架（隔离优先 + 防御）: 拒绝 — 把 Agent 当威胁，削弱操作能力；E2B 红海，无差异化
  - 身体框架（赋能操作 + 自愈）: 采纳 — Agent 是主体非威胁；恢复/安全是支撑操作的"自愈"，非目的
- 决策: 第一性 = 赋能操作（给 AI 身体和手，作为 AI 操作现实的支点）；恢复与安全降为次优先级
  （防止自我崩溃，非防外敌）
- 影响: 核心哲学重排（赋能第一、自愈第二）；spec §0 重写；"不拦命令"获得更深根据
  （拦截 = 废手）；叙事从防御姿态转赋能姿态。与 AD-001 关系：AD-001 的"不拦命令"决策
  保留，但其理由从"安全靠回滚"升级为"赋能操作是第一性"
- 日期: 2026-11-23

### AD-007: env 恢复——标准镜像优先、commit 备选（先 stop 再 commit）

- 状态: Accepted → **Superseded（commit 部分，v3.7 由 AD-009 裁剪为暂缓）**
- 背景: 原 env 快照 = `docker commit / run from tag`，但 commit 运行中容器有大问题：
  崩溃不一致（半写状态）、慢（大容器几十秒）、镜像层膨胀，与 NFR-1（revert p95<5s）矛盾
- 备选方案:
  - commit 运行中容器: 拒绝 — 崩溃一致性问题 + 慢 + 膨胀
  - 纯 commit（先 stop）: 部分采纳 — 消除崩溃一致，但仍慢、不可复现
  - 标准镜像优先 + commit 兜底: 采纳 — 声明式真相在 Dockerfile，重建快/可复现/可审计；
    commit 只保运行时增量（Agent 临时装依赖），先 stop 再 commit，时间宽容
- 决策: env 恢复 = 标准镜像重建（首选）+ commit 快照（备选，先 stop 再 commit）；NFR-1
  只约束标准镜像路径，commit 路径时间宽容
- 影响: §7.0/§7.3/§10 更新；恢复的正确性优先于速度；与"执行环境不可变"哲学一致
  （声明式真相在 Dockerfile，commit 是运行时增量的逃生舱）
- 日期: 2026-11-23

### AD-008: 身体自治——心智归 Agent（进程/睡眠/自状态文档）

- 状态: Accepted
- 背景: 赋能操作（AD-006）推出后暴露三个旧框架缺口：无后台进程语义、无睡眠/唤醒
  续用通道、Agent 唤醒后无处自我定位。三者共同指向一个原则切面：平台越界替 Agent
  记忆与决策
- 备选方案:
  - 平台管进程守护/自动重启: 拒绝 — 平台不知道"该跑什么"（应用语义），复活进程 =
    重建应用状态，复杂易腐；越俎代庖
  - 平台维护状态文档: 拒绝 — 文档须承载 Agent 的主观任务上下文，平台只能写客观事实；
    平台维护则文档成治理对象，需要配套审计，成本倒挂
  - 身体归平台、心智归 Agent: 采纳 — 平台保证持久性与事实（stop 保留可写层、播种
  身体事实头部），Agent 决定进程、睡眠、记忆
- 决策: ① 进程手（exec_async/process_*，per-env 句柄，平台不复活进程）；② 自状态文档
  （MCP 直连 state_get/state_put，平台侧随 session 持久化；记**手的状态**——Agent 握持的
  机器/容器集合，非 workdir 状态；平台播种一次、永不改写，自叙记忆 ≠ 治理真相；
  v3.6 修订：原 workdir 载体方案作废——workdir 是可切换多开的视角，不是本体锚点）；
  ③ 睡眠/唤醒 Agent 自主（wake = start 续用，恢复阶梯最便宜档；失败自动降级重建）
- 影响: §3.1（sleep/wake + 降级链）、§4.1/§4.2 新增、NFR-9/10（赋能度量）；
  唤醒闭环 = wake → state_get → 重启进程 → 继续干活；策略时限默认仅计 running
- 日期: 2026-11-24

### AD-009: v3.7 一致性收口——session 键/快照裁剪/句柄持久化/凭证同钟

- 状态: Accepted
- 背景: v3.6 自审暴露四个一致性缺口：① 状态文档"随 session 持久化"但 session 生命周期
  未定义（session = 连接则重连失忆，文档失去存在意义）；② baseline commit 快照与标准
  镜像零信息量冗余；③ 进程句柄表内存态，控制面重启即丢；④ 凭证 expired TTL 未定钟
- 备选方案:
  - session 绑连接: 拒绝 — MCP 连接幂等无状态（协议层 initialize 不携带业务身份），
    绑连接 = 每日重开客户端即失忆
  - session 显式命名键: 采纳 — 客户端声明 session_id（默认 default），键跨连接稳定，
    持久化在键不在连接；文档锚 = 命名的工作身份
  - commit 快照引入: 暂缓 — 独立快照流（stop/commit/tag/轮转）复杂度不匹配当下收益；
    增量状态正向工作流 = 写进 Dockerfile（修正声明而非快照运行时）
  - 自动 baseline commit 快照: 删除 — 标准镜像优先后创建时 env == 镜像，baseline :=
    标准镜像引用（零拷贝），补偿链兜底 = 从镜像重建
- 决策: ① session_id 客户端声明、跨连接稳定、TTL GC（P1）；② env 轴恢复 = wake 续用 +
  标准镜像重建两档，commit 快照 P1 评估；baseline = 标准镜像引用；③ 进程句柄持久化
  SQLite（P0-m2），容器停止句柄标 dead 不静默清理；④ 凭证 expired TTL 与任务时限同钟
  （累计 running，不含睡眠；凭证次要优先级，P1 落地）
- 影响: §3.1/§3.3/§4.1/§4.2/§7.0/§7.3/§10/AD-007 更新；P0 快照子系统收窄为
  workdir 轴 + 镜像引用（更小施工面）
- 日期: 2026-11-24

### AD-010: status 工具——本体感觉与记忆分离（v3.8）

- 状态: Accepted
- 背景: 播种头携带身体事实（env 清单/网络位置）与"平台永不改写文档"承诺矛盾——
  播种即过时（env 删了崩了，文档还留着旧事实）；Agent 需要一个永远真的活体状态入口
- 备选方案:
  - 平台定期刷新播种头: 拒绝 — 违反"平台不改写文档"（AD-008 边界），文档半平台半
    Agent 所有，权责混乱
  - Agent 靠 inspect/audit 自行拼凑: 可行但贵 — 多次往返，且无全景视图
  - status 只读聚合: 采纳 — 一次调用看全身，零新状态（注册表/句柄表实时算）
- 决策: 新增 `status` 工具（只读聚合：env 清单+生命周期、进程 alive/dead、capability、
  网络位置、凭证在场元数据）；播种头收缩为最小引导（"活体事实调 status" +
  勿存秘密警告）
- 影响: §4.1 播种头收缩、§4.3 新增；唤醒闭环升级为感觉+记忆对账（wake → status +
  state_get → 对账 → 修正 → 干活）；status = 本体感觉（永远真），state doc = 记忆
  （可过时），前者是后者的活体校准源；与 AD-008 无冲突（status 非文档，不改写）
- 日期: 2026-11-24

### AD-011: 记忆键去 session 化——匿名键值，平台不建模会话（v3.9）

- 状态: Accepted（Supersedes AD-009 的 session 键决策①；键值设计后被 AD-012 终态化）
- 背景: session 是 Agent 会话管理的范畴（心智层）；平台（身体层）键控 session_id
  违反分层纪律（I7）与 AD-008 自己立的边界（"心智归 Agent"）——身体在替心智登记会话
- 备选方案:
  - session_id 键控（AD-009 ①）: 撤回 — 键语义（会话）平台必须解释 = 越界建模
  - 匿名键值: 采纳 — key 由客户端自带、平台不解释，只保证持久化/跨连接稳定/GC
- 决策: `state_get(key) / state_put(key, doc)` 匿名键值文档；未命中返回引导模板
  （替代"播种"——平台从此无任何写文档路径）；status 作用域 = P0 全实例，P2 按
  治理 Subject 过滤（治理元数据 ≠ 会话管理）
- 影响: §4.1/§4.3/工具清单更新；键语义整体活在客户端层；§11 三层身份不受影响
  （那是治理身份供给，非会话管理）
- 日期: 2026-11-24

### AD-012: 记忆终态 = 单文档无键（v3.10，Supersedes AD-011 的键值设计）

- 状态: Accepted
- 背景: AD-011 匿名 KV 仍有两个死穴：① 多 key 无真实需求——P0 单机单用户没有分文档
  场景（假想消费者，违反 AD-004），文档内自由分节更灵活；② key 遗忘 = 自指死锁——
  记忆的锚点存在记忆必须被记住才能找到，忘 key 即失忆；`state_list` 救不了（平台不
  解释键，认不出哪个是主记忆）
- 根因: **锚点不能由记忆自己持有**——必须零信息量（不需要记住的东西才不会忘）
- 备选方案:
  - 匿名 KV + state_list: 拒绝 — 见背景②，列表无语义仍是死锁
  - 单文档（实例物理身份为锚）: 采纳 — 这个 sandboxd 的记忆就这一份，忘不了
  - 未来多身份 per-Subject 文档: P2 — 锚由认证层供给（治理身份），仍非 Agent 记忆
- 决策: `state_get() / state_put(doc)` 无键无参；从未写过时返回空白模板（引导）；
  删除 = 简单覆盖/清空（客户端显式）
- 影响: §4.1/工具清单更新；记忆接口缩减为两个零参数工具——平台对 Agent 心智的
  假设降到零（不建模会话、不建模身份、不建模主题划分）
- 日期: 2026-11-24

### AD-013: Agent 自建凭证归 userland——平台保证自己经手的，不保证自己看不见的（v3.11）

- 状态: Accepted
- 背景: status/credential 结构性无 read 只覆盖平台注入物；Agent 在环境内自建的凭证
  （gh auth login、自生成 key）归属未定义——暴露 NFR-5 隐藏矛盾：workdir 快照捕获
  userland 文件，若 Agent 把 token 存 workdir，"快照明文密钥 = 0"必然被打破，除非
  平台扫描内容拦截（内容治理，越界）
- 备选方案:
  - 平台扫描快照内容拦截秘密: 拒绝 — 内容治理违反"平台不解释 userland"边界，
    且扫描永远有漏报，虚假安全感
  - 自建凭证禁止: 拒绝 — 无法执行也违背赋能第一性（Agent 操作现实必然积累凭证）
  - 归 userland + 意图自选存放 + NFR-5 收窄: 采纳 — 谁创造谁负责；平台通道保证
    平台注入物
- 决策: 自建凭证 = userland 数据；存放按生命周期意图自选（env 层临时 / workdir
  资产 / 记忆文档记元数据非值）；可选上交通道 credential_register P1 评估
  （语义预留不预建）；NFR-5 范围收窄为"平台通道快照"，诚实声明承诺边界
- 影响: §9 新增澄清节、NFR-5 措辞；平台保证边界从此对称：**保证自己经手的，
  不保证自己看不见的**——这是诚实条款而非安全放松（扫描的漏报才是虚假安全）
- 日期: 2026-11-24

### AD-014: 凭证子系统降级 P2 预留——P0 唯一认证是 MCP 入口门锁（v3.12）

- 状态: Accepted
- 背景: 连续追问拆完了凭证的存在理由：快照隔离的触发条件是快照**出境**（P2）；
  无 read 的消费者是多租户不信任场景（P2）；recycle/expired 是长期任务轮换（P1尾
  ~P2）；审计脱敏是审计的功能而非凭证的。P0/P1 全程无真实消费者。且需区分两类
  概念：凭证子系统 = Agent 用钥匙开环境的锁；MCP 入口认证 = 谁能连上 sandboxd
  的门锁——门锁不属于钥匙柜
- 备选方案:
  - 凭证子系统保留 P1: 拒绝 — 无消费者即施工（违反 AD-004）
  - 整节删除: 拒绝 — NFR-5/6 与 §3.3 状态机需要主体；语义留档成本低
  - 降级 P2 预留 + 入口认证独立: 采纳
- 决策: §9 降级为 P2 预留（资源类型/状态常量/本节语义全部留档，代码随第一个
  真实消费者引入）；credential_inject/recycle 工具标 P2；P0 入口认证 = unix
  socket 天然门禁（HTTP 监听时 static token）；detach/re-inject 语义修正触发
  条件为"快照出境检疫"（本地快照无需）
- 影响: §9/§4/§13/P1 清单/NFR 分期更新；P0 施工面进一步收窄（凭证子系统完全
  出局）；AD-013 的"平台通道"承诺顺延至 P2 兑现
- 日期: 2026-11-24

### AD-015: 奥卡姆清扫——工具面按阶段分组，P0 零快照存储（v3.13）

- 状态: Accepted
- 背景: 全文"谁消费它"拷问发现：v3.7 裁剪 commit 快照后 **P0 没有任何快照存储**
  （env commit 已裁、baseline = 镜像引用零存储、workdir 快照轴 P1），但工具清单
  仍在发放 snapshot_list/delete，§7.1 仍在描述 chunk hash 存储；full 快照在 env
  轴快照不存在后结构上不可能；policy/metrics/凭证工具的主体均不在 P0
- 备选方案:
  - 保持工具清单全集 + 脚注标注阶段: 拒绝 — 未实现工具混在清单里，Agent 客户端
    无法区分"能用"与"预告"，接口面撒谎
  - 工具清单按阶段分组: 采纳 — P0 组（10 个）明确可实现可测试；P1/P2 组为预告
  - full 快照保留字段: 拒绝 — 结构上不可能（env 快照不存在），删除逻辑而留字段
    是僵尸实体；P1 评估后按真实需求重启
- 决策: ① 工具清单按 P0/P1/P2 分组（P0 = resource_* ×3 + shell/file + 进程手×4 +
  revert + state_*×2 + status + env）；② §7.1 标 P1 留档，full/baseline/excluded
  三字段删除；③ §7.2 revert 分 P0 三步（镜像重建）/P1 五步（快照回滚）；④ §6 事件
  类型按阶段分组，file_op 并入 tool_call detail；⑤ §12 WebSocket 降评估项
- 影响: P0 工具面 = 10 个左右，每个有消费者；快照子系统从"P0 收窄"变为"P0 不存在"；
  P0-m1 已建的 pkg/snapshot 骨架保留（契约无害），实现随 P1（后按 ㊽/AD-004 删除——
  零消费者；快照轴整体留待 P2 真实消费者）
- 日期: 2026-11-24

### AD-016: 远程伴生服务——协议对话取代隧道透传，断线从试错变感知（v3.14）

- 状态: Accepted
- 背景: sandbox-mcp（Python 前身）远程模式是瘦客户端——SSH 隧道透传 PTY，Windows
  代码页/GBK 编码/PowerShell 管道无 Ctrl-C 等坑全在本地端逐平台适配，异构追不完；
  且 SSH 断线无连接状态概念，Agent 只能试错（不断开新 powershell），烧上下文。
  根因：健壮性逻辑放错了位置——远端异构性应由**远端同构程序**封装（vscode
  Remote-SSH 语义），而"远端部署任意程序"要求自包含静态二进制 ⇒ **Go 是架构级
  必要条件**，非偏好
- 备选方案:
  - 瘦模式继续逐平台适配: 拒绝 — 天花板已到（sandbox-mcp v0.3 实证），每平台
    一批坑，永不收敛
  - 伴生服务（协议对话）: 采纳 — 两端同构，编码/信号/PTY 语义协议层对齐
  - 全自动部署伴生: 部分采纳 — 体验好但"往服务器部署常驻 daemon"信任门槛高；
    默认半自动（scp + 打印启动命令 + 人工确认），全自动为配置开关
- 决策: ① ssh backend 主模式 = 伴生服务（sandboxd-lite Go 静态二进制），瘦模式降级
  bootstrap（送二进制/拉起/握手/退役）；② 会话与连接解耦（tmux 语义，断线不杀会话）；
  ③ 断线五层协议（心跳探测/connected 状态/立即失败反馈/会话解耦/自动重连自愈，
  §10.0）；④ 执行语义继承 sandbox-mcp 已验证设计（PTY/原子写/渐进发现/敏感路径
  警告），sandbox-mcp 远程模式冻结新特性（Python 版 = 单机身体）
- 影响: §1 分层补远端、§10.0 新增、Backend 契约加 health()；P1 路线图加伴生服务
  （第一个硬仗）；差异化定位：接入**用户已有机器**的远程身体（E2B/Daytona 的远程
  是平台托管沙箱，不接入既有主机——伴生架构是该赛道的独有路径）
- 日期: 2026-11-24

### AD-017: 身体事件流 = 拉模式订阅，不使用 MCP notification 推送（v3.15）

- 状态: Accepted
- 背景: 工具面原为纯拉，Agent 对进程死亡/env 崩溃/断线的感知延迟 = 轮询间隔。
  MCP 协议有 server → client notification 能力（resources/subscribe 等），但其
  客户端支持度参差（Claude Desktop 等处理不一，推了可能无人收）；且推送接收方
  是 Agent 的 context window——推送 = 平台往 Agent 脑内塞消息，打扰不可控
- 备选方案:
  - MCP notification 推送: 拒绝 — 客户端生态未成熟（可靠性风险）+ 打扰权错位
    （平台替 Agent 决定何时被打断，违反"心智归 Agent"）
  - 纯轮询（维持现状）: 拒绝 — 长任务感知延迟大，Agent 要自建轮询循环烧上下文
  - 拉模式订阅（events 游标 + 长操作阻塞等待）: 采纳 — 零协议依赖，两个机制都
    有已上线先例（audit_query 游标、shell_exec(wait=)）
- 决策: ① `events(after_seq)` 工具 = §6 审计流的窄化视图（身体相关事件），增量
  游标 = 订阅；② `process_logs(wait=true)` 阻塞等待语义（新输出/进程退出/超时）；
  ③ 不新增事件源（审计流复用）；MCP 原生 notification 与 WebSocket 同批留待
  客户端生态成熟后评估
- 影响: §4.4 新增、工具清单 +1（events）、process_logs 加 wait 参数（后随 AD-020/021 演进收缩）；感知权 =
  拉模式（Agent 决定何时看、一看即得），与 v3.14 断线五层的 L2 状态迁移闭环
  （events 可增量消费状态迁移）
- 日期: 2026-11-24

### AD-018: description 内嵌拉取指引——用 100% 可达面编码感知习惯（v3.16）

- 状态: Accepted
- 背景: 四家客户端源码实证（opencode / deepseek-harness / hermes / Claude Desktop 生态）
  确认：唯一被普遍消费的 server → client 通知是 `tools/list_changed`；`resources/updated`
  无处理器或 stub；`notifications/message` 静默丢弃（hermes 源码注释自证 SDK 默认行为
  = discard）。主动推送需要逐运行时适配（opencode 自建 events scheme / dsh+hermes
  只认工具面变化）——适配成本高且仅覆盖部分客户端。而工具 description 是 MCP 协议
  的 100% 可达面：必然注入模型上下文，全客户端一致
- 备选方案:
  - 逐运行时推送适配层（notify.Sink 接缝 + opencode-events/tools-list adapter）:
    暂缓 — 无真实消费者前不施工（AD-004）；触发条件 = P2 出现"长任务轮询烧上下文"
    的真实用户诉求
  - 全量工具 description 加拉取指引: 拒绝 — 11 个工具全加 = 上下文与行为双重浪费，
    非状态敏感操作（resource_create/snapshot 等）无此需求
  - 状态敏感工具 description 加一行指引: 采纳 — process_logs/process_signal（进程
    可能已死）、shell_*/file_*（machine 可能断线）、state_get（唤醒首调配对 events）
- 决策: 4 类状态敏感工具的 description 内嵌一行拉取指引（约 +40 tokens/工具面）；
  与错误内嵌指引互补（description = 事前习惯，L3 立即失败错误 = 事中发现）；
  诚实条款：指引提高拉取概率但不担保依从性，可靠性兜底仍是 L3 + wait 阻塞语义
- 影响: §4.4 新增小节、P0-m4 MCP server 实现时 description 模板随工具面落地；
  推送适配层（notify.Sink）留待 P2，与 §14.1 计量接缝同构（核心发流，下游适配）
- 日期: 2026-11-24

### AD-019: 响应捎带通知——感知终态，拉取动作吸收进既有调用（v3.17）

- 状态: Accepted
- 背景: v3.15 主动拉（烧显式往返）→ v3.16 description 指引（依从性不保证）——
  两条路径都让 Agent 付出感知成本。第三条路：工具调用本来就有往返间隙，服务端在
  **响应里附带滞留事件** = 拉取动作被既有调用吸收，Agent 零新增成本；工具响应是
  全客户端 100% 消费的第二个协议保证面（第一个是 description）
- 备选方案:
  - 维持纯拉（v3.15）: 降级 — 感知依赖 Agent 主动性，长任务延迟大
  - 仅 description 指引（v3.16）: 降级为辅助 — 依从性中等，不担保
  - 响应捎带: 采纳 — 平台侧保证每次调用必然携带，可靠性不依赖任何单一依从性
- 决策: ① 每次工具响应附带 pending body-events（无则省略 = 零开销）；② 投递水位
  （delivery watermark）per-connection 由平台维护，Agent 无需传参——连接是传输
  事实非心智概念，不违反 v3.9 边界；③ payload 防淹没（积压 > N 条压缩为摘要 +
  events 提示）；④ description 指引降级为"主动回看历史"的辅助入口
- 影响: §4.4 捎带小节；P0-m4 MCP server 实现时在工具响应组装层统一注入（单点
  实现，非逐工具）；感知栈四通道合成：捎带（必然即时）→ wait 阻塞 → events 回看
  → description 习惯——感知可靠性不再依赖任何单一通道
- 日期: 2026-11-24

### AD-020: 进程手收缩为 exec_async 单工具——观察干预归 shell（v3.18）

- 状态: Accepted
- 背景: 连环质疑拆解 process_*：① `ps`/`tail`/`kill` 是 shell 现成命令，包装它们
  = 冗余工具烧 schema；② `process_logs(wait=true)` 的"等待期间保持可操控"是
  错觉——MCP 工具调用同步，wait 挂起期间 Agent 同样冻结，与阻塞执行无异（唯一
  剩余差异"结构化结局"价值不足以撑独立语义）；③ process_list 的账本视图价值
  （"我起了什么、活着吗"）可由 exec_async 返回值 + 捎带死亡事件 + status 进程
  存活字段覆盖；"我起了什么"本质是记忆问题，归 state doc（AD-008 唤醒闭环）
- 备选方案:
  - 保留三工具 + 砍 wait 参数: 部分 — list/logs 仍与 shell 冗余
  - 收缩为 exec_async + process_list 两工具: 不彻底 — list 的读账场景已被
    捎带+status 覆盖
  - exec_async 单工具，账本退化为一等数据: 采纳 — 平台记账（事实），读账走
    status/捎带，无专门读账工具
- 决策: process_list/process_logs/process_signal 全砍；exec_async 保留（核心价值
  = 非阻塞地起，不占 shell 会话）；句柄持久化 SQLite 保留；死亡事实走捎带通知；
  观察干预归 shell（tail/ps/kill——userland 命令是 Agent 与生俱来的手）；跨机
  聚合真需求出现时 status 扩字段而非恢复工具
- 影响: §4.2 收缩、工具清单 P0 面 11→8（resource×3 + shell/file + exec_async +
  revert + state×2 + status + events + env）；§4.4 感知栈 wait 通道移除（三通道：
  捎带→events→description）；AD-017/018/019 的 process_logs 表述作废；
  判决标准沉淀：**平台只造 shell 做不到的原语，shell 能做的一律不造**
- 日期: 2026-11-24

### AD-021: revert 出局——动词还原为名词的属性（v3.19）

- 状态: Accepted（Supersedes §7.2 五步流程与"保留 revert"论证）
- 背景: 三轮质疑链：① container_build 与 revert/create 重叠（都是"从镜像 run 容器"）；
  ② revert 对 docker 是借来的快照术语，摩擦大；③ **致命一击——workdir 不变量
  （workdir = f(work_home, env_name)）成立后，"Agent 自己编排 create+挂卷+改绑定"
  的保留论证失效**：create 的 schema 里本来就没有挂卷参数，因为根本不需要——
  不变量替它做了。同名 create 即完整自愈
- 备选方案:
  - 保留 revert 工具: 拒绝 — 剩余差异仅为审计事件类型，不值一个工具 + 五步流程
  - revert 并入 create 参数: 拒绝 — 同样冗余且名字撒谎
  - 自愈 = remove + 同名 create + 三个既有机制: 采纳 — workdir 不变量（名字即地址）+
    注册表 name 键控（身份复活）+ 审计 resource_recreated 事件（自愈语义标记）
- 决策: revert 工具出局；§7.2 重写为"自愈 = 同名重建"；NFR-1/2 改挂自愈重建路径；
  事件类型 resource_recreated 进入 P0 组
- 影响: 工具面 -1；§3.1 并发仲裁措辞、§7.0/7.1/7.3 同步；给 Agent 的一句话：
  "拆了重搭，东西还在原地；换镜像 = 拆重搭时给新镜像"
- 日期: 2026-11-24

### AD-022: backend 双轴矩阵 + 工具命名去泛型（v3.19）

- 状态: Accepted
- 背景: ① P0 范围修正为 docker×linux + ssh×linux + ssh×windows（瘦模式过渡），
  P1 增 companion×android（安卓是伴生架构的决定性用例：无原生 Docker、shell 非标配，
  瘦客户端不可用）；② "resource_create 承担太多"担忧验算后发现 P0 参数面仅
  (name, image?)——最薄工具；真膨胀点在 P1 多类型，解法是按类型分裂兄弟工具
- 备选方案:
  - 泛型 resource_create(type=...) 服务多资源: 拒绝 — 参数并集爆炸（AWS 泛型
    Create 之误）；"一切皆资源"应统一在数据层（注册表/ID/审计），非动词层
  - P0 resource_create、P1 分裂: 不一致 — P0 就一个类型，泛型前缀名不副实
  - **env_create** 直呼其名，P1 加 policy_set 等兄弟: 采纳 — 名字诚实且分裂路径顺滑
    （**后随 AD-027 进化为 container_create——族重排后被操作物命名更诚实**）
- 决策: ① §10 重构为 backend（docker/ssh/companion）× OS（linux/windows/android）
  双轴矩阵，OS 差异 = 伴生内部实现分支，协议层 kill(handle)/wait OS 无关；
  ② 工具名 resource_create → **env_create**（P0 唯一类型）；③ P0 ssh 瘦模式
  最小过渡分级（connect/阻塞 exec/file(SFTP)/编码层抄 ✅；async/账本 ❌ 等伴生）；
  ④ 搬运原则：代码债便宜就还，架构债必须等终态
- 影响: §10/§10.0 重构、P0-m3 拆 m3a/m3b、P1 路线图（伴生提前为第一个硬仗）；
  resource_ 前缀仅存 inspect/remove（P1 类型分化时再定去留）
- 日期: 2026-11-24

### AD-023: 否决批——share 共享目录、admin god-mode、env 元工具（v3.19）

- 状态: Accepted（env 元工具部分被 AD-024 部分取代：help/渐进发现否决维持，
  lifecycle 动词以专用工具回归）
- 背景: Python 对照轮收获的三个候选机制逐一拷问：① 共享目录（ro 全棵 + rw overlay）
  精巧但 backend 专属（bind-mount 到 ssh/vm 不存在）+ DNS 网络下 shell 可代
  （http.server + curl）+ 容器化部署再收一份双路径税；② admin /host 全局视图
  容器服务于"跨机清理"，与 revert/自愈语义重复且是安全负债；③ env(action=help)
  渐进发现在 7 工具薄面下节省 < 元工具自身成本（description 100% 注入优于按需 help）
- 备选方案:
  - share 留 P1 评估: 拒绝 — 否决理由充分（非"暂无场景"而是"有更好的替代"），
    留评估位 = 给精巧但错误的方案留门
  - admin 容器: 拒绝 — 跨机操作 P1 走伴生正门
  - env 渐进发现: 拒绝 — 它的正确继承物是"tools/list 保持小"，靠工具面本身小达成
- 决策: 三者否决，否决理由存档（防止未来看着 Python 版"设计挺精巧"又搬回来）；
  env 互联 = DNS 网络（§13.2，容器名即主机名，不开宿主端口——继承 Python 版立场）；
  工具面 7 个终态
- 影响: §13.2 新增、工具清单 -1；Python 对照轮的最终资产清单 = PTY 会话语义 +
  原子写 + SFTP + 编码层 + DNS 网络 + 显式 tag 防碰撞（commit P1 回归时）——
  其余（share/admin/渐进发现/瘦客户端终态）全部否决且有档
- 日期: 2026-11-24

### AD-024: 生命周期动词回归 + machine 参数退场（v3.20）

- 状态: Accepted（Partially supersedes AD-023）
- 背景: scheme 复审发现两处结构缺陷。① AD-008 承诺"睡眠/唤醒由 Agent 自主决定"，
  但工具面只有 create/remove——Agent 无任何工具触达 stopped↔running 迁移（NFR-8
  "睡眠不烧执行时长"是空头支票）；AD-023 埋 env 元工具时把 action 调度和 help 用途
  一刀切陪葬了。② shell_exec/image_build 带 machine? 参数，但 P0 单机形态下所有
  env 都在本机 daemon——参数无消费者（AD-004 违规），且 machine 概念全文 11 处
  出现却从无定义，connect 工具也不存在
- 备选方案:
  - env(action=sleep|wake) 元工具回归: 拒绝 — AD-023 否决的是元工具形态，不是动词；
    sleep/wake 直呼其名与身体隐喻一致（create/sleep/wake/remove 四动词完整一生）
  - 只加 env_sleep/wake 其一: 拒绝 — 睡眠无唤醒 = 单程电梯，AD-008 双向自主缺一半
  - machine? 保留占位: 拒绝 — 无消费者的参数是 schema 噪音 + 幽灵语义；
    P1 ssh 落地时随 connect 族一起设计，届时参数有真实语义（machine = 连接目标）
  - write_stdin 三件套复活（sudo 场景触发）: 拒绝 — sudo 是已知时点 stdin，
    管道（echo PW | sudo -S）精确解决；三件套的独特价值是未知时点中途交互，
    那类程序对 Agent 是反模式且 Windows UAC 连 PTY 都驱动不了（Python 版从未解决）
- 决策: ① +env_sleep/env_wake（lifecycle 族 5 工具，**AD-026 撤销**）；② 全部签名删
  machine?（**AD-026 部分推翻——P0 含 ssh，目标选择型签名回归 machine?**）
  （P1 随 connect 族回归）；③ §4.0 跟随式默认两维拆分——P0 默认维度只有 env
  （workdir 可多开，§4.1），machine 维度 P1；④ §4.0.1 sudo 管道注记进
  shell_exec description
- 影响: 工具面 16→18（7 族不变）；跟随式默认的"驻留型"增补 env_wake，
  env_sleep 是探取型（睡觉不换台）——**随后被 AD-026 撤销**（见下）
- 日期: 2026-11-25

### AD-026: scheme 再审——sleep/wake 移除、image_list 补缺、machine 参数回归（v3.21）

- 状态: Accepted（Supersedes AD-024 之 ①③；AD-024 的 sudo 注记与 write_stdin
  判决维持）
- 背景: scheme 复审第二轮，三个新事实：① 用户裁定 sleep/wake 非关键功能——
  两个工具 = 两份 schema token 上下文税，且 P0 无配额执行器（睡眠"省执行时长"
  是空头收益），ssh 物理机更无"睡机器"语义（docker backend 专属），AD-004
  检验不通过；② env_create(image?) 缺选型依据（工具后更名 container_create，AD-027）——Agent 不知道有哪些镜像可用
  （Python 版 list_images 有消费者）；③ **P0 不是单机形态**——双轴矩阵早有
  ssh×linux/windows（AD-022），AD-024"单机无消费者"判决事实错误
- 备选方案:
  - sleep/wake 保留 + ssh 报 unsupported: 拒绝 — capability 声明可以救语义，但救不了
    上下文税；无消费者的动词不进面（奥卡姆）
  - sleep/wake 实现为平台内部路径（自愈重建的 stop 步骤）: 采纳 — 状态机 stopped 态
    保留，迁移由内部驱动，Agent 视角只有 create/inspect/remove
  - image_create 缺省值绑定默认镜像: 采纳搭配 — image 缺省 = 该 env 当前镜像
    （同名自愈不换身体），换身体 = 显式给 image 参数
  - machine_connect 工具进 P0: 拒绝 — 远程注册走 sandbox.yaml 配置声明（Python 版
    同构：SSHTarget 静态配置），动态注册的消费者是伴生架构（P1）；P0 工具面
    machine 参数只做**目标选择**（选择已声明的 machine），注册是配置问题
  - set_default 保留: 拒绝 — 跟随式默认已覆盖（§4.0），"不够用时再评估"的尾巴
    也剪掉；真不够用是 P1 多形态验证后的事
  - policy_*/snapshot_* 留 P1: 拒绝 — 网络策略的消费者是多租户治理（P2），
    快照轴消费者是多 backend 场景（P2）；单机单用户 P0/P1 用不上，降 P2
- 决策: ① env_sleep/env_wake 移除（P1 随配额执行器回归，记录在 P1 路线图）；
  ② +image_list()（image 族 2 工具，**后随 AD-027 更名 container_images 并入 container 族**）；③ machine? 参数回归全部目标选择型签名
  （shell_exec/shell_new/file_*——P0 = 已声明 machine 的选择器）；④ policy_*/
  snapshot_*/set_default 全部挪 P2；⑤ machine_list 不设——status 全景返回清单
  增补 machines 维度（含连接状态），专门枚举工具与全景快照重合，奥卡姆砍；
  machine_connect/disconnect 降为**条件触发**（"任务中途接新机"场景出现才建，
  默认答案 = 配置声明 + 热加载——Python 版至今无连接工具活得很好）
- 影响: 工具面 18→17（6 族）；NFR-8 验证阶段改 P2（配额执行器随治理身份）；
  P0-m3b 的 machine 注册 = sandbox.yaml SSHTarget 声明式配置（抄 Python 版
  config.py 结构）；AD-008 的"睡眠省时长"承诺顺延至 P1 配额执行器；
  §4.3 status 返回清单增补 machines 维度；P1 路线图 machine_list 划除
- 日期: 2026-11-25

### AD-025: Python 对照终审——特性映射表与豁免条款（v3.20）

- 状态: Accepted
- 背景: v3.19 只立了搬运原则（代码债便宜就还/架构债等终态），未做全工具面系统
  盘点。本轮逐项对照 sandbox-mcp 13 工具 + 14 底层特性，补齐判定存档
- 判定（抄）:
  - **控制面重启对账**（_reattach_existing + list_managed_containers 语义）:
    sandboxd 重启 ≠ 身体丢失——容器在跑、注册表有记录、缺的是桥接。启动时
    注册表 × daemon 实际容器比对（收编/标 error/孤儿列出不静默删）——§3.1 新条款
  - **原子写 + 编码归一化**（temp+mv、UTF-8 LF no BOM、BOM/GBK 四级检测、
    写后语法检查）: file_* 族底层，docker/ssh 两 backend 通用——m3a 即抄
  - **敏感路径警告**（safety.py denylist，advisory 不阻断）: file_write 返回带
    warning 字段，纯函数孤立易移植——m3a 即抄
  - **sudo 管道注记**（§4.0.1）: 零代码，description 携带
- 判定（不抄，有档）:
  - shell_read/wait=false 三件套: v3.18 死刑维持；**豁免条款**——若 P1 伴生工作
    中出现真实的未知时点交互消费者（非 sudo/非 REPL），三件套作为整体回归评估，
    以 Python 版为参考实现。防止将来重新考古
  - audit_query: Agent 消费面已有 events(after_seq)；人直接 sqlite3 读库。
    P1 复盘工具化时再评估（AD-004）
  - commit/logs/diff/history/stats: P1 评估/P2 metrics（观察干预归 shell）
  - write_stdin 单独搬运: 三件套的原子部分，见 AD-024
- 决策: 判定表存档于本 AD；m3a 实现清单增补（原子写/归一化/敏感路径）；
  m3b 实现清单增补（编码层照旧）
- 影响: §3.1（对账条款）、§4.0.1（sudo 注记）、§10.0（分级表补 3 行）；
  Python 前身的设计遗产至此全部清算完毕——该抄的有名有份，不抄的有档有据
- 日期: 2026-11-25

### AD-027: 族重排——docker 专属面归位 + 被操作物命名（v3.22）

- 状态: Accepted（Renames AD-022 之 env_create；supersedes AD-025 之 companion
  远程操控预留）
- 背景: 实质检验发现 lifecycle 族名撒谎——env_create/resource_remove/image_build/
  image_list 四工具**只有 docker backend 有消费者**（ssh 机器是配置声明的事实，
  无生命周期；瘦模式只有 shell+SFTP 碰不到远端 docker）；workdir 不变量与同名
  自愈（AD-021）本是 bind-mount 语义，ssh 机器上结构性不存在。另发现 AD-025
  "companion 可在远端操控 docker"的预留是伪需求——那本质是"在远程 shell 里跑
  docker 命令"，userland 正路，工具门彻底关死
- 备选方案:
  - 保留 lifecycle 族 + capability 声明挡 ssh: 拒绝 — 机制正确但族名继续撒谎，
    Agent 看到"lifecycle"以为对一切 env 生效
  - docker_create/docker_remove（backend 名进 API）: 拒绝 — P1 docker×windows、
    P2 vm/k8s 出现时要再改名；backend 是实现细节不是心智模型
  - **container_* 以被操作物命名: 采纳** — Agent 心智"我在操作一个容器"，
    vm/k8s 将来造的也是容器语义的实例，名字不撒谎；list→images 因宾语是镜像清单
  - resource_inspect 留 lifecycle: 拒绝 — 它对 ssh machine 同样有意义（深查
    os_type/编码/连接状态），是真正的通吃者；归入 sense 族（全景/回放/单查，
    只读观察同类，探取型不切默认）
- 决策: ① 四 docker 专属工具重组为 **container 族**（container_create/remove/
  build/images）；ssh machine 上调用返回 ErrUnsupported（capability 未声明——
  pkg/backend 机制现成，面终于诚实）；② resource_inspect 并入 sense 族
  （sense 2→3，lifecycle 族消亡）；③ AD-025 的 companion 远程操控预留撤销
  （远程 docker 走 shell 命令，平台不造门）；④ 工具名 resource_ 前缀旧账
  维持 AD-022"类型分化时再定"
- 影响: 工具面 17 工具/6 族→**17 工具/5 族**；全文引用替换（§4/§7.2/§7.4/
  §10.0/P0-m3a）；AD-022/026 的命名记录加演化注记；schema 面 Agent 首次
  见到即自解释——container_ 前缀 = 容器操作，无歧义
- 日期: 2026-11-25

### AD-028: ssh 连接自愈——僵尸往返探测（v3.23）

- 状态: Accepted
- 背景: P0 ssh 瘦模式的连接恢复机制此前是空洞（断线五层全标"等伴生"，
  分级表无连接行）——SSH 一断操作报错，Agent 只能试错。Python 版已有成熟方案
  （ControlMaster 三件套 + `_ensure_alive` 惰性重建，代码债便宜就还范畴），
  但其探活用 `ssh -O check`，存在盲区：check 只证 socket 文件活着，**僵尸 master**
  （网络半开连接/sshd 半死/Windows conhost 会话泄漏拖坏 server 侧）check 通过
  但新 channel 打开挂死——用户实测确认此症状真实存在，Python 版无解
- 备选方案:
  - 只抄 Python 版（-O check 探活）: 不够 — 僵尸 master 盲区原样继承
  - 主动心跳线程（L1 提前实现）: 拒绝 — 架构债（断线五层是伴生协议的一部分），
    提前造 = 伴生来了重造；且心跳解决的是"发现断线"，不解决"master 半死"
  - **往返探测（echo nonce + 超时）+ 强拆重建: 采纳** — 真实往返证 master 可用，
    挂死即 -O exit 强拆 + socket 清理 + 全新重建；重建仍失败标 disconnected
  - 会话并发无上限: 拒绝 — Windows OpenSSH conhost 清理 bug 会进程树堆积
    （症状像"socket 污染"：新会话全挂），上限（默认 4）是便宜的护栏
  - **硬拒绝超限（422 式报错）: 2026-12-17 修订时拒绝** — 拒绝与感知栈相悖：
    护栏的正确形态是让 Agent 看见事实自己决定（v3.5 心智归 Agent），不是替
    Agent 决定；且 shell_new 硬失败会让"多开会话跑并行任务"这个完全合理的
    工作流直接不可用
- 决策: §10.0.1 新小节——ControlMaster 三件套（复用/探活/显式重连）+ 往返探测
  加固 + 会话卫生（PowerShell -File - 无 PTY 模式、console 状态隔离是 ssh 协议
  原生、并发上限、硬超时）；边界诚实条款：这是连接层自愈非断线五层（无 L1 心跳/
  L4 解耦，重连惰性），五层仍等伴生
- **修订（2026-12-17）**: 上限从硬拒绝改为通知式（notice-soft）——计数上移
  orchestrator 层（o.sessions 权威注册表，覆盖 ssh+docker；backend 层计数机械
  删除——考古发现 acquire 从未接线且无释放路径，等 wiring 修复时发现其语义
  已随通知式修订整体上移），到达阈值 shell_new 正常返回 + SessionInfo.notice
  警告 + audit 事件 piggyback 送达；terminated 不计入；废弃 errSessionCap。
  背景：原 acquire/release 实现存在双重缺陷（从未接线进 OpenSession 生产路径、
  计数器无任何释放点），wiring 修复当天用户决策改通知式——硬护栏从未真实生效
  过，正好以正确形态落地
- 影响: §10.0 分级表补"连接自愈 ✅"行；P0-m3b 实现清单 +1（三件套+探测+
  上限）；Python 版对照——三件套直接抄，探活升级，其余（-O check 单一探活）
  为已知缺陷不继承
- 日期: 2026-11-25

### AD-029: P0 收口——收编所有权证据、捎带游标、身份分层（v3.24）

- 状态: Accepted
- 背景: P0-m3a/m3b/m4 落地过程中，三处设计含糊被真实管道暴露：
  ① **收编所有权无判据**——"daemon 有、注册表无"的孤儿一律收编，但宿主 docker
  daemon 上还有大量与本项目无关的容器（实测 15 个：mysql-server、xray 等），
  首次对账把它们全收编 = 越权认领他人物品（虽不删除，但污染注册表与身份面）
  ② **捎带事件无游标**——v3.17 定义"响应捎带身体事件"，实现按"最近 N 条"取，
  表现为每条响应重放全部历史事件（实测 3 次响应携带同样的 6 条）——事件面
  变成噪音，且随时间无界增长
  ③ **身份只有一层**——资源 ID 曾在 backend（"local"）与控制面（"default"）两处
  各造一个（`local:exec_env:e2e-x` 与 `default:exec_env:e2e-x` 并存），注册表
  查不到 = 名字解析失效 = 创建撞名；且工具只认全 ID 不认名字（Agent 手里
  只有名字）
- 备选方案:
  - 收编按容器命名约定（sandbox 前缀）: 不够 — 前缀可被绕过/重名，证据弱
  - 收编按 docker label 标记: 拒绝 — 标签是实现细节不是不变量；且 P0 已有更强证据
  - **收编按 workdir 证据（WorkHome/<name> 存在且非空）: 采纳** — workdir 不变量
    本就是"这个身体在此工作过"的物证；无证据 = 他人容器，不认领、不删除
  - 捎带继续取"最近 N 条": 拒绝 — 重放 = 噪音 + 无界；事件面应像消息队列
  - **捎带走游标（每事件每会话一次）: 采纳** — 追加序(rowid)作 seq 游标，
    已投递的不再投递；多客户端扇出待 events.after_seq 暴露（P1）
  - 身份统一成"名字即地址": 采纳 — 名字是资产的地址（§7.0 已如此定位），
    工具层接受裸名字或全 ID，内部统一 canonical ID（tenant:exec_env:name）
- 决策: §3.1 对账补"收编须有 workdir 证据"门；§4.4 捎带小节补游标语义；
  §2.1 身份记法统一为 tenant:exec_env:name，工具层接受裸名或全 ID
- 影响: reconcile 的孤儿判定加证据门（宿主他物不再被认领）；捎带事件去重
  （每事件一次，游标随会话）；创建/移除按名字正常工作；tenant 由配置统一
  （backend 与控制面必须同 tenant，否则身份分裂）
- 日期: 2026-11-25

### AD-030: 所有权归位——数据库是唯一记录，取消收编（v3.25）

- 状态: Accepted（**取代 AD-029 的 workdir 证据门**）
- 背景: v3.24 为"孤儿收编"补了 workdir 证据门（WorkHome/<name> 存在且非空
  才认领）——但这仍是**猜测所有权**：得靠目录存在与否反推容器是谁的。用户裁示：
  "mcpserver 有本地 sqlite，由它管理的容器直接在数据库记录就行了，这样也省去
  了识别 workdir 的工作"。换言之：**注册表是"我们管什么"的唯一记录**，不需要
  从 workdir 二次推断。
  真正的问题在写入顺序：原实现是"先建容器，后写注册表"，崩在中间 = 无主容器
  （daemon 有、注册表无），才逼出收编机制。正确解法是**写前意图（write-ahead）**：
  先落注册表行（created 态），再建容器，成功转 running、失败转 error——
  崩溃窗口留下的是**我们的行**（对账时认领或标 error），永远不产生无主容器。
- 备选方案:
  - 保留 workdir 证据门收编: 拒绝 — 仍需猜；且目录可被外部创建，证据不唯一
  - 给容器打 label 再按 label 收编: 拒绝 — 实现细节不是不变量；且标签可被外部仿冒
  - **写前意图 + 注册表权威（daemon-only = 他物）: 采纳** — 不需要识别 workdir；
    对账退化为"注册表 ∩ daemon 校准"，daemon-only 只报告
  - daemon-only 直接删除: 拒绝 — 他人物品，永不删
- 决策: §3.1 对账条款重写（取消收编）；创建路径改为 write-ahead（意图先落库）；
  注册表行扩字段（镜像进 spec 列）；status 全量从注册表回答（不探测不猜测）
- 影响: ① reconcile 报告字段 = ours / corrected / markedError / unmanaged，
  unmanaged 列出但从不认领；② 失败创建留下 error 行（自愈两步法的既决条件，
  比"无记录"更贴语义）；③ status 增列 image/workdir/created/name/tags；
  ④ workdir 不变量退回到**纯粹路径语义**（workdir = work_home/<name>），
  不再承担所有权判定职责
- 日期: 2026-11-25

### AD-031: status 结构分层——集合是 map，指针是标量，地址入面（v3.26）

- 状态: Accepted
- 背景: P0 实现暴露三个问题——① **结构混层**：`envs`（集合）、`machines`（集合）、
  `default`（指向某一个 env 的标量指针）被平铺在同一层，Agent 读到的是"三张
  平级清单"，无法从形状上区分"我能改的东西"与"我当前在哪儿"；用户裁示：
  "default 只有一个，而 name 对象有多个"——单值与多值不同层
  ② **地址缺席**：docker 有内部网络（用户自定义 bridge，容器名即 DNS 名，§13.2），
  但 status 不报 IP/DNS——Agent 想知道"别的身体怎么找到我"只能瞎猜
  ③ **状态说谎**：`machines[].state` 在适配层写死 `"connected"`——启动时 ssh
  连不上也报 connected。§4.3 要求 connected/disconnected/reconnecting
- 备选方案:
  - envs/machines 保持数组: 拒绝 — Agent 要按名直取必须扫；且与 default 形状同构
  - 给 default 也包一层对象（{"env": name}）: 拒绝 — 多一层壳，名字本身就是键
  - **集合改按名键控 map + default 保持标量指针: 采纳** — 形状即语义：
    object = 多值集合，scalar = 指针；按名寻址
  - 网络地址进 status 还是 resource_inspect: 采纳 status（全景层就要有地址，
  inspect 是单资源深查，不该是"唯一能看到地址的地方"）
  - machine 状态继续写死: 拒绝 — status 是"本体感觉"，说谎比没有更坏
- 决策: §4.3 载荷按上图分层；env 行加 network{name,ip,dns}；machine 行加
  address（host:port）+ os；machine 状态取 pkg/remote 的真实连接态
- 影响: ① 状态面板从"三张平级清单"变为"两集合 + 一指针"；② ssh 瘦模式的
  异步能力诚实拒绝（blocking-only，async 单独报不支持）；③ SFTP 侧修 Go 不做
  波浪号展开导致 key 读不到的真 bug（exec 走 ssh 二进制自带展开，故只有 SFTP
  中招）；④ P1 当 env 可落在远端 backend 上时，machine 状态应下沉挂到 env 行
  （env.backend/env.target），顶层 machines 退化为端点目录
- 日期: 2026-11-25

### AD-032: 载荷按轴命名——docker / ssh，而非 envs / machines（v3.27）

- 状态: Accepted
- 背景: v3.26 把 status 分成"集合 + 指针"，但集合的**键名**仍是抽象类目
  （`envs` / `machines`）。用户裁示："env 应该叫 docker 才比较合适吧？machines
  改成 ssh"——理由是这两个集合**不是抽象概念，而是本实例实际部署的两条轴**
  （§13.2 双轴矩阵：docker×linux / ssh×linux / ssh×windows）：`envs` 里装的就
  是 docker 容器（backend 字段恒为 docker），`machines` 里装的就全是 ssh 目标。
  用抽象词命名，反而遮蔽了"这台实例到底有什么"。
- 备选方案:
  - 保持 envs/machines: 拒绝 — 抽象词遮蔽实况；且 docker 身体与 ssh 目标
    混在两个同构 map 里，读者仍要靠字段猜哪个轴
  - 改成 containers / hosts: 拒绝 — 又是抽象类目，换了个词而已
  - **按轴命名（docker / ssh），新轴各加一键: 采纳** — 键即轴，载荷自解释；
    扩展时是"加键"而非"改键"
  - 配置侧也改成 ssh: 拒绝 — k8s 集群同样是 machine（配置声明保持通用：
    `machines:` + `kind:`，默认 ssh）
- 决策: §4.3 载荷键 = 部署轴（docker / ssh；P0 恒有这两键，ssh 无机器时为空
  map）；配置 `machines:` 条目加 `kind` 字段（默认 ssh）作为轴声明
- 影响: ① status 载荷 = {docker, ssh, default, _events}；② machine 按 kind 分组
  进对应轴的 map；③ 工具参数 `machine` 保持不变（它是**选择器**语义：选一个已
  声明的远程目标 = status.ssh 的键；P1 加别的轴时该参数泛化为 target）
  ——注意这与 AD-027"工具名不焊 backend"并不矛盾：工具名按**被操作物**命名
  （container_*），载荷键按**部署轴**报告，两者各司其职
- 日期: 2026-11-25

### AD-033: 浅查/深查分工——status 瘦身，身份与出处下沉 inspect（v3.28）

- 状态: Accepted
- 背景: v3.27 之后 status 的 env 行仍带 `backend`、`created`（以及与 map 键重复的
  `id`）——但这些都不是"动手当下"要的信息：`backend` 在 `docker` 轴下恒为 docker
  （键已经说了），`created` 是**出处**而非**现状**（Agent 问"这身体还在吗"不需要
  它的出生时间），`id` 与键重复（名字即地址，AD-029）。用户裁示："backend 看起来
  也可以删除，created 感觉也没啥用，应该防止 inspect 里面详细显示"——即：深的东西
  放 inspect。
- 备选方案:
  - status 保留全部字段: 拒绝 — 全景的作用是"一次看完"，冗余字段稀释信噪比、
    占 context；且 §4.3 已定"status = 全景浅查，inspect = 单资源深查"
  - 把 created_at 也删掉（inspect 也不给）: 拒绝 — 出处有回溯价值（NFR-7 回溯），
    只是不该占用全景
  - **status 瘦身 + 出处下沉 inspect: 采纳** — 两层各司其职：浅查答"现在怎样、
    怎么用"，深查答"这是谁、从哪来、什么时候的"
- 决策: §4.3 载荷图更新——status 的 env 行 = {status, image, workdir, network}；
  resource_inspect 载荷 = {id, name, type, backend, status, image, workdir,
  created_at, tags?, owner?, network}（inspect 顺带补上此前缺失的 image/workdir/
  network——深查反而比浅查信息少是荒谬的）
- 影响: ① 编排层新增 Inspect 门面（orchestrator.Inspect，工具面走契约不直接摸
  store）；② status 与 inspect 的字段集互补而非包含；③ 用户给的判据可复用：
  **"当下动手要用的" 留 status，其余进 inspect**
- 日期: 2026-11-25

### AD-034: 拆除提速——PID 1 必须响应 SIGTERM（v3.29）

- 状态: Accepted
- 背景: 管道测试全绿但每次 ~6 分钟（372s），逐测计时发现每个测试都恰好 ~61s——
  不是测试逻辑慢，是**拆除的固定开销**：容器 PID 1 是 `sleep infinity`，它
  **忽略 SIGTERM**，docker stop 因此等满优雅窗口（代码里是 60s）才 SIGKILL。
  6 个测试 × 60s = 全是拆除账
- 备选方案:
  - 每次测试手动 `docker rm -f`: 治标——生产路径（container_remove）照样慢，
    而"拆身体要等一分钟"本身就是产品缺陷（Agent 的自愈/重建会被拖住）
  - 把优雅窗口从 60s 调到 10s: 不够——仍是每次 10s，且 SIGKILL 硬杀不给
    清理机会
  - **PID 1 改为真正处理 SIGTERM（`sh -c "trap 'exit 0' TERM; sleep infinity & wait"`），
    优雅窗口降到 10s 兜底: 采纳** — 实测 docker stop 0.64s vs 10.5s；身体
    收到 SIGTERM 即退，Agent 的重建不再被拆除拖住
- 决策: 容器默认命令改为 trap 包装的常驻 shell；DefaultStopTimeout 60→10s 兜底
- 影响: ① 管道套件 372s → 9.2s（40×），全量 `go test ./...` 10s；② 拆除语义
  更正确（SIGTERM → 优雅退出，而非等窗口后硬杀）；③ 测试发现的路径问题：
  删除正在被挂载的 workdir 会让容器 exec 报 "outside of container mount
  namespace root"——不变量要求 workdir 存续，运维清理须先摘容器
- 日期: 2026-11-25

### AD-035: 持久会话 marker 分帧 + 搜索引擎化 + 句柄账本闭环（v3.30）

- 状态: Accepted
- 背景: Python 前身用 PTY + prompt token 嵌 exit code 实现持久会话，Go 移植
  面临选择：PTY 复刻（termios/ttyslot 平台差异大）vs 管道 + 协议分帧。同时
  file_search 的宿主遍历版（go walk）违反"在数据所在处执行"——目标机文件
  必须在目标机上搜
- 备选方案:
  - PTY 复刻: 保真（prompt/颜色/行编辑）但跨 OS 差异大，且 Agent 不需要行
    编辑——工具调用本来就是程序化输入
  - **marker 分帧（管道 + `<cmd>; printf '__SB_END_<marker>__:<code>\n'`）: 采纳**
    — 无 PTY 依赖，POSIX sh / PowerShell 双方言只差 frame 构造；marker 由
    每次 Send 生成（UnixNano+count），幂等可重入
  - file_search 宿主 walk: 违反目标机执行原则，ssh 机器的宿主视角不存在
- 决策: ① 会话 = Session{marker 分帧 + drain goroutine + ANSI strip}；超时
  是事实不是悬挂——返回 124 + 已积累输出，**清 pending**，会话存活可复用；
  busy（并发 Send）拒绝第二命令；② shell_exec 加 shell_id 路由（session 内
  blocking-only），cd/export/后台任务跨调用持久；③ 会话 ctx 是进程级
  （sessCtx）——请求级 ctx 的取消会在 shell_new 返回时杀掉 ssh 进程
  （实测踩坑）；④ file_search 在目标机执行 rg，缺失时 grep 兜底（stock 镜像
  无 rg），rg: 前缀诊断行分离不入结果；⑤ async 句柄写账本（write-ahead，
  AD-030 同构）+ docker reaper 的死亡 hook 翻 dead + 审计——账本从悬空
  脚手架变活链路（P0 docker 范围；P1 伴生把它带去远程）
- 影响: ① 工具面 17 不变（shell 族 4: exec/new/remove/list）；② markerEndRe
  曾漏冒号致超时——正则必须贴 frame 构造的逐字面（含 `:`）；③ ssh 会话
  e2e 全绿（loop@39222：cd 持久/退出码/远端输出）；④ 单元测试补
  marker 分帧/超时存活/busy 拒绝
- 日期: 2026-11-25

### AD-036: companion 落地——sandboxd-server 全链路（v3.31）

- 状态: Accepted
- 背景: v3.14 的远程伴生（§10.0）在 P0 只留了 thin 过渡绳（AD-028）。P1
  第一战把它做成真事：THINK 30 决策卡（companion-spec.md）+ Red Team 3 轮
  17 findings 全 ACCEPT 后按 7 波 BUILD
- 决策: ① 传输 = unix socket + `ssh host nc -U <socket>` stdio 桥
  （OpenSSH 8.9 的 -W 端点仅 TCP；unix 一跳走远端 nc，进程随连接死，无
  监听残留）；② 安全不变量全部代码强制：token 首行 fail-closed、目录
  0700/文件 0600、uid0 拒启（--allow_root 显式翻转；**2026-12-17 修订为
  RootNotice**：ssh 目标 = 声明即信任域，sandbox.yaml 就是信任决策，root
  伴生是受支持形态——守卫降级为启动日志通知，原拒启形态在 root 目标上
  令无人值守部署必然失败且逃生门 --allow_root 部署路径从不传递 = 死角）、
  owner socket 命名
  空间隔离、32MB 双向帧界（超限 FramingError 永不静默截断）；③ 诚实终态
  三态（exited(N)/signaled(N)/exit_unknown）贯彻两轴——docker reaper 用
  /proc starttime 防 pid 复用错杀 + base64 exit wrapper（heredoc 变体被
  任意含引号命令打碎——golden 教训）；④ supervisor = 单循环 + 磁盘账本
  （D-23）+ boot 重扫（adopt 存活行 / 死亡行落 exit_unknown）+ 256 硬顶
  typed 拒绝 + request-id 幂等；⑤ mode 翻转由 ping 真值驱动（CompanionState
  ≠active → thin，机器不断开）；⑥ 文件协议化 companion-first：typed 拒绝
  （binary/10MB cap）必须浮出——下沉 thin 会绕过 D-08/D-07（transport 错
  误才允许 thin 兜底）；⑦ L5 reattach = sessions.list 启动对账（companion
  行收编进平台账本，daemon 真值赢）
- 影响: ① 工具面 17→18（process_wait 新增，异步句柄的诚实等待面）；②
  ssh 桥进程生命周期不得绑请求级 ctx（CommandContext 在 dial 返回时取消
  = 桥死——实测踩坑两次）；③ e2e：t5_probe/t6_modeflip/t7_tristate/
  t9_probe/t11_reattach/t10_gate.sh（5 场景 exit code 门禁）全绿；④ 矩阵
  38-45；⑤ 遗留：companion 自然死亡暂为 exit_unknown（wrapper 属 W4 细
  化）、iptables 注入场景需 root netns（环境无权限，L2 状态机单测覆盖）、
  windows companion 矩阵钉 thin
- 日期: 2026-11-26

### AD-037: windows 收口——回环 TCP + Job Object（v3.32，补录）

- 状态: Accepted
- 背景: 修订头 v3.32 声明过本条但正文漏落档（文档债，2026-12-21 补录）。
  windows 真机（win-build）实战暴露两个平台缺口：unix socket + `nc -U` 桥在
  Windows 无着落（OpenSSH `-W` 端点仅 TCP、nc 非标配），子进程树失控
  （Windows 无进程组语义）
- 决策: ① 传输 = 回环 TCP 监听 + 内核自动分配端口 + 原生 `ssh -W` 桥——
  监听 127.0.0.1（不对局域网暴露）、端口随连接生命周期（无监听残留）、
  nc 依赖全平台移除；② 进程模型 = Windows Job Object（kill-tree 语义对齐
  POSIX 进程组）+ Git Bash sh 包装（windows shells 无 POSIX 语义）；③
  windows/amd64 进 goreleaser 矩阵；④ 连带修复：数字 JSON-RPC id 被拒的
  协议挂死（D-31/D-32）
- 影响: CHANGELOG 2026-11-27 条目为其实录；windows 真机部署链（schtasks
  自启 + conn.json pid kill 换版 + 桥断诚实断连）2026-12-08 落地（D-42/43/44）
- 日期: 2026-11-27（正文补录 2026-12-21）

### AD-038: 单引擎双视图——宿主直写轨道废除（v3.33）

- 状态: Accepted
- 背景: v3.19 立的 work_home 双路径（D-09/D-10）隐含"sandboxd 可以拿宿主路径
  直接 os.*"的假设。生产容器化部署实锤两处假阳性：① 宿主直写快路径把
  written=true durable=true 写进 overlay，目标容器经 exec cat 看不到——
  文件系统真相劈成两半，只有 shell_exec 泄露天机；② `Remove(purge)` 与
  `.outputs` 捕获走宿主路径，daemon 容器自己的 overlay 里静默失效（purge
  后宿主 workdir 纹丝不动）。打补丁（路径翻译）= 把"两路径同一 inode"从
  部署约定升级成对部署方式的新增要求，裸机/不同 compose 写法仍会错
- 备选方案:
  - 修路径翻译（hostPath → volume 挂载点）: 拒绝 — 翻译依赖"sandboxd 看得见
    宿主文件系统"这个恰好为真的部署巧合；且翻译函数就是当年的 bug 源头
  - 宿主路径再挂进 daemon 容器（同路径挂载）: 拒绝 — 把隐式巧合变成显式
    部署要求，换个 compose 写法就复发，无机制保证
  - 单引擎 + 双视图: 采纳 — 容器命名空间是文件唯一真相，exec/协议是唯一
    手段；两个 work_home 路径降格为"同一份数据的两个视图"，按消费者分工，
    互不越界
- 决策: ① file_read/file_write/file_patch 全走 exec（base64 桥、同目录
  temp+mv、UTF-8 归一化）——任何路径同一行为，D-09/D-10 双轨废除；②
  file_search/file_list 走目标 exec（`find -prune` + `grep -HnE` +
  `stat -c %Y`，busybox/GNU 双验证，输出形制与 companion walker 一致）；
  ③ container_build 上下文经 CopyFromContainer 从目标拉取（stripTarPrefix
  剥 workspace/ 前缀），Dockerfile 存在性检查走 exec；④ §13.1 改语义为
  双视图：storage.work_home = sandboxd 全部 os.*（mkdir/purge/捕获/探测），
  work_home_host = bind source 字符串（docker API 专用，零 os.*），
  WorkdirFor 展示用宿主视图（运维者在宿主找得到字节）；⑤ 删除
  hostPath/underWorkspace/contextSize/tarDir；⑥ 路径归一化 Go 侧完成
  （相对 → /workspace 绝对，exec WorkingDir 钉死——不赌 exec 继承 cwd）
- 影响: ① `container.Options{WorkHome, HostWorkHome}` / `orchestrator.Deps
  {WorkHome, WorkHomeHost}` 字段语义钉死（注释 + 回归测试
  TestDualPathWorkHome / TestWorkdirForUsesHostView）；② §7.0/§7.4/§13.1
  改写；③ CI 根因顺带修复：rootful docker（GitHub runner）bind 内 root
  属主目录令 t.TempDir 清理失败——测试侧宿主预建目录（c09f285/fac6d94）；
  ④ 生产 purge 首次真除（my_data workdir 遗留化石已清）
- 日期: 2026-12-21

### AD-039: shell_exec 无隐式默认会话——smp-parity 有意豁免（v3.33）

- 状态: Accepted
- 背景: Python 前作 sandbox-mcp 的 shell_exec 在无 shell_id 时路由到
  per-machine 隐式默认会话（get_or_create_default）——cd/venv 状态默认持久。
  Go 版每次调用是一次性 exec，持久状态须显式 shell_new + 逐次带 shell_id
  （样板税）。对照基准（2026-12-18）确认两版单次往返同为 ~1.5ms，性能不
  构成差异理由，属纯语义分歧，需裁定
- 备选方案:
  - 完全 smp-parity（隐式默认会话默认生效）: 拒绝 — 三项代价对所有现存部署
    默认生效：① 会话 busy 拒绝（一次性 exec 可并发，会话同时只跑一条——
    并发 shell_exec 的现有客户端行为会静默改变）；② 输出交错（后台任务
    打印混入后续返回；一次性 exec 密封）；③ 超时语义漂移（exec 超时 =
    杀进程树的确定性终态；会话超时 = 不等了但进程仍挂着）——与 v3.19
    "shell_exec 双模式"刻意分开的语义冲突
  - 配置声明式 opt-in（default_session 开关）: 拒绝（暂不立项）— 保有两个
    默认语义 = 每个行为差异都要双轨测试与文档，两个部署形态的 Agent 教材
    互不通用；当下无真实消费者提出需求（AD-004：代码跟随需求）
  - 调用参数式（session="default"）: 拒绝 — 省的样板税有限（每次仍多一参），
    schema 面反增
  - 保持现状 + description 指引: 采纳 — 行为不动，样板税用一段 description
    兑掉
- 决策: ① shell_exec 无 shell_id 永远一次性 exec，无隐式默认会话；②
  description 写明持久状态 recipe（"要持久状态先 shell_new，之后每次带
  shell_id；cd/source 的状态留在会话里"）；③ async=true 语义不动（本来就是
  "自包含命令"契约）；④ 若未来出现真实的隐式会话消费者（LLM 客户端反复
  忘带 shell_id 且显式 recipe 无法纠正），再按 AD-004 评估 opt-in 开关
- 影响: §4.2 补裁定段落；shell_exec description 更新（tools.go 注册处）；
  无代码行为变化
- 日期: 2026-12-21

### AD-041: 空闲生命周期——会话 TTL + 机器空闲断开 + 透明惰性重连（v3.35）

- 状态: Accepted
- 背景: 生产轮询发现两处连接资源泄漏形态：① shell 会话无空闲回收（Python 版
  87 天漏 54 个的同类风险——marker 分帧会话没有 PTY 断开信号，死会话靠
  shell_remove 人肉清）；② companion 桥与 ControlMaster 永久粘住——thin 的
  ControlPersist=300s 空闲自灭被 `status→CompanionState→ping` 探测路径抵消
  （每次 status 都把 master 顶活），companion 断网后 runEvents 每 2s 死循环
  重拨（弱机连接风暴）。操作者提出连接管理需求（弱机 vps04 拟入列），6 条裁定
  见 §10.0.2
- 备选方案:
  - 严格门（断开后工作操作直接报错，必须 machine_connect）: 拒绝 — agent 需要
    先调 connect 才能干活，与"赋能"相悖；AD-028 自愈本就是惰性重建，透明重连
    是既有语义的自然延伸（方案 A 采纳）
  - status 探测继续拨号（保证 mode 实时准确）: 拒绝 — 观察唤醒被观察物是
    本末倒置；空闲断开在 status 轮询下永远不生效。mode 从缓存事实回答，
    探测只由真实工作流量刷新
  - 机器空闲断开用 DisconnectForget（摘注册）: 拒绝 — 注册摘除后账本行/会话
    失去寻址，与"机器是声明资产"相悖；MasterExit 保注册是正确姿势
  - companion 断开时顺带 shutdown 远端服务器: 拒绝 — 服务器进程是部署资产，
    生命周期归 deployer；账本行照常累积，重连 probe→adopt 找回（D-44）
- 决策: ① `limits.session_idle_seconds`（默认 1800s，负值 Validate 拒绝）——
  空闲钟从命令返回起算、busy 永不回收、回收即从 status 消失 + audit
  `shell_idle_closed`；② `limits.machine_idle_seconds`（默认 1800s）——守卫
  链 in-flight→live session→running handle，空闲钟工作返回时重启，断开 =
  thin master exit（注册保留）/ companion Park，audit
  `machine_idle_disconnected`；③ Park 硬状态：ensureConnected 拒拨、runEvents
  停轮（unparked 信号唤醒）、PingVersion/CompanionState 走缓存不拨号——
  **status 永不唤醒机器**；④ machine_connect/machine_disconnect 两工具
  （19→21），machine_connect 即 unpark + master 重建；⑤ 工作操作透明惰性
  重连（方案 A，AD-028 路径不变）；⑥ runEvents 重连指数退避 2s→60s 封顶
  （顺带修复连接风暴）；⑦ status shells 行/async_list 会话伪行带
  idle_seconds；⑧ 长运行句柄提醒：RUNNING 账本行 ≥30min → audit
  `handle_long_running` 经 piggyback 送达（同句柄间隔 ≥30min；本地账本
  only，零探测——与 ruling 3 的不唤醒契约一致）
- 修订（2026-12-23，操作者三条裁定）: ⑨ **parked 在工作调用时自愈**——
  parked 的价值是挡后台探测/事件循环的重拨，不是门禁工作（thin 本来就自愈，
  companion 各工作入口 wakeForWork 先 unpark，两轴收敛；machine_connect 仍
  是显式预热手段）；⑩ **ControlPersist ≥ machine_idle 窗口**——
  ControlMaster 的 ssh 自毁定时器绝不抢先于平台的空闲裁定（idle sweep 是
  唯一合法的提前行刑人）；`limits.control_persist_seconds` 显式可钉（弱机
  可短），默认跟随 machine_idle（60s 下限）；⑪ **可配置尽可配置**——
  `limits.sweep_interval_seconds`（默认 30s）开放生命周期心跳节拍
- 修订（2026-12-23 第二轮，整体复审 + 操作者三裁定）: ⑫ **running async =
  忙碌机器**——忙碌判定收敛为**账本真值单源**（RUNNING 行 + live session +
  blocking inflight 括号），machineIdlePass 在**工作闸门 W 锁下**复核
  running 行（扫描与断开之间的 spawn 竞争窗口关闭）；带 running 句柄的机器
  永不 parked、idle 钟重启；⑬ **queue-then-wake**——每机器一把工作闸门
  （RWMutex）：工作操作持 R 锁全程，清扫断开取 W 锁——断开等在飞操作完成，
  断开后排队的工作操作经 wakeForWork 自愈；⑭ 长运行提醒的冻结真值问题
  （第三轮 ⑱ offline 状态取代 parked 跳过方案）；⑮ **声明时播种空闲钟**
  （自复审修复：从未使用的机器照样老化——"声明即最闲"，boot + hot-reload
  都播）；⑯ **async 不再计数**——async busy-ness 完全归账本真值
  （PutHandle 失败不再泄漏"永久忙碌"钉死；blocking 括号 defer 化，所有
  提前返回结构保证退出）；⑰ supervisor backends map 加锁（reloadPass 写
  vs status/sweep 读——Go map 并发读写是 fatal crash），supervisor 复用
  单一实例（audit + seed 后接）
- 修订（2026-12-23 第三轮，操作者四问）: ⑱ **账本 offline 状态**——
  断联时（machine_disconnect / 空闲清扫）该机器的 RUNNING 行**先翻
  `offline` 再断通道**（audit `rows_offline`）：账本断言"真值不可得"而非
  "running"；offline 行结构性退出长运行提醒（看不到的工作不告警）和清扫
  busy 复核（不可知 ≠ 忙碌）；唤醒（machine_connect 或任意工作操作的
  wakeForWork 钩子）先 `rows_reonline` 翻回 running，再由对账拉到真值；
  ⑲ **对账失败语义修正**（Q4）——daemon 不可达 / PGID 探测失败 = 真值
  不可得 → 行翻 **offline**（下次唤醒重试），绝不"保持 running"（那是
  赌博不是知识）；三级真值源：daemon 句柄表（sessions.list 一轮往返）→
  PGID 存在性探测（dialect 正确）→ offline；probe 失败 ≠ 进程活着
- 修订（2026-12-23 第五轮，操作者裁定）: ㉕ **真值单源 = companion server**
  ——管理权在哪，真值就在哪：对账的 PGID 存在性探测**整个删除**（"某个
  进程占着这个 PID"对我们没有任何证明力——PID 复用会谎报 alive）；daemon
  句柄表认 = 按它说的算，**不认 = unmanaged = dead(exit_unknown)**（绝不
  伪造 exited(0)）；daemon 不可达 → 行保持 offline 下次唤醒重试；
  probePgidCmd/probe 执行路径代码移除，真值链从三级收敛为两级
  （daemon 表 / offline-等重试）
- 修订（2026-12-23 真机对抗轮）: ㉖ **M6 fail-fast 宽限重试**——connect 时
  事件桥从 park 醒来先拨号占住 single-flight 槽，对账的 sessions.list
  拨号被秒拒（"dial in flight"），曾把这一瞬态误读为"daemon 不可达"
  而跳过裁定；按 M6 契约（调用者重试复用赢者连接）加一次 2s 宽限重试；
  ㉗ **manager 随连接回归**——machine_connect 是人的路径：对账发现
  daemon 不在就触发 ensureDeploy 重建管理器，仍不可达 → 行诚实翻
  offline 等下次唤醒（绝不假 alive）；㉘ **周期对账安全网**——裁定触发
  此前全是连接边沿事件，桥静默死亡时 RUNNING 行失去一切真值路径；
  生命周期心跳每 2 分钟一次后台对账（仅 RUNNING 行；OFFLINE 冻结按
  裁定 3；PARKED 机器跳过）；㉙ **终态词表四态全解析**——daemon 侧
  exit_unknown（未看护死亡，D-21）此前不匹配 exited(/signaled 前缀被
  误读为 running，daemon 的终态裁定在平台侧永挂；现四态全映射。
  另证：daemon 重启会按 PGID 存活收养孤儿（supervisor boot 重扫），
  收养行报 running 是真值非陈旧——裁定正确性的基准场景）
- 修订（2026-12-23 第五轮裁定落定 + 残缝清扫）: ㉚ **换代清扫**——管理器
  换代拥有子进程的**生命权**（统一 Windows 模式）：boot 重扫删除收养
  分支，旧代 running 行 killProcFamily 后一律 exit_unknown（Windows 上
  Job 随旧 daemon 关闭树早已死；unix 真杀进程组）——跨平台行为一致；
  ㉛ **offline 是静止态**——offline→online 翻转整个删除
  （MarkMachineOnline 已删）：翻转 = 无证据断言 running；唤醒只对账，
  查得到落精确真值、查不到行留 offline；残留四接缝（wakeHook/
  channelUp/MachineConnect/清扫失败回撤）全部改为对账路径；㉜
  **单连接**——客户端对每 daemon 只有一条连接，M6 fail-fast 删除
  （"没有第二个拨号者"）：并发调用在 dialMu 排队复用赢者连接，
  "dial in flight" 瞬态谎言结构性消失；㉝ **平台只盯机器级**——任务
  状态归 companion（TCP 事件桥推送），周期 pass 只守通道诚实：桥
  down 的机器其 RUNNING 行翻 offline 冻结，恢复由对账落真值；㉞
  **全称裁定词表**——daemon 报 running → running，其余一切 → dead
  （真实退出码保留），不认识的字符串不是活着的证据
- 修订（2026-12-24 进程模型精化）: ㉟ **旧代自杀子进程，新代按继承
  pid 不杀**——按旧代记录的 pgid 杀有错杀风险（Windows Job 随崩溃
  daemon 关闭后 pid 号可被无辜进程复用；unix 回绕同理）：旧代在两个
  优雅退出点（shutdown RPC = deploy swap tier1 路径、信号退出）先
  KillAllRunning（按**自己的内核身份**杀：Windows 仅 Job 注册表
  terminate、无裸 pid 兜底；unix 杀进程组）再退场；新代 boot 清扫
  连 best-effort kill 也删除——**只判决**（exit_unknown），终结交给
  死代的保证（Job close / 优雅杀光）或操作者；
- 修订（2026-12-24 全项目复审轮）: ㊱ **热移除 = 账本冻结**——SIGHUP
  删机器声明时其 RUNNING 行此前失去一切真值路径仍断言 running（清扫
  只遍历声明机器、无桥事件、通道诚实 pass 无 CompanionState 可读），
  现在随路由蔽罩同步 rows_offline（裁定 3 语义的闭合：声明在 = 有
  真值路径，声明不在 = 冻结）；㊲ **async_list 终态窗口**——平台账本
  无删除路径（设计如此，取证留存），async_list 此前全量返回无限膨胀；
  终态行窗口化为最新 50 条 + 诚实 truncated 尾行（running/offline 行
  **绝不截断**：活断言与冻结真值必须可见；async_read 按 handle_id
  仍可取任何行）
- 修订（2026-12-24 通知精化轮）: ㊳ **rows_offline 话术**——机器为主语
  进程为结果："machine X went offline/disconnected — N process(es)
  entered offline"（六个发点全部改写）；㊴ **一次性通知显示**——默认
  async_list 视图中非 running 行（终态/offline）**只显示一次**
  （handles.shown 位，显示即置位）；offline 行**再次上线可再显示**
  （MarkHandleRunning / reconcileMachineRows 唤醒时 ClearShown 重置；
  docker running→dead 的拉真值翻转保留为一次性死亡通知）。state=all
  不受影响（全量窗口）
- 修订（2026-12-24 docker 轴监控轮）: ㊵ **reaper 探测节奏旋钮**——
  limits.reaper_probe_ms（I6 层 1），默认 500ms → 2s（算账裁决：
  500ms 下每个异步进程 ~1-3% 单核探测开销，死亡通知延迟无关键性；
  宽限窗口改为按时间 3s 计，不随间隔缩放）；㊶ **reaper 识别
  "is not running"**——真机发现：docker kill 后容器是 exited 而非
  removed，探测 exec 报错不含 "No such"，旧检查把死亡当暂态无限
  空转、行永挂 running；现在 removed/exited 两种身体级死亡都诚实
  判 exit_unknown（D-21：包装文件随容器同灭，真实码不可达）；㊷
  **删除 pullDockerTruth 假死拉取**——async_list 的 docker 拉真值
  探的是发射 exec 实例（setsid 发射器秒退），每个异步行首次拉取即
  被假判 exited(0) 而 payload 还活着（真机抓到：fin 两行死期前数
  分钟被 async_list 流量假杀）；docker 轴进程真值归 reaper 独有，
  async_list 只服务账本（bld- 行保留 stale 标记，C-4）；同轮修正
  boot 对账的 launch-exec WaitHandle 探测（同根假死 oracle）为
  **账本锚定 reaper 重挂**（pid 取自行内 PGID），ReapHandleByID/
  watchExecInspect 旧 inspect 门与 ResurrectBootReapers（无消费者）
  一并删除；㊴ 所述"拉真值翻转保留为一次性死亡通知"随之作废；㊸ **死亡钩子构造期接线**——真机抓到：钩子原在 spawn 路径
  懒接线，boot 对账重挂的 reaper 判决落进 nil 钩子静默蒸发（跨重启
  kill 后行永挂 running）；现在 New() 里 reconcileHandles 之后一次
  接线（spawn 路径的接线成为幂等重写），跨重启链路真机验证：
  存活行跨重启不假杀 → boot 重挂 → kill 后 +1.9s 判 exit_unknown
- 修订（2026-12-24 全项目设计审计轮——按当前代码非提交史）: ㊷ 补充
  **假死 oracle 的最后 API 座位拔除**（container.Backend.WaitHandle 删
  除，契约注释点名 reaper 为进程真值唯一面；三个一直空转通过的测试
  改为死亡钩子断言+句柄校验）；㊸ **读不醒观察物**——async_read 对
  offline companion 行不再走 FileTail（其 wakeForWork 会解 park 被
  观察的机器，违反 AD-041 "status 永不唤醒" 同源纪律；frozen-truth
  轴，state 字段即答案）；孤儿面清除：HandleState 全链（face/adapter/
  实现/测试替身，零工具调用）与 ShellList 全链（status 的 shells 键
  走 shellsKey()，此方法是幽灵）删除；ProtoVersion 镜像（protocol↔
  companion 有意重复）加漂移钉测试（单侧 bump 即 CI 失败并指向两个
  文件——否则握手 mismatch 在边远机器砖死重部署）；文档漂移：spec
  工具表 17/5→21/7、幽灵 shell_list 行注记 D-34 吸收、修订链头部
  停在 v3.35 而节内裁定已到 ㊷（头部现指向裁定链）、events schema
  "0 = from start" 改 TAIL 语义（2026-12-21 修复后行为）
- 修订（2026-12-24 生产测试轮 ㊼, v2 操作人裁定）: **早逝判决直写**——
  生产压测抓到实案：companion 死亡推送走 events 通道（与 spawn RPC 回
  程并发），毫秒级死亡进程的 verdict 先于 write-ahead PutHandle 落地，
  旧 unknown 分支审 "handle dead (unrecorded)" 后**静默丢弃判决**，行
  以 stale-running 落账（影响面：后台对账 2min 节流，最坏 2 分钟假
  running，且有连接边界对账兜底）。初版用内存锁存器（FIFO 环+落账消
  费），操作人裁定改为**直写方案**：verdict 无行时立即 PutHandleDead
  落终态占位行；spawn 的 running 写入 ON CONFLICT 时**状态让位**（终
  态粘滞：dead 不被 running 覆盖，只吸收 env/pgid/cmd/backend 元数据）。
  因果判定 = 行内终态粘滞（同一句柄 id 的行已存在即为先），**明确不比
  对任何墙上时钟**——daemon 与平台时钟有漂移，时间戳比较会在每次偏斜
  时重现此 bug。双重判决 INSERT OR IGNORE 首-row 站立。回归测试 §15.1
  正反配对三层：store 粘滞单测（verdict→running 写入 → 仍 dead + 元
  数据齐全；正常序 + 双重判决）；orchestrator 早死替身（ExecAsync 返
  回前触发钩子 → born-dead + 早到判决审计在案 + 元数据齐全）；健康替
  身 → 零早到路径泄漏
- 修订（2026-12-24 收尾轮 ㊽）: ① **死包清除**——pkg/snapshot +
  pkg/policy 全仓零消费者（AD-004 证据门：出生即超前建设），删除；
  P2 消费者出现时从 git 史复活。② **spawn 验尸纪律**——companion 的
  exit_unknown 判决从此携带证据包（Forensics：行生命周期/寿命毫秒、
  wrapper exit 文件存在性、kill 意图标记、capture 尾巴 512B），OnDead
  钩子对 exit_unknown 判决落 server.log 一条 forensics JSON（exited(N)/
  signaled(N) 是已理解死亡，不落噪音）。起因：生产实案 spawn 后
  ~100ms 即死、exit_unknown 无 WHY、同命令 4/4 复现健康——下次案发
  必有证据。③ Python 版审计脱敏核查结论：**两版本暴露面相同**——
  sandbox-mcp 的 _CONTENT_KEYS={"content"} 只对 file_write 内容做
  SHA-256 指纹，shell_exec 的 cmd 全参数原样入账；Go 版 cmd 列同为
  明文。两侧均待掩码方案（P1，见审计脱敏挂起项）。④ **ProtoVersion 1.0.0 → 1.1.0**——
  forensics 改动落在 companion 二进制，而 D-15 规定 handshake
  proto mismatch 是唯一重装触发器：bump 即让 win 侧下次连接自装
  新代（漂移钉测试验证两侧镜像同步）。⑤ **部署悬挂链四重修复**（真机实案：
  proto bump 后 daemon 重启，boot 部署协程在半死 sshd 上永久悬挂——
  masterUp 的 `ssh -M -N -f` 用裸 exec.Command（ConnectTimeout 只管
  TCP 握手，banner 阶段无限挂）→ ensureConnected 拨号循环无退避无限
  重试 → 单飞槽位永不释放 → 后续 spawn 的 wg.Wait() 无预算等待 →
  status/async 全家挂死而 ssh 直连路径正常）。修：masterUp 挂 2×
  connectTO 硬预算 + CommandContext 硬杀；Ensure 单次 run 上
  DeployBudget（默认 5m）天花板（context.Background 调用者也有界）；
  joiner 的 wg.Wait 改 bounded join（超预算诚实失败，退避梯子管下次）；
  拨号循环 2s 退避。原则：**每个后台协程必须有预算，每把可竞争的锁/
  槽位必须有天花板**——预算不足只降速，预算缺失则永久挂死。⑥ **D-46 wrapper 记账自保**——forensics 首案即破谜：
  `exit 0` 类命令恒 exit_unknown + exit 文件缺席的 WHY = wrapper 把
  用户 cmd 与记账语句放同一层 shell，`exit` 终止的是 wrapper 本身，
  记账永不执行。修：cmd 下放子结构（PS：`powershell -NoProfile
  -Command <cmd>`；POSIX：`( cmd )` 子 shell），外层记账必活，
  $LASTEXITCODE/$? 是真值。128+ 子码仍编码 sig:N-128，词表不变。⑨ **v0.3.0 生产轮 ㊿——陈旧 drop 竞态**：v0.3.0 镜像
  生产测试 F5 抓到 disconnect→connect 序列后行卡死 offline：旧连接的
  EOF 迟到（Park 关闭后 events pump 才读到），无守卫的 drop() 把
  **新**连接 nil 掉并 fire channelDown，把已重连机器的行重新冻结，
  直到下一次工作操作的对账才翻正。修：dropConn(ec, err) 连接身份
  守卫——events pump 只允许掉**本轮**的连接；陈旧 drop 记日志忽略
  （直接路径 drop(why) 保持无条件——它们失败在当下）。回归测试
  §15.1 正反配对：当前连接 drop 必须拆除状态+触发 channelDown
  （正臂）；陈旧连接 drop 必须新连接原封不动+钩子沉默（反臂，
  500ms 窗口覆盖异步 dispatcher）。⑩ **v0.3.1 生产轮 F5 复发真凶 =
  词表漂移**：backgroundReconcilePass 的守卫查 `CompanionState() ==
  "connected"`，而真实词表是 active|stale|down|parked|absent——healthy
  active 机器匹配不上，每 2 分钟被本 pass 把 running 行翻 offline
  （boot+2min 的 rows_offline "(events bridge down)" 就是它，两次 F5
  失败的同一根因）。修：守卫改词表 active/stale 跳过（stale=old proto
  仍在应答）；补 §15.1 正反测试（active/stale 行保持 running；down 行
  必须翻 offline）。另：CI 自动测试"总是失败"实锤为
  TestMachineIdleSweepGuardsAndParks 的 100ms TTL 墙钟竞态（慢 runner
  上 m1 中途过期被扫）：改小时级窗口（ttl=1h, stale=-2h）。⑪ **全功能生产测试抓到超时杀树误杀
  PID 1 真 bug**：`shell_exec` 带 timeout_seconds 时，Exec 的扫尾命令
  `pkill -P <execPid>; kill <execPid>` 遇到 ContainerExecInspect 在
  exec 启动瞬间返回 Pid=0 的竞态——`pkill -P 0` 命中 PPID=0 的进程
  （容器内是 PID 1）、`kill 0` 杀调用者进程组，载体 PID 1 的 trap
  TERM→exit 0，**整个容器被停掉**（26 项连锁失败）。修：pid 延迟解析
  （到期时重查一次）+ 非正 pid 永不执行 kill 命令；回归测试加"超时
  杀后容器仍可 exec"正臂断言。⑫ **"spawn 即死"悬案告破（forensics 首功）**——v0.3.1 发布物复测
  时 F7 长跑行偶发 exit_unknown，win server.log 验尸包给出铁证：
  `lifetime_ms:4, pgid:0, exit_file:absent`。根因 = 预留窗口竞态：
  ExecAsync 先落行（PGID=0），fork+SetPGID 随后；reaper tick 落进缝里
  时 `pidAlive(0)=false` 把刚预留的行判死（进程其实随后正常 spawn）。
  修：reaper 候选过滤跳过 PGID<=1（未 fork 的预留行不可探测）；回归
  测试 §15.1 正反配对（PGID 0 行存活 tick；真实死 pgid 仍被判决）。⑬ **测试闸门收敛**（操作人指出"每轮都能测出新问题"）——根因：
  每轮测试是修复锚定的子集 + 一次性 /tmp 脚本，无版本化全表面闸门；
  状态词表为裸字符串、消费方手写比较，漂移无编译期约束；单测只断言
  返回面不变量（超时返回 timeout，不查容器存活）。收敛：① 两套 e2e
  套件收进仓库 tests/e2e/（full_feature 59 项 + fault_replay 20 项），
  发布前必须对候选构建与发布镜像复跑；② CompanionState 词表改共享
  常量 orchestrator.CompanionState*（生产/消费同源，漂移变编译错误）
  + 五态全量正反测试；③ 纪律：每修一个 bug 先补同面正反单测再发布。⑭ **随机不变量探索层**（操作人提出"固定 e2e 会固化遗漏"）
  ——三层测试：固定 e2e（回归闸门，必跑）/ 不变量随机探索
  tests/e2e/fuzz_explore.py（每轮新种子，随机 21 工具序列 + 不变量
  oracle，失败带 seed 可回放并收缩进固定回归）/ 单测。首轮即抓到
  events cursor 契约 bug：追平无新事件时 cursor 回 0（0=TAIL 语义 →
  下次回退重拿最新窗口）；修：追平回显调用方 cursor + 回归测试。⑮ **多维度生产测试**（并发/对抗输入/规模/重启韧性/
  companion进程被杀）：并发 OK（6 并行 exec、3 并行 spawn+kill、同名
  create 竞态恰一个赢、并行写文件）；对抗输入 OK（路径穿越仅容器命名
  空间、空 cmd/未知 machine/否 handle 均 typed error、limit 夹取、
  灾难正则不挂、unicode roundtrip）。抓到两个真修：① **file_write
  大文件失败**——base64 走 sh -c argv 撞 128KB MAX_ARG_STRLEN（~96KB
  即 exit 255，契约是 10MB），改走 exec stdin 流式；② **重启后
  companion 死亡钩子未接线**——只在 lazy spawn 路径接线，daemon 重启
  后既有 cp- 行的死亡推送无订阅者（行永 running），改 New() 对全部
  命名后端 + HotAdd 接线。⑯ **文档漂移核对轮**（2026-12-25）：README
  目录树/工具数（19→21、7 族）、版本示例（v0.2.0→v0.3.1）、Roadmap、
  sandbox.yaml limits 旋钮补全；CHANGELOG 补 v0.3.0 / v0.3.1 段（原
  [Unreleased] 条目归 v0.3.0）；design/* 17 工具→21、删 phantom
  pkg/snapshot+pkg/policy 行、加 companion/protocol/file/shell/deploy
  模块、e2e 引用注明历史会话脚本并指向 tests/e2e/；companion-spec
  windows wrapper 改 PowerShell（D-45）；本 spec §4 工具表补 async(3)
  与 machine(2) 族、shell 族 (4)→(3)、P0-m4 17→21、§4.4 events TAIL/
  回显语义。⑦ **Python 版退役**——sandbox-mcp 仓库本地删除
  （历史保留在 GitHub sandbox-env-mcp 远端；删前确认零未推送提交），
  内嵌 config/（auth_tokens + windows_rsa）随之销毁；vps04 的
  sandbox-mcp 审计备份（12003 行，696 行含敏感物：354 token / 249
  密码参数 / 20 ghp_ 令牌 / 1 私钥）双侧 hash 核对一致后删除；本地
  /tmp/opencode/audit-backup 同删。脱敏方案按操作人裁定不做——退役
  比掩码更彻底。⑧ **v0.3.0 发布**——80 提交积累：进程真值单一来源
  （假死 oracle 三连拔 + 早到判决终态粘滞）、forensics 验尸 + D-46
  wrapper 记账自保、部署管线四层预算（悬挂链事故）、offline 休止态、
  §15.1 反空转纪律、死包清除
  ⑳ **工作闸门语义澄清**（Q2）——R 锁全程持锁 = 清扫断开必然等在飞操作
  完成后才能断；"断开进行中的工作"不存在，竞争窗口由闸门内复核关闭
- ⑰ **图片 file_read（v0.4.0，2026-12-25）**——只支持图片输入模型，音视频与模型输出图片入参暂缓。MCP 工具面接入标准 `ImageContent`：`file_read` 按魔数识别 PNG/JPEG/GIF/WebP，返回 `[事实 JSON 文本块, image 块]`，不填 `structuredContent`（避免 OpenCode/Codex/Claude Code 丢 content）；不设模型侧 opt-in 参数，是否调用由 Agent 决定、模型模态门控归运行时。BMP/TIFF/HEIC/HEIF/AVIF/ICO/PSD/JP2 等已知图片签名返回转换建议而非笼统 binary；音频/视频及其它二进制维持 D-08。D-07 10MB 文件上限不变，内联图片另受 `limits.media_max_bytes`（默认 8MB）约束。三传输同一语义：docker exec raw 读、companion `file.read allow_image=true`（协议 1.2.0→1.3.0）、thin SFTP raw 读；新增 `ReadFileBytes` 接口族，文本 `ReadFile` 保持拒绝一切二进制。e2e full_feature 59→61（图片块正臂 + 不支持图片格式建议臂）+ 单测正反。
- 修订（2026-12-23 整体复审轮）: ㉓ **钩子异步有序分发**——复审抓到
  `fireDown` 同步调用的自死锁：`cc.Call` 传输错误路径在**调用者
  goroutine** 上触发 drop→channelDown，而调用者正持有该机器闸门的 R 锁
  （工作操作全程持锁），同步钩子取同一闸门 W 锁 = 单 goroutine R 求 W =
  机器永久楔死。修法：每客户端一个**单 goroutine FIFO 分发器**，down/up
  入队异步执行（消除锁环）且保序（晚到的 up 不被陈旧 down 覆盖）；
  队列满丢最旧（最新状态才值得行动）；㉔ **清扫 TryLock**——阻塞
  gate.Lock 在长会话 Send（调用者 timeout 可达小时级）下会楔死共享心跳
  且随后 park 一台真忙的机器；TryLock 失败 = 有操作在飞 = 忙 = 跳过，
  操作返回即刷空闲钟，下个节拍重新候选——两轴语义同时更优
- 修订（2026-12-23 第四轮，操作者两问）: ㉑ **单一决策点**（Q1）——清扫的
  扫描与断开合并进闸门 W 锁内一次性完成（"扫描时上锁阻塞新任务"），
  复核概念删除：锁内读到的账本即决策时刻真值，锁释放前通道已断、账本已
  翻 offline，中间不存在"问完又有任务来"的窗口（新任务在 R 锁上排队，
  断开后经 wakeForWork 自愈）；ruling 1 的 running 守卫同在锁内；
  ㉒ **远端离线的账本诚实**（Q2）——不只服务端主动断开：companion 事件桥
  **自己断掉**（远端掉电/断网）= 远端离线信号，`drop()` 触发
  `OnChannelDown`（park 不走 drop，主动断开不会双触发）→ 平台在**工作闸门
  锁内**翻 rows_offline（audit `rows_offline`）；桥自愈重订阅成功 =
  `OnChannelUp` → rows_reonline（漏掉的死亡事件随重订阅/下次对账补齐）；
  事件桥是 daemon 权威心跳，其断/连即远端存活事实源
- 影响: internal/config Limits+ResolveSessionIdle/ResolveMachineIdle；
  internal/orchestrator sessionRecord.lastUsed + sessionIdlePass/
  machineIdlePass + machineTouch/machineBusyEnter/Exit + MachineConnect/
  MachineDisconnect + 两个 sweep ticker；pkg/remote CompanionClient
  Park/Unpark/Parked + ensureConnected parked 门 + runEvents 退避，
  Backend.MasterExit/EnsureConnected，CompanionClient.PingVersion 缓存门；
  cmd/sandboxd remoteMachine.Disconnect/UnparkConnect/InvalidateStateCache +
  machineConnAdapter + CompanionState 缓存回答；internal/mcpserver 两工具
  + schema + face 接口 + deriveModeStrings parked/disconnected 措辞；
  docs §10.0.2

### AD-040: 身体模式 mode=image——Dockerfile 决定身体跑什么（v3.34）

- 状态: Accepted
- 背景: container_create 此前无条件用 exec 载体覆盖镜像的
  CMD/ENTRYPOINT（`sh -c "trap 'exit 0' TERM; sleep infinity & wait"`）
  ——Dockerfile 里声明的服务命令被静默丢弃，声明式服务（HTTP 等长期
  进程）无法作为身体运行，只能塞进 async exec 句柄。真实消费者（agent
  用 docker 起持久化服务）提出需求，AD-004 门槛过
- 备选方案:
  - cmd 参数直通（调用时传完整命令）: 拒绝 — 两个真相源（Dockerfile
    CMD 成死声明）、任意 PID-1 是平台扛不住的承诺（信号/回收语义）
  - 无条件尊重镜像 CMD: 拒绝 — python:3.14-slim 的 CMD 是 python3 交互
    REPL，非 TTY 下立即退出，exec 载体语义是平台默认（身体与工作分离）
  - mode 枚举（exec|image）: 采纳 — 显式、可持久化、可校验（未知值
    报错，不静默回落）
- 决策: ① container_create 增 mode：exec（默认，行为不变，exec 载体）
  / image（不注入 Cmd 也不注入 WorkingDir——镜像自己的 CMD/ENTRYPOINT
  和 WORKDIR 生效，服务即身体）；mode 归一化（"" → exec）并落库 spec，
  create 响应与 resource_inspect 回显；② **exec 三入口（blocking /
  async / session）WorkingDir 全部钉死 /workspace**——image 模式的身体
  WORKDIR 归镜像（/app），但 exec 的相对路径基准必须与文件工具的
  containerAbsPath 同一基准（AD-038「一场一基准」），不赌 exec 继承
  cwd（真机实测抓到的缝：image 模式 shell_exec pwd=/app 而 file_write
  相对落 /workspace，两套相对基准）；③ image 模式下 PID-1 信号纪律归
  镜像作者：Linux 不给无 handler 的 PID 1 送 SIGTERM（真机实测
  `docker kill -s TERM` 后仍 running），container_remove 将烧满
  DefaultStopTimeout 后 SIGKILL——Dockerfile 作者自行 trap/用 tini 等
  init；该窗口随 AD-040 收口从 10s 收紧为 3s（实测不响应 TERM 的
  image 模式服务 remove 10.3s → ~3.3s；exec 载体与响应 TERM 的服务
  本来 ~0.3s 退，不受影响——身体层可抛弃、资产在 workdir，窗口只是
  有界宽限）
- 影响: pkg/resource ExecEnvSpec.Mode / Meta.Mode；pkg/container Create
  分叉 + Exec/ExecAsync/OpenSession WorkingDir 钉死；pkg/store spec
  encode/decode 带 mode；orchestrator Create 归一化+校验；mcpserver
  schema/description；回归测试 TestImageModeExecCwdPinned /
  TestCreateModeNormalization
- 日期: 2026-12-21
