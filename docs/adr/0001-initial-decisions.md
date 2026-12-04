# ADR-0001 初始技术选择（Proposed）

- 模块化单体，初期禁止拆分微服务或引入服务间 RPC，API 单进程起步。数据面与控制面边界见[架构](../ARCHITECTURE.md)。
- Gin 提供 HTTP API，核心逻辑优先用 Go 标准库。GORM 访问 PostgreSQL，关键事务可用参数化 SQL。golang-migrate 执行显式版本化 SQL，Redis 使用 go-redis 和有界 Lua。
- AF-01 引入本地 Docker Compose。扩展 Compose 和 Kubernetes 的范围待 MVP 后冻结。
- Mock Provider 先行。真实兼容 Provider 按[路线图](../ROADMAP.md#gateway-mvp)验证，实际调用须经负责人授权并设置费用上限，凭据通过环境注入。MiniLLM 为 MVP 后的可选 Gateway Provider，仅接入已验证的能力。

## 工具链与运行依赖

本地和 CI 固定 Go `1.27.4`，已在 WSL2 实测 `go1.27.4 linux/amd64`，满足已选依赖要求。[Go 官方发布记录](https://go.dev/doc/devel/release)

| 组件 | 候选版本 | 上游声明的最低 Go 版本 |
|---|---|---|
| `github.com/gin-gonic/gin` | `v1.12.0` | [`1.25.0`](https://raw.githubusercontent.com/gin-gonic/gin/v1.12.0/go.mod) |
| `gorm.io/gorm` | `v1.31.2` | [`1.18`](https://raw.githubusercontent.com/go-gorm/gorm/v1.31.2/go.mod) |
| `gorm.io/driver/postgres` | `v1.6.2` | [`1.25.0`](https://raw.githubusercontent.com/go-gorm/postgres/v1.6.2/go.mod) |
| `github.com/golang-migrate/migrate/v4` | `v4.20.1` | [`1.25.11`](https://raw.githubusercontent.com/golang-migrate/migrate/v4.20.1/go.mod) |
| `github.com/redis/go-redis/v9` | `v9.24.0` | [`1.26.0`](https://raw.githubusercontent.com/redis/go-redis/v9.24.0/go.mod) |

- AF-01A 已批准 Gin v1.12.0。AF-01B 已批准 PostgreSQL 17、GORM v1.31.2、PostgreSQL Driver v1.6.2 和 golang-migrate v4.20.1。镜像 `postgres:17.12-bookworm`，实测 17.12。API 与 GORM 复用 pgx v5.10.0 stdlib 创建的单一 database/sql 连接池，迁移由独立命令执行。
- AF-01C 已批准单节点 Redis 8.2，使用 `redis:8.2.11-bookworm` 和 go-redis v9.24.0。DB 0、密码认证、128 MB、noeviction。PostgreSQL 与 Redis 各用独立命名卷和回环端口。Redis AOF everysec 已验证正常重启恢复，异常断电可能丢失尚未落盘数据，本地密码经环境变量注入。

## 默认值与生命周期

- PostgreSQL 最大连接 20、最大空闲 5、生命周期 30 分钟、最大空闲时间 5 分钟、启动连接超时 3 秒、就绪探测 1 秒。
- Redis 的 `PoolSize`、`MaxActiveConns`、`MaxIdleConns` 分别表示连接池基线、总连接上限、最大空闲数，默认值为 20／20／5，空闲时间 5 分钟、生命周期 30 分钟。拨号、读、写、等连接和 Ping 分别为 2 秒、1 秒、1 秒、1 秒和 1 秒。连接只尝试一次，禁用命令自动重试与独立 Pipeline 池。
- API 组装并关闭两个必需依赖，退出有界。`/healthz` 仅检查进程且独立于外部依赖，`/readyz` 依次限时探测两者，故障恢复后自动恢复就绪。迁移独立于 Redis。
