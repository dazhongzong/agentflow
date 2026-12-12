# Project status

Current: AF-15 / DRAFT REVIEW
Last accepted task: AF-14

- [AF-15 本地 Qwen3-0.6B 推理](https://github.com/dazhongzong/agentflow/pull/19) 待负责人最终验收与合并。AF-16 尚未启动。
- [AF-14 账本归因与调权保护](docs/tasks/AF-14.md) 已验收并合并，[主线 CI](https://github.com/dazhongzong/agentflow/actions/runs/48998168698) 通过。

## 非阻塞遗留风险

- [Mock 治理演练](docs/GOVERNANCE.md#ubuntu-2404-实测) 使用加速窗口与模拟审批，真实多端点治理及独立人员联合演练未测。
- 常规 PostgreSQL、Redis 平台及鉴权集成测试仍未启用 Race Detector，待验证 `PoolSize < MaxActiveConns` 的扩展容量。
- Redis 错误诊断的脱敏粒度待完善。
- WSL2 压测中测到 Redis 回拨最高 8.234 秒和 503，根因未定。TTL 测试修复后通过 25/25。AF-06 对保留水位内回拨拒绝准入。前跳及 Redis 状态丢失仍可能提前释放或重置配额，部署要求 Redis 单写主节点、noeviction 与持久化，固定拓扑下按实例静态分配容量。详见 [AF-06 任务卡](docs/tasks/AF-06.md)。API Key 缓存延后。
- PG 时钟回拨可能使未永久撤销的到期凭证恢复有效，正式对外部署前处理。
- AF-07 模拟账本遇到未知结果会保留已持久化预留，须凭可信证据人工对账。禁止超时自动退款或重发推理。
