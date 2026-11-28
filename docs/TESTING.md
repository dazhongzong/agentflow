# Testing and evidence
- 单元：业务函数、状态机、价格计算、路由、mock tools；`go test ./...`、`go vet ./...`、`go test -race ./...`。有集成依赖时使用显式命令，不跳过后称通过。
- 集成：真实 PostgreSQL/Redis（Compose）；迁移 up、约束、事务、租户隔离、Lua 多并发、TTL、缓存撤销、stream reclaim 与重复投递。
- SSE：httptest 模拟分片、多行、错误、usage 缺失、客户端断开、慢读、连接复用及 goroutine 释放；输出后不透明重试。
- 账本：重复结算、进程崩溃后恢复、并发预算、费率版本、部分流、对账差异；不使用浮点金额。
- Agent：确定性 Mock 返回工具调用、非法参数、越权、循环上限、预算、审批重放、取消、重启恢复、旧 worker 提交、外部副作用不确定。
- 安全：跨租户 ID、撤销 key、secret redaction、SSRF、恶意工具内容、审批参数篡改、资源上限。
- 压测：优先本地 mock，明确连接数/并发、请求混合、响应 token、mock 延迟、持续时间、硬件、版本；记录 RPS、成功率、P50/P95/P99、TTFT、活跃连接、CPU、内存、goroutines、DB/Redis、队列积压。分别测试网关开销、真实模型瓶颈；不把 mock RPS 当真实模型吞吐。k6 测 SSE 时确认工具支持/使用专门流式压测客户端；验证实际收到事件。
- 部署：Compose 一键启动，K8s readiness/liveness、双副本、删除 pod、滚动更新、回滚、流式连接 drain、worker 重投递；记录实际命令和结果。
- 每张卡保存测试证据（docs/testing/AF-xx.md）；可复现输入、实际运行结果、未测项、已知缺陷与决策。无实际数据时写未测，不填虚构数字。
