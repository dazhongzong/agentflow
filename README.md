# AgentFlow

AgentFlow 是基于 Go 的模块化单体项目，面向 AI Agent 执行和 LLM 推理网关。Go module 路径为 `github.com/dazhongzong/agentflow`。

## 当前阶段

AF-01A 提供本地 HTTP 服务基础设施，包含健康探针、请求 ID、结构化访问日志和优雅退出。

## 本地检查

在 WSL2 Ubuntu 22.04 的项目根目录使用 Go 1.27.4 和 GNU Make。竞态检查需要 C 编译器，HTTP 烟测需要 curl。

```bash
GOTOOLCHAIN=local go version
GOTOOLCHAIN=local make check
./bin/agentflow-api
```

`make check` 运行格式检查、vet、测试、竞态检查和构建烟测。`make fmt` 写入 Go 格式。`make smoke` 使用临时回环端口验证两个探针，并发送 SIGTERM 检查退出。开发流程见 [AGENTS.md](AGENTS.md)。

服务默认监听 `127.0.0.1:8080`，可用 `AF_HTTP_ADDR` 指定回环地址和端口。端口为 0 时使用启动日志中的实际地址。配置由进程环境读取。在另一终端访问 `http://127.0.0.1:8080/healthz` 或 `http://127.0.0.1:8080/readyz`，按 Ctrl+C 停止服务。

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
