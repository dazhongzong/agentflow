# Architecture v0.1
## 逻辑拓扑
```mermaid
flowchart TD
  Client[SDK / CLI / Web] --> API[Gin HTTP API]
  API --> Auth[Auth and quota middleware]
  Auth --> Gateway[LLM Gateway]
  Auth --> Run[Agent Run Service]
  Run --> Runtime[Agent Runtime / Scheduler]
  Runtime --> Gateway
  Runtime --> Tool[Tool Gateway / MCP]
  Gateway --> Billing[Usage / Billing]
  Gateway --> Providers[Mock / Compatible LLM / MiniLLM optional in AF-17]
  Tool --> Builtin[Allowlisted metrics / routes / MCP]
  Auth --> PG[(PostgreSQL)]
  Auth --> Redis[(Redis)]
  Run --> PG
  Runtime --> PG
  Runtime --> Redis
  Billing --> PG
  API --> Obs[Metrics / logs / traces]
  Runtime --> Obs
  Gateway --> Obs
```
项目采用模块化单体，初期禁止拆分微服务或引入服务间 RPC。前期运行单个 API 进程，AF-12 从同一仓库构建 API 与 worker。AF-01 引入 Docker Compose 运行独立的 PostgreSQL 和 Redis 容器，AF-15 扩展 Compose 以运行 API 和 worker，并首次引入 Kubernetes。

HTTP 层使用 Gin，PostgreSQL 访问使用 GORM，显式 SQL 迁移由 golang-migrate 执行，Redis 客户端使用 go-redis。PostgreSQL 是业务数据的最终事实来源，包括账本、Agent run、事件与 outbox。Redis 负责缓存、限流、并发协调，并在 AF-12 通过 Streams 承担异步投递。
## 目录（按任务逐步创建）
```
cmd/api/                 # composition root, server lifecycle
cmd/worker/              # M4
internal/config/
internal/platform/{db,redis,telemetry}/
internal/httpapi/        # handlers, middleware, error mapping
internal/auth/           # tenant/key policies
internal/model/          # provider contract, adapters, model registry
internal/gateway/        # request orchestration, streaming, routing
internal/ratelimit/      # interface and Redis implementation
internal/billing/        # usage, budget reservation, settlement, ledger
internal/agent/          # session/run/step state, bounded loop
internal/tool/           # registry, policy, MCP adapter
internal/scheduler/      # task queue, worker, retry/outbox
migrations/
web/
deploy/{compose,k8s}/
tests/{integration,e2e,load}/
docs/
```
优先 Go internal package；业务接口放在消费方，避免全局 singleton、循环依赖和统一万能 repository。handler 只处理协议，服务负责业务，store 实现持久化；事务由用例拥有。模型适配器独立于 HTTP handler。Agent 的所有模型调用均经 LLM Gateway 的服务接口，统一执行权限、配额和计费策略。依赖通过 cmd 注入。
## Gateway 调用链
Mock Provider 先行。MiniLLM 是 AF-17 可选的 Gateway Provider，须验证模型服务能力，独立于 Gateway MVP 的交付与验收。

1. 校验请求体上限、租户 Key 和模型访问权限，生成 request_id；客户端可提供受租户约束的幂等键，重复请求返回记录/冲突（不自动重放 SSE）。
2. 查路由、候选副本、健康状态；Redis 原子 RPM、TPM 预估预留及并发配额，PG 事务预算预留；拒绝则返回明确错误并释放已获得的预留。
3. Provider Adapter 普通/流式调用，贯穿 context、上游连接池、首包及总时限；慢客户端有写超时/有界缓冲，禁止无限 goroutine。
4. SSE 解析/转发：按事件边界处理，不按 TCP read 断言；支持 role/content/tool calls/usage/finish/[DONE] 子集。发送响应头前可返回 HTTP 错误，发送后用约定终止事件；流一旦输出不可透明重试。客户端断开取消上游，结算使用独立有界上下文。
5. 使用上游权威 usage；缺失标记 unknown/pending，保留预留与估算证据，待对账，不声称精准。结算/释放有事务幂等及后台恢复，记录费率版本。Redis TPM 根据已知实际值修正，失败保守处理并记录。
6. 记录延迟（含 TTFT、总时延）、错误类别、token、并发、费用/状态，严禁记录密钥或默认记录 prompt 内容。
## Agent run 调用链
AF-09 使用内部同步入口演示 Agent 执行循环，AF-11 在同一循环中完善持久化、审批和事件。AF-12 引入以下后台执行路径，公开的 `POST /api/v1/runs` 按既有契约返回 `202`。

POST run → PostgreSQL 事务创建 run 和 outbox → dispatcher 投递 Redis Streams → worker 原子获取执行权及租约/版本 → 获取上下文 → LLM Gateway 模型调用 → 解析完整 tool call → Tool Gateway 校验工具白名单、参数 schema、租户权限和预算 → 只读执行或等待写操作人工审批 → 持久化 step 和 event → 继续循环或完成、失败、取消。循环上限、总时限、输入大小及 token 预算必须强制执行。人工审批等待释放 worker。
运行状态：queued -> running -> waiting_approval -> queued -> running -> succeeded；running/queued/waiting_approval 可取消或按规则失败。状态 CAS/version 防并发覆盖。终态不可逆。外部写工具须有幂等键和结果检查，不确定副作用标记人工核查，不盲目重试。过期审批不可重用。
Agent SSE 是独立事件流，event seq 持久化，重连按 Last-Event-ID 回放且去重；客户端断开不等于取消后台任务，显式 cancel 才触发取消。Gateway 请求断开与此语义不同。早期同步演示后升级异步，不同时维护两套状态机。
## Queue/可靠性
PostgreSQL outbox 与任务同事务；dispatcher 可重复投递；Redis Streams consumer group at-least-once；处理后 XACK，超时 pending reclaim、退避和死信记录。PG run 状态/幂等 key 保证重复投递不会重复提交业务结果；租约过期旧 worker 的结果用 fencing/version 拒绝。Redis 不是唯一任务事实来源。不得声称跨外部工具 exactly once。
## 安全与运维
配置/密钥从 env 或 Secret 注入；防 SSRF（provider/MCP 地址由管理员白名单约束，检查重定向/DNS/出站策略）；工具输出是不可信数据，禁止任意 shell。工具默认只读，每次调用须命中白名单并通过服务端租户权限检查。写操作还须先取得人工一次性审批，审批绑定租户、run、tool、规范化参数哈希与有效期。API 与 worker 优雅退出：停止新请求/领取任务、有限 drain、回收未完成任务；K8s liveness 不依赖外部服务、readiness 按实际依赖定义；滚动发布验证，canary 额外路由策略后做。
