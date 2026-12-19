import { useState } from "react";
import { current, notify } from "./api";
import type { Message } from "./stream";
export type Turn = {
  question: string;
  answer: string;
  complete: boolean;
  meta: string;
};
export type Chat = { model: string; title: string; turns: Turn[] };
export function context(turns: Turn[], question: string): Message[] {
  return [
    ...turns
      .filter((t) => t.complete)
      .flatMap((t) => [
        { role: "user", content: t.question },
        { role: "assistant", content: t.answer },
      ]),
    { role: "user", content: question },
  ];
}
export function decodeChats(raw: string): Chat[] {
  const rows: Chat[] = JSON.parse(raw);
  return rows
    .filter(
      (c) =>
        typeof c?.title === "string" &&
        typeof c.model === "string" &&
        Array.isArray(c.turns) &&
        c.turns.every(
          (t) =>
            typeof t?.question === "string" &&
            typeof t.answer === "string" &&
            typeof t.complete === "boolean" &&
            typeof t.meta === "string",
        ),
    )
    .slice(0, 30);
}
export function useHistory() {
  const session = current(),
    storage = "agentflow.chats.v1." + session.tenant_id + "." + session.user_id;
  const [initial] = useState(() => {
    try {
      const raw = localStorage.getItem(storage);
      return {
        chats: raw ? decodeChats(raw) : [],
        remember: raw !== null,
        enter: localStorage.getItem(storage + ".enter") !== "false",
      };
    } catch {
      return {
        chats: [],
        remember: false,
        enter: true,
        warning: "本机历史不可用，仍可在当前页面对话",
      };
    }
  });
  const [chats, setChats] = useState(initial.chats),
    [remember, setRemember] = useState(initial.remember),
    [enter, setEnter] = useState(initial.enter);
  const [active, setActive] = useState<Chat>(),
    [term, setTerm] = useState("");
  function save(list: Chat[]) {
    try {
      localStorage.setItem(storage, JSON.stringify(list.slice(0, 30)));
      return true;
    } catch {
      notify("本机保存失败，请检查存储空间");
      return false;
    }
  }
  function change(list: Chat[]) {
    setChats(list);
    if (remember) save(list);
  }
  function toggle() {
    if (remember) {
      try {
        localStorage.removeItem(storage);
        setRemember(false);
      } catch {
        notify("无法删除本机记录，请检查浏览器设置");
      }
    } else if (
      confirm("将最近 30 个会话的明文保存在此浏览器？请勿在共享设备开启。") &&
      save(chats)
    )
      setRemember(true);
  }
  function keyboard() {
    setEnter(!enter);
    try {
      localStorage.setItem(storage + ".enter", String(!enter));
    } catch {
      notify("偏好只在本页生效");
    }
  }
  return {
    chats,
    active,
    setActive,
    change,
    toggle,
    remember,
    enter,
    keyboard,
    term,
    setTerm,
    warning: initial.warning,
  };
}
export type History = ReturnType<typeof useHistory>;
