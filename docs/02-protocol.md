# uci_net 协议草案

> `uci_net` 是承载 UCI 语义的网络标准协议。UCI 本身是面向 stdio 的行协议；`uci_net` 给它加上分帧、会话、重连、用量上报。
>
> **本文件是草案（DRAFT），尚未定稿。** 字段会在实现 shell / gateway 的过程中收敛。本项目唯一的真源是最终实现的 `internal/protocol`；这里是它的设计说明。

---

## 1. 设计原则

1. **角色与传输方向解耦**：谁拨号由网络可达性决定（内网的一方只能拨出去），谁扮演哪个会话角色由 `HELLO.role` 协商决定。`consumer` 发 `UCI_IN`、收 `UCI_OUT`；`provider` 相反。Shell 永远是 consumer，算力 Gateway 拨上游时是 provider。缺省是 consumer，所以不声明 role 的对端行为与旧版完全一致。
2. **UCI 负载保持原样行文本**：UCI 命令/输出仍是行文本，只是被封进消息。Gateway 解包后能原样喂给任何标准 UCI 引擎——呼应"不实现引擎，只按 UCI 标准接入"。
3. **编码统一 UTF-8**：不再用 `gbk`。
4. **分帧明确**：WebSocket 二进制帧天然分帧，一条 WS 消息承载一个 JSON 信封，不需要长度前缀。
5. **为未来留口**：保留 `session_id` / 多路复用字段，当前实现可只跑一条会话一连接，但协议不锁死。

---

## 2. 传输层（Transport）

**只保留 WebSocket**（`ws://` / `wss://`）。原始 TCP 与长度前缀分帧已删除：

- 一条 WS 二进制消息 = 一个 JSON `Message`，边界由 WS 自己保证。
- 地址可省略协议前缀，`HOST:PORT` 按 `ws://HOST:PORT` 处理。
- 公网可达性由连接方向解决：Gateway 只需要一个公网端口，Shell 与算力机都主动拨入，不依赖任何隧道工具。

---

## 3. 帧结构（Frame）

```
WebSocket binary message
└── payload: 一个 JSON 编码的 Message
```

- 没有 `length` 前缀：WS 帧边界即是消息边界。
- 单条消息上限 `protocol.MaxPayload`（16 MiB），超过即断开。

> 编码格式用 **JSON**（控制消息）+ JSON 字符串（UCI 负载，保留原始行文本）。稳定后再评估是否换 protobuf/msgpack。

---

## 4. 消息模型（Message）

每帧封一条消息，核心字段：

```jsonc
{
  "session_id": "uuid",   // 贯穿会话的标识（由 Gateway 分配）；为未来多路复用保留
  "seq":        123,       // 序号，用于重连后去重/续传
  "type":       "UCI_IN",  // 见消息类型表
  "payload":    "position startpos moves ..."  // UCI 命令/输出行；或控制消息的结构体
}
```

- UCI 的**有状态命令**（`position` / `setoption` / `ucinewgame`）在 Shell 或 Gateway 侧额外记成"会话状态快照"，作为重连续传与后端迁移的基础。

---

## 5. 消息类型（草案）

分五类。具体字段待实现时敲定。

### 5.1 握手类

| type | 方向 | 说明 |
|------|------|------|
| `HELLO` | 拨号方 → 接受方 | 自我介绍：协议版本、`client`、`role`（`consumer` / `provider`）、期望引擎类型、`node_id`、总容量 |
| `WELCOME` | 接受方 → 拨号方 | 接受：分配 `session_id`、回显 `role`、服务端能力、期望的槽位数 `slots` |
| `AUTH` | 拨号方 → 接受方 | 鉴权（token 等） |
| `AUTH_OK` / `AUTH_FAIL` | 接受方 → 拨号方 | 鉴权结果 |

> `role` 只在握手时协商一次。握手之后线上字节与方向无关：`UCI_IN` 永远表示"一行命令给引擎"，`UCI_OUT` 永远是引擎输出。每条连接只是把这两个方向映射到自己的读/写。
>
> `provider` 必须带 `node_id`：算力机可能同时开 N 条连接，上游按 `node_id` 把它们聚合成**一个**容量为 N 的后端，而不是 N 个后端。`node_id` 必须跨重连稳定。

### 5.2 数据类（承载 UCI）

| type | 方向 | 说明 |
|------|------|------|
| `UCI_IN` | consumer → provider | 界面 → 引擎的一行 UCI 命令 |
| `UCI_OUT` | provider → consumer | 引擎 → 界面的一行输出（`info` 多行逐条，按行切分） |

> 握手、`option` 列表、`setoption`、`bestmove`、`info` 全部**逐跳透传**，每个接缝按行缓冲。本地应答仅作掉线降级兜底。

### 5.3 控制类

| type | 方向 | 说明 |
|------|------|------|
| `PING` / `PONG` | 双向 | 保活探测（替代裸 TCP keepalive 的脆弱设置） |
| `CLOSE` | 双向 | 优雅关闭会话 |
| `ERROR` | S→C | 错误上报（后端崩溃、容量不足、鉴权失效等） |

### 5.4 重连/恢复类

| type | 方向 | 说明 |
|------|------|------|
| `RESUME` | C→S | 带 `session_id` + 最后已确认 `seq` 请求恢复既有会话。只存在于 consumer ↔ Gateway 这一跳；反向 provider 链路是一次性槽位，不做补发 |
| `RESUME_OK` | S→C | 后端仍在保留窗口内，重新挂接；随后补发缓冲输出 |
| `RESUME_MISS` | S→C | 后端已回收，需客户端重放状态快照（`setoption + position`） |
| `REPLAY` | C→S | 重放状态快照以在新后端上恢复局面 |

### 5.5 用量/计费类（Gateway 侧使用）

| type | 方向 | 说明 |
|------|------|------|
| `USAGE` | 内部 | 会话级用量埋点：思考时长、`go`/`bestmove` 次数、算力占用时间 |

> 计费数据 Gateway 自己就能从 `UCI_IN`/`UCI_OUT` 流里采集，不依赖下游上报。`USAGE` 主要是 Gateway 内部累计/落库的消息形态。

---

## 6. 会话状态快照（State）

重连重放所需的最小集合（UCI 引擎只认当前局面，不持久化历史）：

```jsonc
{
  "options":     { "Threads": "8", "Hash": "1024", "EvalFile": "..." }, // 累积的 setoption
  "newgame":     true,                                                   // ucinewgame 标记
  "position":    "position startpos moves e2e4 ..."                      // 最后一条 position
}
```

恢复流程：`RESUME` 命中保留窗口则直接挂接 + 补发；未命中则 `REPLAY` 把 `options + position` 重放到新后端。

---

## 7. 保活与超时

- 用 `PING`/`PONG` 做应用层保活，取代脆弱、平台相关的 TCP keepalive socket 选项。
- 保留窗口（会话断线后后端保留时长）由 Gateway 配置，默认值待定（建议 30~60s 起）。

---

## 8. 待定 / 开放问题

- [ ] 编码格式：JSON 先行，是否换 protobuf/msgpack，何时换。
- [ ] 鉴权具体形态：token 结构、是否 JWT、租户身份如何过 stdio 接缝（见架构文档第 8 节"已接受代价"）。
- [ ] `seq` 的确认语义：累计确认还是逐条 ack。
- [ ] 多路复用：当前一会话一连接；干线多路复用字段先保留不实现。
- [ ] 版本协商：`HELLO` 里协议版本不兼容时的降级策略。
