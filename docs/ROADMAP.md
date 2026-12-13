# AgentFlow 演示索引

AF-00～AF-17 已验收。当前状态和有效风险见 [STATUS](../STATUS.md)，复现步骤见 [README](../README.md#快速体验)。

## Gateway MVP

- [Mock 网关](tasks/AF-08.md)与[接口契约](DATA_AND_API.md)说明租户鉴权、配额、流式请求和预算结算。
- [Mock 治理演练](GOVERNANCE.md)使用加速窗口与模拟审批。[性能归因](tasks/AF-14.md)保留测试条件与原始结论。
- [AF-15 本地 Qwen 推理](../README.md#可选的本地-qwen3-06b)验证常规 API 的单槽推理路径。

## AF-16 同模型双端点对照

[自动演示](../README.md#双端点调权演示)固定慢端注入，比较调权前、均分后和恢复原权重后的流量、等待与占用，核对账本和审计。见 [PR #21](https://github.com/dazhongzong/agentflow/pull/21)。

## AF-17 Agent 辅助治理闭环

[联合演示](../README.md#agent-与人工联合调权)沿用双端点场景，加入外部 Agent 和独立人工审批。通过 [PR #22](https://github.com/dazhongzong/agentflow/pull/22) 中的证据 ID、提案 ID 与生效版本追溯一次变更，结合[复测结果](../README.md#一次真实调权)判断是否保留均分。
