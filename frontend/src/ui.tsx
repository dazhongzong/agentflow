import { useRef, useState, useEffect, type ReactNode } from "react";
import { Copy, Check, Moon, Sun, RefreshCw, Inbox, X } from "lucide-react";
import { useApp, update, notify } from "./api";
export function Logo() {
  return (
    <div className="brand">
      <svg viewBox="0 0 34 34" width="34" aria-hidden>
        <rect x="1" y="1" width="32" height="32" rx="10" fill="currentColor" />
        <path
          d="M7 24 16 9h3l8 15M12 17h10M15 24h4"
          fill="none"
          stroke="var(--logo)"
          strokeWidth="3"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
      AgentFlow
    </div>
  );
}
export function Theme() {
  const dark = useApp((s) => s.dark);
  return (
    <button
      type="button"
      className="icon"
      title={dark ? "切换亮色" : "切换深色"}
      onClick={() => update({ dark: !dark })}
    >
      {dark ? <Sun /> : <Moon />}
    </button>
  );
}
export function CopyButton({ text, label }: { text: string; label?: string }) {
  const [ok, set] = useState(false);
  return (
    <button
      type="button"
      title={label || "复制"}
      className="subtle"
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
          set(true);
          setTimeout(() => set(false), 1500);
        } catch {
          notify("无法访问剪贴板，请手动复制");
        }
      }}
    >
      {ok ? <Check /> : <Copy />}
      {label && (ok ? "已复制" : label)}
    </button>
  );
}
export function useTask() {
  const lock = useRef(false),
    [pending, set] = useState(false);
  const run = async (fn: () => Promise<void>) => {
    if (lock.current) return;
    lock.current = true;
    set(true);
    try {
      await fn();
    } catch (e) {
      notify(e);
    } finally {
      lock.current = false;
      set(false);
    }
  };
  return { run, pending };
}
export function Modal({
  title,
  close,
  children,
}: {
  title: string;
  close: () => void;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null),
    notice = useApp((s) => s.notice);
  useEffect(() => {
    ref.current?.showModal();
  }, []);
  return (
    <dialog
      ref={ref}
      aria-label={title}
      onCancel={(e) => {
        e.preventDefault();
        close();
      }}
    >
      <div className="row">
        <h3>{title}</h3>
        <button className="icon" title="关闭" onClick={close}>
          <X />
        </button>
      </div>
      {children}
      {notice && (
        <div role="alert" className="warning">
          {notice}
        </div>
      )}
    </dialog>
  );
}
export function Table({
  headers,
  rows,
  empty = "暂无记录",
}: {
  headers: string[];
  rows: ReactNode[][];
  empty?: string;
}) {
  return rows.length ? (
    <div className="scroll">
      <table>
        <thead>
          <tr>
            {headers.map((h) => (
              <th key={h}>{h}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, i) => (
            <tr key={i}>
              {row.map((cell, j) => (
                <td key={j} data-label={headers[j]}>
                  {cell ?? "—"}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  ) : (
    <div className="empty">
      <Inbox />
      {empty}
    </div>
  );
}
export function Page({
  title,
  note,
  refresh,
  children,
}: {
  title: string;
  note?: string;
  refresh?: () => void;
  children: ReactNode;
}) {
  return (
    <div className="page">
      <div className="row">
        <h1>{title}</h1>
        {refresh && (
          <button onClick={refresh}>
            <RefreshCw />
            刷新
          </button>
        )}
      </div>
      {note && <p>{note}</p>}
      {children}
    </div>
  );
}
export function Loading({
  error,
  retry,
}: {
  error?: Error | null;
  retry?: () => void;
}) {
  return error ? (
    <div className="warning">
      {error.message} {retry && <button onClick={retry}>重新加载</button>}
    </div>
  ) : (
    <div className="skeleton" aria-label="加载中" role="status">
      <i />
      <i />
      <i />
    </div>
  );
}
