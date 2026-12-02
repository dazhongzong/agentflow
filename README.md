# AgentFlow

AgentFlow 是基于 Go 的模块化单体项目，面向 AI Agent 执行和 LLM 推理网关。Go module 路径为 `github.com/dazhongzong/agentflow`。

## 当前阶段

AF-01B 为 HTTP 服务接入 PostgreSQL。有效的 AF_DATABASE_URL 是 API 启动前提。/healthz 只检查进程，/readyz 每次限时探测 PostgreSQL。

## 本地启动

使用 Go 1.27.4、GNU Make 和 Docker Compose。Compose 固定 PostgreSQL 镜像 `postgres:17.12-bookworm`，数据保存在命名卷中。端口默认绑定 `127.0.0.1:5432`，可用 `AF_POSTGRES_PORT` 修改宿主机端口。

```bash
# 输入本地密码，例如预先生成并保存的十六进制随机串。
read -rsp 'PostgreSQL password: ' AF_POSTGRES_PASSWORD
printf '\n'
export AF_POSTGRES_PASSWORD
docker compose -f deploy/compose/compose.yml up -d --wait --wait-timeout 40
export AF_DATABASE_URL="postgres://agentflow:${AF_POSTGRES_PASSWORD}@127.0.0.1:5432/agentflow?sslmode=disable"
make migrate-up
make build
./bin/agentflow-api
```

上例 DSN 适用于 URL 安全的密码。复用数据卷时使用初始化该卷的密码。应用从进程环境读取配置。`AF_HTTP_ADDR` 默认 `127.0.0.1:8080`，端口为 0 时从启动日志读取实际地址。用 `docker compose -f deploy/compose/compose.yml stop postgres` 停止数据库，数据卷会保留。

连接池默认最大 20、空闲最大 5、连接生命周期 30 分钟、最大空闲时间 5 分钟。启动连接验证限时 3 秒，就绪探测限时 1 秒。对应环境变量见 [.env.example](.env.example)。

运行 `make migrate-up` 应用 `migrations/` 中的版本化 SQL。可用 `./bin/agentflow-migrate version` 查询状态，或用 `./bin/agentflow-migrate down` 执行当前版本的回退 SQL，单次只回退一个版本。空目录在无已应用版本时正常退出，只会初始化迁移版本元数据。遇到 dirty 状态时退出并保留现场，须先人工核对数据库和迁移 SQL。

## 本地检查

`make test` 的单元测试无需 PostgreSQL。安装 C 编译器和 curl 后，用 `make check` 运行格式、vet、单元、竞态和隔离 PostgreSQL 验收。`make test-db` 单独验证连接池、SQL 迁移和故障恢复。`make smoke` 只运行真实数据库的 HTTP 烟测。这两条命令使用临时项目和卷，与开发数据库隔离。开发流程见 [AGENTS.md](AGENTS.md)。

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
