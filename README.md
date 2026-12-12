# AgentFlow

AgentFlow 是用 Go 构建的 AI 推理流量治理网关，支持多租户、Token 计量、模拟预算和 Mock 治理。[本地 Qwen3-0.6B 接入](https://github.com/dazhongzong/agentflow/pull/19)待负责人验收与合并。

[演示路线](docs/ROADMAP.md)围绕同一模型的慢端点展开，展示 Agent 如何协助人判断是否调权、执行已批准的操作并验证效果。当前进度见 [STATUS](STATUS.md)。

## 本地启动

使用 Go 1.27.4、GNU Make 和 Docker Compose。API 需要 PostgreSQL 与 Redis，镜像及连接默认值见 [ADR-0001](docs/adr/0001-initial-decisions.md)。配置见 [.env.example](.env.example)。默认监听 `127.0.0.1:8080`，端口设为 0 时从日志读取实际地址。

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

用 `docker compose -f deploy/compose/compose.yml stop postgres redis` 停止服务并保留数据卷。复用 PostgreSQL 卷时使用初始化该卷的密码。

`make migrate-up` 应用 `migrations/` 中的 SQL。用 `./bin/agentflow-migrate version` 查询版本，`./bin/agentflow-migrate down` 回退一个版本。迁移仅依赖 PostgreSQL，空目录在无已应用版本时只初始化迁移元数据并正常退出。遇到 dirty 状态先核对数据库和 SQL。

## 本地验证与文档入口

- `make test` 无需运行依赖。`make check` 需要 C 编译器和 curl，覆盖格式、vet、单元、竞态与 PostgreSQL/Redis 集成测试。`make test-db` 验证集成及双依赖故障恢复，`make smoke` 只运行 HTTP 烟测，两者使用临时 Compose 项目及数据卷。
- [开发规范](AGENTS.md) · [定位与路线图](docs/ROADMAP.md) · [架构](docs/ARCHITECTURE.md) · [数据与 API](docs/DATA_AND_API.md) · [测试与验收](docs/TESTING.md) · [任务卡](docs/tasks/)。

- [AF-08 Mock 验收与实测](docs/tasks/AF-08.md)提供 `make load`。它在独立 Compose 项目运行真实 HTTP/SSE 和账本一致性检查，不接受外部推理地址。`make check` 包含端到端验收。指标默认关闭，使用方法见[观测契约](docs/DATA_AND_API.md#af-08-mock-观测契约)。

## Mock 流量治理（已验收）

默认关闭。参见[治理方案与演练](docs/GOVERNANCE.md#6-实现与复核草稿)。用 `make governance-demo` 重放审批与回滚，用 `make isolation` 单独复测隔离开销。

## 三分钟导览

先看[已记录的演练结果](docs/GOVERNANCE.md#ubuntu-2404-实测)，再用以下命令复现。需 Go、Docker Compose 与可用的本地容器环境，首次构建与拉取镜像另计。各命令使用临时数据库，不需要模型密钥。

1. `make governance-demo` 演示慢端点降权、拒绝不安全调权、退化回滚与恢复。确定性回放示例为 `v1 first choices 200:100` → `v2 first choices 150:150`。加 `AF_LIVE_DELAY=1` 使用真实定时器。
2. `make attribution` 比较均匀流量和租户热点下的账本事务。先看 missed 和 lock，再比较 account 与 commit 的时间。详见 [AF-14](docs/tasks/AF-14.md)。
3. `make load` 独立验证 HTTP/SSE、配额与结算。WSL2 有 Redis 回拨记录，性能比较优先使用稳定 Linux。

当前仅支持已验收的 Mock 范围，安全与部署约束见[契约](docs/DATA_AND_API.md)。仓库尚未授予开源许可证，许可证由负责人另行决定。
