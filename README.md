# AgentFlow

AgentFlow 是基于 Go 的模块化单体项目，面向 AI Agent 执行和 LLM 推理网关。Go module 路径为 `github.com/dazhongzong/agentflow`。

## 当前阶段

AF-00 提供工程骨架。运行 `cmd/api` 生成的二进制会打印启动信息并退出。服务层、依赖环境和其他阶段请参阅路线图。

## 本地检查

在 WSL2 Ubuntu 22.04 的项目根目录使用 Go 1.27.4、GNU Make 和 C 编译器。竞态检查需要 C 编译器。

```bash
GOTOOLCHAIN=local go version
GOTOOLCHAIN=local make check
./bin/agentflow-api
```

`make check` 运行格式检查、vet、测试、竞态检查和构建烟测。`make fmt` 写入 Go 格式。`make smoke` 单独构建并在 5 秒内验证入口正常退出。真实密钥通过运行环境注入，本地配置文件由 Git 忽略。每张任务卡先审批，实施后独立审查。

## 入口
- docs/PRD.md：范围与验收目标
- docs/ARCHITECTURE.md：模块、调用链及依赖规则
- docs/DATA_AND_API.md：数据与 API 契约草案
- docs/ROADMAP.md：顺序、依赖和里程碑
- docs/TESTING.md：测试矩阵、压测与报告
- docs/adr/0001-initial-decisions.md：待确认决策
- docs/tasks/：逐项开发卡
- PROMPTS.md：设计、实施、审查、验收的指令模板
- STATUS.md：唯一的任务状态入口，由负责人更新
