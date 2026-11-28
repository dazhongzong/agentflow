# Roadmap（12–16 周目标；每天 1–2 小时，非承诺）
每卡独立审批/验收/提交，不允许并行修改同一核心模块。AF-00 至 08 网关优先，可独立投简历；AF-09 至 13 Agent MVP；AF-14 至 16 工程化。时间不足时优先完成 AF-08，再做 AF-09 至 AF-12。UI 或 Kubernetes 的验收范围可由负责人批准缩减，任务仍按表中依赖推进。AF-17 可选。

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
