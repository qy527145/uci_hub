# 部署与配置

> 算力侧定位是"简单、可批量铺开"，部署摩擦必须接近零。本文件记录部署形态与配置。

---

## 1. 部署形态

两个二进制，两个角色：

- `uci_shell`：用户侧的空壳客户端，对棋类 GUI 而言就是一个"引擎 exe"。
- `uci_gateway`：控制台 + 管理 API + WS uci_net 服务端。配了 `[engine] engine_path` 就是算力服务器；没配就是纯调度器。可选通过 `[upstream]` 拨入上游，作为它的算力。

原先的 `node` 角色已经并入 gateway：一台算力机现在跑的是"只开 `[engine]`、不开下游"的 gateway。

---

## 2. 一键脚本

`scripts/install-gateway.sh` 让一台裸机 → 可接入的算力节点：

1. **装运行时**：安装 `uci_gateway`（本地二进制或下载 release）。
2. **拉引擎**：pikafish / stockfish 二进制 + NNUE 权重（`.nnue`），放到约定路径。
   - 平台与版权差异走占位参数：`ENGINE_URL`、`NNUE_URL`、`ENGINE_PATH`。
3. **生成 `gateway.toml`**：监听地址、引擎路径、线程/Hash、最大并发、可选 `[upstream]`（拨入上游）。
4. **装成后台服务**：systemd（Linux）/ launchd（macOS）/ nohup 兜底；开机自启、崩溃重拉。
5. **打印接入提示**：如果没有配置上游，输出上游该怎么加一条 `[[backends]]`。

---

## 3. 配置

### 3.1 Shell 配置

关键点：**目标地址必须可由启动参数覆盖**。棋类 GUI 通常不能传参，所以先 `init` 写配置，之后无参启动。

```toml
# shell.toml（也支持 --addr / 环境变量覆盖）
addr   = "gateway.example.com:11717"   # 裸地址按 ws:// 处理
token  = "..."                          # 鉴权 token（可选）
reconnect_window = "60s"
ping_interval = "20s"
idle_timeout = "60s"
```

### 3.2 本地引擎（原 Node 配置）

每台算力 gateway **带自己的能力配置**，既是自描述，也是上游的调度输入：

```toml
# gateway.toml 的一段
[engine]
path         = "ENGINE_PATH"      # 留空 = 不提供本地算力
max_sessions = 4                  # 0 = 不限制；init 默认写 4
ready_timeout = "30s"

[engine.options]
Threads = "8"
Hash = "1024"
# EvalFile = "NNUE_PATH"
```

启动时 `path` 必须存在且可执行，否则进程直接失败——不会拖到第一个会话才报错。运行时可以通过 `PUT /api/engine` 修改（需要先设置 token，因为这个接口等价于远程执行任意程序）。

### 3.3 Gateway 配置

```toml
# gateway.toml
role   = "gateway"
listen = "0.0.0.0:11717"
token  = ""

# 可选：本地算力（见 3.2）
# [engine] ...

# 可选：静态下游（级联）
[[backends]]
addr        = "peerA:11717"
weight      = 2

# 可选：拨入上游，作为它的算力。上游不需要能访问本机。
[upstream]
url = "ws://boss:11717"
token = ""
mode = "provider"   # provider（默认）| off
node_id = ""        # 留空按主机名 + 监听地址派生，需跨重启稳定
interval = "1s"     # 断线重连的初始退避，逐次翻倍，上限 30s

[policy]
lifecycle = "on_demand"   # on_demand | pool
pool_size = 0             # lifecycle=pool 时生效
allocation = "exclusive"  # exclusive | queue | quota
scheduler = "least_load"  # round_robin | least_load | weighted
resume_window = "60s"
queue_timeout = "30s"
max_hops = 1              # 允许经过几层 gateway
health_interval = "15s"   # 远端后端探活间隔

[billing]
enabled = false
metering = "duration"     # duration | count
file = ""
```

配置来源的优先级：命令行参数 > `--config` 指定的文件 > `$UCI_HUB_GATEWAY_CONFIG` > 二进制同级目录的 `gateway.toml` > 旧位置的 `<UserConfigDir>/uci_hub/gateway.toml` > 默认值。`uci_gateway init` 默认写到二进制同级目录。管理后台的改动落在状态文件里，默认按配置文件名派生（`gateway.toml` → `gateway-state.json`），同目录多实例不会冲突。

---

## 4. 多引擎 / 多实例

一台机器有多个引擎时，起多个 gateway，各占一个端口、各自配置 `[engine]`：

```sh
uci_gateway init --config ~/.config/uci_hub/pikafish.toml \
  --port 11717 --engine-path /opt/pikafish/pikafish
uci_gateway init --config ~/.config/uci_hub/sf.toml \
  --port 11718 --engine-path /opt/sf/stockfish
uci_gateway --config ~/.config/uci_hub/pikafish.toml
uci_gateway --config ~/.config/uci_hub/sf.toml
```

两者的状态文件分别是 `pikafish-state.json` 和 `sf-state.json`。

---

## 5. 公网接入

只需要让**控制台所在的 Gateway** 有一个公网可达的端口：控制台、管理 API 和 WS uci_net 共用它。Shell 与算力 Gateway 都在内网也没关系，它们主动拨入：

```
            公网 Gateway（唯一暴露的节点）
                 ↑              ↑
        拨入     │              │   拨入（role=provider）
    内网 Shell 客户端        内网算力 Gateway → 本地引擎
```

因此不需要 ngrok / frp / `ssh -R` 这类隧道。算力侧的接入就是让它拨向 `ws://公网地址/uci_net`，两种写法等价：

```sh
# 一键启动：参数全带上，不落配置，前台运行
uci_gateway --upstream ws://HOST/uci_net --upstream-mode provider \
            --engine-path /opt/pikafish --engine-max 4

# 初始化再启动：配置写进 gateway.toml，之后不带参数启动
uci_gateway init --upstream ws://HOST/uci_net --upstream-mode provider \
                 --engine-path /opt/pikafish --engine-max 4
uci_gateway
```

`--engine-max` 就是这台机器愿意同时跑几个引擎，也是它向中心拨入的连接数。容量由算力机自己声明，中心的控制台只决定启用或禁用这份算力（`PATCH /api/backends?addr=NODE&disabled=true`），不声明上限。除此之外：

- 算力机按 `--engine-max` / `[engine] max_sessions` 开同样数量的长连接，空闲连接停在中心的槽位池里。
- 连接断开即视为容量减少，算力机按 `interval` 起步的指数退避重连；中心重启后所有算力机会自动回来。
- 中心对 provider 后端不做探活；静态 `[[backends]]` 仍然周期探活。
- 如果算力机与中心在同一局域网、中心能直连它，也同样建议用拨入模式，这样两种拓扑只有一条代码路径。
