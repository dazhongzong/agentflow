# Project status

Current: AF-05 / REVIEW
Last accepted task: AF-04

- 负责人批准 AF-04 最终验收。[PR #10](https://github.com/dazhongzong/agentflow/pull/10) 已审查提交 `72a626791cd4b72b80e0949db0feca1b7cbf1198` 的 [CI #48570890898](https://github.com/dazhongzong/agentflow/actions/runs/48570890898) 通过，P2-01～03 全部关闭。
- 本地 make check、git diff --check 及 10 轮专项竞态测试通过。真实 HTTP 连接验证活跃流在 Shutdown 超时后经 Server.Close 中止，上游收到取消并释放资源。
- OpenAI Python SDK 1.109.1 实跑本地 Mock，验证流式文本、finish reason、模拟 usage 和非流式兼容性。复现见 [AF-04 任务卡](docs/tasks/AF-04.md#sdk-复现)及 [AF-03 任务卡](docs/tasks/AF-03.md#sdk-复现)。
- AF-05 的 make check、20 轮专项竞态测试和 git diff --check 通过，待 GPT 审查与最新 CI。范围见 [AF-05 任务卡](docs/tasks/AF-05.md)。

## 非阻塞遗留风险

- 真实依赖集成测试尚未启用 Race Detector，仍待验证 `PoolSize < MaxActiveConns` 的扩展容量。
- Redis 错误诊断的脱敏粒度待完善。
- Redis 时钟回拨在隔离环境中已复现，TTL 测试修复后通过 25/25。AF-06 验证时钟跳变对限流窗口、在途配额 TTL 和密钥撤销一致性的影响。
- PG 时钟回拨可能使未永久撤销的到期凭证恢复有效，正式对外部署前处理。
