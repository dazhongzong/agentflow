# Project status
Current: AF-01 / ACCEPTED
Approved decisions: AF-01B database infrastructure and AF-01C Redis infrastructure (ADR-0001 proposed)
Last accepted task: AF-01
AF-00 implementation evidence: docs/testing/AF-00.md (local Go 1.27.4 checks passed; GitHub Actions PASSED).

- 文档精简：COMPLETED
- 首次 Commit / Push：COMPLETED
- GitHub Actions：PASSED（AF-00）
- AF-01A：ACCEPTED，架构师审查通过，已合并 [PR #1](https://github.com/dazhongzong/agentflow/pull/1)。
- AF-01A 实现提交 fe0682b 的 [GitHub CI](https://github.com/dazhongzong/agentflow/actions/runs/46260608664)：PASSED。
- AF-01B：PostgreSQL postgres:17.12-bookworm 实测 17.12。本地 make check、竞态检查、回退与版本查询、数据库恢复和 SIGTERM 验证已通过。负责人已批准最终验收。
- AF-01B [PR #2](https://github.com/dazhongzong/agentflow/pull/2) 的已审查提交 5ddab34dcfb1464f1ea11bc5e391ffbf233682b4，[GitHub CI](https://github.com/dazhongzong/agentflow/actions/runs/46928693486/job/143630823038)：PASSED。
- AF-01C：实测 Redis 8.2.11、go-redis v9.24.0。make check（含竞态）与 make smoke 通过，已验证认证、连接池、AOF 正常重启持久化、双依赖故障恢复与停机期间迁移。架构、源码、本地验收及远端 CI 日志审查通过，负责人已批准最终验收。
- AF-01C [PR #3](https://github.com/dazhongzong/agentflow/pull/3) 的已审查提交 2490f954373279a6a4b88428ff6cd40b2a5b84a3，[GitHub CI](https://github.com/dazhongzong/agentflow/actions/runs/47105910952/job/144251547073)：PASSED。
- AF-01C 非阻塞遗留事项：
  - 真实依赖集成测试尚未启用 Race Detector。
  - PoolSize 小于 MaxActiveConns 时的扩展容量测试。
  - 活跃长请求下的强制关闭测试。
  - 更精细的 Redis 脱敏诊断日志。
- AF-01 整体：ACCEPTED，负责人已批准最终验收。[PR #5](https://github.com/dazhongzong/agentflow/pull/5) 已审查提交 `1cbbb962cc59a320cf1a47c8b7c3a9cedb47fdcd` 的 [GitHub CI](https://github.com/dazhongzong/agentflow/actions/runs/47339559289) 通过。
- AF-01 收尾实测：本地 `make check`、`make smoke`、`git diff --check` 通过，交互式 Bash 已验证烟测不暂停。Redis 8.2.11 隔离复测由 22/25 提升至 25/25，Redis 记录了 25 次键过期。
- AF-01 非阻塞遗留：AF-01C 上述四项仍待处理。诊断复现中 Go 单调时钟前进约 3 秒，Redis 墙上时钟却比起点早约 5.3 秒，键仍有约 5.8 秒 TTL。AF-06 验证时钟跳变对限流窗口、在途配额 TTL 和密钥撤销一致性的影响。
- AF-02：尚未开始。
