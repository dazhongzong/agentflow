# Project status

Current: AF-08 / REVIEW
Last accepted task: AF-07

- 负责人批准 [AF-07 Token 计量与模拟账本](docs/tasks/AF-07.md) 最终验收。[PR #13](https://github.com/dazhongzong/agentflow/pull/13) 已审查提交 `7ec4263fbb51620e34b05043dac6adda8c793271` 的 [CI #48914052153](https://github.com/dazhongzong/agentflow/actions/runs/48914052153) 通过。
- make check、10 轮真实 PostgreSQL 专项竞态测试和 git diff --check 通过。
- [AF-08](docs/tasks/AF-08.md) 本地 make check、端到端验收与 [Ubuntu Mock 压测](https://github.com/dazhongzong/agentflow/actions/runs/48917938235/job/150449559877) 通过。真实 Provider 未授权、未测，Mock 证据待审查和负责人验收。

## 非阻塞遗留风险

- 常规 PostgreSQL、Redis 平台及鉴权集成测试仍未启用 Race Detector，待验证 `PoolSize < MaxActiveConns` 的扩展容量。
- Redis 错误诊断的脱敏粒度待完善。
- AF-08 在 WSL2 持续压测中再次测到 Redis 回拨约 8.19 秒和 503，根因未定。TTL 测试修复后通过 25/25。AF-06 对保留水位内回拨拒绝准入。前跳及 Redis 状态丢失仍可能提前释放或重置配额，部署要求 Redis 单写主节点、noeviction 与持久化，固定拓扑下按实例静态分配容量。详见 [AF-06 任务卡](docs/tasks/AF-06.md)。API Key 缓存延后。
- PG 时钟回拨可能使未永久撤销的到期凭证恢复有效，正式对外部署前处理。
- AF-07 模拟账本遇到未知结果会保留已持久化预留，须凭可信证据人工对账。禁止超时自动退款或重发推理。
