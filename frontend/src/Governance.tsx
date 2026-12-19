import { useState } from "react";
import { current, request, date } from "./api";
import { Table, Page, CopyButton, useTask } from "./ui";
import type { Route } from "./Office";
type Sample = { Success: number; FirstP95MS: number; Peak: number };
type Evidence = {
  ID: string;
  Windows: {
    End: string;
    A: Sample;
    B: Sample;
    Errors: number;
    Invalid: boolean;
  }[];
};
type Reply = {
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
export default function Governance() {
  const [grant, token] = useState(""),
    [id, identify] = useState(""),
    [review, mode] = useState(false);
  const [a, setA] = useState("1"),
    [b, setB] = useState("1"),
    [data, show] = useState<Reply>(),
    [base, remember] = useState<Reply>();
  const { run, pending } = useTask(),
    c = data?.Change,
    actions = decisions(c, review, id.trim());
  function reset() {
    remember(undefined);
    show(undefined);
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
          prompt("共享池变更影响所有租户。请输入 " + phrase + " 确认") !==
          phrase
        )
          return;
        input = { ID };
        reset();
      } else if (action === "compare_instances") reset();
      else {
        if (!base?.Evidence.ID) throw Error("请先读取有效的两窗证据");
        if (![+a, +b].every((v) => Number.isInteger(v) && v >= 1 && v <= 1000))
          throw Error("权重须为 1 至 1000 的整数");
        input = {
          Base: base.Target,
          Evidence: base.Evidence.ID,
          A: +a,
          B: +b,
          Nonce: action === "submit_proposal" ? crypto.randomUUID() : undefined,
        };
      }
      try {
        const result = await request<Reply>(
          "/api/v1/admin/routes/" + action,
          review ? current().credential : grant.trim(),
          input,
        );
        if (action === "compare_instances") remember(result);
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
                reset();
                mode(!!i);
                token("");
              }}
            >
              {v}
            </button>
          ))}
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
                reset();
              }}
            />
            <div className="filters">
              <button
                disabled={!grant.trim()}
                onClick={() => act("compare_instances")}
              >
                读取路由与证据
              </button>
              <label>
                权重 A
                <input
                  type="number"
                  min="1"
                  max="1000"
                  value={a}
                  onChange={(e) => setA(e.target.value)}
                />
              </label>
              <label>
                权重 B
                <input
                  type="number"
                  min="1"
                  max="1000"
                  value={b}
                  onChange={(e) => setB(e.target.value)}
                />
              </label>
              <button disabled={!base} onClick={() => act("evaluate_weights")}>
                评估
              </button>
              <button disabled={!base} onClick={() => act("submit_proposal")}>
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
              生效 v{data.Route.Version} / 目标 v{data.Target}
            </h3>
            {data.Route.Instances.map((i) => (
              <p key={i.ID}>
                {i.ID} · 权重 {i.Weight} · 槽位 {i.Inflight}/{i.Capacity} ·{" "}
                {i.Healthy ? "健康" : "异常"}
              </p>
            ))}
            {data.Reason}
          </section>
          <Table
            headers={[
              "证据",
              "窗口结束",
              "成功 A/B",
              "首内容 P95 ms",
              "峰值槽位",
              "错误",
              "状态",
            ]}
            rows={[c?.Evidence, data.Evidence].flatMap((ev, i) =>
              !ev?.ID
                ? []
                : ev.Windows.map((w) => [
                    i ? "最新" : "提案",
                    date(w.End),
                    w.A.Success + " / " + w.B.Success,
                    w.A.FirstP95MS + " / " + w.B.FirstP95MS,
                    w.A.Peak + " / " + w.B.Peak,
                    w.Errors,
                    w.Invalid ? "无效" : "有效",
                  ]),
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
                基线 v{c.Base} → A:B = {c.A}:{c.B} · 回滚{" "}
                {c.Rollback ? "是" : "否"} · 恢复 {c.Recovery ? "是" : "否"}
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
