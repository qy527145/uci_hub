# uci_hub

一个象棋云引擎平台。把"在远端运行 UCI 引擎、通过网络传输推理结果"的理念，重新设计成一套分层、可级联、可多租户的架构。

设计文档见 [docs/](./docs/)：
- [架构总纲](./docs/01-architecture.md)
- [uci_net 协议](./docs/02-protocol.md)
- [部署与配置](./docs/03-deployment.md)
- [路线图](./docs/04-roadmap.md)
- [实现说明](./docs/05-implementation.md)

## 实现

两个二进制，两种角色：

| 程序 | 向上 | 向下 |
|------|------|------|
| `uci_shell` | UCI（stdio，界面或上游 Gateway 的引擎位） | uci_net 客户端（WebSocket） |
| `uci_gateway` | HTTP 控制台 + 管理 API + WS uci_net 服务端 | 本地 UCI 引擎进程（配置 `[engine]` 时），或下游 Gateway（WebSocket） |

原来独立的 `node` 角色已并入 gateway：**配了 `[engine] engine_path` 的 gateway 就是算力服务器，没配就是纯调度器**。一个 gateway 可以同时是控制台、调度者、本地算力和别人的算力；通过 `[upstream]` 主动拨入上游并声明为 `provider`。连接方向由网络可达性决定：公网 gateway 只接受连接，内网的 Shell 和算力机都拨进来。

传输只剩 WebSocket，`uci_net` 每条 WS 二进制帧承载一个 JSON 信封，不再有长度前缀分帧。地址可省略协议前缀，`HOST:PORT` 按 `ws://HOST:PORT` 处理。

已落地：WS 传输、单端口（控制台 + 管理 API + `/ucinet`）、握手透传、会话状态快照（`setoption` / `ucinewgame` / `position`）、保留窗口 + `seq` 补发、`RESUME` / `REPLAY` 恢复、后端故障切换重放、四种调度器、on-demand / pool 生命周期、独占/排队分配、本地引擎（每会话一个进程）、拨入式算力（连接即注册、连接即健康）、provider 槽位池、静态后端主动探活、跳数上限、服务端接入引导、Gateway 侧计量、token 鉴权、引擎崩溃自动重建、级联。

## 构建

```sh
# 多合一二进制（shell / gateway 子命令）
go build -o bin/uci_hub ./cmd/uci_hub

# 独立二进制
go build -o bin/uci_shell ./cmd/uci_shell
go build -o bin/uci_gateway ./cmd/uci_gateway
```

Web 管理界面源码在 `web/`，使用 bun + Vite + React 构建为单文件，已嵌入二进制：

```sh
cd web && bun install && bun run build   # 输出到 internal/gateway/webdist/
```

## 快速开始

一条命令起一个带本地引擎的 gateway：

```sh
./bin/uci_gateway init --engine-path /usr/local/bin/pikafish --engine-type pikafish
./bin/uci_gateway                             # 自动读取 init 写入的配置

# 同一端口同时提供：管理后台 http://127.0.0.1:11717/
#                   WS 接入  ws://127.0.0.1:11717/ucinet
# 客户端接入（棋类 GUI 把下面命令当引擎加载）
./bin/uci_shell --addr ws://127.0.0.1:11717
./bin/uci_shell --addr 127.0.0.1:11717        # 裸地址按 ws:// 处理

# GUI 通常不能传参数：先 init 写入用户配置，之后直接加载二进制即可
./bin/uci_shell init --addr ws://127.0.0.1:11717 [--token TOKEN]
./bin/uci_shell                               # 自动读取 init 的配置

# 或者用管道驱动
printf 'uci\nisready\ngo depth 20\nquit\n' | ./bin/uci_shell --addr 127.0.0.1:11717
```

不想在 gateway 进程里跑引擎，就把 `[engine]` 留空，再用 `[[backends]]` 指向另一台 gateway；一台机器有多个引擎时，起多个 gateway 各占一个端口，各自配置自己的 `[engine]`。`uci_gateway init` 会把状态文件按配置文件名派生（`gateway.toml` → `gateway-state.json`），同目录多实例不会互相覆盖。

## 测试

```sh
go test ./...
go test -race ./...
```

测试内置一个假引擎（`internal/testutil`），覆盖握手掌路、多行 `info`、`bestmove`、会话恢复/重放、引擎崩溃重启、Gateway 故障切换、级联、池化和计费。
