# Project status

Current: AF-04 / REVIEW
Last accepted task: AF-03

- AF-03 最终复审通过。[PR #9](https://github.com/dazhongzong/agentflow/pull/9) 的已审查提交 `7f43227cecf5b0d8fc7c9b52ce5ed86c634c62ed` 对应 [CI](https://github.com/dazhongzong/agentflow/actions/runs/47841404338) 通过。本地 `make check` 和 `git diff --check` 通过。
- OpenAI Python SDK 1.109.1 实跑本地 Mock，验证模型列表、生成文本、finish reason、模拟 usage 和请求 ID。复现见 [AF-03 任务卡](docs/tasks/AF-03.md#sdk-复现)。
- AF-04 已获准实施，范围见 [AF-04 任务卡](docs/tasks/AF-04.md)。
- AF-04 本地 make check 与 git diff --check 通过，待 GPT 审查和 PR CI。

## 非阻塞遗留风险

- 真实依赖集成测试尚未启用 Race Detector，仍待验证 `PoolSize < MaxActiveConns` 的扩展容量及活跃长请求下的强制关闭。
- Redis 错误诊断的脱敏粒度待完善。
- Redis 时钟回拨在隔离环境中已复现，TTL 测试修复后通过 25/25。AF-06 验证时钟跳变对限流窗口、在途配额 TTL 和密钥撤销一致性的影响。
- PG 时钟回拨可能使未永久撤销的到期凭证恢复有效，正式对外部署前处理。
