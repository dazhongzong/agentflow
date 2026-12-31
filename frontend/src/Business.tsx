import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { admin, current, date } from "./api";
import { Table, useTask } from "./ui";

type Limits = { RPM: number; TPM: number; Inflight: number };
type Policy = Limits & { Models: string[] | null };
type Diff = {
  Tenant: string;
  Model: string;
  Instance: string;
  Before: Policy | null;
  After: Policy | null;
  Enabled: boolean | null;
  Was: boolean | null;
  Restore: number;
  Route: number;
};
type Revision = {
  Version: number;
  State: string;
  Created: string;
  Applied: string | null;
  Actor: string;
  Reason: string;
  Diff: Diff;
};
type Status = {
  Target: Revision;
  Active: number;
  Unavailable: boolean;
  Ceiling: Limits;
  Config: {
    Tenants: Record<string, Policy>;
    Members: Record<string, Record<string, boolean>>;
  };
  History: Revision[];
  Events:
    { Version: number; Created: string; Actor: string; Event: string }[] | null;
};
const states: Record<string, string> = {
  review: "等待独立审批",
  queued: "等待生效",
  draining: "切换中，等待在途请求完成",
  active: "已生效",
  failed: "发布失败",
  rejected: "已拒绝",
};
const limits = { RPM: "每分钟请求", TPM: "每分钟 Token", Inflight: "并发" };
const describe = (p: Policy) =>
  [
    p.Models?.join("、") || "未授权",
    p.RPM + " RPM",
    p.TPM + " TPM",
    "并发 " + p.Inflight,
  ].join(" · ");
export function difference(d: Diff) {
  if (d.Tenant && d.Before && d.After)
    return d.Tenant + " · " + describe(d.Before) + " → " + describe(d.After);
  if (d.Instance)
    return (
      d.Model +
      " / " +
      d.Instance +
      " · 路由 v" +
      d.Route +
      (d.Enabled ? " · 停用 → 启用" : " · 启用 → 停用")
    );
  return "首次导入部署配置";
}
export function BusinessPanel({
  users,
}: {
  users: { TenantID: string; Slug: string }[];
}) {
  const query = useQuery({
    queryKey: ["business", current().user_id],
    queryFn: () => admin<Status>("platform/config"),
    refetchInterval: 2000,
    retry: false,
  });
  const client = useQueryClient();
  const data = query.data;
  useEffect(() => {
    if (data) void client.invalidateQueries({ queryKey: ["overview"] });
  }, [data?.Active, client]);
  if (query.error)
    return (
      <p role="alert">业务配置读取失败，暂停编辑，请检查服务和管理权限。</p>
    );
  if (!data) return <p>读取业务配置…</p>;
  const h = data.Target;
  return (
    <section className="panel">
      <h3>
        业务配置 · 生效 v{data.Active} / 目标 v{h.Version}
      </h3>
      <p role="status">
        {data.Unavailable ? "同步失败，网关将重试" : states[h.State]}{" "}
        {h.Reason === "probe_failed"
          ? "预热或探活失败，保留原路由"
          : h.Reason === "withdrawn"
            ? "平台已撤回"
            : h.Reason === "invalid_config"
              ? "配置与部署不匹配"
              : h.Reason === "route_changed"
                ? "路由已变化，请重新提交"
                : ""}
      </p>
      <p>
        网关每秒同步，页面每 2
        秒刷新。实例变更需要独立审批，停用时等待在途请求结束。
      </p>
      <p>{difference(h.Diff)}</p>
      {h.Applied && <p>生效时间 · {date(h.Applied)}</p>}
      <Editor
        key={h.Version + "-" + h.State}
        data={data}
        users={users}
        refresh={() => void query.refetch()}
      />
      <details>
        <summary>配置历史与审批记录</summary>
        <Table
          headers={["版本", "变更", "提交人", "提交时间", "结果", "生效时间"]}
          rows={data.History.map((r) => [
            "v" + r.Version,
            difference(r.Diff),
            r.Actor,
            date(r.Created),
            states[r.State] + (r.Reason ? " · " + r.Reason : ""),
            r.Applied ? date(r.Applied) : "—",
          ])}
        />
        <Table
          headers={["时间", "版本", "操作者", "动作"]}
          rows={(data.Events || []).map((e) => [
            date(e.Created),
            e.Version,
            e.Actor,
            states[e.Event] || e.Event,
          ])}
        />
      </details>
    </section>
  );
}

function Editor({
  data,
  users,
  refresh,
}: {
  data: Status;
  users: { TenantID: string; Slug: string }[];
  refresh: () => void;
}) {
  const { run, pending } = useTask();
  const models = Object.keys(data.Config.Members).sort();
  const [tenant, select] = useState("");
  const initial = (id: string) =>
    data.Config.Tenants[id] || { ...data.Ceiling, Models: [] };
  const [policy, set] = useState<Policy>(initial(""));
  const [restore, version] = useState(0);
  const [draft, preview] = useState<{ edit: object; diff: Diff }>();
  const locked =
    ["queued", "draining", "review"].includes(data.Target.State) ||
    data.Unavailable;
  function prepare(change: object) {
    const edit = { ...change, Base: data.Target.Version };
    preview(undefined);
    return run(async () => {
      const diff = await admin<Diff>("platform/config/preview", edit);
      preview({ edit, diff });
    });
  }
  return (
    <>
      {draft ? (
        <div className="panel">
          <h4>确认变更 · 基线 v{data.Target.Version}</h4>
          <p>{difference(draft.diff)}</p>
          {draft.diff.Restore > 0 && (
            <p>从 v{draft.diff.Restore} 回退，不恢复已撤销授权。</p>
          )}
          <button
            disabled={pending || locked}
            className="primary"
            onClick={() =>
              run(async () => {
                await admin("platform/config/submit", draft.edit);
                preview(undefined);
                refresh();
              })
            }
          >
            {draft.diff.Instance ? "提交独立审批" : "确认发布"}
          </button>{" "}
          <button disabled={pending} onClick={() => preview(undefined)}>
            取消
          </button>
        </div>
      ) : null}
      {data.Target.State === "review" && (
        <button
          disabled={pending}
          onClick={() =>
            run(async () => {
              if (
                !confirm("撤回待审批的实例变更 v" + data.Target.Version + "？")
              )
                return;
              await admin("platform/config/withdraw", {
                Version: data.Target.Version,
              });
              refresh();
            })
          }
        >
          撤回待审提案
        </button>
      )}
      <fieldset disabled={pending || locked || !!draft}>
        <div className="filters">
          <label>
            配置来源
            <select
              value={restore}
              onChange={(e) => version(Number(e.target.value))}
            >
              <option value={0}>编辑当前配置</option>
              {data.History.filter(
                (r) => r.State === "active" && r.Version < data.Active,
              ).map((r) => (
                <option key={r.Version} value={r.Version}>
                  回退到 v{r.Version}
                </option>
              ))}
            </select>
          </label>
          <label>
            租户
            <select
              value={tenant}
              onChange={(e) => {
                select(e.target.value);
                set(initial(e.target.value));
              }}
            >
              <option value="">选择租户</option>
              {Array.from(new Map(users.map((u) => [u.TenantID, u.Slug]))).map(
                ([id, slug]) => (
                  <option key={id} value={id}>
                    {slug} · {id}
                  </option>
                ),
              )}
            </select>
          </label>
        </div>
        {tenant && (
          <>
            <p>当前 · {describe(initial(tenant))}</p>
            {!restore && (
              <>
                <div className="row wrap">
                  {models.map((m) => (
                    <label key={m}>
                      <input
                        type="checkbox"
                        checked={!!policy.Models?.includes(m)}
                        onChange={(e) =>
                          set({
                            ...policy,
                            Models: e.target.checked
                              ? [...(policy.Models || []), m]
                              : (policy.Models || []).filter((x) => x !== m),
                          })
                        }
                      />{" "}
                      {m}
                    </label>
                  ))}
                </div>
                <div className="filters">
                  {(Object.keys(limits) as (keyof Limits)[]).map((k) => (
                    <label key={k}>
                      {limits[k]} · 上限 {data.Ceiling[k]}
                      <input
                        type="number"
                        min={1}
                        max={data.Ceiling[k]}
                        value={policy[k] || ""}
                        onChange={(e) =>
                          set({ ...policy, [k]: Number(e.target.value) })
                        }
                      />
                    </label>
                  ))}
                </div>
              </>
            )}
            <button
              onClick={() =>
                prepare(
                  restore
                    ? { Tenant: tenant, Restore: restore }
                    : { Tenant: tenant, Policy: policy },
                )
              }
            >
              预览租户变更
            </button>
          </>
        )}
        <h4>登记实例</h4>
        <Table
          headers={["模型", "实例", "当前配置", "变更"]}
          rows={models.flatMap((Model) =>
            Object.entries(data.Config.Members[Model]).map(([Instance, on]) => [
              Model,
              Instance,
              on ? "启用" : "停用",
              <button
                onClick={() =>
                  prepare({
                    Model,
                    Instance,
                    ...(restore ? { Restore: restore } : { Enabled: !on }),
                  })
                }
              >
                {restore ? "预览回退" : on ? "预览停用" : "预览启用"}
              </button>,
            ]),
          )}
        />
      </fieldset>
    </>
  );
}

export function InstanceReview() {
  const [proposal, show] = useState<Revision>();
  const { run, pending } = useTask();
  function act(Decision: string) {
    return run(async () => {
      const Version = proposal?.Version || 0;
      if (
        Decision !== "inspect" &&
        !confirm(
          "确认" +
            (Decision === "approve" ? "批准" : "拒绝") +
            "共享池变更 v" +
            Version +
            "？",
        )
      )
        return;
      show(undefined);
      show(await admin<Revision>("config/review", { Decision, Version }));
    });
  }
  return (
    <details className="panel">
      <summary>实例启停审批</summary>
      <button disabled={pending} onClick={() => act("inspect")}>
        读取待审批实例变更
      </button>
      {proposal && (
        <>
          <p>
            v{proposal.Version} · {states[proposal.State]} · 提交人{" "}
            {proposal.Actor}
          </p>
          <p>{difference(proposal.Diff)}</p>
          {proposal.State === "review" && (
            <>
              <button disabled={pending} onClick={() => act("approve")}>
                批准并发布
              </button>{" "}
              <button disabled={pending} onClick={() => act("reject")}>
                拒绝实例变更
              </button>
            </>
          )}
        </>
      )}
    </details>
  );
}
