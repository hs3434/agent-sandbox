# agent-sandbox

AI 操作现实的支点（Go）：给 Agent 一个**身体**（执行环境）和**手**（操作原语），
让 AI 像人一样在各平台开发、操作系统。可释放能力、可回滚状态、可审计行为。

> 定位：平台级重版。轻量个人工具见 [sandbox-env-mcp](https://github.com/hs3434/sandbox-env-mcp)（Python，开源传播版）。
> 两者共享设计哲学：`docs/design-spec-v3.md`（v3 参考架构）。

## 设计哲学

1. **第一性 = 赋能操作** — 给 AI 身体（执行环境）和手（操作原语），让 AI 像人一样操作现实
2. **能力释放 + 自愈兜底** — 不拦命令（拦截 = 废了手）；恢复优先为**防止自我崩溃**（自愈），非防外敌
3. **一切皆资源，治理统一，操作分化** — 资源模型统一；capability 是运行时保证的原语，不是软件清单；物理机诚实说不支持快照
4. **执行环境不可变** — 无 update，改配置 = 重建（与回滚天然一致）
5. **恢复按可重建成本分层** — 环境用标准镜像重建/快照；策略用版本化；秘密只走注入回收、永不落快照
6. **控制面/数据面分离** — Agent 只见资源模型，底层实现可插拔
7. **用例中立** — 沙箱是开发/执行环境的通用底座；爬虫、浏览器、数据库都是环境里的程序（userland），不是平台概念

## 架构

```
控制面（MCP 工具集 + 资源模型 + 审计/策略/快照注册表）
    ↓
编排层（生命周期状态机 / 恢复调度 / 任务归属 / 配额保活）
    ↓
数据面（backend: docker / ssh / k8s(future)）
```

## 目录结构

```
cmd/sandboxd/        # 组合根：配置装配 + orchestrator 适配 + 热加载 + 无人值守部署
cmd/sandboxd-server/ # 伴生服务器（远端进程/文件面）
internal/config/     # sandbox.yaml（storage / docker / machines / limits 旋钮）
internal/deploy/     # 伴生服务器部署管线（上传 / 校验 / 换代 / 预算）
internal/orchestrator/  # 控制面门面：write-ahead 创建 / 对账 / 会话注册表 / 状态机
internal/mcpserver/  # 21 工具 / 7 族 MCP 面，不 import orchestrator（adapter 缝）
pkg/resource/        # 资源模型：类型 / capability / 元数据 / 状态常量
pkg/backend/         # 数据面契约：Backend 接口 + 注册表 + ErrUnsupported
pkg/container/       # docker backend：生命周期 / 双模式 exec / 持久会话 / async reaper
pkg/remote/          # ssh backend（瘦模式 + companion 客户端 + 部署传输）
pkg/companion/       # 伴生服务器：supervisor 账本 / 捕获 / 幂等 / 协议 RPC
pkg/protocol/        # 伴生协议编解码（JSON lines + 握手 + 32MB 帧）
pkg/file/            # 文件语义库：归一化 / 原子写 / 敏感路径 / 二进制判定 / 图片嗅探
pkg/shell/           # 会话引擎：marker 分帧 / 方言（posix|powershell）/ 内置搜索引擎
pkg/store/           # SQLite：注册表（name 键控）+ 状态文档 + 句柄账本
pkg/audit/           # 审计：事件记录 + Sink 接口 + Bus（SQLite sink + 游标）
tests/e2e/           # 版本化 e2e 套件（full_feature / fault_replay / fuzz_explore）
docs/design-spec-v3.md  # 参考架构（P0 施工基线，§14 开源核心/平台层边界）
```

## 部署

### 1. 下载

从 [Releases](https://github.com/hs3434/agent-sandbox/releases) 取对应平台的归档（`sandboxd` 单文件，内嵌双平台伴生服务器 + sha256 manifest，无外部依赖），解压后放到 PATH：

```bash
tar xzf agent-sandbox_v0.3.1_linux_amd64.tar.gz && sudo mv sandboxd /usr/local/bin/
sandboxd -version   # → sandboxd v0.3.1
```

Windows 同理（zip，GUI 子系统二进制，无控制台窗口）。

### 2. 声明 `sandbox.yaml`

daemon 的全部世界来自这份声明（配置零工具面——机器是资产地址，不是运行时状态）：

```yaml
storage:
  work_home: /srv/sandboxd            # 必填：状态/审计/工作目录的根
# docker:
#   work_home_host: /srv/sandboxd     # 仅容器化部署：docker 宿主视角（bind source
#                                     # 专用——sandboxd 不对宿主路径做任何文件操作）

machines:                              # 可选：ssh 轴机器（docker 轴无需声明）
  win-build:
    host: 192.168.90.253
    port: 22
    user: hs3434
    key: /home/me/.ssh/win_rsa         # 私钥路径（本机文件）
    os_type: windows                   # linux | windows
  # companion_auto_deploy: false      # 可选：显式退出无人值守伴生部署

limits:                                # 可选：全部可配（下列为示例值；省略走契约默认）
  exec_timeout_seconds: 90
  capture_retention_hours: 24
  audit_retention_days: 0              # 0 = 永保留（默认）
  session_idle_seconds: 1800
  machine_idle_seconds: 1800
  control_persist_seconds: 1800
  reaper_probe_ms: 2000
  sweep_interval_seconds: 30
  media_max_bytes: 8388608             # file_read 内联图片上限（默认 8MB）
```

### 3. 启动

```bash
sandboxd -config sandbox.yaml                 # stdio MCP（接 Claude Desktop / OpenCode 等）
sandboxd -config sandbox.yaml -http :8011     # streamable HTTP MCP
sandboxd -config sandbox.yaml -http :8011 \
  -auth tokens.txt                            # Bearer 令牌文件（一行一个，0600）
```

#### 容器部署（ghcr.io 镜像）

不打 tag 之前也可以直接拉镜像（tag 推送后 ghcr 自动多架构发布）：

```bash
# 一条命令: 生成 sandbox.yaml 骨架 + 随机 Bearer token + 空闲端口 + 起 compose
curl -fsSL https://raw.githubusercontent.com/hs3434/agent-sandbox/main/scripts/bootstrap-container.sh | sh
# 或分步: 参考接线在 docker-compose.image.yml
docker run -d --name sandboxd -p 8011:8011 \
  -v $PWD/sandbox.yaml:/etc/sandboxd/sandbox.yaml:ro \
  -v $PWD/tokens.txt:/etc/sandboxd/tokens.txt:ro \
  -v $PWD/ssh:/etc/sandboxd/ssh:ro \
  -v $PWD/work:/var/lib/sandboxd/work \
  -v /var/run/docker.sock:/var/run/docker.sock \
  ghcr.io/hs3434/agent-sandbox:v0.3.1 \
  -config /etc/sandboxd/sandbox.yaml -http :8011 -auth /etc/sandboxd/tokens.txt
```

镜像内 daemon 以 root 跑——容器就是声明出来的信任域（与 D-17 同一裁决：compose 文件即信任决策），root 让挂载的宿主配置/私钥（0600）免于 uid 匹配问题，也无需 docker.sock 组接线。**rootless docker 宿主**也能跑容器路：挂载**每用户 socket**（`/run/user/<uid>/docker.sock`，bootstrap 自动检测写入 SOCKET_SRC）——容器 root 经 userns 映射回 socket 属主，连接验证可行（Python 前作的容器正是这套接线在生产跑）；勿挂 rootlesskit 兼容口 `/var/run/docker.sock`（跨映射边界，容器视角 nobody:65534）。

> **宿主平台边界（诚实声明）**：daemon 本体目前支持 **Linux 宿主**（二进制/容器/systemd 均可）。**Windows 宿主暂不支持**——Windows OpenSSH 不支持 ControlMaster mux（ssh 轴连接复用被硬阻断），且发布的 Windows 二进制是 GUI 子系统（stdio 面不可用）。Windows 机器的正确用法是**作为 ssh 轴被管理目标**（伴生架构全链支持，见上表），daemon 请放 Linux 盒或 WSL2。

配套：`scripts/install.sh`（二进制路——下载 Release 归档装到 PATH + sandbox.yaml 骨架 + 可选 systemd user 服务）、`scripts/bootstrap-container.sh`（容器路——上文一条命令）。

### 4. 之后发生什么（全自动）

| 阶段 | 行为 |
|---|---|
| 启动 | docker 轴对账（收编幸存容器）；ssh 机器声明式注册 |
| 伴生部署 | 每台 `os_type` 机器自动上传内嵌的伴生服务器（SFTP tmp+rename + sha256 校验）、windows 经 schtasks 会话脱离启动（GUI 二进制无窗口）、linux nohup —— **这一步就是伴生架构的落地，无需人工登录远端** |
| 模型翻转 | 探测伴生 `ping` 成功 → 该机器从瘦模式（blocking-only）翻转为完整模式（async exec / 协议化文件操作 / 断线感知）；失败 → 保持瘦模式诚实拒绝，status 可见 `companion: absent/down/stale/active` |
| keepalive | windows: schtasks 每分钟重试（守护进程死了自动拉起）；proto 版本不符 → `stale` 状态触发换新 |

要求：本机装 docker（docker 轴）；远端机器只需 ssh 可达 + 目标用户可写 `$HOME`（伴生装在 `~/.sandboxd-server/`）。Windows 远端需要 PowerShell 5.1+ 与 OpenSSH Server。

### 客户端接入

任何 MCP 客户端把 sandboxd 的 stdio/HTTP 端点配为一个 MCP server 即可——21 工具 / 7 族（`file_read` 会把 PNG/JPEG/GIF/WebP 图片作为 MCP image 内容块返回，兼容多模态模型；其余二进制和暂不支持的图片格式仍拒绝）（container / shell / file / machine / async / sense / memory）在首次 `tools/list` 暴露，`status` 工具是部署体检的第一站（机器、伴生状态、句柄账本一屏看穿）。

## Roadmap

- **P0 ✅**：资源模型 + 21 工具 / 7 族 MCP 面（container / shell / file / machine / async / sense / memory；含 async 句柄账本与 machine_connect/disconnect）+ docker×linux + ssh×linux/windows（伴生服务全链：无人值守部署 / 远程 async / 捕获 / 断线感知 / 重连对账）+ 持久会话 + 对账自愈 + 审计
- **P1**：伴生服务深化 + 策略资源化（网络边界；P0 现状 = 默认放行）
- **P2**：三层身份（tenant/task/session）+ 快照轴 + metrics + vm/k8s backend 评估

## Build

```bash
go build ./...
go test ./...
```

## License

AGPL-3.0（与 sandbox-env-mcp 一致）