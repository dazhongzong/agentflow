import { create } from "zustand";
import { useQuery } from "@tanstack/react-query";

export type Session = {
  name: string;
  credential: string;
  tenant_id: string;
  user_id: string;
  expires_at: string;
};
export type Key = {
  id: string;
  prefix: string;
  expires_at: string;
  scopes: string[];
  status: string;
};
export type Issued = { key: string; metadata: Key };
export type Entry = {
  RequestID: string;
  Model: string;
  State: string;
  Reason: string;
  CreatedAt: string;
  Amount: number;
  Charge: number | null;
  InputTokens: number | null;
  OutputTokens: number | null;
};
export type Billing = {
  account: { Initial: number; Available: number; Spent: number; Held: number };
  models: string[] | null;
  rows: Entry[] | null;
  platform: boolean;
  business?: boolean;
  paused: boolean;
};

export class HttpError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}
export async function request<T>(
  path: string,
  token?: string,
  body?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
  };
  if (token) headers.Authorization = "Bearer " + token;
  const response = await fetch(path, {
    method: body === undefined ? "GET" : "POST",
    headers,
    body: JSON.stringify(body),
    signal,
    cache: "no-store",
    redirect: "error",
  });
  if (!response.ok) {
    const msg: Record<number, string> = {
      400: "请检查输入内容",
      401: "凭证无效或已过期，请重新登录",
      403: "没有权限或授权已失效",
      404: "找不到对应记录",
      409: "操作与当前状态冲突，请刷新后核对",
      429: "请求过于频繁，请稍后再试",
      503: "服务暂不可用",
    };
    throw new HttpError(
      response.status,
      msg[response.status] || "请求失败 · " + response.status,
    );
  }
  return response.status === 204 ? (undefined as T) : response.json();
}

// Credentials live only in this page's memory. Never persist this store.
type State = {
  session: Session | null;
  key: string;
  keyInfo?: Key;
  busy: boolean;
  notice: string;
  dark: boolean;
  drawer: boolean;
};
export const useApp = create<State>(() => ({
  session: null,
  key: "",
  busy: false,
  notice: "",
  dark:
    typeof window !== "undefined" &&
    window.matchMedia("(prefers-color-scheme: dark)").matches,
  drawer: false,
}));
export const update = useApp.setState;
// Replace identity and all page-only session data in one store update.
export function startSession(session: Session) {
  update({
    session,
    key: "",
    keyInfo: undefined,
    busy: false,
    drawer: false,
    notice: "",
  });
}

// A key request or stream started by an earlier session may finish late.
export function updateSession(
  owner: Session,
  patch: Partial<Pick<State, "key" | "keyInfo" | "busy">>,
) {
  if (useApp.getState().session === owner) update(patch);
}
export function current() {
  const s = useApp.getState().session;
  if (!s) throw Error("请先登录");
  return s;
}
export function admin<T>(
  path: string,
  body?: unknown,
  params: Record<string, string> = {},
) {
  const session = current();
  return request<T>(
    "/api/v1/" +
      path +
      "?" +
      new URLSearchParams({ ...params, tenant_id: session.tenant_id }),
    session.credential,
    body,
  );
}
export function useBill(state = "") {
  return useQuery({
    queryKey: ["billing", current().tenant_id, state],
    queryFn: () => admin<Billing>("billing", undefined, { state }),
  });
}
let timer: number;
export function notify(error: unknown) {
  clearTimeout(timer);
  update({
    notice:
      error instanceof TypeError
        ? "连接中断，请核对操作结果"
        : error instanceof Error
          ? error.message
          : String(error),
  });
  timer = window.setTimeout(() => update({ notice: "" }), 5500);
}
export const num = (v: number) => v.toLocaleString("zh-CN");
export const date = (v: string) =>
  new Date(v).toLocaleString("zh-CN", { hour12: false });
export const scopes = ["models:read", "chat:completions"];
