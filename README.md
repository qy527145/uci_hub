# uci_hub

一个象棋云引擎平台。把"在远端运行 UCI 引擎、通过网络传输推理结果"的理念，重新设计成一套分层、可级联、可多租户的架构。

设计文档见 [docs/](./docs/)：
- [架构总纲](./docs/01-architecture.md)
- [uci_net 协议](./docs/02-protocol.md)
- [部署与配置](./docs/03-deployment.md)
- [路线图](./docs/04-roadmap.md)
- [实现说明](./docs/05-implementation.md)

## 实现

单个 Go 二进制，三种 profile 覆盖全部角色：

| profile | 向上 | 向下 |
|---------|------|------|
| `shell` | UCI（stdio，界面或上游 Gateway 的引擎位） | uci_net 客户端 |
| `node` | uci_net 服务端 | 真 UCI 引擎进程 |
| `gateway` | uci_net 服务端 | 下游 Node / Gateway（uci_net），或真实 Shell_g 进程 |

已落地：长度前缀分帧的 `uci_net` 协议（JSON 信封 + 原样 UCI 行）、TCP transport、握手透传、会话状态快照（`setoption` / `ucinewgame` / `position`）、保留窗口 + `seq` 补发、`RESUME` / `REPLAY` 恢复、后端故障切换重放、四种调度器、on-demand / pool 生命周期、独占/排队分配、Gateway 侧计量、token 鉴权、引擎崩溃重启、级联。

## 构建

```sh
go build -o bin/uci_hub ./cmd/uci_hub
```

## 快速开始

用仓库里的示例配置（把 `ENGINE_PATH` 换成真实的 pikafish / stockfish）：

```sh
cp examples/node.toml node.toml
cp examples/gateway.toml gateway.toml
# 编辑 node.toml 的 engine_path，gateway.toml 的 [[backends]] 指向 node

./bin/uci_hub node --config node.toml
./bin/uci_hub gateway --config gateway.toml

# 界面侧：把下面这个命令当成引擎加载，或直接管道驱动
printf 'uci\nisready\ngo depth 20\nquit\n' | ./bin/uci_hub shell --addr 127.0.0.1:1717
```

`shell` 的 `--addr` / `$UCI_HUB_ADDR` 会覆盖配置，Gateway 可以据此为每个会话拉起一个指向不同算力的 Shell。配置项见 [examples/](./examples/)。

## 测试

```sh
go test ./...
go test -race ./...
```

测试内置一个假引擎（`internal/testutil`），覆盖握手掌路、多行 `info`、`bestmove`、会话恢复/重放、引擎崩溃重启、Gateway 故障切换、级联、池化和计费。
