# Architecture v0.1

## 逻辑拓扑

```mermaid
flowchart TD
  Client[SDK / CLI] --> Inference
  Operator[Internal developers / operators] --> Admin
  subgraph DP[Data Plane]
    Inference[Inference API / tenant API key] --> Gateway[LLM Gateway]
    Gateway --> Router[Routing / health / failover]
    Gateway --> Limits[Rate limits / concurrency]
    Gateway --> Billing[Token usage / budget / ledger]
  end
  subgraph CP[Control Plane]
    Admin[Internal management API / operator permissions] --> Config[Tenants / keys / models / routes]
    Admin --> Obs[Metrics / logs / audit / usage]
    Admin --> Ops[Ops Agent]
    Ops --> Tool[Allowlisted tools / MCP]
  end
  Router --> Providers[Provider adapters]
  Ops -->|Restricted service identity| Gateway
  Tool --> Obs
  Config --> PG[(PostgreSQL)]
  Billing --> PG
  Ops --> PG
  Limits --> Redis[(Redis)]
  Gateway -->|Telemetry| Obs
```

项目采用模块化单体。Data Plane 执行推理请求，Control Plane 管理配置、可观测性与内部运维，两者是逻辑边界。配置通过明确的数据契约供数据面使用，遥测采集不得阻塞推理。Ops Agent 不在请求关键路径上，其可用性不作为推理就绪条件。初期禁止拆分微服务或引入服务间 RPC。API 单进程起步，之后从同一仓库构建 API 和 worker。Compose 运行独立的 PostgreSQL 和 Redis 容器，引入阶段见[路线图](ROADMAP.md)。

外部推理 API 通过租户 API Key 和模型权限鉴权。内部管理与运维 API 通过受限入口访问，服务端校验员工身份、角色和资源权限。业务 API Key 无权访问控制面。Ops Agent 的模型调用经 LLM Gateway 服务接口，使用独立最小权限身份和单独的 Token、费用及并发配额，限制其资源占用并为业务请求保留容量。鉴权、路由、配额、账本和配置写入由确定性 Go 代码执行。

HTTP 层使用 Gin，PostgreSQL 访问使用 GORM，显式 SQL 迁移由 golang-migrate 执行，Redis 客户端使用 go-redis。PostgreSQL 是业务数据的最终事实来源，包括账本、运维任务、事件与 outbox。Redis 负责缓存、限流、并发协调，并在 AF-12 通过 Streams 承担异步投递。

## 目录（按任务逐步创建）
```
cmd/api/                 # composition root, server lifecycle
cmd/worker/              # AF-12 internal ops jobs
internal/config/
internal/platform/{db,redis,telemetry}/
internal/httpapi/        # handlers, middleware, error mapping
internal/auth/           # tenant/key policies
internal/model/          # provider contract, adapters, model registry
internal/gateway/        # request orchestration, streaming, routing
internal/ratelimit/      # interface and Redis implementation
internal/billing/        # usage, budget reservation, settlement, ledger
internal/agent/          # internal ops diagnostics and bounded run loop
internal/tool/           # registry, policy, MCP adapter
internal/scheduler/      # task queue, worker, retry/outbox
migrations/
web/
deploy/{compose,k8s}/
tests/{integration,e2e,load}/
docs/
```
优先 Go internal package；业务接口放在消费方，避免全局 singleton、循环依赖和统一万能 repository。handler 只处理协议，服务负责业务，store 实现持久化；事务由用例拥有。模型适配器独立于 HTTP handler。依赖通过 cmd 注入。
## Gateway 调用链
Mock Provider 先行。MiniLLM 是 AF-17 可选的 Gateway Provider，须验证模型服务能力，独立于 Gateway MVP 的交付与验收。

1. 校验请求体上限、租户 Key 和模型访问权限，生成 request_id；客户端可提供受租户约束的幂等键，重复请求返回记录/冲突（不自动重放 SSE）。
2. 按路由配置、候选副本健康和熔断状态做负载均衡。故障转移只在未输出且可安全重试时有限执行。Redis 原子校验 RPM、TPM 预估预留及并发配额，PG 事务预留预算。拒绝则返回明确错误并释放已获得的预留。
3. Provider Adapter 普通/流式调用，贯穿 context、上游连接池、首包及总时限；慢客户端有写超时/有界缓冲，禁止无限 goroutine。
4. SSE 解析/转发：按事件边界处理，不按 TCP read 断言；支持 role/content/tool calls/usage/finish/[DONE] 子集。发送响应头前可返回 HTTP 错误，发送后用约定终止事件；流一旦输出不可透明重试。客户端断开取消上游，结算使用独立有界上下文。
5. 使用上游权威 usage；缺失标记 unknown/pending，保留预留与估算证据，待对账，不声称精准。结算/释放有事务幂等及后台恢复，记录费率版本。Redis TPM 根据已知实际值修正，失败保守处理并记录。
6. 记录延迟（含 TTFT、总时延）、错误类别、token、并发、费用/状态，严禁记录密钥或默认记录 prompt 内容。
## 内部运维任务调用链

AF-09 先用内部同步入口验证有界诊断流程。Ops Agent 根据网关指标和模型状态分析异常、定位故障、评估性能与配置，完成诊断并给出建议。每次工具调用检查白名单、schema、资源权限和预算。输入大小、步骤数、总时限、Token 预算与并发量有硬上限。写入由工具服务执行，先校验操作者权限，再消费一次性人工审批并记录审计。

AF-11 增加运维任务、步骤、事件和审批持久化。同步与异步执行共用状态机。典型运行状态为 `queued → running → waiting_approval → queued → running → succeeded`，非终态可按规则取消或失败。状态 CAS/version 防并发覆盖，终态不可逆。外部写操作使用幂等键和结果检查，副作用不明确时转人工核查。审批过期后不可重用。

AF-12 的内部 `POST /api/v1/runs` 在任务和 outbox 同事务提交后返回 `202`。Dispatcher 投递 Redis Streams，worker 获取执行权、租约及版本，写回步骤和事件。等待审批时释放 worker。独立的 SSE 事件流持久化 event seq，按 Last-Event-ID 回放并去重。后台任务在 SSE 断开后继续运行，通过显式请求取消。

## 异步投递与恢复

Redis Streams consumer group 按至少一次语义投递。结果或可恢复状态持久化后 XACK，超时 pending reclaim，重试有上限、退避和死信记录。PostgreSQL 任务状态及幂等键防止重复提交结果，fencing/version 拒绝过期 worker 写回。外部工具执行无 exactly-once 保证。队列和 worker 配置按实际运维需求定界。

## 安全与运维

配置和密钥由环境或 Secret 注入。Provider 与 MCP 地址由管理员白名单管理，检查重定向、DNS 及出站策略以防 SSRF。工具输出是不可信数据，禁止任意 shell。工具默认只读，服务端按租户及资源检查权限。写审批绑定操作者、租户、run、tool、规范化参数摘要及有效期，只能消费一次。审计记录决策和实际执行结果，排除密钥和敏感正文。

API 和 worker 优雅退出时停止接收新请求或领取任务，在有界时间内 drain 并回收未完成任务。Kubernetes liveness 独立于外部依赖，readiness 以推理核心依赖为准，部署需验证滚动更新和回滚。Canary 路由策略留待按需批准。
