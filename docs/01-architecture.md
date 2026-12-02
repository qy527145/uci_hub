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
- **Gateway / Node 的铁律**：向上永远是 **uci_net（作为服务端）**，向下永远把后端当成一个 **uci（stdio）引擎进程**来管。它不关心这个"引擎"是真引擎还是一个 Shell——它也分不出来。

**由这两条组合得到的关键结论：**

> **级联 = 把一个 Shell 插进 Gateway 的"引擎位"。**
> 不需要为"第 N 级网关"写任何特殊代码，因为 Gateway 的后端永远只有一种类型：UCI-stdio 引擎。

因此：
- **uci_net 客户端只有 Shell 一种，uci_net 服务端只有 Gateway/Node 一种。** 协议是严格的单向 C/S，不是对等 peer-to-peer，这让协议本身简单一大截。
- 用户界面用的 Shell 二进制，和 Gateway 用来够到下游的 Shell，是**同一个经过测试的二进制**。一份制品，两处复用。

### 2.3 节点只有一种，配置不同

Gateway 与算力服务器在结构上是**同一个东西**：一个 uci_net 服务端 + 一个 uci-stdio 后端。区别只在后端配置：

- **算力服务器（Node）** = uci_net 服务端，后端 = **真引擎进程**。保持极简、无状态、可随意横向扩。它是前身 `server.py` 的进化版。
- **Gateway** = uci_net 服务端，后端 = **一组 Shell**（Shell 再去连下游节点），额外叠上鉴权/计费/会话/调度策略层。
- **Gateway 不配下游算力时** = 可被上游 Gateway 调度的中间层，机制与 Gateway 相同。

> 一套核心代码 + 一份 Shell 代码，用不同 profile 跑出全部角色。

---

## 3. 目标拓扑（三层定稿）

实际部署绝大多数情况是三层，不做无限级联（但机制上天然支持，见 2.2）：

```
用户侧                          Gateway（唯一的"大脑"）                 算力侧
界面 --uci--> Shell_u --uci_net--> ┌────────────────────────┐
                                   │ 鉴权 / 计费 / 会话 / 调度  │
                                   │  ┌ Shell_g1 ─uci_net──┼──> 算力服务器A --uci--> pikafish
                                   │  ├ Shell_g2 ─uci_net──┼──> 算力服务器B --uci--> pikafish
                                   │  └ Shell_g3 ─uci_net──┼──> 算力服务器C --uci--> stockfish
                                   └────────────────────────┘
```

- 界面通过 Shell_u 接入 Gateway。
- Gateway 后台可配置**多台算力服务器**。
- 每个 Shell_g 背后是从算力资源池中**动态调度**出来的算力。
- 算力服务器只提供基础算力；**所有计费、会话管理等逻辑统一放在 Gateway 侧**。

### 级联的回归（免费）

因为"Gateway 不配算力服务器时自己也能被上游调度"，级联以最干净的形式回来了：上游 Gateway 调度一个下游 Gateway，用的还是"启动一个 Shell_g 连过去"的同一机制，**完全不关心**下游背后是真引擎还是又一层 Gateway。级联是配置的自然结果，不需要专门代码。

---

## 4. 角色模型（最终）

一份核心二进制 `uci_hub`（暂名），四种 profile，全由配置区分：

| profile | 向上 | 向下（后端） | 职责 |
|---------|------|-------------|------|
| `shell` | uci（stdio，面向界面或上游 Gateway 的引擎位） | uci_net 客户端（连下游节点） | stdio ↔ 网络转换；断线重连；握手透传 |
| `node` | uci_net 服务端 | **真引擎进程** | 提供基础算力；简单、无状态、可横向扩 |
| `gateway` | uci_net 服务端 | **一组 shell** + 策略层 | 鉴权 / 计费 / 调度 / 会话恢复 |
| `gateway`（无下游算力） | uci_net 服务端 | 一组 shell（连下游 Gateway） | 可被上游调度的中间层 |

外加：**一键部署脚本**（主要服务 `node`，也能装 `gateway`）。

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
| 会话恢复 | 保留窗口时长 / 是否跨机重放 | 状态快照、重连挂接、重放 |

代码里每个策略点是一个 Go `interface` + 若干内置实现，配置里用字符串选实现。

**每台算力服务器带自己的配置**：线程数、Hash、最大并发会话、是否允许排队、引擎类型……既是算力服务器自描述，也是 Gateway 的调度输入。

---

## 7. Go 模块划分（建议）

```
cmd/uci_hub/             # main，子命令/profile：shell / node / gateway
internal/protocol/       # uci_net 帧编解码 + 消息类型（整个系统唯一真源）
internal/transport/      # Transport 接口 + tcp/、ws/ 实现（可插拔）
internal/session/        # Session 对象 + 状态机 + 状态快照（position/setoption）
internal/uci/            # UCI 行解析：区分命令类型、识别 uciok/readyok/bestmove
internal/shell/          # 对界面/上游的 UCI 端 + 重连 + 本地重放
internal/node/           # 引擎进程管理：启动/isready握手/崩溃重启/多行info分帧
internal/gateway/        # 会话注册表 + 路由器 + 后端池 + 策略层 + 级联拨号
scripts/                 # 算力服务器一键部署脚本
```

### 三个关键接口（级联与可插拔的支点）

```go
// 一跳传输，TCP/WS/QUIC 都实现它
type Transport interface {
    Dial(ctx context.Context, addr string) (Conn, error)
    Listen(addr string) (Listener, error)
}

// "一个可被上游当引擎用的东西" —— Node 和 Gateway 都实现它。
// 这是级联能递归展开的根本：上游只认这个接口。
type Backend interface {
    OpenSession(ctx context.Context, meta SessionMeta) (Session, error)
}

// 一条逻辑会话：写入 UCI 命令行，读出引擎输出行
type Session interface {
    Send(line string) error          // 界面 → 引擎
    Recv() (<-chan string, error)    // 引擎 → 界面（流式，info 多行）
    Snapshot() State                 // 当前 position/setoption/ucinewgame
    Restore(State) error             // 重连后重放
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
