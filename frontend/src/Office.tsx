import { BusinessPanel } from "./Business";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { admin, current, date, num } from "./api";
import { Page, Table, Loading, useTask } from "./ui";
import { advice } from "./advice";
type Traffic = {
  Start: number;
  Requests: number;
  Errors: number;
  TotalMS: number;
  Output: number;
};
type Slot = { Inflight: number; Capacity: number };
export type Route = {
  Version: number;
  Strategy: string;
  Instances: (Slot & {
    ID: string;
    Healthy: boolean;
    Weight: number;
    LastProbe: string;
    Open: boolean;
    Trial: boolean;
    HalfOpen: boolean;
  })[];
};
type Stats = {
  Requests: number;
  Errors: Record<string, number>;
  TotalMS: number;
  FirstMS: number;
  FirstCount: number;
  FirstP95UpperMS: number;
  ReserveMS: number;
  ReserveCount: number;
  FinishMS: number;
  FinishCount: number;
};
type Diagnostics = {
  End: number;
  Route: Route;
  Workers: Record<string, Slot & { State: string }>;
  Models: Record<string, Stats>;
};
type Member = {
  Name: string;
  TenantID: string;
  UserID: string;
  Role: string;
  Slug: string;
  Web: boolean;
  Disabled: boolean;
  Paused: boolean;
  Models: string[];
  Blocked: string;
  Available: number;
  Held: number;
  Spent: number;
};
type Overview = {
  business?: boolean;
  users: Member[] | null;
  more: boolean;
  audit:
    | {
        Actor: string;
        TenantID: string;
        Blocked: boolean;
        Resource: string;
        CreatedAt: string;
      }[]
    | null;
};
function Chart({
  label,
  value,
  points,
}: {
  label: string;
  value: string;
  points: number[];
}) {
  const peak = Math.max(...points, 0);
  return (
    <article className="panel">
      {label}
      <strong>{value}</strong>
      <svg viewBox="0 0 300 90" role="img" aria-label={label + "近五分钟趋势"}>
        {points.map((v, i) => {
          const h = v ? Math.max(3, (86 * v) / peak) : 1;
          return (
            <rect
              key={i}
              rx="1"
              x={i * 5}
              y={88 - h}
              width="3.6"
              height={h}
              fill="currentColor"
            >
              <title>
                {(points.length - i) * 5} 秒前 · {v.toFixed(2)}
              </title>
            </rect>
          );
        })}
      </svg>
      <small>5 分钟前 → 当前 · 峰值 {peak.toFixed(2)}</small>
    </article>
  );
}
function SlotCard({
  id,
  slot,
  state,
  info,
}: {
  id: string;
  slot: Slot;
  state: string;
  info: string;
}) {
  return (
    <article className="panel">
      <div className="row">
        <b>{id}</b>
        <span
          className={
            "badge " +
            (["异常", "熔断", "恢复中"].includes(state) ? "pending" : "")
          }
        >
          {state}
          {slot.Inflight >= slot.Capacity ? " · 已满" : ""}
        </span>
      </div>
      <p>
        在用槽位 {slot.Inflight} / {slot.Capacity}
      </p>
      <progress
        value={slot.Inflight}
        max={slot.Capacity}
        aria-label={id + " 槽位占用"}
      />
      <small>{info}</small>
    </article>
  );
}
const mean = (total: number, n: number) =>
  n ? (total / n).toFixed(2) + " ms" : "—";
function Monitor() {
  const { data, error, refetch } = useQuery({
    queryKey: ["monitor", current().user_id],
    queryFn: () =>
      Promise.all([
        admin<Traffic[]>("platform/traffic"),
        admin<Diagnostics>("platform/diagnostics"),
      ]),
    refetchInterval: 5000,
  });
  if (!data) return <Loading error={error} retry={refetch} />;
  const [points, { Route, Workers, Models, End }] = data;
  const sum = (k: keyof Traffic) => points.reduce((n, p) => n + p[k], 0),
    count = sum("Requests");
  const stats = Object.entries(Models).sort(([a], [b]) => a.localeCompare(b));
  return (
    <Page
      title="监控与诊断"
      refresh={refetch}
      note={
        "当前网关 · 近 5 分钟（含拒绝和错误） · 每 5 秒更新 · 截至 " +
        new Date((points.at(-1)!.Start + 5) * 1000).toLocaleTimeString()
      }
    >
      {error && (
        <div className="warning">
          更新失败，以下数据可能已过期。{error.message}
        </div>
      )}
      <div className="stats">
        <Chart
          label="完成请求"
          value={count + " 次"}
          points={points.map((p) => p.Requests)}
        />
        <Chart
          label="失败请求"
          value={sum("Errors") + " 次"}
          points={points.map((p) => p.Errors)}
        />
        <Chart
          label="平均请求耗时"
          value={mean(sum("TotalMS"), count)}
          points={points.map((p) => (p.Requests ? p.TotalMS / p.Requests : 0))}
        />
        <Chart
          label="输出吞吐量"
          value={(sum("Output") / 300).toFixed(2) + " tok/s"}
          points={points.map((p) => p.Output / 5)}
        />
      </div>
      <div className="row">
        <h2>实例状态</h2>
        <small>
          Mock 路由 v{Route.Version} · {Route.Strategy}
        </small>
      </div>
      <div className="cards">
        {Route.Instances?.map((i) => {
          const probed = Date.parse(i.LastProbe) > 0;
          return (
            <SlotCard
              key={i.ID}
              id={i.ID}
              slot={i}
              state={
                i.Open
                  ? "熔断"
                  : i.Trial
                    ? "试探中"
                    : i.HalfOpen
                      ? "半开"
                      : !i.Healthy
                        ? "异常"
                        : probed
                          ? "就绪"
                          : "等待探测"
              }
              info={
                "权重 " +
                i.Weight +
                (probed
                  ? " · 最近探测 " + new Date(i.LastProbe).toLocaleTimeString()
                  : "")
              }
            />
          );
        })}
        {Object.entries(Workers).map(([id, w]) => (
          <SlotCard
            key={id}
            id={id}
            slot={w}
            state={
              w.State === "cold"
                ? "按需启动"
                : w.State === "ready"
                  ? "就绪"
                  : "恢复中"
            }
            info={
              w.State === "cold" ? "非常驻 · 无持续健康探测" : "本地常驻进程"
            }
          />
        ))}
      </div>
      <h2>模型耗时与异常</h2>
      <p>
        截至 {new Date(End * 1000).toLocaleTimeString()} ·
        仅统计已匹配模型的完成请求。首段只计已送出正文的流式请求，P95
        显示分桶上界，其余耗时为平均值。
      </p>
      <Table
        headers={[
          "模型",
          "请求",
          "异常",
          "全程",
          "首段均值",
          "首段 P95",
          "首段样本",
          "预留",
          "结算",
        ]}
        rows={stats.map(([id, s]) => [
          id,
          s.Requests,
          Object.values(s.Errors).reduce((a, b) => a + b, 0),
          mean(s.TotalMS, s.Requests),
          mean(s.FirstMS, s.FirstCount),
          !s.FirstCount
            ? "—"
            : s.FirstP95UpperMS
              ? "≤ " + s.FirstP95UpperMS + " ms"
              : "> 120 s",
          s.FirstCount,
          mean(s.ReserveMS, s.ReserveCount),
          mean(s.FinishMS, s.FinishCount),
        ])}
      />
      {stats.flatMap(([id, s]) =>
        Object.entries(s.Errors)
          .sort((a, b) => b[1] - a[1])
          .map(([code, n]) => (
            <div key={id + code} className="warning">
              <b>
                {id} · {code} × {n}
              </b>
              　{advice[code] || "请结合网关日志核对错误码"}
            </div>
          )),
      )}
    </Page>
  );
}
function Access({ path, title }: { path: string; title: string }) {
  const { data, error, refetch } = useQuery({
    queryKey: ["overview", current().user_id],
    queryFn: () => admin<Overview>("platform/overview"),
  });
  const [term, set] = useState(""),
    { run, pending } = useTask();
  const members = (data?.users || []).filter((u) =>
    [u.Name, u.Slug, u.UserID, u.TenantID].some((s) =>
      s.toLowerCase().includes(term.trim().toLowerCase()),
    ),
  );
  function policy(
    u: Member,
    resource: string,
    blocked: boolean,
    label: string,
  ) {
    if (!u.Web || u.UserID === current().user_id) return "只读";
    return (
      <button
        disabled={pending}
        onClick={() =>
          run(async () => {
            if (
              !confirm(
                u.Name +
                  " · " +
                  u.TenantID +
                  "\n" +
                  label +
                  " " +
                  resource +
                  "？",
              )
            )
              return;
            await admin("platform/policy", {
              tenant: u.TenantID,
              resource,
              blocked: !blocked,
            });
            await refetch();
          })
        }
      >
        {label}
      </button>
    );
  }
  const tenant = (u: Member) => (
    <>
      {u.Slug}
      <p>{u.TenantID}</p>
    </>
  );
  return (
    <Page
      title={title}
      refresh={refetch}
      note={
        path === "/admin/audit"
          ? "最近 20 条平台操作"
          : "Web 用户独占租户。停用账户会撤销登录并阻断业务密钥，暂停推理保留登录。模型屏蔽在授权后仍然生效。"
      }
    >
      {!data || error ? (
        <Loading error={error} retry={refetch} />
      ) : path === "/admin/audit" ? (
        <Table
          headers={["时间", "目标租户", "操作", "操作人员"]}
          rows={(data.audit || []).map((a) => [
            date(a.CreatedAt),
            a.TenantID,
            (a.Blocked ? "限制 " : "恢复 ") + a.Resource,
            a.Actor,
          ])}
        />
      ) : (
        <>
          {path === "/admin/permissions" && data.business && (
            <BusinessPanel users={data.users || []} />
          )}
          <input
            type="search"
            placeholder="筛选用户名、人员 ID 或租户"
            value={term}
            onChange={(e) => set(e.target.value)}
          />
          <p>
            {data.more ? "仅显示前 500 条 · " : ""}
            {members.length} 条成员关系
          </p>
          {path === "/admin/members" ? (
            <Table
              headers={[
                "用户名 / 角色",
                "租户",
                "可用 / 预留 / 消费",
                "账户",
                "推理",
              ]}
              rows={members.map((u) => [
                <>
                  {u.Name} · {u.Role}
                  <p>{u.UserID}</p>
                </>,
                tenant(u),
                [u.Available, u.Held, u.Spent].join(" / "),
                policy(
                  u,
                  "login",
                  u.Disabled,
                  u.Disabled ? "恢复账户" : "停用账户",
                ),
                policy(
                  u,
                  "inference",
                  u.Paused,
                  u.Paused ? "恢复推理" : "暂停推理",
                ),
              ])}
            />
          ) : path === "/admin/budgets" ? (
            <Table
              headers={["用户", "租户", "可用额度", "预留", "已消费"]}
              rows={members.map((u) => [
                u.Name,
                tenant(u),
                num(u.Available),
                num(u.Held),
                num(u.Spent),
              ])}
            />
          ) : (
            <Table
              headers={["用户", "租户", "模型", "实际状态", "访问控制"]}
              rows={members.flatMap((u) =>
                (u.Models || []).map((m) => {
                  const blocked = u.Blocked.split(",").includes(m);
                  return [
                    u.Name,
                    u.Slug,
                    m,
                    u.Disabled || u.Paused
                      ? "账户或租户暂停"
                      : blocked
                        ? "已限制"
                        : "允许",
                    policy(u, m, blocked, blocked ? "恢复模型" : "限制模型"),
                  ];
                }),
              )}
            />
          )}
        </>
      )}
    </Page>
  );
}
export default function Office(props: { path: string; title: string }) {
  return props.path === "/admin" ? <Monitor /> : <Access {...props} />;
}
