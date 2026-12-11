# Project status

Current: AF-07 / REVIEW
Last accepted task: AF-06

- 负责人批准 AF-04 最终验收。[PR #10](https://github.com/dazhongzong/agentflow/pull/10) 已审查提交 `72a626791cd4b72b80e0949db0feca1b7cbf1198` 的 [CI #48570890898](https://github.com/dazhongzong/agentflow/actions/runs/48570890898) 通过，P2-01～03 全部关闭。
- 本地 make check、git diff --check 及 10 轮专项竞态测试通过。真实 HTTP 连接验证活跃流在 Shutdown 超时后经 Server.Close 中止，上游收到取消并释放资源。
- OpenAI Python SDK 1.109.1 实跑本地 Mock，验证流式文本、finish reason、模拟 usage 和非流式兼容性。复现见 [AF-04 任务卡](docs/tasks/AF-04.md#sdk-复现)及 [AF-03 任务卡](docs/tasks/AF-03.md#sdk-复现)。
- 负责人批准 AF-05 最终验收。[PR #11](https://github.com/dazhongzong/agentflow/pull/11) 已审查提交 6079faba11a2d1bf27346fc6d22a78a101b27e8c 的 [CI #48605882812](https://github.com/dazhongzong/agentflow/actions/runs/48605882812) 通过，P2-01 已关闭。
- make check 与 git diff --check 通过。初版通过 20 轮专项竞态测试及真实 HTTP 跨租户容量回收测试。修复通过 50 轮路由竞态测试，验证健康恢复后旧试探仍占有资格，结束后方可重新准入，旧结果不改变熔断状态。
- 负责人批准 AF-06 最终验收。[PR #12](https://github.com/dazhongzong/agentflow/pull/12) 已审查提交 7c4e1eb5f6e32ab22c8c328f3fe2c6ebec321cc2 的 [CI #48771600930](https://github.com/dazhongzong/agentflow/actions/runs/48771600930) 通过。make check、git diff --check 和 20 轮真实 Redis 专项竞态测试通过。该专项已在 make check 中启用 Race Detector。
- AF-07 通过 make check、10 轮真实 PostgreSQL 专项竞态测试和 git diff --check，待 GPT 审查及 CI。见 [任务卡](docs/tasks/AF-07.md)。

## 非阻塞遗留风险

- 常规 PostgreSQL、Redis 平台及鉴权集成测试仍未启用 Race Detector，待验证 `PoolSize < MaxActiveConns` 的扩展容量。
- Redis 错误诊断的脱敏粒度待完善。
- Redis 时钟回拨在隔离环境中已复现，TTL 测试修复后通过 25/25。AF-06 对保留水位内回拨拒绝准入。前跳及 Redis 状态丢失仍可能提前释放或重置配额，部署要求 Redis 单写主节点、noeviction 与持久化，固定拓扑下按实例静态分配容量。详见 [AF-06 任务卡](docs/tasks/AF-06.md)。API Key 缓存延后。
- PG 时钟回拨可能使未永久撤销的到期凭证恢复有效，正式对外部署前处理。
- AF-07 模拟账本遇到未知结果会保留已持久化预留，须凭可信证据人工对账。禁止超时自动退款或重发推理。
