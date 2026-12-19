import { useState } from "react";
import { Link } from "react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, Boxes, KeyRound } from "lucide-react";
import {
  current,
  useBill,
  num,
  date,
  admin,
  useApp,
  updateSession,
  notify,
  scopes,
  type Key,
  type Issued,
} from "./api";
import { Page, Table, Loading, Modal, CopyButton, useTask } from "./ui";
import type { History } from "./history";

export function Models({ choose }: { choose: (m: string) => void }) {
  const { data, error, refetch } = useBill(),
    busy = useApp((s) => s.busy);
  return (
    <Page
      title="模型中心"
      note="这里只展示当前租户已获准使用的模型。选择模型将打开新对话。"
      refresh={refetch}
    >
      {error || !data ? (
        <Loading error={error} retry={refetch} />
      ) : !data.models?.length ? (
        <div className="empty">
          {data.paused ? "租户已暂停推理" : "暂无已授权模型"}
        </div>
      ) : (
        <div className="cards">
          {data.models.map((m) => (
            <section key={m} className="panel">
              <div className="row">
                <Boxes />
                <span className="badge">
                  {m === "mock" ? "测试模型" : "本地模型"}
                </span>
              </div>
              <h2>{m}</h2>
              <p>
                {m === "mock"
                  ? "返回固定内容，用于验证对话和计费。"
                  : "支持多轮对话与流式输出。"}
              </p>
              <button disabled={busy} onClick={() => choose(m)}>
                开始对话
                <ArrowUpRight />
              </button>
            </section>
          ))}
        </div>
      )}
    </Page>
  );
}

export function Keys() {
  const owner = current();
  const [after, setAfter] = useState(""),
    [selected, setSelected] = useState(scopes),
    [secret, setSecret] = useState("");
  const { data, error, refetch } = useQuery({
    queryKey: ["keys", owner.tenant_id, after],
    queryFn: () =>
      admin<{ keys: Key[] | null; next_after?: string }>(
        "keys",
        undefined,
        after ? { after } : {},
      ),
  });
  const { run, pending } = useTask(),
    query = useQueryClient(),
    { keyInfo, busy } = useApp();
  function reveal(d: Issued) {
    if (d.metadata.scopes.includes("chat:completions"))
      updateSession(owner, { key: d.key, keyInfo: d.metadata });
    setSecret(d.key);
  }
  function action(k: Key, op: "rotate" | "revoke") {
    return run(async () => {
      if (
        !confirm(
          (op === "rotate" ? "轮换" : "撤销") +
            " " +
            k.prefix +
            "？旧密钥将立即失效。",
        )
      )
        return;
      const result = await admin<Issued | undefined>(
        "keys/" + k.id + "/" + op,
        op === "rotate" ? { grace_seconds: 0 } : {},
      );
      if (k.id === keyInfo?.id)
        updateSession(owner, { key: "", keyInfo: undefined });
      if (result) reveal(result);
      await query.invalidateQueries({ queryKey: ["keys"] });
    });
  }
  const label = (s: string) =>
    s === scopes[0] ? "模型列表" : s === scopes[1] ? "推理" : s;
  return (
    <Page
      title="API 密钥"
      note="明文仅在签发时显示。轮换会立即停用旧密钥。"
      refresh={refetch}
    >
      <section className="panel row wrap">
        {scopes.map((s) => (
          <label key={s}>
            <input
              type="checkbox"
              checked={selected.includes(s)}
              onChange={(e) =>
                setSelected(
                  e.target.checked
                    ? [...selected, s]
                    : selected.filter((v) => v !== s),
                )
              }
            />
            {label(s)}
          </label>
        ))}
        <button
          className="primary"
          disabled={pending || busy || !selected.length}
          onClick={() =>
            run(async () => {
              reveal(await admin<Issued>("keys", { scopes: selected }));
              setAfter("");
              await query.invalidateQueries({ queryKey: ["keys"] });
            })
          }
        >
          <KeyRound />
          签发密钥
        </button>
      </section>
      {!data || error ? (
        <Loading error={error} retry={refetch} />
      ) : (
        <Table
          headers={["密钥标识", "权限", "到期", "状态", "操作"]}
          rows={(data.keys || []).map((k) => [
            k.prefix + " · " + k.id.slice(0, 8),
            k.scopes.map(label).join("、"),
            date(k.expires_at),
            k.id === keyInfo?.id ? "当前使用" : k.status,
            <div className="flex gap-2">
              {k.status === "active" && (
                <button
                  disabled={pending || busy}
                  onClick={() => action(k, "rotate")}
                >
                  轮换
                </button>
              )}
              {k.status !== "revoked" && (
                <button
                  className="danger"
                  disabled={pending || busy}
                  onClick={() => action(k, "revoke")}
                >
                  撤销
                </button>
              )}
            </div>,
          ])}
        />
      )}
      <div className="row">
        {after && <button onClick={() => setAfter("")}>首页</button>}
        {data?.next_after && (
          <button onClick={() => setAfter(data.next_after!)}>下一页</button>
        )}
      </div>
      {secret && (
        <Modal title="请保存业务密钥" close={() => setSecret("")}>
          <p>关闭后无法重新查看。含推理权限的密钥已填入对话区。</p>
          <input readOnly value={secret} onFocus={(e) => e.target.select()} />
          <div className="row">
            <CopyButton text={secret} label="复制密钥" />
            <button onClick={() => setSecret("")}>已保存</button>
          </div>
        </Modal>
      )}
    </Page>
  );
}

const states: Record<string, string> = {
  reserved: "已预留",
  pending: "待核对",
  settled: "已结算",
  released: "已释放",
};
const reasons: Record<string, string> = {
  unknown_usage: "用量未知",
  over_reservation: "超出预留",
  recovery: "恢复核对",
  not_executed: "未执行",
};
export function Ledger() {
  const [state, filter] = useState(""),
    [term, search] = useState(""),
    [day, pick] = useState("");
  const { data, error, refetch, dataUpdatedAt } = useBill(state),
    account = data?.account;
  const list = data?.rows || [],
    rows = list.filter(
      (r) =>
        (!day || new Date(r.CreatedAt).toLocaleDateString("sv-SE") === day) &&
        [r.Model, r.RequestID].some((v) =>
          v.toLowerCase().includes(term.trim().toLowerCase()),
        ),
    );
  const tokens = rows.reduce(
      (s, r) => s + (r.InputTokens ?? 0) + (r.OutputTokens ?? 0),
      0,
    ),
    charge = rows.reduce((s, r) => s + (r.Charge ?? 0), 0);
  return (
    <Page
      title="用量与账单"
      note={
        "按状态查看最近 50 笔 · 模拟额度" +
        (dataUpdatedAt
          ? " · 更新于 " + new Date(dataUpdatedAt).toLocaleTimeString()
          : "")
      }
      refresh={refetch}
    >
      {account && !error && (
        <>
          <div className="stats">
            {Object.entries({
              可用额度: account.Available,
              预留中: account.Held,
              已消费: account.Spent,
              初始额度: account.Initial,
            }).map(([title, n]) => (
              <div className="panel" key={title}>
                {title}
                <strong>{num(n)}</strong>
              </div>
            ))}
          </div>
          {(!!account.Held || state === "pending") && (
            <div className="warning">
              结果未知时会保留预留。请按账本 ID 核对，避免重复提交。
            </div>
          )}
        </>
      )}
      <div className="filters">
        <select
          aria-label="结算状态"
          value={state}
          onChange={(e) => filter(e.target.value)}
        >
          <option value="">全部状态</option>
          {Object.entries(states).map(([key, v]) => (
            <option key={key} value={key}>
              {v}
            </option>
          ))}
        </select>
        <input
          type="search"
          aria-label="搜索模型或账本 ID"
          placeholder="搜索模型或账本 ID"
          value={term}
          onChange={(e) => search(e.target.value)}
        />
        <input
          type="date"
          aria-label="日期"
          value={day}
          onChange={(e) => pick(e.target.value)}
        />
        <button
          onClick={() => {
            pick("");
            search("");
            filter("");
          }}
        >
          清空
        </button>
      </div>
      {!data || error ? (
        <Loading error={error} retry={refetch} />
      ) : (
        <>
          <p>
            显示 {rows.length} / {list.length} 笔 · 已知用量 {num(tokens)}{" "}
            tokens · 已实扣 {num(charge)} 模拟额度
          </p>
          <Table
            headers={[
              "时间",
              "模型",
              "状态",
              "输入 / 输出",
              "预留",
              "实扣",
              "账本 ID",
            ]}
            rows={rows.map((r) => [
              date(r.CreatedAt),
              r.Model,
              <span className={"badge " + r.State}>
                {states[r.State] || r.State}
                {reasons[r.Reason] && " · " + reasons[r.Reason]}
              </span>,
              (r.InputTokens ?? "—") + " / " + (r.OutputTokens ?? "—"),
              r.Amount,
              r.Charge,
              <code>
                {r.RequestID}
                <CopyButton text={r.RequestID} />
              </code>,
            ])}
          />
        </>
      )}
    </Page>
  );
}
export function Settings({ history: h }: { history: History }) {
  const s = current(),
    busy = useApp((s) => s.busy);
  return (
    <Page title="个人设置" note={"当前登录有效至 " + date(s.expires_at)}>
      <section className="panel">
        {Object.entries({
          用户名: s.name,
          "人员 ID": s.user_id,
          "租户 ID": s.tenant_id,
        }).map(([name, v]) => (
          <div className="row" key={name}>
            <b>{name}</b>
            <code>{v}</code>
            <CopyButton text={v} />
          </div>
        ))}
      </section>
      <section className="panel">
        <h3>对话偏好</h3>
        <label>
          <input type="checkbox" checked={h.enter} onChange={h.keyboard} />
          Enter 发送
        </label>
        <p>关闭后使用 Ctrl 或 ⌘ + Enter 发送。</p>
        <label>
          <input
            type="checkbox"
            disabled={busy}
            checked={h.remember}
            onChange={h.toggle}
          />
          在此浏览器保存最近 30 个会话
        </label>
        <p>仅在个人设备开启。问题和回答会以明文保存，关闭即删除本机副本。</p>
        <button
          className="danger"
          disabled={busy || !h.chats.length}
          onClick={() => {
            if (confirm("清空所有对话？此操作无法撤销。")) {
              h.change([]);
              h.setActive(undefined);
              notify("已清空当前页面会话");
            }
          }}
        >
          清空对话
        </button>
      </section>
      <details className="panel">
        <summary>独立授权入口</summary>
        <p>Agent 委托和人工审批均需独立授权。</p>
        <Link to="/governance">Agent 治理中心 ↗</Link>
      </details>
    </Page>
  );
}
