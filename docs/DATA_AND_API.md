# Data & API contracts（草案，任务实施前冻结）
## PostgreSQL
所有租户对象 tenant_id 非空；关联约束阻止跨租户引用；所有时间 UTC；编号使用 UUID 或统一 ID 策略（AF-01 ADR 确认）。
| 表 | 核心字段 / 约束 |
|---|---|
| tenants, users, memberships | tenant/user/role；membership 唯一 |
| api_keys | tenant_id, prefix, digest, scopes, status, expires_at；digest unique，轮换支持有限过渡期 |
| model_routes, provider_endpoints, price_versions | model, endpoint, weight, capability, price/input/output, currency, effective_at；provider secret ref 不存明文 |
| requests | tenant_id, request_id, idempotency_key, status, route, timestamps；租户幂等键唯一（可空） |
| usage_records | request_id unique, input/output tokens nullable, source, status, price_version_id, raw evidence metadata |
| accounts, reservations, ledger_entries | integer micro-units, currency, request_id；reservation unique；ledger (request_id, entry_kind) unique；append-only；余额更新、流水和状态同事务 |
| agent_configs, sessions, messages | tenant, agent/session, role, content, version；数据保留策略 |
| runs, run_steps, run_events | status, version, budget, lease, attempt; unique(run_id, step_no/seq) |
| tool_invocations, approvals | tool, args_hash, idempotency_key, status, approval expiry, actor, decision；一次性 CAS |
| outbox, audit_events | event_id unique, delivery attempts, created_at；audit 不存秘密 |
表按任务迁移创建，避免空壳全量表。金额、费率精度与舍入规则在 AF-07 冻结；退款/调整通过新流水而非覆盖历史。
## Redis
`af:rl:{tenant:model}:rpm` / `...:tpm` / `...:inflight`（Lua、TTL、同哈希槽；算法与预留策略 AF-06 定义）；`af:key:<digest>` 短 TTL + 撤销版本/失效；`af:health:<endpoint>`；`af:jobs` Stream、consumer group；`af:notify:<run>` 仅唤醒提示，事件仍在 PG。初期单 Redis；敏感操作缓存失效要求明确，无法校验时 fail closed。不要使用 KEYS 扫描生产 key；Lua 脚本有界。
## 外部 API
- GET /healthz, /readyz; GET /metrics (内部/受限)
- GET /v1/models; POST /v1/chat/completions (普通 JSON 或 SSE; 明确字段子集)
- /api/v1/keys (创建、撤销、轮换；管理员权限), /api/v1/usage, /api/v1/billing/ledger
- POST /api/v1/agents; POST /api/v1/sessions; POST /api/v1/runs (202 run_id)
- GET /api/v1/runs/{id}; GET /api/v1/runs/{id}/events (SSE); POST /api/v1/runs/{id}/cancel
- POST /api/v1/approvals/{id}/decision (approve/reject，服务端校验参数绑定与身份)
- /api/v1/admin/routes (受限；审计)
OpenAI 子集错误：HTTP status + {error:{message,type,code}}；其他 API 可统一错误结构，request_id 在响应头。错误不泄漏上游 secret。Agent 事件 envelope：id=seq，event=run.status/model.delta/tool.call/tool.result/approval.required/run.completed/run.failed，data 含 run_id、seq、timestamp 与受限 payload。禁止持久化或展示模型隐含推理内容；只保存外显消息、工具参数与结果摘要。API 及状态机测试先于 UI。
