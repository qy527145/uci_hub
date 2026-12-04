# 实现说明

> 代码结构、关键类型和测试范围。协议格式见 [02-protocol.md](./02-protocol.md)。

## 1. 包结构

```
cmd/uci_hub/        网关：flag / init / config
cmd/uci_cli/          适配器：flag / init / config

internal/protocol/      ws-ucinet 信封、消息类型、HELLO/WELCOME
internal/link/          一条连接：双向握手、UCI_IN/UCI_OUT 通道、保活、关闭
internal/transport/     WebSocket Conn / Listener（唯一的传输实现）
internal/engine/        引擎子进程；StartSession 应用 setoption、等 readyok、合并 stderr
internal/uci/           UCI 行分类、setoption 解析、bestmove/info/readyok 识别
internal/envkv/         -e KEY=VALUE 与 [engine] env 的解析
internal/config/        shell.toml / hub.toml 的读写与路径解析
internal/hub/           服务端：会话、本地引擎、算力槽位、管理 API、控制台
internal/shell/         适配器：client 模式（stdio↔ws）、server 模式（ws↔engine）
internal/testutil/      测试夹具：假引擎、启动网关、读行
web/                    React 控制台（Vite 单文件构建，嵌入二进制）
```

旧包 `internal/remote`、`internal/session` 已删除：没有恢复机制，就不需要客户端会话对象和状态追踪器。

## 2. 关键类型

### link.Link

一条 ws-ucinet 连接，对称地暴露两个方向：

```go
func Dial(ctx, t, addr, DialConfig) (*Link, error)   // 拨号方
func Accept(conn, ServerConfig) (*Link, error)       // 接受方

l.Send(line)          // 写 UCI_IN
l.SendOutput(line)    // 写 UCI_OUT
l.Commands() <-chan string   // 收 UCI_IN
l.Outputs()  <-chan string   // 收 UCI_OUT
l.Role() / NodeID() / Capacity() / SessionID()
l.Probe(timeout) / Done() / Close() / Kill()
```

握手两端共用一套读循环和同一套心跳：`Dial` 与 `Accept` 都会每 5s 发 WebSocket 控制帧 ping，10s 收不到 pong 就断开。谁用哪个通道由调用方按端口角色决定。

### hub.Server

```
sessions map[id]*session      客户端会话
providers map[nodeID]*provider 拨入的算力节点
engines []EngineConfig        本地引擎列表
loads map[engineID]int        每个引擎已用会话数
```

一次绑定（`Server.bind`）：先在启用中、未满、负载最低的本地引擎上 spawn 进程（失败换下一个），再按节点 ID 稳定顺序取一个 parked 链接；都失败则返回 `errNoCompute`。会话会保留这个错误，仅发一次 `info string`。

### hub.session

一个客户端连接。`serveConsumer` 读 `l.Commands()`；`ensure()` 惰性绑定一次并启动 `pump` 把引擎输出写回 `l.SendOutput`。绑定在会话建立时就发起（`go s.ensure()`），避免把引擎启动时间压到第一条命令。

### shell

- `clientRunner`：stdin → `l.Send`，`l.Outputs()` → stdout；断线缓冲、退避重连、首次连接失败时对 `uci`/`isready` 本地兜底并在连上后补发；`quit`/stdin 关闭时用一次 `isready` 排空在途搜索。
- `server`：按 `--max-sessions` 维持链接；每条链接在收到第一条命令时 `engine.StartSession`，引擎输出写 `UCI_OUT`；引擎退出即关链路，外层重连。

## 3. 控制台

单页 React（`web/src`）：

| 页面 | 内容 |
|------|------|
| 概览 | uptime、会话、算力来源（会话格、已用、待命链接）、在线会话；只读 |
| 管理后台 | 管理令牌解锁；本地引擎列表（显示名、路径、并发上限、`Name = Value` 选项）、拨入算力节点启停、服务策略占位 |
| 接入引导 | 客户端/算力端命令（按浏览器地址重写）、含下载的一键命令、按平台区分的 shell 下载、端口表 |

管理 API：

| 方法 | 路径 | 作用 |
|------|------|------|
| GET | `/api/status` | 状态快照 |
| GET/PUT | `/api/engines` | 读取/整体替换本地引擎列表（需管理令牌） |
| PATCH | `/api/providers?node=ID` | 启停一个拨入算力节点（需管理令牌） |
| GET | `/api/guide` | 接入引导所需内容，含 `admin` 表示是否需要令牌 |

管理令牌来自 `ADMIN_TOKEN` 或 `--admin-token`，为空时回退到控制台 `token`；两者都没有时管理接口不设防。引擎列表的改动写回 TOML 配置文件；算力节点的启停写入 `<config>-state.json`（`--state` 可覆盖）。网关重启后恢复；算力链接和会话不恢复。

## 4. 测试

`go test ./...` 覆盖：

| 包 | 用例 |
|----|------|
| `protocol` | 行文本字节保留、HELLO 编解码、版本兼容、角色归一化 |
| `link` | 双向握手、会话 ID 一致、命令/输出通道、provider 身份、AUTH 拒绝、保活 |
| `transport` | WS 往返、拨号失败、回环地址绕过代理、路径前缀 |
| `config` | 两种 TOML 读取、往返、server 模式校验、路径查找顺序 |
| `engine` / `uci` / `envkv` | 引擎进程、行分类、环境变量 |
| `hub` | 本地引擎透传、stderr 转发、无算力提示、多引擎按负载分配与启停、算力槽位、算力掉线、管理 API + 状态持久化、算力节点启停持久化 |
| `shell` | client 端到端、server 端到端（无本地引擎的网关）、断线兜底、脚本 quit 排空、bench stderr |

`go test -race ./...` 全绿。

## 5. 构建

```sh
go build -o bin/uci_hub ./cmd/uci_hub
go build -o bin/uci_cli ./cmd/uci_cli

bun run build          # 前端 + 两个二进制
bun run dev            # 前端 HMR + go run 网关
```
