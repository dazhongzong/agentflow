# Roadmap
AF-00 至 AF-08 交付网关 MVP，AF-09 至 AF-13 交付 Agent MVP，AF-14 至 AF-16 做工程化，AF-17 为可选扩展。按表中依赖推进。UI 或 Kubernetes 验收范围可由负责人批准缩减。

| 任务 | 依赖 | 目标 |
|---|---|---|
| AF-00 | 无 | 工程规格与环境核查 |
| AF-01 | 00 | 服务骨架与依赖环境，首次引入 Docker Compose（PostgreSQL、Redis） |
| AF-02 | 01 | 租户、API Key 与鉴权 |
| AF-03 | 02 | 模型抽象与普通请求 |
| AF-04 | 03 | SSE 流式转发 |
| AF-05 | 04 | 模型路由与健康控制 |
| AF-06 | 05 | Redis 缓存与流量治理 |
| AF-07 | 06 | Token 计量与账本 |
| AF-08 | 07 | 网关 MVP 验收与基线 |
| AF-09 | 08 | Agent 基础执行循环 |
| AF-10 | 09 | 工具注册、MCP 与策略 |
| AF-11 | 10 | 状态机、人工审批与事件 |
| AF-12 | 11 | Outbox 与异步 Worker |
| AF-13 | 12 | Web 控制台 |
| AF-14 | 13 | 评估与性能优化 |
| AF-15 | 14 | 扩展 Compose 运行 API/worker，首次引入 Kubernetes |
| AF-16 | 15 | 最终交付与面试复盘 |
| AF-17 | 16 | 可选扩展：Eino、MiniLLM Provider、RPC。Gateway MVP 独立验收 |
