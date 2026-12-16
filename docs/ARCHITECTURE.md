# AgentFlow 架构

[双端点演示架构图](../README.md#架构图) · [常规服务入口](../cmd/api/main.go) · [联合演示入口](../internal/governance/review_integration_test.go)

## 模块化单体

- 数据面处理推理、模型路由、额度与账本，读取已生效配置。控制面管理配置、可观测性和流量治理。遥测采集不得阻塞推理，MCP Server 和 AI 客户端不进入推理关键路径，也不参与推理就绪判定。
- 外部推理和内部管理使用独立鉴权，见[数据与 API](DATA_AND_API.md)。治理客户端经网关调用模型时，使用独立最小权限身份、预算和并发额度。
- PostgreSQL 是业务数据最终事实来源，Redis 负责租户 RPM、TPM 和并发准入。技术选型和部署约束见下文。

## 模块与依赖

Go module 为 `github.com/dazhongzong/agentflow`。

- `cmd/api` 注入依赖并管理服务生命周期，`internal/config` 加载配置，`internal/platform/{db,redis}` 提供基础设施。
- `internal/httpapi` 处理协议、中间件及错误映射。`internal/{auth,model,gateway,routing,quota,billing}` 分别负责鉴权、模型适配与注册、推理编排、实例路由、租户配额和计量账本。
- 业务接口放在消费方，模型适配器独立于 HTTP handler。服务负责业务，store 负责持久化，事务由用例拥有。避免全局单例、循环依赖和万能 repository。

## 部署约束

- Go 1.27.4；依赖版本以 [go.mod](../go.mod) 为准。Compose 使用 PostgreSQL 17.12 和 Redis 8.2.11，Go API 与可选 Python Worker 在宿主运行。数据库独立命名卷、回环端口；Redis 使用密码、AOF everysec、128 MB、noeviction。AOF 不能保证异常断电零丢失。
- PostgreSQL 与 GORM 复用同一 database/sql 池，默认最大连接 20、空闲 5；Redis 默认 PoolSize/MaxActiveConns/MaxIdleConns 为 20/20/5。配置和超时以 [环境变量](../.env.example) 和 [config](../internal/config) 为准。迁移独立执行。
- 当前普通治理仅支持单网关进程。多副本共享物理模型时，需静态分配并核对总容量（含发布重叠副本），尚未验证多节点部署。API 与管理调用限制回环；对外部署前需解决时钟、身份及网络边界。
- `/healthz` 检查进程；`/readyz` 限时检查 PostgreSQL 与 Redis，不检查模型是否加载。退出采用有界 HTTP Shutdown，并关闭后台任务和依赖。

## 推理调度边界

常规服务按租户授权模型。Mock 使用实例池，可选的本地 Qwen 通过 CPU 子进程处理请求，单进程单槽，冷启动计入超时。双 Qwen 常驻进程只在[隔离演示](../internal/governance/pair_integration_test.go)装配。演示复用 HTTP 推理接口、Redis 准入和 PostgreSQL 账本，使用测试服务器承载回环请求。

网关只在可用实例中分流，容量耗尽时拒绝请求。Mock 默认权重 2:1，可切换 `AF_MOCK_ROUTING=least-inflight`。每实例默认 8 槽（配置范围 1–8），在池锁内原子选路并占槽。探测每 5 秒、超时 1 秒；连续失败 3 次后熔断，冷却 10 秒后单请求试探。取消、慢读和容量拒绝不计入熔断；SSE 槽位持有至上游关闭。租户配额另见[接口契约](DATA_AND_API.md#redis)。

## Gateway 调用链

1. 网关生成 request_id，并校验请求体上限、租户 Key 和模型访问权限。配额与账本使用同租户的服务端请求 ID 保证内部操作幂等。外部 API 暂不接收客户端幂等键。
2. 先由 Redis 原子准入租户配额，再以 PostgreSQL 短事务预留预算。预留确认后，按路由配置、健康和熔断状态分发并预留实例槽位。仅在未输出且明确未执行时允许有限故障转移。
3. Provider Adapter 普通/流式调用，贯穿 context、上游连接池、首包及总时限；慢客户端有写超时/有界缓冲，禁止无限 goroutine。
4. SSE 解析/转发：按事件边界处理，不按 TCP read 断言；支持 role、content、finish reason、usage 和 [DONE]。Tool Calling 暂未实现。发送响应头前可返回 HTTP 错误，发送后用约定终止事件；流一旦输出不可透明重试。客户端断开取消上游，结算使用独立有界上下文。
5. 依据可信上游 usage 和不可变费率版本，普通响应及 SSE DONE 前持久化结算。用量未知或费用超出预留时保留冻结额与证据，交由本地 CLI 人工恢复和对账。Redis TPM 根据可信用量修正，未知时保留预估。
6. 记录延迟（含 TTFT、总时延）、错误类别、token、并发、费用/状态，严禁记录密钥或默认记录 prompt 内容。

## AI 辅助治理

1. MCP Server 对现有 AI 客户端提供经权限过滤的指标、业务上下文与路由配置。客户端提交有证据、作用域和基线版本的提案。
2. Go 对照现行配置评估影响，评估不修改生效配置。执行前重新校验权限、审批和基线版本。提案人不能自批，审批与执行分别确认。基线变化后重新评估与审批。
3. Go 记录配置版本、审批和执行结果。用相同指标验证实际效果，需要回滚时按受控流程恢复已知版本并记入审计。

### 联合演示的权限边界

- [MCP 进程](../cmd/mcp)使用提案委托。`get_route` 和 `compare_instances` 读取版本与窗口，`evaluate_weights` 评估候选权重，`submit_proposal` 写入提案，`get_change` 回读结果。没有审批、执行或任意命令工具。
- [独立控制终端](../cmd/govern)由人操作。普通调权需要两窗有效证据，等待期间暂停业务流量，证据继续计时。证据过期须重新采样，旧提案不能沿用。执行结果不明时先按 ID 查询。
- [治理服务](../internal/governance/control.go)负责复核与审计。联合演示同步权重后在相同注入条件下复测，人工验证，再由 Agent 解释结果。恢复原权重需针对新版本另提回滚并走审批流程。

隔离依赖可信的同机环境和独立凭证。不要把控制终端或审批凭证授予 Agent。详见[操作顺序与超时处理](../README.md#agent-与人工联合调权)。
