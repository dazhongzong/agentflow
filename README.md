# AgentFlow

AgentFlow 是基于 Go 的高并发 LLM 网关与 AI 辅助自适应流量治理系统。Go module 路径为 `github.com/dazhongzong/agentflow`。

项目采用模块化单体。数据面负责租户鉴权、模型路由、HTTP/SSE 推理、限流和用量结算。控制面计划通过 MCP Server 向现有 AI 客户端提供网关指标、业务上下文、路由配置、策略评估和受控变更工具。AI 分析并提出策略，Go 服务校验权限、审批与配置版本，执行、审计并支持回滚。MCP 和 AI 客户端的可用性不影响推理。

## 当前阶段

AF-01C 接入单节点 Redis。API 启动需要可用的 PostgreSQL 与 Redis。/healthz 只检查进程，/readyz 依次限时探测两个依赖，故障恢复后自动恢复就绪。

## 本地启动

使用 Go 1.27.4、GNU Make 和 Docker Compose。Compose 固定 PostgreSQL 镜像 `postgres:17.12-bookworm` 和 Redis 镜像 `redis:8.2.11-bookworm`，各自使用命名卷和回环端口。

```bash
# 输入本地密码。PostgreSQL 示例 URL 需要 URL 安全的密码。
read -rsp 'PostgreSQL password: ' AF_POSTGRES_PASSWORD
printf '\n'
read -rsp 'Redis password: ' AF_REDIS_PASSWORD
printf '\n'
export AF_POSTGRES_PASSWORD AF_REDIS_PASSWORD
docker compose -f deploy/compose/compose.yml up -d --wait --wait-timeout 40
export AF_DATABASE_URL="postgres://agentflow:${AF_POSTGRES_PASSWORD}@127.0.0.1:${AF_POSTGRES_PORT:-5432}/agentflow?sslmode=disable"
export AF_REDIS_ADDR="127.0.0.1:${AF_REDIS_PORT:-6379}"
make migrate-up
make build
./bin/agentflow-api
```

用 `docker compose -f deploy/compose/compose.yml stop postgres redis` 停止依赖，数据卷会保留。复用 PostgreSQL 数据卷时使用初始化该卷的密码。Redis 密码经环境变量注入，用于本地开发。Redis 使用 AOF everysec，支持正常停止和重启后的数据恢复，异常断电可能丢失尚未落盘的数据。

配置见 [.env.example](.env.example)。`AF_HTTP_ADDR` 默认 `127.0.0.1:8080`，端口为 0 时从启动日志读取实际地址。PostgreSQL 默认最大连接数 20、空闲最大 5，连接生命周期 30 分钟、最大空闲时间 5 分钟，启动连接超时 3 秒、就绪探测超时 1 秒。

Redis 使用 DB 0、128 MB 内存上限和 noeviction。连接池默认基线 20、总连接上限 20、空闲上限 5。拨号、读、写、等待连接和 Ping 的默认超时依次为 2 秒、1 秒、1 秒、1 秒和 1 秒。

运行 `make migrate-up` 应用 `migrations/` 中的版本化 SQL。可用 `./bin/agentflow-migrate version` 查询状态，或用 `./bin/agentflow-migrate down` 回退一个版本。迁移只依赖 PostgreSQL。空目录在无已应用版本时正常退出，只初始化迁移元数据。遇到 dirty 状态须先人工核对数据库和迁移 SQL。

## 本地检查

`make test` 的单元测试不需要运行依赖。安装 C 编译器和 curl 后，用 `make check` 执行格式、vet、单元、竞态与真实 PostgreSQL、Redis 集成测试。`make test-db` 运行集成测试及双依赖故障恢复，`make smoke` 仅运行 HTTP 烟测。两者均使用临时 Compose 项目和数据卷。开发流程见 [AGENTS.md](AGENTS.md)。

## 入口
- docs/PRD.md：范围与验收目标
- docs/ARCHITECTURE.md：模块、调用链及依赖规则
- docs/DATA_AND_API.md：数据与 API 契约草案
- docs/ROADMAP.md：顺序、依赖和里程碑
- docs/TESTING.md：测试与验收
- docs/adr/0001-initial-decisions.md：待确认决策
- docs/tasks/：逐项开发卡
- PROMPTS.md：设计、实施、审查、验收的指令模板
- STATUS.md：唯一的任务状态入口，由负责人更新
