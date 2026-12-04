# Project status

Current: AF-02 / REVIEW
Last accepted task: AF-01

- 负责人已批准 AF-02 安全契约与实施，以 [AF-02 任务卡](docs/tasks/AF-02.md) 为准。
- AF-02 本地 `make check` 与 `git diff --check` 通过，待 GPT 审查和 PR 最新 CI。
- AF-01 验收与合并证据：[PR #5](https://github.com/dazhongzong/agentflow/pull/5)、[主线 CI](https://github.com/dazhongzong/agentflow/actions/runs/47361090827)。

## 非阻塞遗留风险

- 真实依赖集成测试尚未启用 Race Detector，仍待验证 `PoolSize < MaxActiveConns` 的扩展容量及活跃长请求下的强制关闭。
- Redis 错误诊断的脱敏粒度待完善。
- Redis 时钟回拨在隔离环境中已复现，TTL 测试修复后通过 25/25。AF-06 验证时钟跳变对限流窗口、在途配额 TTL 和密钥撤销一致性的影响。
- PG 时钟回拨可能使未永久撤销的到期凭证恢复有效，正式对外部署前处理。
