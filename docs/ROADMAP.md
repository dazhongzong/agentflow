# Roadmap
AF-00～AF-01 完成工程与依赖基础，AF-02～AF-08 优先交付 LLM Gateway MVP。AF-09～AF-13 增加内部管理与智能运维，网关 MVP 独立验收。AF-14～AF-16 完成性能优化、部署与交付，AF-17 为可选扩展。按表中依赖推进。UI 或 Kubernetes 验收范围可由负责人批准缩减。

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
| AF-09 | 08 | 内部 Ops Agent 与必要的网关指标查询 |
| AF-10 | 09 | 受控运维工具与 MCP |
| AF-11 | 10 | 运维任务状态、人工审批与审计 |
| AF-12 | 11 | 可靠异步运维任务：Outbox、Redis Streams、Worker |
| AF-13 | 12 | 网关管理与运维控制台 |
| AF-14 | 13 | 高并发压测与性能优化 |
| AF-15 | 14 | 容器化与多副本部署，首次引入 Kubernetes |
| AF-16 | 15 | 最终交付 |
| AF-17 | 16 | 可选扩展：MiniLLM Provider、RPC 等 |
