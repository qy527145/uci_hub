# 部署与配置

> 算力服务器定位是"傻、可批量铺开"，部署摩擦必须接近零。本文件记录部署形态与配置草案。

---

## 1. 部署形态

一份核心二进制 `uci_hub`，靠 profile（子命令 + 配置）区分角色：

- `uci_shell`：用户侧或 Gateway 内部的空壳客户端。
- `uci_hub node`：算力服务器。
- `uci_gateway`：网关（大脑，含 Web 管理后台）。

用户侧的 `shell` 对象棋界面而言就是一个"引擎 exe"，在界面里当普通引擎加载即可。

---

## 2. 算力服务器一键脚本

脚本（`scripts/` 下）职责，让一台裸机 → 可接入的算力节点：

1. **装运行时**：下载 `uci_hub` 预编译 release（或源码构建）。
2. **拉引擎**：pikafish / stockfish 二进制 + NNUE 权重（`.nnue`），放到约定路径。
   - 引擎二进制有平台与版权差异，脚本中相关 URL / 路径先留占位参数：`ENGINE_URL`、`NNUE_URL`、`ENGINE_PATH`。
3. **生成 `node.toml`**：角色=node、引擎路径、线程/Hash、监听地址、最大并发、排队/计费口径。
4. **装成后台服务**：systemd（Linux）/ launchd（macOS）/ nohup 兜底；开机自启、崩溃重拉。
5. **打印接入提示**：输出 Gateway 该怎么把这台加进来的那行配置（地址 + 能力描述），复制粘贴即可接入。

---

## 3. 配置草案

### 3.1 Shell 配置

关键点：**目标地址必须可由启动参数覆盖**（不能像前身只读 `client.json`）。因为 Gateway 动态调度时，会"启动一个 Shell_g，把目标节点地址作为启动参数/环境变量传进去"。

```toml
# shell.toml（也支持 --addr / 环境变量覆盖）
addr   = "gateway.example.com:1717"   # 下游节点地址，可被 --addr 覆盖
token  = "..."                         # 鉴权 token（可选）
# 协议/重连参数
reconnect_window = "60s"
```

### 3.2 Node（算力服务器）配置

每台 node **带自己的能力配置**，既是自描述，也是 Gateway 的调度输入：

```toml
# node.toml
role        = "node"
listen      = "0.0.0.0:1717"
engine_path = "ENGINE_PATH"            # 占位，部署脚本填实际路径
engine_type = "pikafish"               # 供 Gateway 做引擎类型亲和
options     = { Threads = "8", Hash = "1024", EvalFile = "..." }
max_sessions = 4                       # 最大并发会话
queueing     = false                   # 是否允许排队（粒度由此决定）
```

### 3.3 Gateway 配置

Gateway 富且策略全走配置（机制 vs 策略，见架构文档第 6 节）。

```toml
# gateway.toml
role   = "gateway"
listen = "0.0.0.0:11717"

# 下游算力服务器池（也可以配成下游 gateway 地址，实现级联）
[[backends]]
addr        = "nodeA:1717"
engine_type = "pikafish"
weight      = 2

[[backends]]
addr        = "nodeB:1717"
engine_type = "stockfish"
weight      = 1

# 策略（都可配，用户自己取舍）
[policy]
lifecycle = "on_demand"   # on_demand | pool
pool_size = 0             # lifecycle=pool 时生效
allocation = "exclusive"  # exclusive | queue | quota
scheduler = "least_load"  # round_robin | least_load | affinity | weighted
resume_window = "60s"

# 鉴权/计费（多租户时启用，当前可留空=个人自建）
[billing]
enabled = false
metering = "duration"     # duration | count
```

> Gateway 不配 `[[backends]]` 算力时 = 可被上游调度的中间层（机制同 gateway）。

---

## 4. 公网接入

沿用前身思路：用 ngrok / frp 等内网穿透工具，把 node 或 gateway 的服务端口映射到公网，即可搭自己的云引擎。
