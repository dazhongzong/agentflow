import { useState, useRef, useLayoutEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  KeyRound,
  ArrowUp,
  Square,
  ArrowUpRight,
  PenLine,
  Code2,
  Lightbulb,
  NotebookText,
  Sparkles,
} from "lucide-react";
import {
  useApp,
  update,
  updateSession,
  admin,
  current,
  type Issued,
  type Billing,
} from "./api";
import { CopyButton, Modal, useTask } from "./ui";
import { context, type History, type Chat, type Turn } from "./history";
import { streamChat } from "./stream";
import { Answer } from "./Answer";

function Connection({ close }: { close: () => void }) {
  const owner = current();
  const [value, set] = useState(""),
    { run, pending } = useTask(),
    query = useQueryClient();
  const create = () =>
    run(async () => {
      if (
        useApp.getState().key &&
        !confirm("创建新密钥并替换当前输入？旧密钥不会被撤销。")
      )
        return;
      const result = await admin<Issued>("keys", {
        scopes: ["chat:completions"],
        ttl_seconds: 3600,
      });
      updateSession(owner, { key: result.key, keyInfo: result.metadata });
      void query.invalidateQueries({ queryKey: ["keys"] });
      close();
    });
  return (
    <Modal title="连接推理密钥" close={() => !pending && close()}>
      <p>
        首次使用？创建一把仅有推理权限的密钥，自动连接当前页面。退出后密钥仍有效，直到过期或撤销。
      </p>
      <button className="primary w-full" disabled={pending} onClick={create}>
        <KeyRound />
        创建 1 小时密钥
      </button>
      <p>或粘贴已有业务密钥</p>
      <div className="row">
        <input
          type="password"
          autoComplete="off"
          aria-label="业务密钥"
          value={value}
          onChange={(e) => set(e.target.value)}
        />
        <button
          disabled={!value.trim() || pending}
          onClick={() => {
            updateSession(owner, { key: value.trim(), keyInfo: undefined });
            close();
          }}
        >
          使用
        </button>
      </div>
    </Modal>
  );
}

const prompts = [
  {
    Icon: PenLine,
    title: "优化表达",
    text: "请帮我润色这段文字，让它更清晰自然。\n",
  },
  {
    Icon: Code2,
    title: "编写代码",
    text: "写一个简短的 Go 并发示例，并解释如何等待任务完成。",
  },
  {
    Icon: Lightbulb,
    title: "理解概念",
    text: "用生活中的例子解释流式推理，最后给一个小结。",
  },
  {
    Icon: NotebookText,
    title: "整理思路",
    text: "帮我整理下面的会议记录，提取结论、负责人和待办事项。\n",
  },
];
export function Conversation({
  history: h,
  bill,
  visible,
}: {
  history: History;
  bill?: Billing;
  visible: boolean;
}) {
  const { key, keyInfo, busy } = useApp(),
    query = useQueryClient();
  const [draft, write] = useState(""),
    [connect, setConnect] = useState(false);
  const input = useRef<HTMLTextAreaElement>(null),
    log = useRef<HTMLDivElement>(null),
    follow = useRef(true),
    active = useRef<AbortController | null>(null);
  const models = bill?.models || [],
    chat = h.active,
    model = chat?.model || models[0] || "",
    turns = chat?.turns || [],
    allowed = models.includes(model) && !bill?.paused;
  useLayoutEffect(() => {
    follow.current = true;
  }, [visible, turns.length]);
  useLayoutEffect(() => {
    const el = log.current;
    if (visible && el && follow.current) el.scrollTop = el.scrollHeight;
  }, [chat, visible, busy]);
  function edit(i: number) {
    if (!chat || busy || (draft && !confirm("替换当前草稿？"))) return;
    h.setActive({ model, title: "", turns: turns.slice(0, i) });
    write(turns[i].question);
    input.current?.focus();
  }
  async function send() {
    const question = draft.trim();
    if (!question || active.current || !allowed) return;
    if (!key) {
      update({ notice: "" });
      setConnect(true);
      return;
    }
    const owner = current();
    const id = crypto.randomUUID(),
      ctrl = new AbortController();
    active.current = ctrl;
    follow.current = true;
    const base: Chat = {
      model,
      title: chat?.title || question.replace(/\s+/g, " ").slice(0, 32),
      turns,
    };
    const turn: Turn = {
      question,
      answer: "",
      complete: false,
      meta: model + " · idem-" + id,
    };
    const snapshot = () => ({ ...base, turns: [...turns, { ...turn }] });
    h.setActive(snapshot());
    write("");
    h.setTerm("");
    update({ busy: true });
    const deadline = setTimeout(
        () => ctrl.abort(new DOMException("超时", "TimeoutError")),
        130000,
      ),
      started = performance.now();
    try {
      const result = await streamChat(
        model,
        context(turns, question),
        key,
        id,
        ctrl.signal,
        (text) => {
          if (!turn.answer && text)
            turn.meta +=
              " · 首段 " + Math.round(performance.now() - started) + " ms";
          turn.answer = text;
          h.setActive(snapshot());
        },
        owner.tenant_id,
      );
      turn.complete = !!result.text;
      turn.answer = result.text || "模型没有返回文本";
      turn.meta +=
        " · " +
        result.usage.total_tokens +
        " tokens" +
        (result.finish === "length" ? " · 达到输出上限" : "");
    } catch (err) {
      const reason = ctrl.signal.aborted
        ? ctrl.signal.reason.name === "TimeoutError"
          ? "请求超时"
          : "已停止接收"
        : err instanceof TypeError ||
            err instanceof SyntaxError ||
            !(err instanceof Error)
          ? "网络或数据流中断"
          : err.message;
      if (reason.includes("密钥失效"))
        updateSession(owner, { key: "", keyInfo: undefined });
      turn.answer ||= reason;
      turn.meta +=
        " · " +
        reason +
        "。本轮未加入上下文，未自动重发。请按账本 ID 核对结算或预留。";
    } finally {
      clearTimeout(deadline);
      active.current = null;
      updateSession(owner, { busy: false });
      const next = snapshot();
      h.setActive(next);
      h.change([next, ...h.chats.filter((c) => c !== chat)]);
      void query.invalidateQueries({ queryKey: ["billing"] });
    }
  }
  return (
    <section hidden={!visible} className="chat">
      <div className="chatbar row">
        <select
          disabled={busy}
          aria-label="当前模型"
          value={model}
          onChange={(e) =>
            h.setActive({ model: e.target.value, title: "", turns: [] })
          }
        >
          {!allowed && (
            <option disabled value={model}>
              {model ? model + " · 不可用" : "暂无可用模型"}
            </option>
          )}
          {models.map((m) => (
            <option key={m}>{m}</option>
          ))}
        </select>
        <button
          className={key ? "connected" : "subtle"}
          onClick={() => {
            update({ notice: "" });
            setConnect(true);
          }}
          disabled={busy}
        >
          <KeyRound />
          {keyInfo
            ? new Date(keyInfo.expires_at).toLocaleTimeString() + " 到期"
            : key
              ? "已填入密钥"
              : "连接密钥"}
        </button>
      </div>
      <div
        className="log"
        ref={log}
        onScroll={(e) => {
          const el = e.currentTarget;
          follow.current =
            el.scrollHeight - el.scrollTop - el.clientHeight < 70;
        }}
      >
        {!turns.length ? (
          <div className="welcome">
            <div className="spark">
              <Sparkles />
            </div>
            <h1>今天想探索什么？</h1>
            <p>
              {!allowed
                ? "当前没有可用模型"
                : model === "mock"
                  ? "Mock 测试模型会返回固定示例。"
                  : "正在使用 " + model + "，从一个问题开始。"}
            </p>
            <div className="suggestions">
              {prompts.map(({ Icon, title, text }) => (
                <button
                  key={title}
                  disabled={!allowed}
                  onClick={() => {
                    const el = input.current!;
                    el.setRangeText(
                      text,
                      el.selectionStart,
                      el.selectionEnd,
                      "end",
                    );
                    write(el.value);
                    el.focus();
                  }}
                >
                  <Icon />
                  {title}
                  <ArrowUpRight />
                </button>
              ))}
            </div>
          </div>
        ) : (
          <div className="thread">
            {turns.map((turn, i) => (
              <div className="turn" key={i}>
                <div className="bubble">{turn.question}</div>
                <div className="tools justify-end">
                  <CopyButton text={turn.question} />
                  <button
                    className="subtle"
                    disabled={busy}
                    onClick={() => edit(i)}
                  >
                    <PenLine />
                    编辑为新对话
                  </button>
                </div>
                <b className="flex items-center gap-2">
                  <Sparkles />
                  {model}
                </b>
                {turn.complete ? (
                  <Answer text={turn.answer} />
                ) : (
                  <article className="partial">
                    {turn.answer || "正在等待首段内容…"}
                  </article>
                )}
                {(!busy || i < turns.length - 1) && (
                  <div
                    className={"tools " + (turn.complete ? "" : "interrupted")}
                  >
                    <CopyButton text={turn.answer} />
                    <span>{turn.meta}</span>
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </div>
      <div className="compose">
        <div className="box">
          <textarea
            ref={input}
            rows={2}
            aria-label="消息"
            disabled={!allowed}
            placeholder="输入消息，Shift + Enter 换行"
            value={draft}
            onChange={(e) => write(e.target.value)}
            onKeyDown={(e) => {
              if (
                e.key === "Enter" &&
                !e.nativeEvent.isComposing &&
                !e.shiftKey &&
                !e.repeat &&
                (h.enter || e.ctrlKey || e.metaKey)
              ) {
                e.preventDefault();
                void send();
              }
            }}
          />
          <div className="row">
            <small>{h.enter ? "Enter" : "Ctrl / ⌘ + Enter"} 发送</small>
            {busy ? (
              <button
                className="primary"
                onClick={() => active.current?.abort()}
              >
                <Square />
                停止
              </button>
            ) : (
              <button
                className="primary"
                title="发送"
                disabled={!allowed || !draft.trim()}
                onClick={send}
              >
                <ArrowUp />
              </button>
            )}
          </div>
        </div>
        <small>
          {!allowed
            ? "当前模型不可用，请在模型中心选择其他模型。"
            : !key
              ? "发送前请先连接密钥，草稿会保留。"
              : h.remember
                ? "历史保存在本机 · 密钥仅在本页使用"
                : "刷新或退出将清空对话 · 密钥仅在本页使用"}
        </small>
      </div>
      {connect && (
        <Connection
          close={() => {
            setConnect(false);
            input.current?.focus();
          }}
        />
      )}
    </section>
  );
}
