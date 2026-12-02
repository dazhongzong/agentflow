# Project status
Current: AF-01B / REVIEW
Approved decisions: AF-01B database infrastructure (ADR-0001 proposed)
Last accepted task: AF-01A
AF-00 implementation evidence: docs/testing/AF-00.md (local Go 1.27.4 checks passed; GitHub Actions PASSED).

- 文档精简：COMPLETED
- 首次 Commit / Push：COMPLETED
- GitHub Actions：PASSED（AF-00）
- AF-01A：ACCEPTED，架构师审查通过，已合并 [PR #1](https://github.com/dazhongzong/agentflow/pull/1)。
- AF-01A 实现提交 fe0682b 的 [GitHub CI](https://github.com/dazhongzong/agentflow/actions/runs/46260608664)：PASSED。
- AF-01B：PostgreSQL postgres:17.12-bookworm 实测 17.12。本地 make check、竞态检查、回退与版本查询、数据库恢复和 SIGTERM 验证已通过。GitHub CI 以 PR 最新提交为准。
- AF-01 整体：未验收。
