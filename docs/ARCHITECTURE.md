# Architecture v0.1

## 逻辑拓扑

```mermaid
flowchart TD
  Client[SDK / CLI] --> Inference
  Operator[Internal operators] --> Admin
  AI[Existing AI clients] --> MCP
  subgraph DP[Data Plane]
    Inference[Inference API / tenant API key] --> Gateway[LLM Gateway]
    Gateway --> Router[Routing / health / failover]
    Router --> Active[Active routing configuration]
    Gateway --> Limits[Rate limits / concurrency]
    Gateway --> Billing[Token usage / budget / ledger]
  end
  subgraph CP[Control Plane]
    Admin[Internal management API] --> Governance[Go governance services]
    MCP[Planned MCP Server] --> Governance
    Governance --> Obs[Metrics / business context]
    Governance --> Config[Routes / policy evaluation / versions]
  end
  Router --> Providers[Provider adapters]
  Billing --> PG[(PostgreSQL)]
  Config --> PG
  Limits --> Redis[(Redis)]
  Gateway -->|Telemetry| Obs
  Config -->|Publish approved versions| Active
```

项目采用模块化单体。Data Plane 执行推理请求，Control Plane 管理配置、可观测性和流量治理，两者是逻辑边界。数据面使用已生效的配置，遥测采集不得阻塞推理。MCP Server 与 AI 客户端均在请求关键路径之外，也不参与推理就绪判定。初期禁止拆分微服务或引入服务间 RPC。

外部推理 API 使用租户 API Key 与模型权限。内部管理和 MCP 使用受限入口，Go 服务独立校验人员或受限服务身份、角色与资源范围。业务 API Key 无权访问控制面。若治理客户端经网关调用模型，使用独立最小权限身份、预算和并发额度。

HTTP 层使用 Gin，PostgreSQL 访问使用 GORM，显式 SQL 迁移由 golang-migrate 执行，Redis 客户端使用 go-redis。PostgreSQL 是业务数据的最终事实来源，Redis 负责缓存、限流和并发协调。

## 目录（按任务逐步创建）
```
cmd/api/                 # composition root, server lifecycle
internal/config/
internal/platform/{db,redis,telemetry}/
internal/httpapi/        # handlers, middleware, error mapping
internal/auth/           # tenant/key policies
internal/model/          # provider contract, adapters, model registry
internal/gateway/        # request orchestration, streaming, routing
internal/ratelimit/      # interface and Redis implementation
internal/billing/        # usage, budget reservation, settlement, ledger
migrations/
deploy/compose/
tests/{integration,e2e,load}/
docs/
```
优先 Go internal package；业务接口放在消费方，避免全局 singleton、循环依赖和统一万能 repository。handler 只处理协议，服务负责业务，store 实现持久化；事务由用例拥有。模型适配器独立于 HTTP handler。依赖通过 cmd 注入。

## Gateway 调用链
Mock Provider 先行。MiniLLM 是 MVP 后的可选 Provider，须验证模型服务能力。

1. 校验请求体上限、租户 Key 和模型访问权限，生成 request_id；客户端可提供受租户约束的幂等键，重复请求返回记录/冲突（不自动重放 SSE）。
2. 按路由配置、候选副本健康和熔断状态做负载均衡。故障转移只在未输出且可安全重试时有限执行。Redis 原子校验 RPM、TPM 预估预留及并发配额，PG 事务预留预算。拒绝则返回明确错误并释放已获得的预留。
3. Provider Adapter 普通/流式调用，贯穿 context、上游连接池、首包及总时限；慢客户端有写超时/有界缓冲，禁止无限 goroutine。
4. SSE 解析/转发：按事件边界处理，不按 TCP read 断言；支持 role/content/tool calls/usage/finish/[DONE] 子集。发送响应头前可返回 HTTP 错误，发送后用约定终止事件；流一旦输出不可透明重试。客户端断开取消上游，结算使用独立有界上下文。
5. 使用上游权威 usage；缺失标记 unknown/pending，保留预留与估算证据，待对账，不声称精准。结算/释放有事务幂等及后台恢复，记录费率版本。Redis TPM 根据已知实际值修正，失败保守处理并记录。
6. 记录延迟（含 TTFT、总时延）、错误类别、token、并发、费用/状态，严禁记录密钥或默认记录 prompt 内容。

## AI 辅助治理（Gateway MVP 之后）

1. MCP Server 向现有 AI 客户端提供经过权限过滤的网关指标、业务上下文和路由配置。客户端根据证据分析并提交策略提案。
2. Go 服务按确定性规则评估提案，对照现行配置解释影响。评估不修改生效配置。提案包含目标作用域、依据和配置基线版本。
3. 变更前重新校验权限、审批及基线版本。人工审批绑定操作者、资源范围、规范化变更及有效期，只能消费一次。基线已变化时重新评估与审批。
4. Go 服务记录配置版本、审批和执行结果。使用相同指标验证实际效果，必要时走受控流程回滚至已知版本，并记录审计。

工具默认只读，入口按白名单开放并校验参数。指标、日志和工具结果按不可信数据处理，避免泄漏密钥、敏感正文或跨租户信息。限制查询和工具调用的资源占用，禁止任意 shell。涉及出站连接时保留地址白名单、重定向、DNS 与出站策略校验。API 保留有界优雅退出，liveness 独立于外部依赖，readiness 以推理核心依赖为准。

MCP 工具契约、审批界面与异步执行方案在 Gateway MVP 完成后确定。仅在真实需求需要时评估可靠异步执行，设计需覆盖幂等、重试和恢复。
