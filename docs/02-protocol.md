# ws-ucinet 协议

> 版本 `ws-ucinet/1`。唯一真源是 [`internal/protocol`](../internal/protocol)，本文说明设计与线上格式。

---

## 1. 定位

ws-ucinet 是 stdio-uci 的网络兄弟：承载的仍然是 UCI 的行文本，只是换成 WebSocket 帧并把身份显式化。

设计约束：

1. **端口身份与连接方向解耦**。谁拨号由网络可达性决定；谁供能由 `HELLO.role` 决定。
2. **UCI 负载原样保留**。命令与输出按行封装成 JSON 字符串，字节不变（去掉行尾换行）。
3. **一条 WS 二进制消息 = 一个 JSON 信封**。WS 自带分帧，不需要长度前缀。
4. **UTF-8**。
5. **无会话恢复**。协议里没有 `seq`、`RESUME`、`REPLAY`；断线就是一条新会话。

---

## 2. 传输与端点

- 只支持 WebSocket：`ws://` 或 `wss://`。
- 默认端点路径 `/uci_net`。裸 `HOST:PORT` 由客户端补成 `ws://HOST:PORT/uci_net`。
- 单条消息上限 `protocol.MaxPayload`（16 MiB），超过即断开。
- 同一端口上还有控制台与管理 API；WS 升级与 HTTP 共享一个 listener。

---

## 3. 信封

```jsonc
{
  "session_id": "0f1e...",   // 接受方在 WELCOME 里分配，之后可省略
  "type": "UCI_IN",
  "payload": "position startpos moves e2e4",  // UCI 行：JSON 字符串；控制消息：JSON 对象
  "error": ""                                  // 仅 ERROR / AUTH_FAIL 使用
}
```

---

## 4. 消息类型

| type | 方向 | 说明 |
|------|------|------|
| `HELLO` | 拨号方 → 接受方 | 身份声明：版本、实现名、`role`、`node_id`、`max_sessions` |
| `WELCOME` | 接受方 → 拨号方 | 接受：版本、实现名、`session_id`、`auth_required`、回显 `role` |
| `AUTH` | 拨号方 → 接受方 | 令牌 |
| `AUTH_OK` / `AUTH_FAIL` | 接受方 → 拨号方 | 鉴权结果（失败时 `error` 带原因） |
| `UCI_IN` | 用电器 → 供电器 | 一行 UCI 命令 |
| `UCI_OUT` | 供电器 → 用电器 | 一行引擎输出（`info` 多行逐条） |
| `PING` / `PONG` | 双向 | 保活 |
| `CLOSE` | 双向 | 优雅关闭 |
| `ERROR` | 接受方 → 拨号方 | 协议错误 |

`UCI_IN` / `UCI_OUT` 只由端口角色决定方向，与谁拨号无关。

---

## 5. 握手

```
拨号方                                  接受方
  |  TCP/WS 连接（方向任意）              |
  |-------------------------------------->|
  |  HELLO{version, agent, role, ...}     |
  |-------------------------------------->|
  |  WELCOME{version, agent, sid, auth}   |
  |<--------------------------------------|
  |  AUTH{token}          （仅当需要）     |
  |-------------------------------------->|
  |  AUTH_OK / AUTH_FAIL                  |
  |<--------------------------------------|
  |  UCI_IN / UCI_OUT / PING / ...        |
```

### HELLO

```jsonc
{
  "version": "ws-ucinet/1",
  "agent": "uci_hub/0.3.0",
  "role": "provider",        // "consumer"（缺省）或 "provider"
  "node_id": "build-01-a1b2",// role=provider 时必填，跨重连稳定
  "max_sessions": 4          // provider 的总并发会话上限
}
```

- `role` 决定两边各持哪个端口；接受方在 `WELCOME.role` 里回显它接受的身份。
- `node_id` 标识**机器**而不是连接：同一个节点的多条链接在网关聚合成一个算力来源。它必须跨重连、跨重启稳定（shell 默认由主机名 + 地址 + 引擎路径派生）。
- `max_sessions` 只在 provider 链接上有意义：它是这台机器愿意提供的并发会话上限，也是它保持的链接数。

### WELCOME

```jsonc
{
  "version": "ws-ucinet/1",
  "agent": "uci_hub/0.3.0",
  "session_id": "…",
  "auth_required": true,
  "role": "provider"
}
```

### AUTH

```jsonc
{ "token": "…" }
```

令牌比较使用常量时间比较。服务端未配置令牌时不要求 `AUTH`。

---

## 6. 保活与关闭

- **双向探活**：两端各自每 5s 发一个 WebSocket 控制帧 ping（`DefaultPingInterval`），必须收到 pong 才算活着；10s 内没有 pong 就判死并断开（`DefaultIdleTimeout`）。控制帧不占 JSON 信封，空闲会话也照常探测。
- 为什么不用信封里的 `PING`/`PONG` 判活：控制帧由对端读循环自动应答，不依赖业务代码；而且 pong 有超时，半开连接（对端休眠、NAT 丢映射、网线拔掉）也能在 `PingInterval + IdleTimeout` 内被发现，而不是等 TCP 重传超时。
- 接收方仍然对信封里的 `PING` 回 `PONG`，兼容旧版只发信封心跳的对端；新版不再主动发信封 `PING`。
- 算力槽位空闲时也照常探活。探活失败与 `CLOSE`、读错误一样，会立刻把该链接从槽位池里摘掉，控制台随即不再显示这台机器。
- 派单前 hub 会先 ping 一次（最多等 3s），确认对端还活着才把槽位交给会话。
- `CLOSE` 表示有序结束。收到后对端不再读写；进程退出、`quit`、算力掉线都走这条路径。

---

## 7. 错误语义

- 握手失败（版本不符、未知 `role`、provider 缺 `node_id`、令牌错误）→ 回 `ERROR` 或 `AUTH_FAIL` 后断开。
- 运行中出现的未知控制消息**忽略**，为将来扩展留口。
- 算力端引擎起不来、或本地引擎退出 → 关闭该链接；网关把会话以 `info string` 告知客户端并断开。

---

## 8. 与旧 uci_net 的差异

| 旧 `uci_net/1` | 新 `ws-ucinet/1` |
|---|---|
| `seq` + `RESUME` / `REPLAY` / `RESUME_OK` / `RESUME_MISS` | 全部删除 |
| `HELLO.client` + `HELLO.hops` | `HELLO.agent`，无跳数 |
| `WELCOME.capacity/full/slots` | 只保留身份与鉴权 |
| 两个 WS 路径 `/ucinet` 与 `/uci_net` | 只保留 `/uci_net` |
| `/api/backends` 等管理面 | 只剩 status / engines / providers / guide |

不保留兼容：新旧端不能互通。
