# 部署

## 1. 拓扑

### 1.1 单机（网关自带引擎）

```
棋类界面 ──stdio──> uci_shell(client) ──ws──> uci_gateway ──stdio──> 皮卡鱼
```

### 1.2 网关 + 算力端（最常见）

```
棋类界面 ──stdio──> uci_shell(client) ──ws──┐
                                            ├─> uci_gateway（公网/局域网，唯一被访问的机器）
算力机 A ── ws ── uci_shell(server) ────────┤      └─ 可选：本地引擎
算力机 B ── ws ── uci_shell(server) ────────┘
```

客户端和算力端都**拨向**网关，网关不回拨；两台机器都可以在 NAT 后面。

### 1.3 级联

```
GW_B（另一台网关）--engine-path /usr/local/bin/uci_shell --engine-arg --addr --engine-arg ws://GW_A/uci_net ...
```

GW_B 把"一个 client shell"当成普通引擎拉起；对 GW_A 来说 GW_B 只是普通客户端。不需要额外配置。

---

## 2. 服务端

```sh
ADMIN_TOKEN='换成你自己的令牌' \
uci_gateway --host 0.0.0.0 --port 11717 --engine-path /usr/local/bin/pikafish
```

- 一个端口同时提供：控制台 `http://HOST:11717/`、管理 API `/api/*`、WS 端点 `/uci_net`。
- `--engine-path` 可重复，配几个就是几个本地引擎；一个都不配就是纯调度，只靠算力端供能。
- `--engine-max-sessions N`：本地引擎的并发会话上限，默认 4（每个会话一个引擎进程），对所有 `--engine-path` 生效。
- `--state PATH`：算力端启停选择的持久化位置。引擎列表本身写回配置文件。
- 管理后台「本地引擎」页可以随时增删引擎、改路径/选项、启用/停用；只有启用的引擎参与调度，正在跑的会话不受影响。
- `ADMIN_TOKEN`（或 `--admin-token`）：管理后台的管理令牌。设置了之后，`/api/engines`、`/api/providers` 和背后的页面都要带令牌；概览、接入引导、下载仍然公开。不设则管理页不设防。

写配置、之后无参启动：

```sh
ADMIN_TOKEN='换成你自己的令牌' \
uci_gateway init --host 0.0.0.0 --port 11717 --engine-path /usr/local/bin/pikafish
uci_gateway
uci_gateway config        # 打印生效配置
```

`gateway.toml`（init 生成，可手改）：

```toml
listen = "0.0.0.0:11717"
token = ""

[[engines]]
id = "pikafish"
name = "pikafish"
path = "/usr/local/bin/pikafish"
max_sessions = 4

[engines.options]
Threads = "8"
Hash = "1024"

# 可以再配多个，后台里逐个启用/停用
# [[engines]]
# id = "stockfish"
# path = "/usr/local/bin/stockfish"
# max_sessions = 2
```

---

## 2.1 TLS（推荐交给 nginx 终止）

网关本身只讲 `http` / `ws`，证书由前面的 nginx 终止；浏览器和 shell 用
`https` / `wss` 访问，协议内容不变：

```nginx
map $http_upgrade $connection_upgrade { default upgrade; '' close; }

server {
    listen 443 ssl;
    server_name hub.example.com;
    ssl_certificate     /etc/nginx/ssl/server.crt;
    ssl_certificate_key /etc/nginx/ssl/server.key;

    location = /uci_gateway { return 302 /uci_gateway/; }

    location ^~ /uci_gateway/ {
        proxy_pass http://192.168.145.125:11717/;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_set_header Host $host;
        proxy_read_timeout 86400s;
        proxy_send_timeout 86400s;
    }
}
```

- 控制台按地址栏自己拼 `ws(s)://host<前缀>/uci_net`，不依赖后端知道外部协议；
  网关在反代后面看不到真实 scheme、host 和前缀，所以 `/api/guide` 只返回事实字段，不拼 URL。
- shell 连自签证书的网关：加 `--insecure`，或 `--ca-file 证书.pem`（会并入系统信任池）。
  `uci_shell init` 同样接受这两个参数，写进 `shell.toml`（`insecure = true` / `ca_file = "..."`）。
- 公开证书（Let's Encrypt 等）不需要任何额外参数，shell 默认用系统信任池校验。

---

## 3. 客户端

```sh
uci_shell --addr ws://192.168.145.125:11717/uci_net --mode client
```

把它填进棋类 GUI 的"引擎路径"即可。`--mode client` 是默认值，可以省略。

GUI 通常不能传参数，所以：

```sh
uci_shell init --addr ws://192.168.145.125:11717/uci_net --mode client [--token TOKEN]
uci_shell      # 读二进制同级的 shell.toml
```

管道驱动（调试用）：

```sh
printf 'uci\nisready\ngo depth 20\nquit\n' | uci_shell --addr 127.0.0.1:11717
```

`quit` 在管道/重定向输入下会先排空在途搜索再退出；交互终端下立即退出。

---

## 4. 算力端

```sh
uci_shell --addr ws://192.168.145.125:11717/uci_net --mode server \
          --engine-path /usr/local/bin/pikafish --max-sessions 4
```

- `--max-sessions N`：这台机器的并发会话上限，保持 N 条空闲链接。每条链接在网关取用时才拉起一个引擎进程，空闲不占资源。
- 引擎在网关发来第一条命令时才启动；加载 NNUE 的耗时落在网关的"预绑定"上（网关在客户端连上时就开始绑定，不等 `go`）。
- 算力端断线会自动重连（500ms 起，指数退避到 10s）。
- 同一个 `node_id` 的多条链接在网关聚合成一个算力来源。默认 `node_id` 由主机名 + 地址 + 引擎路径派生，可用 `--node-id` 固定。

无参启动：

```sh
uci_shell init --addr ws://192.168.145.125:11717/uci_net --mode server \
               --engine-path /usr/local/bin/pikafish --max-sessions 4
uci_shell
```

`shell.toml`：

```toml
addr = "ws://192.168.145.125:11717/uci_net"
mode = "server"
max_sessions = 4

[engine]
path = "/usr/local/bin/pikafish"

[engine.options]
Threads = "8"
Hash = "512"
```

---

## 5. 令牌

网关设置 `--token` 后：

- 所有 ws-ucinet 对端都要在 AUTH 里带同一个令牌；
- 控制台和 `/api/*` 接受 `Authorization: Bearer TOKEN` 或 `?token=TOKEN`；
- 接入引导页会把令牌位置留成 `YOUR_TOKEN` 占位。

局域网自建可以不带令牌；公网暴露时务必设置，并建议加 TLS 反向代理。

---

## 6. 反向代理

WS 与 HTTP 共用一个端口，反代只需放行 `/`、`/api/`、`/uci_net`：

```nginx
location /uci_gateway/ {
    proxy_pass http://127.0.0.1:11717/;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
}
```

控制台的接入引导按浏览器地址生成 WS URL，前缀和 `wss://` 都会保留。客户端也可以直接写完整地址：

```sh
uci_shell --addr wss://example.com/uci_gateway/uci_net --token TOKEN
```

---

## 7. systemd

网关：

```ini
[Unit]
Description=uci_gateway
After=network-online.target

[Service]
ExecStart=/usr/local/bin/uci_gateway
Restart=always
RestartSec=2
User=uci

[Install]
WantedBy=multi-user.target
```

算力端：

```ini
[Unit]
Description=uci_shell compute
After=network-online.target

[Service]
ExecStart=/usr/local/bin/uci_shell --addr ws://GW:11717/uci_net --mode server \
          --engine-path /opt/engine/pikafish --max-sessions 4
Restart=always
RestartSec=2
User=uci

[Install]
WantedBy=multi-user.target
```

`scripts/install-gateway.sh` 与 `scripts/install-compute.sh` 是这两份单元的参考安装脚本。

---

## 8. 排查

| 现象 | 看哪里 |
|------|--------|
| 客户端显示 `gateway unreachable` | 地址、端口、防火墙；反代是否放行 `/uci_net` |
| 客户端显示 `no compute available` | 网关控制台的"算力来源"是否为空；算力端是否已连接 |
| 客户端显示 `compute lost` | 本地引擎崩溃或算力端掉线；`--max-sessions` 是否小于并发需求 |
| 算力端连不上 | 令牌是否一致；网关是否要求 `AUTH` |
| 引擎没有输出 | 引擎路径是否可执行；该引擎的会话上限是否已满；控制台中该引擎是否被停用 |
