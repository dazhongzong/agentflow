# Roadmap

AgentFlow 以高并发 Go LLM 网关为核心。业务开发者通过统一 API 调用不同 Provider，内部开发者与运维人员管理租户、密钥、模型、路由、预算和用量。AF-00～AF-01 提供工程与依赖基础，[当前进度](../STATUS.md) 记录任务授权和验收。

## Gateway MVP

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

- 支持租户与 API Key 签发、撤销、轮换，模型列表，以及 OpenAI chat completions 子集的普通和 SSE 请求。明确支持字段和错误语义，验证成功、失败、取消及租户隔离。接口见[数据与 API](DATA_AND_API.md)。
- 通过 Provider Adapter 支持负载均衡、健康检查、熔断和故障转移，验证超时、背压、资源回收和流式错误处理。
- 使用 Redis 做分布式 RPM/TPM 限流及并发控制。记录 Token 和费率快照，支持预算预留、幂等结算、对账及模拟账本。并发预算不得超发，缺少权威 usage 时保留证据并标记待对账。
- 先验证可重复的 Mock 全链路。经负责人授权后接入并验证至少一个真实兼容 Provider，记录支持范围、usage 语义和费用上限。压测记录见[测试与验收](TESTING.md)。

## Gateway MVP 之后

MVP 完成后重新冻结 AF-09 起的范围、依赖、接口和验收，旧任务卡可从 Git 历史查阅。MiniLLM 为可选 Provider，Kubernetes 多副本及滚动部署以实测为准。

通过 MCP 为内部人员提供可观测、可理解、可操作、可验证的流量治理能力。现有 AI 客户端辅助诊断和提案，具体工具和用例待范围冻结。自研 Agent Runtime 为可选项，详细边界见[架构](ARCHITECTURE.md)。

## 范围边界

财务仅支持模拟额度账本。通用 Agent 平台、面向普通业务用户的 Agent 产品、通用多 Agent、RAG/向量库、自研推理引擎、全量 OpenAI API 兼容、真钱支付、任意 shell、任意 MCP 服务器、Kafka 与服务网格均不在范围内。
