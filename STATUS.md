# Project status

Current: AF-09～13 / DRAFT REVIEW
Last accepted task: AF-08

- [单进程 Mock 治理](docs/GOVERNANCE.md#6-实现与复核草稿) 已实现并进入草稿审查。[Ubuntu 隔离验收与实测演示](docs/GOVERNANCE.md#ubuntu-2404-实测) 通过，等待增量审查，暂不合并。WSL2 开关治理均出现 Redis 回拨和 503，最大回拨 8234 ms，根因待查。

- 负责人批准 [AF-08 Gateway Mock MVP](docs/tasks/AF-08.md) 最终验收。真实 Provider 验证暂缓，兼容范围、usage 语义与实际费用未测。
- [PR #14](https://github.com/dazhongzong/agentflow/pull/14) 已审查提交 `3e47f337bb409b2093f0e992d56285203084816d` 的 [CI #48918569619](https://github.com/dazhongzong/agentflow/actions/runs/48918569619) 通过。本地 make check、遥测专项竞态与端到端验收通过。
- [Ubuntu Mock 压测](https://github.com/dazhongzong/agentflow/actions/runs/48917938235/job/150449559877) 三组通过，6470 次成功请求的用量、配额和账本一致。WSL2 异常记录见任务卡。

## 非阻塞遗留风险

- 常规 PostgreSQL、Redis 平台及鉴权集成测试仍未启用 Race Detector，待验证 `PoolSize < MaxActiveConns` 的扩展容量。
- Redis 错误诊断的脱敏粒度待完善。
- AF-08 在 WSL2 持续压测中再次测到 Redis 回拨约 8.19 秒和 503，根因未定。TTL 测试修复后通过 25/25。AF-06 对保留水位内回拨拒绝准入。前跳及 Redis 状态丢失仍可能提前释放或重置配额，部署要求 Redis 单写主节点、noeviction 与持久化，固定拓扑下按实例静态分配容量。详见 [AF-06 任务卡](docs/tasks/AF-06.md)。API Key 缓存延后。
- PG 时钟回拨可能使未永久撤销的到期凭证恢复有效，正式对外部署前处理。
- AF-07 模拟账本遇到未知结果会保留已持久化预留，须凭可信证据人工对账。禁止超时自动退款或重发推理。
