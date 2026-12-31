import { InstanceReview } from "./Business";
import { useState } from "react";
import { current, request, date } from "./api";
import { Table, Page, CopyButton, useTask } from "./ui";
import type { Route } from "./Office";
type Sample = { Success: number; FirstP95MS: number; Peak: number };
type Evidence = {
  ID: string;
  Windows: {
    End: string;
    Instances?: Record<string, Sample>;
    A: Sample;
    B: Sample;
    Errors: number;
    Invalid: boolean;
  }[];
};
type Reply = {
  PoolID: string;
  NextStep?: string;
  Shares?: Record<string, number>;
  EstimatedOccupancy?: Record<string, number>;
  Target: number;
  Route: Route;
  Reason: string;
  Evidence: Evidence;
  Change?: {
    ID: string;
    Approved: boolean;
    Rejected: boolean;
    Applied: number;
    Verification?: { Result: string } | null;
    Base: number;
    Weights?: Record<string, number>;
    A: number;
    B: number;
    ProposerGrant?: string;
    Rollback: boolean;
    Recovery: boolean;
    Evidence: Evidence;
    Expires: string;
  };
};
const labels = {
  approve: "批准",
  reject: "拒绝",
  apply: "执行",
  verify: "验证复测",
};
export function decisions(
  c:
    | Pick<
        NonNullable<Reply["Change"]>,
        | "ID"
        | "ProposerGrant"
        | "Applied"
        | "Approved"
        | "Rejected"
        | "Verification"
      >
    | undefined,
  review: boolean,
  id: string,
) {
  if (
    !review ||
    !c?.ProposerGrant ||
    !id ||
    c.ID !== id ||
    c.Rejected ||
    c.Verification
  )
    return [];
  return c.Applied
    ? ["verify"]
    : c.Approved
      ? ["apply"]
      : ["approve", "reject"];
}
export default function Governance({ business }: { business?: boolean }) {
  const [grant, token] = useState(""),
    [id, identify] = useState(""),
    [review, mode] = useState(false);
  const [pool, setPool] = useState("mock"),
    [pools, setPools] = useState<string[]>([]),
    [weights, setWeights] = useState<Record<string, string>>({}),
    [data, show] = useState<Reply>(),
    [base, remember] = useState<Reply>();
  const { run, pending } = useTask(),
    c = data?.Change,
    actions = decisions(c, review, id.trim());
  function reset() {
    remember(undefined);
    show(undefined);
  }
  function clearIdentity() {
    reset();
    setPools([]);
    setPool("mock");
    identify("");
  }
  function discover() {
    return run(async () => {
      clearIdentity();
      const result = await request<{ Pools: string[] }>(
        "/api/v1/admin/routes/list_pools",
        review ? current().credential : grant.trim(),
        {},
      );
      setPools(result.Pools);
      setPool(result.Pools[0]);
    });
  }
  function act(action: string) {
    return run(async () => {
      const ID = id.trim();
      let input: object = {};
      if (action === "get_change") {
        input = { ID };
        reset();
      } else if (review) {
        if (!actions.includes(action)) throw Error("请先读取并核对提案");
        const phrase = action + " " + ID;
        if (
          prompt(
            pool + " 共享池变更影响所有租户。请输入 " + phrase + " 确认",
          ) !== phrase
        )
          return;
        input = { ID };
        reset();
      } else if (action === "compare_instances") reset();
      else {
        if (!base?.Evidence.ID) throw Error("请先读取有效的两窗证据");
        const entries = base.Route.Instances.map(
          (i) => [i.ID, Number(weights[i.ID])] as const,
        );
        if (entries.length < 2) throw Error("单实例池仅支持诊断");
        if (
          !entries
            .map(([, v]) => v)
            .every((v) => Number.isInteger(v) && v >= 1 && v <= 1000)
        )
          throw Error("权重须为 1 至 1000 的整数");
        input = {
          Base: base.Target,
          Evidence: base.Evidence.ID,
          ...(pool === "mock"
            ? { A: entries[0][1], B: entries[1][1] }
            : { Weights: Object.fromEntries(entries) }),
          Nonce: action === "submit_proposal" ? crypto.randomUUID() : undefined,
        };
      }
      try {
        const result = await request<Reply>(
          "/api/v1/admin/routes/" + action,
          review ? current().credential : grant.trim(),
          { ...input, PoolID: pool },
        );
        if (result.PoolID !== pool) throw Error("模型池不一致，请重新读取");
        if (action === "compare_instances") {
          remember(result);
          setWeights(
            Object.fromEntries(
              result.Route.Instances.map((i) => [i.ID, String(i.Weight)]),
            ),
          );
        }
        if (result.Change) {
          if ("ID" in input && result.Change.ID !== ID)
            throw Error("变更 ID 不一致，请重新核对");
          identify(result.Change.ID);
        }
        show(result);
      } catch (error) {
        reset();
        throw error;
      }
    });
  }
  return (
    <Page title="Agent 治理中心">
      <div className="row wrap">
        <code>人员 ID · {current().user_id}</code>
        <CopyButton text={current().user_id} label="复制人员 ID" />
      </div>
      <fieldset className="panel" disabled={pending}>
        <div className="flex gap-2">
          {["Agent 委托", "人工审批"].map((v, i) => (
            <button
              key={v}
              className={review === !!i ? "primary" : ""}
              onClick={() => {
                clearIdentity();
                mode(!!i);
                token("");
              }}
            >
              {v}
            </button>
          ))}
        </div>
        {business && review && <InstanceReview />}
        <div className="filters">
          <button disabled={!review && !grant.trim()} onClick={discover}>
            读取授权池
          </button>
          <label>
            模型池
            <select
              value={pool}
              onChange={(e) => {
                setPool(e.target.value);
                identify("");
                reset();
              }}
            >
              {(pools.length ? pools : ["mock"]).map((id) => (
                <option key={id} value={id}>
                  {id}
                </option>
              ))}
            </select>
          </label>
        </div>
        {review ? (
          <p>
            使用当前登录身份的独立审批授权。操作影响共享池的所有租户，请先核对提案、两窗证据与生效版本。
          </p>
        ) : (
          <>
            <label htmlFor="grant">共享路由池 · 委托令牌</label>
            <input
              id="grant"
              type="password"
              autoComplete="off"
              placeholder="由部署者签发的只读或提案委托令牌"
              value={grant}
              onChange={(e) => {
                token(e.target.value);
                clearIdentity();
              }}
            />
            <div className="filters">
              <button
                disabled={!grant.trim()}
                onClick={() => act("compare_instances")}
              >
                读取路由与证据
              </button>
              {base?.Route.Instances.map((i) => (
                <label key={i.ID}>
                  {i.ID} 权重
                  <input
                    type="number"
                    min="1"
                    max="1000"
                    value={weights[i.ID] ?? ""}
                    onChange={(e) => {
                      setWeights({ ...weights, [i.ID]: e.target.value });
                      show(base);
                    }}
                  />
                </label>
              ))}
              <button
                disabled={!base || base.Route.Instances.length < 2}
                onClick={() => act("evaluate_weights")}
              >
                评估
              </button>
              <button
                disabled={!base || base.Route.Instances.length < 2}
                onClick={() => act("submit_proposal")}
              >
                提交提案
              </button>
            </div>
          </>
        )}
        <div className="row">
          <input
            placeholder="变更 UUID"
            value={id}
            onChange={(e) => {
              identify(e.target.value);
              reset();
            }}
          />
          <button
            disabled={!id.trim() || (!review && !grant.trim())}
            onClick={() => act("get_change")}
          >
            查看变更
          </button>
        </div>
      </fieldset>
      {data && (
        <>
          <section className="panel">
            <h3>
              {data.PoolID} · 生效 v{data.Route.Version} / 目标 v{data.Target}
            </h3>
            {data.Route.Instances.map((i) => (
              <p key={i.ID}>
                {i.ID} · 权重 {i.Weight} · 槽位 {i.Inflight}/{i.Capacity} ·{" "}
                {i.Healthy ? "健康" : "异常"}
              </p>
            ))}
            {data.Reason} {data.NextStep}
            {data.Route.Instances.length === 1 && <p>单实例池仅支持诊断</p>}
            {data.Shares && (
              <p>
                预计分流{" "}
                {Object.entries(data.Shares)
                  .map(([id, v]) => id + " " + (100 * v).toFixed(1) + "%")
                  .join(" · ")}
              </p>
            )}
            {data.EstimatedOccupancy && (
              <p>
                预计槽位占用（两窗较高值，接收端须低于 75%）{" "}
                {Object.entries(data.EstimatedOccupancy)
                  .map(([id, v]) => id + " " + (100 * v).toFixed(1) + "%")
                  .join(" · ")}
              </p>
            )}
            {c && (
              <p>
                复测时核对两窗流量、错误率与首段延迟。若错误率上升超过 1
                个百分点或总耗时 P95 上升超过 20%，建议另提回滚并独立审批。
              </p>
            )}
          </section>
          <Table
            headers={[
              "证据",
              "窗口结束",
              "实例",
              "成功",
              "首内容 P95 ms",
              "峰值槽位",
              "错误",
              "状态",
            ]}
            rows={[c?.Evidence, data.Evidence].flatMap((ev, i) =>
              !ev?.ID
                ? []
                : ev.Windows.flatMap((w) =>
                    Object.entries(w.Instances ?? { A: w.A, B: w.B }).map(
                      ([id, x]) => [
                        i ? "最新" : "提案",
                        date(w.End),
                        id,
                        x.Success,
                        x.FirstP95MS,
                        x.Peak,
                        w.Errors,
                        w.Invalid ? "无效" : "有效",
                      ],
                    ),
                  ),
            )}
          />
          {c && (
            <section className="panel">
              <h3>
                {c.Verification
                  ? "已验证 · " + c.Verification.Result
                  : c.Applied
                    ? "已执行 v" + c.Applied
                    : c.Rejected
                      ? "已拒绝"
                      : c.Approved
                        ? "已批准"
                        : "待审批"}{" "}
                · {c.ID}
              </h3>
              <p>
                基线 v{c.Base} →{" "}
                {c.Weights
                  ? Object.entries(c.Weights)
                      .map(([id, w]) => id + " = " + w)
                      .join(" · ")
                  : "A:B = " + c.A + ":" + c.B}{" "}
                · 回滚 {c.Rollback ? "是" : "否"} · 恢复{" "}
                {c.Recovery ? "是" : "否"}
              </p>
              <p>
                提案授权 {c.ProposerGrant || "仅审批人可见"} · 到期{" "}
                {date(c.Expires)}
              </p>
              <p>
                提案证据 {c.Evidence.ID} · 最新 {data.Evidence.ID}
              </p>
              <div className="flex gap-2">
                {actions.map((k) => (
                  <button
                    disabled={pending}
                    className={k === "reject" ? "danger" : "primary"}
                    key={k}
                    onClick={() => act(k)}
                  >
                    {labels[k as keyof typeof labels]}
                  </button>
                ))}
              </div>
            </section>
          )}
          <details className="panel">
            <summary>完整证据与变更记录</summary>
            <pre>{JSON.stringify(data, null, 2)}</pre>
          </details>
        </>
      )}
    </Page>
  );
}
