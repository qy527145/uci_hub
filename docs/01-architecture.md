# UCI Hub 架构设计

> 云端 UCI 引擎接入与调度系统。把"在远端运行引擎、通过网络传输推理结果"的理念，重新设计成一套分层、可级联、可多租户的架构。

本文档是架构总纲。协议细节见 [02-protocol.md](./02-protocol.md)，部署见 [03-deployment.md](./03-deployment.md)，落地计划见 [04-roadmap.md](./04-roadmap.md)。

---

## 1. 背景与目标

### 1.1 由来

前身是一个 TCP 裸管道 demo：服务端每来一个连接就 `spawn` 一个真引擎进程，把 socket 字节原样喂给引擎 stdin、把引擎 stdout 原样回吐；客户端把界面的 UCI 命令转发到 socket、把结果写回 stdout。能跑，但有几处硬伤，正是本次重做要解决的：

- **无协议分帧**：按固定字节 `recv`，UCI 是行协议，长 `info` 行会被截断/粘包；编码还写死 `gbk`。
- **无会话概念**：连接即会话，断了全丢，无法重连、迁移、复用。
- **无鉴权、无路由**：谁连上都给开引擎，一个连接焊死一个后端。
- **资源模型粗暴**：N 个客户端 = N 个常驻引擎，无调度、排队、抢占。
- **不可级联**：服务端只会 spawn 本地进程，不能把"另一个服务端"当引擎接入。

### 1.2 设计目标

1. **不实现引擎本身**，只按 UCI 标准接入，底层可灵活接入各种实现 UCI 标准的引擎（pikafish / stockfish / …）。
2. 实现一个**空壳客户端（Shell）**：对界面是一个正常的 UCI 引擎程序；对自身只需配好云端地址、定义好通信协议，即可用云端算力提供 UCI 引擎能力。
3. **网关（Gateway）做会话管理、鉴权、计费、调度、路由**；算力服务器只提供基础算力，保持简单、无状态、可横向扩展。

### 1.3 技术选型与定位（已决策）

- **实现语言：Go**。天生适合高并发网关、单二进制好分发、引擎进程管理方便。
- **首要场景：先个人自建云引擎，架构留多租户余地**。核心只提供机制，多租户切面作为中间件叠加，不动核心。
- **会话恢复：保留后端 + 重放状态**。断线重连时尽量保住远端引擎与其在算的结果，必要时用状态快照重放恢复局面。

---

## 2. 核心洞察

### 2.1 UCI 是面向 stdio 的协议，我们要定义它的网络标准

UCI 本身是界面与引擎之间的 **stdio 行协议**。本项目的核心工作，是定义一套 **`uci_net`**：承载 UCI 语义的网络标准协议（带分帧、会话、重连、用量）。详见 [02-protocol.md](./02-protocol.md)。

### 2.2 两条铁律，推导出整个系统

系统只有两类网络角色，各守一条不变量：

- **Shell 的铁律**：向上永远是 **uci（stdio）**，向下永远是 **uci_net（作为客户端）**。它就是个 "stdio ↔ 网络" 转换器。它不关心向上接的是人的界面，还是某个 Gateway 的"引擎位"——它分不出来，也不需要分。
- **Gateway 的铁律**：向上永远是 **uci_net（作为服务端）**，向下永远把后端当成一个 **uci（stdio）引擎进程**来管。它不关心这个"引擎"是本地真进程、一个 Shell，还是另一台 Gateway——它也分不出来。

**由这两条组合得到的关键结论：**

> **级联 = 把一个 Shell 插进 Gateway 的"引擎位"。**
> 不需要为"第 N 级网关"写任何特殊代码，因为 Gateway 的后端永远只有一种类型：UCI-stdio 引擎。

因此：
- **uci_net 客户端只有 Shell 一种，uci_net 服务端只有 Gateway 一种。** 协议是严格的单向 C/S，不是对等 peer-to-peer，这让协议本身简单一大截。
- 用户界面用的 Shell 二进制，和 Gateway 用来够到下游的 Shell，是**同一个经过测试的二进制**。一份制品，两处复用。

### 2.3 只有一种服务端，能力由配置决定

Gateway 与算力服务器在结构上是**同一个东西**：一个 uci_net 服务端 + 一个 uci-stdio 后端。原先独立的 `node` 角色已经并入 Gateway，区别只在配置：

- **`[engine] engine_path` 有值** = 这个 Gateway 自己 spawn 引擎，每会话一个进程。它就是原来的算力服务器。
- **`[engine]` 留空** = 纯调度器：控制台 + 会话管理，把会话路由到 `[[backends]]`。
- **`[upstream] url` 有值** = 主动拨向上游 Gateway 并声明自己是 `provider` 算力。连接即注册，失败不影响本地服务。
- **两者都没有** = 可被上游调度、但暂时没有算力可转发的中间层。

> 一个二进制 + 一份 Shell，配置决定它站在拓扑的哪一层。

---

## 3. 目标拓扑（三层定稿）

实际部署绝大多数情况是三层，不做无限级联（但机制上天然支持，见 2.2）：

```
用户侧                          Gateway（唯一的"大脑"）                 算力侧
界面 --uci--> Shell_u --ws--> ┌────────────────────────┐
                              │ 鉴权 / 计费 / 会话 / 调度  │
                              │  [engine] 本地引擎 ─────┼──> pikafish
                              │  [[backends]] ─ws───────┼──> 算力 Gateway A --engine--> pikafish
                              │  [[backends]] ─ws───────┼──> 算力 Gateway B --engine--> stockfish
                              └────────────────────────┘
```

- 界面通过 Shell_u 接入 Gateway。
- Gateway 可以自己 spawn 引擎（`[engine]`），也可以把会话路由到下游 Gateway（`[[backends]]`），或两者并存。
- 下游 Gateway 通过 `[upstream]` 主动拨入上游并声明 `provider`；上游把同一 `node_id` 的多条连接聚合成一个后端。**中心从不拨号**，所以算力机可以在 NAT 后面。
- **所有计费、会话管理等逻辑统一放在 Gateway 侧**。

### 级联的回归（免费）

上游 Gateway 调度一个下游 Gateway，用的还是同一套 uci_net 客户端机制，**完全不关心**下游背后是本地引擎还是又一层 Gateway。级联是配置的自然结果，不需要专门代码。跳数上限（`policy.max_hops`，默认 1）防止自动接入形成的环路把会话无限转发。

---

## 4. 角色模型（最终）

两个二进制，两个角色，全部行为由配置区分：

| 程序 | 向上 | 向下（后端） | 职责 |
|------|------|-------------|------|
| `uci_shell` | uci（stdio，面向界面或上游 Gateway 的引擎位） | uci_net 客户端（WS） | stdio ↔ 网络转换；断线重连；握手透传 |
| `uci_gateway` | HTTP 控制台 + 管理 API + uci_net 服务端 | 本地引擎进程 / 下游 Gateway / 拨入的 provider 连接 | 鉴权 / 计费 / 调度 / 会话恢复 / 可选算力 |

`uci_gateway` 的四种配置形态：

| 配置 | 行为 |
|------|------|
| `[engine]` 有 `path` | 算力服务器：每会话一个引擎进程 |
| `[engine]` 为空 | 纯调度器：只路由 `[[backends]]` |
| `[upstream]` 有 `url` | 拨向上游，作为它的 provider 算力（连接即注册） |
| 都没有 | 中间层：可被上游调度，但没有算力可转发 |

外加：**一键部署脚本** `scripts/install-gateway.sh`（装二进制、拉引擎、写配置、装服务、可选拨入上游）。

---

## 5. 关键机制

### 5.1 会话亲和（必须）

UCI 引擎是**有状态的**（当前局面、hash 表、学习）。因此路由是**会话粒度**绑定后端，不是请求粒度：

- 注册表存 `session_id → backend 实例`，整条会话生命周期粘住同一后端。
- 调度只发生在**会话建立那一刻**，之后不迁移（除非故障恢复）。
- 多租户时在其上叠配额/隔离。

### 5.2 会话恢复：保留后端 + 重放状态（逐跳本地）

会话状态可用极少信息完整描述（UCI 引擎本身不持久化历史，只认当前 position）：
- 最近的 `setoption *` 集合
- `ucinewgame` 标记
- 最后一条 `position ...`

恢复是**逐跳本地**的，每一跳各自处理，Gateway 是唯一需要记账的点：

- `界面 ↔ Gateway` 断：Gateway 保住整条链路（Shell_g + 远端引擎）在**保留窗口**内不回收；重连后用 `seq` 对齐去重，补发缓冲的 `info/bestmove`——**长思考不白费**（这是"保留后端"优于"仅重连"之处）。
- `Gateway ↔ 算力服务器` 断：Gateway 用缓存的 `setoption + position` 换一台算力服务器**重放恢复**，对用户透明。
- **算力服务器自己不需要任何会话持久化**——符合其"傻"的定位。

### 5.3 握手透传（不要本地应答）

Shell 在握手期**默认透传**，不本地应答：`uci` → `uciok` 之间的 `id name` 和 `option` 列表必须一路穿到真引擎再带回，顶层界面才能看到真引擎的真实名字与真实选项（线程数、Hash、NNUE 路径等）。

- 握手、`option` 列表、`setoption`、`bestmove`、`info`：**逐跳透传**，每个接缝按行缓冲。
- 本地应答仅作为**掉线降级兜底**（网络断了，临时回个 `readyok` 之类，避免界面卡死）。

### 5.4 计费数据来源

Gateway 在其 uci_net 服务端一侧，天然能看到每条会话的 `go`/`bestmove`、思考时长、算力占用时间。**计费所需的一切都在 Gateway 手里，不依赖算力服务器上报。**

### 5.5 拨入式算力（连接即注册，连接即健康）

真实拓扑里只有控制台所在的 Gateway 是所有人都能访问的；Shell 和算力机都在内网。因此**中心从不拨号**，算力侧的 Gateway 主动拨入并声明 `HELLO.role = "provider"`：

- **连接即注册**：算力机按 `[engine] max_sessions` 拨入同样数量的长连接，每条连接就是一个空闲槽位。`HELLO` 里带 `node_id`、引擎类型和总容量，上游据此把这些连接聚合成一个后端。没有地址要上报，没有 TTL，没有租约。
- **连接即健康**：连接还在就是活的，断开即容量减少。算力机按指数退避自动重连；中心重启后它们会自己回来。因此 provider 后端不参与探活（`health_interval` 只对静态 `[[backends]]` 有意义）。
- **调度语义不变**：槽位为空时该后端 `Available() == false`，`allocation = queue` 会让会话等待而不是报错。取到槽位后，会话看到的仍是一个普通的 `clientConn`，快照重放、计费、故障切换全部复用现有路径。
- **一次性槽位**：槽位用掉就作废，算力机补一条。反向链路不做 `RESUME`；断开后由上游用 `setoption + position` 快照在另一条槽位上重放。
- **跳数上限**（`max_hops`）只约束 consumer 连接：provider 连接不转发别人的会话，不参与环路风险。

---

## 6. 设计总纲：机制 vs 策略

> **Gateway 核心只提供机制（mechanism），所有取舍都是策略（policy），策略由配置注入。**

"功能丰富灵活"不等于"核心复杂"：核心只认接口，用户用配置自己取舍。可插拔的策略点：

| 策略点 | 配置决定 | 机制侧（代码固定提供） |
|--------|---------|---------------------|
| 后端生命周期 | 按需 / 预热池 / 池大小 / 空闲回收 | 启动、ready 探活、回收 Shell_g |
| 算力分配 | 独占 / 排队 / 配额 / 降配（减线程、限时） | 会话→后端绑定、排队队列、`setoption` 改写 |
| 调度选机 | 轮询 / 最少负载 / 引擎类型亲和 / 权重 | 后端健康表、负载采集、选择器接口 |
| 鉴权计费 | token 规则 / 计费口径（时长/次数）/ 配额 | 会话级埋点、用量累计 |
| 算力接入方向 | `[upstream] mode = provider` 或静态 `[[backends]]` | provider 连接池、`node_id` 聚合、槽位取出 |
| 会话恢复 | 保留窗口时长 / 是否跨机重放 | 状态快照、重连挂接、重放 |

代码里每个策略点是一个 Go `interface` + 若干内置实现，配置里用字符串选实现。

**每台算力服务器带自己的配置**：线程数、Hash、最大并发会话、是否允许排队、引擎类型……既是算力服务器自描述，也是 Gateway 的调度输入。

---

## 7. Go 模块划分（建议）

```
cmd/uci_hub/             # main，子命令/profile：shell / gateway
cmd/uci_shell/           # 独立 shell 二进制
cmd/uci_gateway/         # 独立 gateway 二进制（含 init）
internal/protocol/       # uci_net 消息类型（整个系统唯一真源）
internal/transport/      # WS 传输（Conn / Listener）
internal/session/        # 状态机 + 状态快照（position/setoption）
internal/uci/            # UCI 行解析：识别 uciok/readyok/bestmove
internal/shell/          # 对界面的 UCI 端 + 重连 + 本地重放
internal/engine/         # 引擎进程：启动 / stdio 行管道 / 退出
internal/gateway/        # 会话 + 调度 + 本地引擎 + provider 链路 + 控制台
scripts/                 # 一键部署脚本
```

### 三个关键接口（级联与可插拔的支点）

```go
// 一跳传输。现在只有 WS 一种实现。
type Transport interface {
    Dial(ctx context.Context, addr string) (Conn, error)
}

// Gateway 的后端只有一种抽象：一个能被写入 UCI 行、读出输出的东西。
// 远端连接、本地引擎进程、Shell_g 都实现同一个 surface，所以级联递归。
type clientConn interface {
    Send(line string) error
    Lines() <-chan string
    SessionID() string
    Close() error
}
```

> `gateway` 对 `shell` 暴露 `Backend`；`gateway` 内部又去 `Dial` 下游的 `Backend`（可能是 node，也可能是另一个 gateway）。同一个 `Backend` 接口，级联天然递归。

---

## 8. 已接受的代价与取舍记录

- **stdio 接缝丢元数据**：中间 `Gateway --uci(stdio)--> Shell` 是纯 UCI，会在接缝处丢掉 uci_net 层的 session_id、seq、鉴权 token、链路追踪、租户身份。
  - *好处*：会话恢复变成逐跳本地，比端到端贯穿 session_id 更简单、更健壮。
  - *代价*：端到端身份过不了这道缝。将来多租户跨级联计费时，需用别的办法带身份（如 Shell 启动带租户 token，或借 UCI `setoption` 捎带）。**当前"留余地"，知道这道缝在哪即可。**
- **每会话一个 Shell 进程、无干线多路复用**：Gateway ↔ 下游是 N 条独立 uci_net 连接（N = 上游会话数）。对象棋负载（会话少、长命、流量低）完全够用。**但 uci_net 协议保留 session_id / 多路复用字段**，以后真要加对等干线时能用；实现上现在只做 Shell 级联这一种。
