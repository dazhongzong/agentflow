import {
  Component,
  lazy,
  Suspense,
  useEffect,
  useState,
  type ReactNode,
} from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, Link, useLocation, useNavigate } from "react-router";
import {
  QueryClient,
  QueryClientProvider,
  useQueryClient,
} from "@tanstack/react-query";
import {
  Menu,
  LogOut,
  Settings2,
  Boxes,
  KeyRound,
  Wallet,
  MessageSquare,
  Plus,
  Search,
  Trash2,
  PenLine,
  PanelLeftClose,
  ShieldCheck,
  Activity,
  Users,
  Layers,
  History as Clock,
  Workflow,
  ArrowLeft,
  type LucideIcon,
} from "lucide-react";
import {
  useApp,
  update,
  notify,
  useBill,
  current,
  admin,
  num,
  HttpError,
} from "./api";
import { Logo, Theme, Loading, useTask } from "./ui";
import { useHistory, type History, type Chat } from "./history";
import Auth from "./Auth";
import "./style.css";

const Office = lazy(() => import("./Office")),
  Governance = lazy(() => import("./Governance"));
const Workspace = lazy(() => import("./Workspace"));
function SessionWorkspace() {
  const [query] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: { retry: false, refetchOnWindowFocus: false },
          mutations: { retry: false },
        },
      }),
  );
  return (
    <QueryClientProvider client={query}>
      <Shell />
    </QueryClientProvider>
  );
}
type Item = [string, string, LucideIcon];
const personal: Item[] = [
  ["/", "对话", MessageSquare],
  ["/models", "模型中心", Boxes],
  ["/keys", "API 密钥", KeyRound],
  ["/billing", "用量与账单", Wallet],
];
const management: Item[] = [
  ["/admin", "监控与诊断", Activity],
  ["/admin/members", "用户与租户", Users],
  ["/admin/permissions", "模型访问", Layers],
  ["/admin/budgets", "额度与消费", Wallet],
  ["/admin/audit", "操作审计", Clock],
];
const close = () => update({ drawer: false });

function Recent({
  history: h,
  select,
}: {
  history: History;
  select: (chat?: Chat) => void;
}) {
  const busy = useApp((s) => s.busy);
  const filtered = h.chats.filter((c) =>
    [c.title, c.model].some((v) =>
      v.toLowerCase().includes(h.term.trim().toLowerCase()),
    ),
  );
  return (
    <div className="history">
      <div className="row">
        <small>最近对话</small>
        <Link to="/settings" title="对话偏好">
          <Settings2 />
        </Link>
      </div>
      <div className="field">
        <Search />
        <input
          type="search"
          placeholder="搜索对话"
          value={h.term}
          onChange={(e) => h.setTerm(e.target.value)}
        />
      </div>
      {h.warning && <p>{h.warning}</p>}
      {!filtered.length && (
        <p>{h.term ? "没有匹配的对话" : "开始对话后，会显示在这里"}</p>
      )}
      {filtered.map((c, i) => (
        <div className={"recent " + (c === h.active ? "selected" : "")} key={i}>
          <button disabled={busy} onClick={() => select(c)}>
            {c.title}
          </button>
          <button
            title="重命名"
            disabled={busy}
            onClick={() => {
              const title = prompt("对话名称", c.title)?.trim();
              if (!title) return;
              const next = { ...c, title };
              if (c === h.active) h.setActive(next);
              h.change(h.chats.map((v) => (v === c ? next : v)));
            }}
          >
            <PenLine />
          </button>
          <button
            title="删除"
            disabled={busy}
            onClick={() => {
              if (confirm("删除此对话？")) {
                if (c === h.active) h.setActive(undefined);
                h.change(h.chats.filter((v) => v !== c));
              }
            }}
          >
            <Trash2 />
          </button>
        </div>
      ))}
    </div>
  );
}
class PanelBoundary extends Component<{ children: ReactNode }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    return this.state.failed ? (
      <div className="warning">
        页面加载失败。请返回工作台，保存必要内容后重新加载页面。
      </div>
    ) : (
      this.props.children
    );
  }
}
function Shell() {
  const query = useQueryClient();
  const path = useLocation().pathname,
    go = useNavigate(),
    h = useHistory(),
    { drawer, busy } = useApp();
  const { data, error, refetch } = useBill(),
    { run, pending } = useTask(),
    session = current();
  const platform = data?.platform === true,
    office = path.startsWith("/admin"),
    govern = path === "/governance",
    managing = office || govern;
  const title = management.find(([url]) => url === path)?.[1] || "管理后台";
  const area = govern ? "Agent 治理" : office ? "管理后台" : "个人工作台";
  useEffect(() => {
    if (
      (path === "/" || office) &&
      query.getQueryData(["billing", session.tenant_id, ""])
    )
      void refetch();
  }, [path, office, refetch, session.tenant_id]);
  useEffect(() => {
    close();
    document.title = area + " · AgentFlow";
    if (path === "/register" || (office && data && !platform)) {
      go("/", { replace: true });
      if (office) notify("此账号没有平台管理权限，已返回个人工作台");
    }
  }, [area, path, office, platform, !!data, go]);
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (e.key === "Escape") close();
    };
    window.addEventListener("keydown", handler);
    return () => window.removeEventListener("keydown", handler);
  }, []);
  function select(chat?: Chat) {
    if (busy) return;
    h.setActive(chat);
    go("/");
    close();
  }
  function nav([url, label, Icon]: Item) {
    return (
      <Link
        key={url}
        to={url}
        aria-current={url === path ? "page" : undefined}
        onClick={close}
      >
        <Icon />
        {label}
      </Link>
    );
  }
  function logout() {
    void run(async () => {
      if (useApp.getState().busy) return;
      try {
        await admin("logout", {});
      } catch (e) {
        if (
          !(e instanceof HttpError && e.status === 401) &&
          !confirm("服务端未确认退出，凭证可能仍有效。仅清空当前页面？")
        )
          throw e;
      }
      query.clear();
      location.replace("/");
    });
  }
  return (
    <div
      className={
        "shell " + (managing ? "managing " : "") + (drawer ? "opened" : "")
      }
    >
      {drawer && (
        <button className="mask" aria-label="关闭菜单" onClick={close} />
      )}
      <aside>
        <div className="row">
          <Logo />
          <button className="mobile icon" title="收起菜单" onClick={close}>
            <PanelLeftClose />
          </button>
        </div>
        {managing ? (
          <nav>
            {platform && management.map(nav)}
            {nav(["/governance", "Agent 治理", Workflow])}
            {nav(["/", "返回工作台", ArrowLeft])}
          </nav>
        ) : (
          <>
            <button
              className="primary new"
              disabled={busy}
              onClick={() => select()}
            >
              <Plus />
              新对话
            </button>
            <nav>{personal.map(nav)}</nav>
            <Recent history={h} select={select} />
          </>
        )}
        <nav className="bottom">
          {!managing && platform && nav(["/admin", "管理后台", ShieldCheck])}
          {!managing && nav(["/settings", "个人设置", Settings2])}
          <div className="identity">
            <span>{session.name[0].toUpperCase()}</span>
            <b>{session.name}</b>
            <button
              className="icon"
              disabled={pending || busy}
              title="退出登录"
              onClick={logout}
            >
              <LogOut />
            </button>
          </div>
        </nav>
      </aside>
      <main>
        <header>
          <button
            className="mobile icon"
            title="菜单"
            onClick={() => update({ drawer: true })}
          >
            <Menu />
          </button>
          <b>{area}</b>
          {!managing && data && (
            <Link to="/billing" className="balance">
              {data.paused
                ? "推理已暂停"
                : "可用额度 " + num(data.account.Available)}
            </Link>
          )}
          <Theme />
          {!managing && (
            <button
              title="新对话"
              disabled={busy}
              className="icon mobile"
              onClick={() => select()}
            >
              <Plus />
            </button>
          )}
        </header>
        {error && <Loading error={error} retry={refetch} />}
        <Suspense fallback={<Loading />}>
          <PanelBoundary>
            <Workspace
              path={path}
              history={h}
              bill={data}
              choose={(model) => select({ model, title: "", turns: [] })}
            />
          </PanelBoundary>
          <PanelBoundary key={path}>
            {govern ? (
              <Governance business={data?.business} />
            ) : (
              office &&
              (platform ? (
                <Office path={path} title={title} />
              ) : (
                !error && <Loading />
              ))
            )}
          </PanelBoundary>
        </Suspense>
      </main>
    </div>
  );
}
function App() {
  const { session, dark, notice } = useApp(),
    route = useLocation();
  return (
    <div className={dark ? "night" : ""}>
      {session ? (
        <SessionWorkspace key={session.tenant_id + "." + session.user_id} />
      ) : (
        <Auth key={route.key} />
      )}
      {notice && (
        <div className="toast" role="status">
          {notice}
        </div>
      )}
    </div>
  );
}
createRoot(document.getElementById("root")!).render(
  <BrowserRouter>
    <App />
  </BrowserRouter>,
);
