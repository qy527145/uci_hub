# uci_hub

一个象棋云引擎平台。把"在远端运行 UCI 引擎、通过网络传输推理结果"的理念，重新设计成一套分层、可级联、可多租户的架构。

设计文档见 [docs/](./docs/)：
- [架构总纲](./docs/01-architecture.md)
- [uci_net 协议](./docs/02-protocol.md)
- [部署与配置](./docs/03-deployment.md)
- [路线图](./docs/04-roadmap.md)
- [实现说明](./docs/05-implementation.md)

## 实现

单个 Go 二进制（`uci_hub`），三种 profile 覆盖全部角色；另有独立的 `uci_shell` 二进制：

| profile | 向上 | 向下 |
|---------|------|------|
| `shell` / `uci_shell` | UCI（stdio，界面或上游 Gateway 的引擎位） | uci_net 客户端（TCP 或 WebSocket） |
| `node` | uci_net 服务端 | 真 UCI 引擎进程 |
| `gateway` | uci_net 服务端 + 可选 Web UI（React） | 下游 Node / Gateway（uci_net），或真实 Shell_g 进程 |

已落地：长度前缀分帧的 `uci_net` 协议（JSON 信封 + 原样 UCI 行）、TCP transport、**WebSocket transport**（`ws://` / `wss://`）、**单端口复用**（同一端口同时提供 Web UI、`/api/status` 状态接口、`/ucinet` WS uci_net）、握手透传、会话状态快照（`setoption` / `ucinewgame` / `position`）、保留窗口 + `seq` 补发、`RESUME` / `REPLAY` 恢复、后端故障切换重放、四种调度器、on-demand / pool 生命周期、独占/排队分配、Gateway 侧计量、token 鉴权、引擎崩溃重启、级联。

## 构建

```sh
# 多合一二进制（shell / node / gateway 子命令）
go build -o bin/uci_hub ./cmd/uci_hub

# 独立 shell 二进制（部署到棋类 GUI 旁，不携带 node/gateway 代码）
go build -o bin/uci_shell ./cmd/uci_shell
```

Web 管理界面源码在 `web/`，使用 bun + Vite + React 构建为单文件，已嵌入二进制：

```sh
cd web && bun install && bun run build   # 输出到 internal/gateway/webdist/
```

## 快速开始

用仓库里的示例配置（把 `ENGINE_PATH` 换成真实的 pikafish / stockfish）：

```sh
cp examples/node.toml node.toml
cp examples/gateway.toml gateway.toml
# 编辑 node.toml 的 engine_path，gateway.toml 的 [[backends]] 指向 node

./bin/uci_hub node --config node.toml
./bin/uci_gateway --config gateway.toml        # 默认 0.0.0.0:11717

# 同一端口同时提供：管理后台 http://127.0.0.1:11717/
#                   WS 接入  ws://127.0.0.1:11717/ucinet
# 客户端接入（棋类 GUI 把下面命令当引擎加载）
./bin/uci_shell --addr ws://127.0.0.1:11717
./bin/uci_shell --addr 127.0.0.1:11717         # 纯 TCP 也可

# GUI 通常不能传参数：先 init 写入用户配置，之后直接加载二进制即可
./bin/uci_shell init --addr ws://127.0.0.1:11717 [--token TOKEN]
./bin/uci_shell                                # 自动读取 init 的配置

# 或者用管道驱动
printf 'uci\nisready\ngo depth 20\nquit\n' | ./bin/uci_shell --addr 127.0.0.1:11717
```

Gateway 默认单端口（`--host 0.0.0.0 --port 11717`）：`/` 是 React 管理后台，`/api/*` 是管理 API，`/ucinet` 是 WebSocket uci_net，同时该端口也接受原生 TCP uci_net 连接（首字节嗅探分流）。

## 测试

```sh
go test ./...
go test -race ./...
```

测试内置一个假引擎（`internal/testutil`），覆盖握手掌路、多行 `info`、`bestmove`、会话恢复/重放、引擎崩溃重启、Gateway 故障切换、级联、池化和计费。
