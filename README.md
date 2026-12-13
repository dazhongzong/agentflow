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

### Agent 与人工联合调权

在有独立控制终端的 Linux/WSL 上沿用双端点环境变量，运行 `make agent-demo`。这是约 20 分钟的隔离会话，启动临时数据库、两个真实 Qwen 进程和本地网关。Qwen 承载业务流量，分析由支持 stdio MCP 的外部 Agent 完成。全程保持 A 的 750 ms 注入，窗口间暂停业务请求，健康检查继续。

1. 审批人在本机终端保留控制权。把屏幕上的 `MCP stdio` 路径设为同一 Linux 环境下可信客户端的启动命令，无参数。临时启动器只带提案委托，不要复制内容、上传或交给不可信程序。Agent 只使用这五个 MCP 工具，不授予终端或审批凭证。
2. 等待 `Ready v1`，给 Agent 下达下面的任务。核对返回的提案 ID、证据、基线和影响。终端输入 `approve ID` 或 `reject ID`，按提示再次输入完整命令确认。批准后单独输入 `apply ID` 并确认。拒绝后原提案不可执行。
3. 发布后自动同步并同条件复测 24 秒。出现 `Ready v2` 后输入 `verify ID` 并确认，让 Agent 用原 ID 读取结果。若建议恢复，要求它针对最新版本以 `Rollback=true` 另提原权重，重复人工审批、执行和复测。用 `quit` 正常结束并清理，会话数据随之删除。
4. 普通调权须在第二窗结束后 5 分钟内完成审批和执行，提案本身另有 5 分钟期限。超时或证据失效时用 `measure` 重采两窗，原调权提案不能沿用。已执行但复测证据过期时重采后对原 ID 验证。操作结果不明确时先 `get_change ID` 核实。

> 用 get_route 和 compare_instances 核对目标与生效版本、健康状态和两个完整窗口。引用证据 ID，比较上游首内容 P95、实际分流、单槽占用与网关平均 TTFT，区分注入延迟与模型耗时。证据不足时说明原因并停止。评估将慢端流量下调到两端均分的收益和风险，只有 evaluate_weights 允许时才以唯一 Nonce 调用 submit_proposal，交回 ID 等待人工操作。人工验证后用 get_change 核对生效版本和 Verification，按实测说明保留还是建议回滚，保留无收益或退化结论。

## 验证

- `make check` 验证 Mock 与基础契约，不依赖 Python。只按变更风险选用专项测试。
- `make governance-demo` 演示[调权与回滚](docs/GOVERNANCE.md)。`make attribution` 和 `make load` 用于[账本与网关实测](docs/tasks/AF-14.md)。

[状态](STATUS.md) · [路线](docs/ROADMAP.md) · [接口和计量](docs/DATA_AND_API.md) · [架构](docs/ARCHITECTURE.md)。开源许可证待定。
