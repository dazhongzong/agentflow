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

接口以[数据与 API](DATA_AND_API.md)为准，验收见对应任务卡。Mock 全链路优先。经负责人授权后接入并验证至少一个真实兼容 Provider，记录支持范围、usage 语义和费用上限。

## Gateway MVP 之后

AF-08 已完成 Mock MVP 验收，真实 Provider 验证暂缓。[AI 原生流量治理实施方案（Mock 阶段冻结方案）](GOVERNANCE.md) 从实例遥测和版本化路由开始，通过 MCP 辅助诊断、评估、审批与效果验证。AF-09～13 已完成单进程 Mock 验收。后续见[架构升级提案](UPGRADE.md)，总体路线已通过审查。当前推进 [AF-14](tasks/AF-14.md)，后续任务按阶段验收。

自研 Agent Runtime 和 MiniLLM 均为可选项。Kubernetes 多副本及滚动部署以实测为准。模块职责与治理约束见[架构](ARCHITECTURE.md)。

## 范围边界

财务仅支持模拟额度账本。通用 Agent 平台、面向普通业务用户的 Agent 产品、通用多 Agent、RAG/向量库、自研推理引擎、全量 OpenAI API 兼容、真钱支付、任意 shell、任意 MCP 服务器、Kafka 与服务网格均不在范围内。
