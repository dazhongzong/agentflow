# ADR-0001 初始技术选择（Proposed）
## 负责人已确定的架构与选型

- 模块化单体，LLM Gateway 是唯一核心。逻辑上划分 Data Plane（对外推理）和 Control Plane（内部管理与运维），初期禁止拆分微服务或引入服务间 RPC。API 单进程起步，AF-12 在同一仓库加入内部运维 worker。
- Gin 提供 HTTP API，核心逻辑优先使用 Go 标准库。GORM 访问 PostgreSQL，关键事务可用参数化 SQL。golang-migrate 执行版本化显式 SQL 迁移。Redis 使用 go-redis 和有界 Lua。
- PostgreSQL 是业务数据的最终事实来源。Redis 负责缓存、限流和并发协调，AF-12 基于 PostgreSQL 事务 outbox 引入 Redis Streams 异步投递。
- Ops Agent 采用有界单 Agent 循环辅助网关诊断与配置建议，其故障不阻塞业务推理。所有模型调用经过 LLM Gateway，使用独立受限身份、预算与并发配额。鉴权、配额、路由、计费和写入由确定性 Go 代码处理。工具默认只读，须命中白名单并通过服务端权限校验。写操作须取得绑定操作者、租户、run、tool、规范化参数摘要和有效期的一次性人工审批，并记录审计。MCP 使用经验证的 SDK 与固定白名单服务。
- Docker Compose 在 AF-01 引入，用于本地 PostgreSQL 和 Redis。AF-15 扩展 Compose 并首次引入 Kubernetes。
- Mock Provider 先行。真实兼容 Provider 按 PRD 验证，实际调用须经负责人授权并设置费用上限，凭据由环境注入。MiniLLM 作为 AF-17 可选 Gateway Provider，独立于 Gateway MVP 的交付与验收，按已验证的服务能力接入。

## Go 工具链与依赖版本

本地和 CI 固定使用 Go `1.27.4`，WSL2 实测 `go1.27.4 linux/amd64`。[Go 官方发布记录](https://go.dev/doc/devel/release)

| 组件 | 候选版本 | 上游声明的最低 Go 版本 |
|---|---|---|
| `github.com/gin-gonic/gin` | `v1.12.0` | [`1.25.0`](https://raw.githubusercontent.com/gin-gonic/gin/v1.12.0/go.mod) |
| `gorm.io/gorm` | `v1.31.2` | [`1.18`](https://raw.githubusercontent.com/go-gorm/gorm/v1.31.2/go.mod) |
| `gorm.io/driver/postgres` | `v1.6.2` | [`1.25.0`](https://raw.githubusercontent.com/go-gorm/postgres/v1.6.2/go.mod) |
| `github.com/golang-migrate/migrate/v4` | `v4.20.1` | [`1.25.11`](https://raw.githubusercontent.com/golang-migrate/migrate/v4.20.1/go.mod) |
| `github.com/redis/go-redis/v9` | `v9.24.0` | [`1.26.0`](https://raw.githubusercontent.com/redis/go-redis/v9.24.0/go.mod) |

Go `1.27.4` 满足上述模块的声明要求。AF-01A 已批准 Gin v1.12.0。AF-01B 已批准 PostgreSQL 17、GORM v1.31.2、PostgreSQL Driver v1.6.2 和 golang-migrate v4.20.1。本地使用 `postgres:17.12-bookworm`，实测服务端 17.12。API 和 GORM 复用 pgx v5.10.0 stdlib 创建的单一 database/sql 连接池，迁移由独立命令执行。ADR 整体仍为 Proposed。

AF-01C 已批准单节点 Redis 8.2，固定镜像 `redis:8.2.11-bookworm` 与 go-redis v9.24.0。Redis 本地使用 DB 0、密码认证、独立数据卷、AOF everysec、128 MB 和 noeviction。密码经环境变量注入供本地开发使用。AOF 验收覆盖正常停止和重启。

go-redis 的 PoolSize 是常规池基线，MaxActiveConns 是连接总分配上限，MaxIdleConns 是保留的空闲连接上限。默认值为 20／20／5，空闲时间 5 分钟，连接生命周期 30 分钟。连接建立只尝试一次，禁用命令自动重试与独立 Pipeline 池。PostgreSQL 和 Redis 均为 API 必需依赖，由 API 组装并关闭。/healthz 独立，/readyz 顺序限时探测两个依赖。迁移独立于 Redis。
