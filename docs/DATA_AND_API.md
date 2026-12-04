# Data & API contracts（草案，任务实施前冻结）
## PostgreSQL
所有租户对象 tenant_id 非空；关联约束阻止跨租户引用；所有时间 UTC；编号使用 UUID 或统一 ID 策略，具体选择在首次业务迁移前确认。
| 表 | 核心字段 / 约束 |
|---|---|
| tenants, users, memberships | tenant/user/role；membership 唯一 |
| api_keys | tenant_id, prefix, digest, scopes, status, expires_at；digest unique，轮换支持有限过渡期 |
| model_routes, provider_endpoints, price_versions | model, endpoint, weight, capability, price/input/output, currency, effective_at；provider secret ref 不存明文 |
| requests | tenant_id, request_id, idempotency_key, status, route, timestamps；租户幂等键唯一（可空） |
| usage_records | request_id unique, input/output tokens nullable, source, status, price_version_id, raw evidence metadata |
| accounts, reservations, ledger_entries | integer micro-units, currency, request_id；reservation unique；ledger (request_id, entry_kind) unique；append-only；余额更新、流水和状态同事务 |

表按任务迁移创建，避免空壳全量表。金额、费率精度与舍入规则在 AF-07 冻结；退款/调整通过新流水而非覆盖历史。
## Redis
`af:rl:{tenant:model}:rpm` / `...:tpm` / `...:inflight`（Lua、TTL、同哈希槽；算法与预留策略 AF-06 定义）；`af:key:<digest>` 短 TTL + 撤销版本/失效；`af:health:<endpoint>`。初期单 Redis；敏感操作缓存失效要求明确，无法校验时 fail closed。不要使用 KEYS 扫描生产 key；Lua 脚本有界。
## 外部推理 API（Data Plane）

- `GET /v1/models` 列出当前租户可调用的模型。
- `POST /v1/chat/completions` 使用租户 API Key 及模型权限，支持普通 JSON 和 SSE，仅提供约定的 OpenAI 字段子集。
- 错误使用 HTTP status 及 `{"error":{"message":"…","type":"…","code":"…"}}`，响应头返回请求 ID。错误不泄漏上游密钥或敏感配置。

## 内部管理与运维 API（Control Plane）

`/api/v1/*` 通过受限入口提供给内部开发者和运维人员。服务端验证人员身份、角色与资源作用域，租户 API Key 不能访问此命名空间。身份和租户范围以服务端鉴权结果为准。

- `/api/v1/keys` 创建、撤销和轮换密钥，`/api/v1/admin/routes` 管理模型路由。租户、密钥、模型与路由配置按管理权限访问，写入留审计。
- `/api/v1/usage` 和 `/api/v1/billing/ledger` 按权限查询用量与账本。指标、日志及审计同样按内部权限与资源范围查询。

内部 API 也在响应头返回请求 ID。

## MCP 治理接口方向（Gateway MVP 之后）

计划供现有 AI 客户端查询网关指标、业务上下文和路由配置，评估策略，以及在授权、人工审批后触发变更或回滚。业务 API Key 不授予 MCP 访问权。Go 服务校验租户和资源范围，禁止跨租户查询，避免持久化密钥、敏感正文或隐含推理。

配置变更关联提案依据、基线与生效版本、审批人及执行结果。评估无写入副作用。具体端点、工具 schema、存储模型和异步协议由 MVP 后的任务冻结。

## 探针与指标端点

`GET /healthz` 和 `GET /readyz` 供部署探针使用。`GET /metrics` 仅开放给内部受限采集端。
