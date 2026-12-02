# UCI Hub 文档

云端 UCI 引擎接入与调度平台的设计文档。

- [01-architecture.md](./01-architecture.md) — 架构总纲：背景、核心洞察、三层拓扑、角色模型、关键机制、机制 vs 策略、模块划分、取舍记录。
- [02-protocol.md](./02-protocol.md) — `uci_net` 协议草案：帧结构、消息模型与类型、会话状态快照、保活。
- [03-deployment.md](./03-deployment.md) — 部署形态、一键脚本、Shell/Node/Gateway 配置草案。
- [04-roadmap.md](./04-roadmap.md) — 落地路线图与里程碑。
- [05-implementation.md](./05-implementation.md) — 实现与文档的对应、协议落地细节、已知取舍。

> 实现已在本仓库中：单二进制 `uci_hub`，profile 为 `shell` / `node` / `gateway`。协议的唯一真源是 [`internal/protocol`](../internal/protocol)。
