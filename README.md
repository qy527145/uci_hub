# uci_hub

象棋云引擎平台。把 UCI 引擎的算力通过网络提供出去，核心是两件事：

- **stdio-uci**：原生的 UCI 行协议，走进程的 stdin/stdout。
- **ws-ucinet**：把同样的 UCI 行搬上 WebSocket 的标准协议，带身份、鉴权、保活。

## 端口模型

协议分**公口**和**母口**：

| 角色 | 端口 | 含义 |
|------|------|------|
| 供电器 | 母口 | 提供算力：收 `UCI_IN`，回 `UCI_OUT` |
| 用电器 | 公口 | 使用算力：发 `UCI_IN`，收 `UCI_OUT` |

一端对着引擎，就是供电器；一端对着界面，就是用电器。公母由 **HELLO 里声明的身份**决定，和谁发起 TCP/WebSocket 连接无关——双方都可以拨号。

| 设备 / 模式 | 公口（用电器） | 母口（供电器） |
|---|---|---|
| 原生 UCI 引擎（皮卡鱼等） | — | stdio-uci |
| 棋类界面 | stdio-uci | — |
| `uci_shell --mode client` | ws-ucinet（拨向网关） | stdio-uci（给 GUI） |
| `uci_shell --mode server` | stdio-uci（拉起引擎） | ws-ucinet（拨向网关） |
| `uci_gateway` | stdio-uci（本地引擎，可配多个） | ws-ucinet（服务拨入的客户端） |

`uci_gateway` 在同一个 WS 端口上同时承载两种身份：客户端用公口拨进来取算力，算力端用母口拨进来给算力。**网关从不回拨**，所以客户端和算力机都可以在 NAT 后面。

## 三种用法

```sh
# 服务端：控制台 + 管理 API + WS + 本地引擎（--engine-path 可重复，配多个）
uci_gateway --host 0.0.0.0 --port 11717 --engine-path <UCI_ENGINE_PATH>

# 客户端：把 shell 当引擎加载进棋类 GUI
uci_shell --addr ws://192.168.145.125:11717/uci_net --mode client

# 算力端：把这台机器的引擎变成网关的算力
uci_shell --addr ws://192.168.145.125:11717/uci_net --mode server --engine-path <UCI_ENGINE_PATH>
```

三种角色可以任意组合：网关自己带一个或多个引擎时，启用中的本地引擎和拨入的算力端一起参与分配；一个网关没有本地引擎时，纯靠算力端供能。

控制台分公开视图和管理后台：概览、接入引导对访问者开放；引擎配置、算力节点启停、以后的服务策略在「管理后台」里，由 `ADMIN_TOKEN` 环境变量（或 `--admin-token`）保护。没设这个变量时管理页不设防，适合完全内的局域网。

棋类 GUI 通常不能传命令行参数，所以 shell 支持一次 `init`、之后无参启动：

```sh
uci_shell init --addr ws://192.168.145.125:11717/uci_net --mode client --token TOKEN
uci_shell            # 自动读取二进制同级的 shell.toml
```

网关同理（`uci_gateway init` / `uci_gateway config`）。

## 构建

```sh
go build -o bin/uci_gateway ./cmd/uci_gateway
go build -o bin/uci_shell ./cmd/uci_shell

# 或者用 bun 脚本交叉编译
bun run build
```

管理界面源码在 `web/`，bun + Vite + React，构建成单文件嵌入二进制：

```sh
cd web && bun install && bun run build   # 输出到 internal/gateway/webdist/
```

## 测试

```sh
go test ./...
go test -race ./...
```

`internal/testutil` 里有一个假引擎，覆盖：本地引擎透传、stderr 透传、多引擎按负载分配与启停、算力槽位、算力掉线、客户端 shell 端到端、算力端 shell 端到端、断线本地兜底、脚本模式排空。

## 文档

- [架构与端口模型](./docs/01-architecture.md)
- [ws-ucinet 协议](./docs/02-protocol.md)
- [部署](./docs/03-deployment.md)
- [实现说明](./docs/05-implementation.md)
