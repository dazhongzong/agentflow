# AgentFlow

AgentFlow 是用 Go 构建的 AI 推理流量治理网关，支持多租户、Token 计量、模拟预算、Mock 治理和可选的本地 Qwen3-0.6B 推理。

[后续演示](docs/ROADMAP.md)将展示同一模型的一个端点变慢时，Agent 如何协助人判断是否调权，并验证调整效果。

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

## 可选的本地 Qwen3-0.6B

Linux CPU，需可信的本地原版 safetensors 权重、配置与分词器。已有兼容环境可跳过安装。以下为实测版本，PyTorch 默认分发包较大，推理仅使用 CPU。验证命令会创建并清理临时 PostgreSQL 和 Redis。

```bash
uv venv --python 3.12 bin/qwen-cache
export AF_QWEN_PYTHON="$PWD/bin/qwen-cache/bin/python"
uv pip install --python "$AF_QWEN_PYTHON" torch==2.13.0 transformers==5.12.1
export AF_QWEN_DIR=/absolute/path/to/Qwen3-0.6B
make qwen
```

正式启动前设置 `AF_QWEN_TENANTS` 为已开通模拟账户的租户 UUID 列表（逗号分隔）。使用该租户业务 Key 调用 `POST /v1/chat/completions`，模型名 `qwen3-0.6b`，可选 `"stream":true`。清空授权列表并重启即可停用，Mock 配置独立。每进程一次只运行一个 CPU 子进程，冷启动计入超时，模型加载不在就绪探针内。

### 双端点调权演示

沿用上面的环境变量运行 `make qwen-pair`。隔离网关启动两个常驻 CPU 进程，各加载一份相同权重。全程只给 A 的 SSE 请求注入 750 ms 等待，依次测量 A:B 权重 2:1、1:1、回滚至 2:1。两个测试身份分别提案和审批，脚本也会尝试并核验委托凭证无法自批。常规 API 仍用单进程模式。

每阶段两个 12 秒窗口，每 2 秒一笔固定请求。查看实际分流、上游首内容 P95（20 ms 桶下界）、网关平均首内容等待和单槽占用率。两窗均需各端点至少两笔成功，调权前检查接收方空闲及实际、预计占用均低于 75%。最后核对 36 笔账本、配额与审计。请在空闲机器运行，单次超过 2 秒会停止。小样本只用于复现治理效果，不代表吞吐能力。

## 验证

- `make check` 验证 Mock 与基础契约，不依赖 Python。只按变更风险选用专项测试。
- `make governance-demo` 演示[调权与回滚](docs/GOVERNANCE.md)。`make attribution` 和 `make load` 用于[账本与网关实测](docs/tasks/AF-14.md)。

[状态](STATUS.md) · [路线](docs/ROADMAP.md) · [接口和计量](docs/DATA_AND_API.md) · [架构](docs/ARCHITECTURE.md)。开源许可证待定。
