# 数据与 API 契约
## PostgreSQL
所有租户对象 tenant_id 非空；关联约束阻止跨租户引用；所有时间 UTC；鉴权实体使用 UUIDv4。
| 表 | 核心字段 / 约束 |
|---|---|
| tenants, users, memberships | tenant/user/role；membership 唯一 |
| web_accounts | 独立租户与用户一一对应，外键关联 membership，仅保存 bcrypt 密码摘要 |
| operator_credentials | user_id、摘要、创建及到期时间、撤销时间 |
| api_keys | tenant_id, prefix, digest, scopes, status, expires_at；digest unique，轮换支持有限过渡期 |
| audit_events | tenant_id、操作者或本地 CLI 来源、动作、目标 ID、请求 ID、时间 |
| route_versions, route_grants, route_changes, route_audit | 治理版本、池级授权、提案审批及审计 |
| requests, price_versions | 同租户 request ID 与逻辑模型、不可变费率版本；按租户和账本 ID 唯一 |
| usage_records | 同租户请求按来源最多一条 Provider 证据、一条对账证据，未知用量时 Token 可空 |
| accounts, reservations, ledger_entries | BIGINT 模拟微单位；同租户请求唯一预留与唯一终态流水，账本追加写入 |

表结构以 [SQL 迁移](../migrations) 为准。

### 模拟账本

初始额等于可用、冻结和已花费之和，各项非负。请求绑定同租户不可变费率，Mock 输入/输出 2/8，预留 64。费用按整数 Token 乘费率相加并检查溢出。锁定账户的短事务同时写入余额、预留状态和流水，Provider 在事务外执行。

Reserved 表示已冻结。可信 usage 在预留范围内转为 Settled 并退回差额，明确未执行转为 Released 并退回全部。未知用量、费用超界或溢出转为 Pending 并保留冻结额及证据。SSE 以合法 DONE 上游用量为准，include_usage 仅控制输出。相同操作重放不重复扣费，冲突证据拒绝。本地使用 `go run ./cmd/admin`，账本命令均需 `--tenant-id UUID`：

- `open-account --amount N` 幂等开账，不提供充值。
- `pending-billing [--limit N] [--after ID]` 查询待处理记录；`recover-billing --request-id ID` 将超过 180 秒的 Reserved 移入 Pending，不修改金额。
- `settle-billing --request-id ID --input-tokens N --output-tokens N --evidence-ref REF` 或 `release-billing --request-id ID --evidence-ref REF` 仅处理 Pending 或同证据重放。必须先取得可信用量或明确未执行证据。
- 提交应答未知、崩溃或故障后按请求 ID 核实持久状态；未知不得自动退款或重发。时钟异常先隔离流量、排空并核对证据。

## Redis

配额模块使用 `af:quota:{tenant}:windows` 与 `...:requests` 两个 Hash 保存固定窗口计数和请求记录，`...:inflight` ZSet 保存租约截止时间。全局 ZSet `af:quota:global:inflight` 用租户键和服务端请求 ID 标识每次推理。准入脚本原子检查集群并发和租户配额，通过后同时占用两层名额。结算脚本同时释放两层名额。每个集合每次最多清理 64 个过期租约，全局计数只统计未到期成员，正常租约 180 秒，幂等凭据 240 秒，窗口字段保留 300 秒以支持跨窗口结算。Redis TIME 决定 60 秒窗口，窗口不会随请求滑动。

每个已准入 Mock 请求计 1 RPM 并预留 8 Token。非流式成功结果或到达合法 DONE 的 SSE 按可信上游 usage 修正原窗口，与 include_usage 无关。缺失或不可信 usage 保留预估，明确未执行时仅退还 TPM。SSE 持有租约直至上游关闭。清理使用独立 1 秒 Context，无法确认清理时由租约回收。API Key 仍由 PostgreSQL 实时校验。默认 RPM/TPM/Inflight 为 60/300/4，Inflight 最大 64。Redis 需使用 8.2 的 Hash 字段过期能力、单写主节点、noeviction 和持久化；保留水位内回拨拒绝准入，前跳可能提前释放租约，状态丢失可能重置额度。异常恢复先隔离流量并排空旧请求。

## 外部推理 API（Data Plane）

- `GET /v1/models` 列出当前租户可调用的模型。
- `POST /v1/chat/completions` 使用租户 API Key 及模型权限，支持普通 JSON 和 SSE，仅提供约定的 OpenAI 字段子集。
- 错误使用 HTTP status 及 `{"error":{"message":"…","type":"…","code":"…"}}`，响应头返回请求 ID。错误不泄漏上游密钥或敏感配置。

- 模拟余额不足或账户未开立返回 402 insufficient_budget。PG 异常或预算预留应答未知返回 503 billing_unavailable，预留未确认时不调用 Provider。若 SSE 已提交，结算失败发送脱敏 billing_unavailable 或中止连接，省略 DONE。
- `AF_GATEWAY_MAX_INFLIGHT` 默认 128，限制单个网关进程内所有租户和模型共享的 `POST /v1/chat/completions` 并发数。鉴权前尝试获取名额，满载立即返回 `503 gateway_overloaded`，不排队、不扣租户配额或预算。名额保留到响应处理和清理结束，包括 SSE。健康检查、模型列表和管理接口不占用名额。各副本独立计数。
- `agentflow_gateway_inflight` 记录占用的网关名额，`agentflow_chat_requests_total{outcome="gateway_overloaded"}` 统计拒绝次数。
- `AF_QUOTA_GLOBAL_INFLIGHT` 默认 64。共享同一 Redis 数据库的网关副本须配置相同上限。鉴权和请求校验后、预算预留前检查集群并发，满载返回 `503 cluster_overloaded`，不消耗租户 RPM、TPM 或并发额度。通过 `agentflow_chat_requests_total{outcome="cluster_overloaded"}` 观察拒绝次数。
- 使用单主 Redis。全局键与租户键跨哈希槽，当前脚本不支持 Redis Cluster 分片。首次升级应先排空旧副本请求再统一切换，旧版本不会登记全局租约。
- 租户 RPM、TPM 或并发配额超限返回 `429 quota_exceeded`；Redis 异常、重复请求 ID 或预留结果未知返回 `503 quota_unavailable`，且不调用 Provider。所有候选实例不可用或均满载时立即返回 `503 model_unavailable`。实例容量在进程内跨租户共享。

Mock 逻辑模型为 `mock`，启动时从 `AF_MOCK_TENANTS` 读取可访问租户 UUID 列表，缺省无授权，AF_WEB=1 时另为注册租户开放 Mock。模型列表与调用共用授权，未知或未授权模型均返回 404。上游模型名只在 Provider 请求中使用。

可选模型 `qwen3-0.6b`、`qwen3-1.7b`、`qwen3-4b` 分别由 `AF_QWEN_TENANTS`、`AF_QWEN17_TENANTS`、`AF_QWEN4_TENANTS` 独立授权，不参与 Mock 调权。使用本地聊天模板，关闭思考。套模板后输入最多 256 Token，超长在生成前返回 400。输出硬限 32 Token。按上界预留 288 TPM 和 768 模拟微单位，首次预留时绑定不可变费率 `qwen3-local-v1`（输入 2、输出 8）。按输入和新增 Token ID 数结算，包含实际生成的结束标记，独立于 SSE 分片。断流缺乏可信终态时保留预留，不重发。默认 TPM 300，连续调用前检查剩余额度能否覆盖预留。

请求接收 `model`、`messages` 和可选 `stream`（默认 false）。仅流式请求接受 `stream_options.include_usage`。消息仅支持 `system`、`user`、`assistant` 的非空文本，至少一条用户消息。未知字段或不支持的请求返回 400，请求体上限 1 MiB（超限 413），网络读取期限 10 秒（超时 408）。非流式 Provider 调用期限 30 秒（超时 504），客户端取消传递给 Provider。上游错误返回 502。Mock 响应返回固定文本、finish reason 和模拟 usage。

`stream:true` 返回 HTTP SSE。每个数据事件为 OpenAI `chat.completion.chunk`，包含 role、content 或 finish reason。成功流先输出唯一的 finish reason，再输出 `data: [DONE]`。启用 `include_usage` 时，仅转发 Provider 在 finish 事件中或随后、DONE 之前提供的 usage。Tool Calling 暂不支持。首事件期限 15 秒（含打开 Provider 流），流式总时限 120 秒，单事件写入及 Flush 共用 5 秒期限且不得超过总时限。解析上限为单行 64 KiB（不含换行符）及单事件 256 KiB。客户端断开会取消并关闭上游流。

提交响应前，上游错误和超时分别返回 502 和 504。提交后，上游失败通过脱敏 SSE 错误事件报告，写入失败、客户端断开或达到总时限时终止流。未收到 `[DONE]` 视为异常，失败时不补发 `[DONE]`。已开的流禁止透明重试。普通调用与打开流失败仅在 Provider 明确未执行时允许至多两个不同上游，共享原超时预算。

## 内部管理与运维 API（Control Plane）

`/api/v1/*` 通过受限入口提供给内部开发者和运维人员。服务端验证人员身份、角色与资源作用域，租户 API Key 不能访问此命名空间。身份和租户范围以服务端鉴权结果为准。

- `/api/v1/keys` 签发、列出元数据、撤销和轮换密钥。可选治理接口为 `POST /api/v1/admin/routes/:action`，按池级授权检查操作。
- 用量和待处理账本通过本地管理 CLI 与受限指标查看；未实现通用 HTTP 用量或账本查询接口。

内部 API 也在响应头返回请求 ID。

### 凭证契约

- 显式 SQL 迁移使用 PostgreSQL UUIDv4 和 `timestamptz`。租户 slug 唯一，`memberships(tenant_id,user_id)` 为主键，角色仅 `admin`/`member`。人员凭证独立存于 `operator_credentials`，每个用户最多一个未撤销凭证。业务 Key 轮换前驱用同租户复合外键，每个前驱最多一个后继。
- 两类 Bearer 凭证分别为 `af_key_`、`af_op_` 加 32 字节随机值的无填充 Base64URL 编码，各表仅存完整凭证的 32 字节 SHA-256 摘要及元数据。人员凭证默认 24 小时、最长 7 天；业务 Key 默认 30 天、最长 90 天。
- 管理组保持回环监听，仅目标租户的 `admin` 可管理 Key。`tenant_id` 是经 membership 校验的查询参数。`POST /api/v1/keys` 接收 `scopes` 和可选 `ttl_seconds`，Scope 仅 `models:read`/`chat:completions`。`GET /api/v1/keys` 仅返回元数据，`limit` 默认 50、最多 100，`after` 为 UUID 游标。
- `POST /api/v1/keys/{id}/rotate` 接收可选 `grace_seconds`，默认 300、范围 0–300；新 Key 继承原 Scope 和绝对到期时间。旧 Key 最晚到原到期时间，零过渡期直接撤销。前驱仍有效时禁止再次轮换。`POST /api/v1/keys/{id}/revoke` 幂等撤销指定 Key。提交后新鉴权观察到撤销，已获准的请求可继续。
- 签发和轮换成功返回 HTTP 201、`metadata` 与一次性的 `key`，响应设 `Cache-Control: no-store`。响应丢失时从元数据定位并撤销对应 Key，再重新签发。撤销成功返回 204。写事务重新检查凭证与角色，按固定顺序加行锁并在锁后采样 PG 时间。变更及审计同事务提交，日志和审计均排除明文及摘要。
- 推理组只收业务 Key，模型列表需 `models:read`、chat completions 需 `chat:completions`。凭证只读 PostgreSQL，Redis 缓存延后。
- 无效或过期凭证 401，权限或 Scope 不足 403，目标不可见 404，轮换冲突 409，PostgreSQL 不可用 503。永久撤销独立于时钟，PG 回拨可能使尚未永久撤销的过期凭证再次有效，正式对外部署前须处理。

## MCP 与治理接口

MCP Server 通过 stdio 提供 `get_route`、`compare_instances`、`evaluate_weights`、`submit_proposal`、`get_change`。独立审批人通过本地 govern CLI 批准、拒绝、执行和验证；业务 Key 不授予池级权限。共享池治理仅暴露汇总信息，不开放租户明细。评估不修改生效配置，提案与版本、证据、审批人、审计关联。详见[治理机制](GOVERNANCE.md)。

## 探针与指标端点

`GET /healthz` 和 `GET /readyz` 供部署探针使用。`GET /metrics` 仅开放给内部受限采集端。

### 观测契约

沿用回环监听。启动前可用 `export AF_METRICS_TOKEN="$(openssl rand -hex 32)"` 生成独立密钥并通过受保护的凭据文件交给采集器。空值不注册路由，非空须为 64 位小写十六进制。只接受单个 `Authorization: Bearer <专用令牌>`，错误返回 401。业务 Key、人员凭证和 URL 参数均不能授权。禁止经外部代理转发。采集者可见全局汇总，不能向租户或 AI 客户端直接开放。建议每 15 秒抓取，限制一次并发抓取和 2 秒处理时限。

每个请求继续使用服务端 `X-Request-ID`，新增随机 128 位小写十六进制 `X-Trace-ID`，忽略来访同名值。通过结构化访问日志的 request_id、trace_id 关联响应与服务端记录。日志仅写路由模板、方法、状态、耗时和推理结果等白名单字段，duration 和 ttft 单位为纳秒。访问日志单写入协程、1024 条缓冲，超载丢弃并计数，关停最多等 1 秒。日志不作为账本凭证。

Prometheus 指标以 `agentflow_` 为前缀，不含身份、请求 ID、凭证、原始 URL、正文和自定义模型名。计数器随进程重启归零。同时导出 Go、进程及 database/sql 池指标。

| 指标 | 采样与解释 |
|---|---|
| chat_requests_total | 每次 chat 结束计一次。mode 为 json、sse 或尚未通过解析授权的 unknown。status 为 HTTP 状态，outcome 为 ok、协议错误码、canceled、write_error 或兜底 http_error。响应已提交时须看 outcome。 |
| chat_inflight、chat_duration_seconds | 处理中的 chat 数、按 mode 统计的总时长直方图，含鉴权、拒绝和清理。 |
| chat_ttft_seconds、chat_stage_seconds | 首个非空 SSE 内容成功 Flush 的时间，未发内容不计。阶段直方图按 stage 区分 quota_reserve、budget_reserve、budget_finish。 |
| chat_tokens_total、billing_results_total | 已校验上游用量，按 direction 分 input、output。账本 result 分 denied、acknowledged、unknown，确认写入也可能是 Pending。 |
| billing_snapshot_up、billing_spent_microunits、billing_held_microunits | 抓取时执行一次限时 250 ms 的账户只读聚合。失败仅报 up=0 并省略本次金额。金额来自 PG，按集群读取一次，禁止跨副本累加。 |
| quota_cleanup_errors_total、log_dropped_total | Redis 清理未确认次数、访问日志丢弃或写入失败次数。 |

异常定位先看 `sum by (outcome) (rate(agentflow_chat_requests_total[5m]))`。429 核对租户配额，503 按 quota_unavailable、model_unavailable、billing_unavailable 区分处理。结合时钟水位、清理错误、各阶段耗时、冻结额和请求 ID 验证原因。未知结果遵循上述人工对账约束。指标为进程内统计和独立时刻快照，不能依此执行自动退款或策略变更。

## 本地工作台与请求防重

- `AF_WEB=1` 开启 `POST /api/v1/register` 和 `POST /api/v1/login`。提交 JSON 的 name、password，返回 tenant_id、user_id、credential 和 expires_at。注册在同一事务内创建人员、租户、管理员关系、凭证与模拟预算。登录替换当前人员凭证。
- `GET /api/v1/billing?tenant_id=…` 和 `POST /api/v1/logout?tenant_id=…` 使用管理员 Bearer 凭证。前者返回本租户余额、已授权模型和最近 50 笔请求，后者撤销当前凭证。
- `POST /v1/chat/completions` 可选单个 UUID 格式的 `Idempotency-Key`。按租户将小写 UUID 加 `idem-` 前缀作为账本 ID，在响应头 `X-Ledger-ID` 返回。一次预留成功后同键任何参数均不能再次推理，重复到达账本返回 409。Redis 限流仍按每次独立请求执行。模型列表和对话接口如携带 `X-Tenant-ID`，必须只有一个值且和业务 Key 对应租户一致。重复或不匹配返回 403。

### 平台管理

`AF_WEB=1` 且设置单个人员 UUID `AF_PLATFORM_ADMIN_ID` 后开放平台管理。以下接口均沿用管理员 Bearer 和 `tenant_id` 查询参数，校验登录者在自身租户的管理员权限和平台指定身份。请求体中的目标租户独立校验。

- `GET /api/v1/platform/overview` 返回用户与租户关系、已部署授权、限制状态、模拟余额和最近的平台操作。不会返回密码摘要、凭证、用户提示词或回答。
- `GET /api/v1/platform/traffic` 返回已结束的 5 秒窗口。Requests 包含错误，Errors 为非成功结果，TotalMS 为处理总耗时，Output 为可信用量的输出 token。
- `POST /api/v1/platform/policy` 接收 `{"tenant":"目标租户UUID","resource":"mock","blocked":true}`。resource 为 login、inference 或目标已授权模型名。限制写入 web_accounts，与 platform_audit 同事务提交。禁止修改自己的 Web 账户。启停只影响后续鉴权，不中断已获准的请求，不更改预算和历史账本。
