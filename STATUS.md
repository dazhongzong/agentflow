# Project status

Current: AF-00～AF-17 已全部验收合并，项目开发结束，不启动 AF-18。本项目采用 [MIT License](LICENSE)，交付说明见 [收尾 PR](https://github.com/dazhongzong/agentflow/pull/23)。

Last accepted task: [AF-17 Agent 辅助治理闭环](https://github.com/dazhongzong/agentflow/pull/22)

- AF-17 合并提交 [cc4583c](https://github.com/dazhongzong/agentflow/commit/cc4583c4ad8a6471bf00e3ba967cbd32c235483a) 的 [main 分支 CI](https://github.com/dazhongzong/agentflow/actions/runs/49123176349) 已通过（make check）。
- [联合演示](README.md#agent-与人工联合调权)已完成 MCP 提案、独立人工审批与执行、双 Qwen 复测及结果回读。未实测真人回滚。

## 非阻塞遗留风险

- 常规 API 的 Qwen 仅支持显式授权的单进程单槽推理，冷启动计入超时。
- [Mock 治理演练](docs/GOVERNANCE.md#ubuntu-2404-实测) 使用加速窗口与模拟审批，AF-17 联合演示使用同机独立身份。
- AF-17 首次联调与测试并行时请求超过 2 秒，整窗作废。单独重测通过，根因未确认。
- AF-16 在 WSL2 复测时一笔账本预留与结算合计 202.42 ms，超过 100 ms 后整窗作废。同配置重测通过，抖动根因未确认。
- 常规 PostgreSQL、Redis 平台及鉴权集成测试仍未启用 Race Detector，待验证 `PoolSize < MaxActiveConns` 的扩展容量。
- Redis 错误诊断的脱敏粒度待完善。
- WSL2 压测中测到 Redis 回拨最高 8.234 秒和 503，根因未定。TTL 测试修复后通过 25/25。AF-06 对保留水位内回拨拒绝准入。前跳及 Redis 状态丢失仍可能提前释放或重置配额，部署要求 Redis 单写主节点、noeviction 与持久化，固定拓扑下按实例静态分配容量。详见 [AF-06 任务卡](docs/tasks/AF-06.md)。API Key 缓存延后。
- PG 时钟回拨可能使未永久撤销的到期凭证恢复有效，正式对外部署前处理。
- AF-07 模拟账本遇到未知结果会保留已持久化预留，须凭可信证据人工对账。禁止超时自动退款或重发推理。
