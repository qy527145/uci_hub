# 实现说明

> 本文记录 [01-architecture.md](./01-architecture.md) 与 [02-protocol.md](./02-protocol.md) 的落地形态、关键取舍，以及路线图各阶段的验证方式。协议的唯一真源是 [`internal/protocol`](../internal/protocol)。

## 1. 模块与文档的对应

| 文档模块 | 实现 |
|---------|------|
| `internal/protocol` | JSON 信封消息、消息类型、`State` 快照、会话 ID、`HELLO.role` / `node_id` / `hops` |
| `internal/transport` | `Transport` / `Conn` / `Listener` 接口 + WebSocket 实现 |
| `internal/uci` | UCI 行分类、`setoption` 解析、`bestmove`/`info` 识别 |
| `internal/session` | 状态跟踪器：选项集合、`ucinewgame`、最后一条 `position` |
| `internal/engine` | UCI 引擎子进程：stdin/stdout 行管道、超长行、退出与 kill |
| `internal/shell` | stdio ↔ uci_net、握手透传、断线重连、本地降级、快照重放 |
| `internal/gateway/engine.go` | 本地引擎：`isready` 探活、每会话一个进程、崩溃后由故障切换重建 |
| `internal/gateway/peer.go` | 拨入式算力：provider 链路维持、node_id 聚合、槽位池、跳数上限 |
| `internal/remote/adopt.go` | 反向链路适配：把已握手的 provider 连接包装成 consumer 语义 |
| `internal/gateway` | 会话注册表、保留窗口、补发、故障切换、调度、池化、计费、本地引擎、拨入算力 |
| `internal/remote` | uci_net 客户端（Shell 与 Gateway 级联共用） |
| `scripts/install-gateway.sh` | 算力侧一键部署：装二进制、拉引擎/NNUE、写配置、装服务、可选拨入上游 |

## 2. 协议落地细节

- **帧**：一条 WebSocket 二进制消息承载一个 JSON `Message`；没有长度前缀，上限 16 MiB。
- **UCI 负载**：`UCI_IN` / `UCI_OUT` 的 `payload` 是 JSON 字符串，行内容逐字节保留；控制消息的 `payload` 是 JSON 对象。
- **会话 ID**：`WELCOME` 分配 UUIDv4；`RESUME` 必须携带**旧会话**的 ID（不是新连接刚拿到的 ID）。
- **序号**：`UCI_OUT` 的 `seq` 由 Gateway 按会话单调递增。Gateway 在保留窗口内缓存最近 4096 行，重连时补发 `seq > last_seq`；客户端落后太多则回 `RESUME_MISS`，要求状态重放。
- **鉴权**：`WELCOME` 带 `auth_required`；客户端据此决定是否必须发 `AUTH`。token 比较使用常量时间比较。
- **保活**：客户端周期性 `PING`，服务端回 `PONG`；双方读超时（默认 120s）远大于 ping 间隔（默认 20s）。

## 3. 会话恢复的两条路径

1. **界面 ↔ Gateway 断开**：Gateway 保留后端与引擎，窗口内（默认 60s）不回收；`RESUME` 命中后直接挂接并补发缓冲输出，长思考结果不丢。
2. **Gateway ↔ 下游断开**：Gateway 用自己记录的 `options + ucinewgame + position` 快照在另一台后端上重放，对上游只表现为一条 `info string uci_hub: backend restored` 提示（或 `backend unavailable`）。本地引擎进程崩溃走的是同一条路径：重新 spawn + 重放。

Shell 侧：重连后先 `RESUME(last_seq)`；未命中则 `REPLAY` 本地快照。首次连接尚未建立时，`uci` / `isready` 会短暂缓冲（默认 1s，且不超过 `reconnect_window`），以便把真实引擎的 `id` / `option` 透传给界面；只有连接丢失或等待超时后才本地兜底应答，避免界面卡死。

## 4. 级联

两种形态都实现了：

- **直接拨号（默认）**：Gateway 把下游 Gateway 当作 uci_net 对端，用与 Shell 相同的客户端逻辑（`internal/remote`）建立会话。上游不知道下游背后是真引擎还是另一层 Gateway。`HELLO.hops` 每跳 +1，超过 `policy.max_hops` 直接拒绝，避免拨入环路。
- **真实 Shell_g 进程**：配置 `[policy] shell_path = "/usr/local/bin/uci_shell"` 后，Gateway 为每个会话启动 `uci_shell --addr <backend>`，把它的 stdio 当普通 UCI 引擎管理。这是架构文档里"级联 = 把一个 Shell 插进 Gateway 的引擎位"的字面形态。

## 5. 策略点（机制 vs 策略）

| 策略点 | 实现 |
|--------|------|
| 生命周期 | `on_demand`（默认）/ `pool`（预热 N 个下游会话） |
| 分配 | `exclusive`：满即报错；`queue` / `quota`：在 `queue_timeout` 内等待空位 |
| 调度 | `round_robin` / `least_load` / `weighted` / `affinity`（按 `HELLO.engine_type` 匹配） |
| 鉴权 | 共享 token；空值即个人自建模式 |
| 计费 | `duration` / `count`，统计 `go` 次数、`bestmove` 次数、搜索时长；写日志或 JSONL 文件 |
| 恢复 | `resume_window`；本地引擎崩溃时由故障切换重建并重放 |

## 6. 路线图验证

| 阶段 | 状态 | 验证 |
|------|------|------|
| 0/1 协议 + WS | ✅ | `internal/protocol`、`internal/transport` 单测（`TestWSRoundTrip`） |
| 2 本地引擎 | ✅ | `TestGatewayPassthroughAndResume`、`TestGatewayFailsOverBetweenBackends` |
| 3 端到端 | ✅ | `TestGatewayPassthroughAndResume` |
| 4 Shell 可用 | ✅ | `TestShellEndToEnd`（真实 stdio 管道） |
| 5 会话恢复 | ✅ | Gateway 保留/补发、过期重放、Shell 网关重启后重放 |
| 6 级联 + 池化 + 路由 | ✅ | `TestGatewayCascade`、`TestGatewayFailovers*`、调度器单测、`TestGatewayPoolPrewarmsBackends` |
| 6.5 拨入算力 + 探活 | ✅ | `TestGatewayProviderServesCompute`、`TestGatewayProviderSlotsQueue`、`TestGatewayProviderLinkLossRecovers`、`TestGatewayProbesBackends`、`TestGatewayRejectsHopLimit` |
| 7 多租户切面 | ◐ | token + 用量计量已具备；配额/隔离按 `max_sessions` 与排队策略表达，未做独立租户账本 |

## 8. Web 界面与 WebSocket 传输

### 单服务单端口

Gateway 默认只有一个端口（`0.0.0.0:11717`，可用 `--host/--port/--listen` 覆盖），同时提供：

| 路径 | 功能 |
|------|------|
| `/` | React 管理界面（单文件，`//go:embed` 嵌入二进制） |
| `/api/status` | JSON 状态接口：在线会话、后端列表、运行时长 |
| `/api/backends` | 后端增删查（GET/POST/DELETE），持久化到状态文件 |
| `/api/engine` | 本地引擎配置读取/热更新（GET/PUT）；未设置 token 时拒绝写入 |
| `/ucinet` | WebSocket uci_net 接入；`HELLO.role = provider` 的连接进入槽位池 |
| `/api/server-guide` | 服务端接入引导：拨入地址、init 命令、TOML 片段 |
| `/api/backends/probe` | 对指定后端立即执行一次探活（POST） |
| `/api/policy` | 服务策略读取与热更新（GET/PUT） |
| `/api/guide` | 客户端接入信息（WS 地址、命令、下载项） |
| `/api/billing` `/api/tenants` | 计费 / 多租户预留接口（空实现，形态已固定） |

端口上只有一个 HTTP server：控制台、管理 API 和 WS 升级共享它，不再有首字节嗅探。Shell 一律使用 `internal/transport.WS{}`；裸 `HOST:PORT` 自动补成 `ws://`。

### 独立 Shell 二进制

新增两个独立二进制，构建只产出 shell + gateway：

- `cmd/uci_shell` — 棋类 GUI 旁的客户端，不携带 gateway 代码。
- `cmd/uci_gateway` — 管理后台 + 单端口接入服务 + 可选本地引擎/拨入上游，默认 `--host 0.0.0.0 --port 11717`，支持 `uci_gateway init`。

```sh
bun run build          # 自动识别本机平台，输出 bin/uci_shell 与 bin/uci_gateway
bun run build:linux    # 交叉编译 linux/amd64
bun run build:mac      # darwin/arm64
bun run build:win      # windows/amd64
bun run dev            # 构建 web + 启动 gateway，并起 Vite HMR（代理 /api /ucinet）
```

管理后台是 React + Vite 单文件产物（`vite-plugin-singlefile` → `internal/gateway/webdist/index.html`，`//go:embed` 进二进制），用 bun 管理依赖。

### Shell 配置文件与 init

棋类 GUI 添加引擎时通常不能传命令行参数，所以 shell 支持「一次 init，之后无参启动」：

```sh
uci_shell init --addr ws://127.0.0.1:11717 --token SECRET
uci_shell            # 自动读取上面的配置
```

配置查找顺序：`--config` → `$UCI_HUB_CONFIG` → 二进制同级目录的 `shell.toml`
→ 旧位置 `<UserConfigDir>/uci_hub/shell.toml`（macOS `~/Library/Application Support`，
Linux `~/.config`，Windows `%AppData%`）。`init` 默认写到二进制同级目录，
把 shell 和配置文件放在一起就算完整安装；旧位置的配置仍然会被读取。
`init` 以 0600 写入，重复执行时只覆盖传入的字段；命令行 `--addr` / `--token` 仍然优先，旧用法完全保留。

### 拨入式算力与探活

- 算力 Gateway 的 `[upstream]` 主动拨中心，`HELLO.role = "provider"` 并带 `node_id`、引擎类型和 `capacity`。中心把同一 `node_id` 的连接聚合成一个后端，每条连接就是一个空闲槽位。
- 没有 `/api/register`、没有 TTL、没有过期清理：连接断开即容量消失，算力机按退避重连。这也意味着 provider 后端不写状态文件。
- 槽位取出后包装成 `remote.Endpoint`（`Send` 写 `UCI_IN`、`Lines` 读 `UCI_OUT`），对会话层就是普通的 `clientConn`，快照重放/计费/故障切换全部复用。
- 探活只剩静态 `[[backends]]`：WS 握手（HELLO / WELCOME / CLOSE），`Client: "probe"`，不 spawn 引擎、不占会话槽。连续 3 次失败才标记 unhealthy。
- 中心接受连接是多协程的：一条长会话不会阻塞后续连接（此前 accept 循环是串行的）。

### 路由表更新

| 阶段 | 状态 | 验证 |
|------|------|------|
| 8 WS + Web UI + 独立 Shell | ✅ | 烟测：WS shell 与 `/api/*`、`/` 同端口通过；`go test -race ./...` 全绿 |
| 9 管理后台 + bun 构建 | ✅ | 后端 CRUD、策略热更新、接入引导、计费/租户预留；`bun run build[:linux|:mac|:win]` 产出两 bin |


- **控制消息用 JSON**：可读、调试友好；单条 `info` 量级下开销可忽略。若将来吞吐成为瓶颈，可换二进制编码而不动消息语义。
- **一条会话一条 uci_net 连接**：保留 `session_id` / `seq` 字段，为将来的干线多路复用留口；当前不做。
- **stdio 接缝丢元数据**：Gateway ↔ Shell 之间只有 UCI，端到端租户身份过不了这道缝；当前用启动参数 token 与后端配置解决，跨级联记账留待后续。
- **`quit` 即退**：Shell 收到 `quit` 立刻关闭连接，不再等待在途输出（与 UCI 语义一致）；用管道一次性灌命令时建议在 `quit` 前留出读取时间。
