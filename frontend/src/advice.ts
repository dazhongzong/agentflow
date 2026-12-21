export const advice: Record<string, string> = {
  gateway_overloaded: "当前网关并发已满，请稍后重试",
  cluster_overloaded: "推理集群并发已满，请稍后重试",
  quota_exceeded: "超过配额或并发上限，检查租户配额和在途请求",
  quota_unavailable: "配额服务不可用，检查 Redis 连接及响应时间",
  insufficient_budget: "预算不足，核对可用额度与预留",
  billing_unavailable: "计费异常，先核对账本，避免重复提交",
  duplicate_request: "重复请求，按账本 ID 核对原请求",
  upstream_timeout: "上游超时，检查模型进程、设备负载和首段耗时",
  upstream_error: "上游响应异常，检查模型进程与流结束状态",
  model_unavailable: "模型不可用，检查实例健康、熔断状态与槽位",
  canceled: "客户端取消或断开，检查网络和未结算请求",
  write_error: "响应写入失败，检查客户端连接和读取速度",
};
