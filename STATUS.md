# Project status

稳定版本已交付，常规维护按需进行，不存在待执行的历史任务。原始交付见 [PR #23](https://github.com/dazhongzong/agentflow/pull/23)。

## 最终功能验收

[Agent 辅助治理闭环](https://github.com/dazhongzong/agentflow/pull/22)

- AF-17 合并提交 [cc4583c](https://github.com/dazhongzong/agentflow/commit/cc4583c4ad8a6471bf00e3ba967cbd32c235483a) 的 [main 分支 CI](https://github.com/dazhongzong/agentflow/actions/runs/49123176349) 已通过（make check）。
- [联合演示](README.md#agent-与人工联合调权)已完成 MCP 提案、独立人工审批与执行、双 Qwen 复测及结果回读。未实测真人回滚。

## Web 联调边界

2026-12-23 的[工作台自动化测试](README.md#按模型池治理)在隔离数据库中使用真实双 Qwen、浏览器工作台、stdio MCP 与独立审批会话完成发布、复测、回读和回滚。平均 TTFT 为 715.26 → 597.02 → 716.91 ms。测试脚本驱动提案与审批，外部 Agent 另用[七场景回放](docs/GOVERNANCE.md#诊断评测)评测。首轮决策命中 5/7，两项定向复测均命中。加入证据核验后完整复测，决策命中 6/7，证据通过 7/7，错误提案 0/6。WSL 演示记录系统时间跳变，按单调时间计算证据时效，Redis 时间落后时在派发前等待。常规网关继续拒绝异常时钟。

[PR #25](https://github.com/dazhongzong/agentflow/pull/25) 的 Web 审批联调已完成身份登记、真实双 Qwen 采样和 MCP 评估，证据失效阻止了提案，真人审批和复测回读未完成。WSL2 观测到约每 30 秒墙钟相对单调时钟回拨 1.95～2.33 秒，临时切换 Hyper-V 时钟源仍有回拨，已恢复 tsc。未放宽时间、配额或证据校验。历史终端联调结果不作为本次 Web 验收。

## 非阻塞遗留风险

- 常规 API 的 Qwen 每实例单槽，显式授权。常驻进程退出会重新加载，恢复期间就绪检查失败。未知请求保留预留，禁止重发。
- [Mock 治理演练](docs/GOVERNANCE.md#ubuntu-2404-实测) 使用加速窗口与模拟审批，AF-17 联合演示使用同机独立身份。
- AF-17 首次联调与测试并行时请求超过 2 秒，整窗作废。单独重测通过，根因未确认。
- AF-16 在 WSL2 复测时一笔账本预留与结算合计 202.42 ms，超过 100 ms 后整窗作废。同配置重测通过，抖动根因未确认。
- 常规 PostgreSQL、Redis 平台及鉴权集成测试仍未启用 Race Detector，待验证 `PoolSize < MaxActiveConns` 的扩展容量。
- Redis 错误诊断的脱敏粒度待完善。
- WSL2 压测中测到 Redis 回拨最高 8.234 秒和 503，根因未定。TTL 测试修复后通过 25/25。AF-06 对保留水位内回拨拒绝准入。前跳及 Redis 状态丢失仍可能提前释放或重置配额，部署要求 Redis 单写主节点、noeviction 与持久化，固定拓扑下按实例静态分配容量。详见 [配额部署约束](docs/DATA_AND_API.md#redis)。API Key 缓存延后。
- PG 时钟回拨可能使未永久撤销的到期凭证恢复有效，正式对外部署前处理。
- AF-07 模拟账本遇到未知结果会保留已持久化预留，须凭可信证据人工对账。禁止超时自动退款或重发推理。
