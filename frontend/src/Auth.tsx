import { useLayoutEffect, useRef, useState, type FormEvent } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import {
  ArrowRight,
  Eye,
  EyeOff,
  LockKeyhole,
  UserRound,
  ShieldCheck,
} from "lucide-react";
import { Logo, Theme } from "./ui";
import { startSession, useApp, request, HttpError, type Session } from "./api";
import { authSchema, bytes, type Credentials } from "./authSchema";

export function Weave() {
  return (
    <svg className="weave" viewBox="0 0 720 420" fill="none" aria-hidden>
      <defs>
        <linearGradient id="silk" x2="1" y2=".25">
          <stop stopColor="#329580" />
          <stop offset=".5" stopColor="#abffe3" />
          <stop offset="1" stopColor="#8dc8fa" />
        </linearGradient>
      </defs>
      {Array.from({ length: 48 }, (_, i) => (
        <path
          key={i}
          d={`M-20 ${197 + 3 * i} C160 ${400 - 7 * i} 264 ${-80 + 7 * i} 422 ${186 + 2 * i} S600 ${303 - 4 * i} 760 ${44 + 4 * i}`}
          stroke="url(#silk)"
          strokeOpacity={0.23 + Math.abs(i - 24) / 50}
          strokeWidth=".9"
        />
      ))}
      {[
        [127, 250],
        [350, 145],
        [582, 225],
      ].map(([x, y]) => (
        <g transform={`translate(${x} ${y})`} key={x}>
          <circle r="18" fill="#a2fadc" opacity=".11" />
          <circle r="9" stroke="#a2fadc" />
          <circle r="4" fill="white" />
        </g>
      ))}
    </svg>
  );
}
export default function Auth() {
  const { pathname } = useLocation(),
    go = useNavigate();
  const signup = pathname === "/register",
    office = pathname.startsWith("/admin"),
    govern = pathname === "/governance";
  const [visible, setVisible] = useState(false),
    [caps, setCaps] = useState(false);
  const {
    register,
    watch,
    handleSubmit,
    setError,
    formState: { errors, isSubmitting },
  } = useForm<Credentials>({
    resolver: zodResolver(authSchema(signup)),
    mode: "onTouched",
  });
  const pwd = watch("password") || "",
    score = pwd
      ? Math.min(
          4,
          Number(bytes(pwd) >= 10) +
            Number(pwd.length >= 15) +
            Number(/[a-z]/i.test(pwd) && /\d/.test(pwd)) +
            Number(/[^a-z0-9]/i.test(pwd)),
        )
      : 0;
  const pending = useRef<AbortController | null>(null);
  useLayoutEffect(() => () => pending.current?.abort(), []);
  function submit(event: FormEvent<HTMLFormElement>) {
    pending.current?.abort();
    const controller = new AbortController();
    pending.current = controller;
    // Navigation can change the URL before React unmounts the old form.
    const valid = () =>
      !controller.signal.aborted &&
      window.location.pathname === pathname &&
      !useApp.getState().session;
    return handleSubmit(async ({ name, password }) => {
      if (!valid()) return;
      try {
        const session = await request<Session>(
          "/api/v1/" + (signup ? "register" : "login"),
          undefined,
          { name, password },
          controller.signal,
        );
        if (!valid()) return;
        if (signup) go("/", { replace: true });
        startSession({ ...session, name });
      } catch (e) {
        if (!valid()) return;
        const message =
          e instanceof HttpError
            ? e.status === 401
              ? "用户名或密码不正确，或账户已停用"
              : e.status === 409 && signup
                ? "该用户名已注册，请更换或直接登录"
                : e.message
            : "连接中断，请检查网络。若已注册请直接登录";
        setError("root", { message });
      }
    })(event);
  }
  return (
    <main className="auth">
      <section className="intro">
        <Logo />
        <div>
          <small>INFERENCE WORKSPACE</small>
          <h1>
            {office ? (
              "平台管理后台"
            ) : govern ? (
              "Agent 治理中心"
            ) : (
              <>
                让想法，在这里
                <br />
                自然流动<span>。</span>
              </>
            )}
          </h1>
          <p>
            {office
              ? "监测服务状态，管理租户与模型权限。"
              : govern
                ? "治理操作需要独立授权，登录不会自动授予审批权限。"
                : "自由切换模型，延续每一次对话。"}
          </p>
        </div>
        <Weave />
        <footer>
          <span>AgentFlow</span> /{" "}
          {office ? "Operations" : govern ? "Governance" : "Workspace"}
        </footer>
      </section>
      <section className="entry">
        <header>
          <Logo />
          <Theme />
        </header>
        <form noValidate onSubmit={submit}>
          <h1>
            {signup
              ? "创建账号"
              : office
                ? "管理员登录"
                : govern
                  ? "登录治理中心"
                  : "欢迎回来"}
          </h1>
          <p>
            {signup
              ? "注册即享 Mock 模型和 100,000 模拟额度。"
              : office || govern
                ? "请使用已有账号继续。"
                : "登录 AgentFlow，继续你的对话。"}
          </p>
          <fieldset disabled={isSubmitting}>
            <label htmlFor="name">用户名</label>
            <div className="field">
              <UserRound />
              <input
                id="name"
                autoComplete="username"
                aria-invalid={!!errors.name}
                placeholder={
                  signup ? "字母或数字开头，最多 64 位" : "输入用户名"
                }
                {...register("name")}
              />
            </div>
            {errors.name && <small role="alert">{errors.name.message}</small>}
            <label htmlFor="password">密码</label>
            <div className="field">
              <LockKeyhole />
              <input
                id="password"
                autoComplete={signup ? "new-password" : "current-password"}
                type={visible ? "text" : "password"}
                aria-invalid={!!errors.password}
                onKeyUp={(e) => setCaps(e.getModifierState("CapsLock"))}
                placeholder={
                  signup ? "10–72 字节，建议混合字母和数字" : "输入密码"
                }
                {...register("password")}
              />
              <button
                className="icon"
                type="button"
                title={visible ? "隐藏密码" : "显示密码"}
                onClick={() => setVisible(!visible)}
              >
                {visible ? <EyeOff /> : <Eye />}
              </button>
            </div>
            {caps && <small>大写锁定已开启</small>}
            {errors.password && (
              <small role="alert">{errors.password.message}</small>
            )}
            {signup && (
              <>
                {pwd && (
                  <div className="row">
                    <progress max={4} aria-label="密码强度" value={score} />
                    <small>
                      {["偏弱", "较弱", "一般", "较强", "强"][score]} ·{" "}
                      {bytes(pwd)} 字节
                    </small>
                  </div>
                )}
                <label htmlFor="confirm">确认密码</label>
                <div className="field">
                  <LockKeyhole />
                  <input
                    id="confirm"
                    autoComplete="new-password"
                    type={visible ? "text" : "password"}
                    placeholder="再输入一次密码"
                    aria-invalid={!!errors.confirm}
                    {...register("confirm")}
                  />
                </div>
                {errors.confirm && (
                  <small role="alert">{errors.confirm.message}</small>
                )}
              </>
            )}
            {errors.root && (
              <div className="warning" role="alert">
                {errors.root.message}
              </div>
            )}
            <button className="primary">
              {isSubmitting
                ? "正在验证…"
                : signup
                  ? "注册并进入工作台"
                  : "登录"}
              <ArrowRight />
            </button>
          </fieldset>
          <div className="switch">
            {office || govern ? (
              <Link to="/">返回个人工作台</Link>
            ) : signup ? (
              <>
                已有账号？ <Link to="/">立即登录</Link>
              </>
            ) : (
              <>
                还没有账号？ <Link to="/register">创建账号</Link>
              </>
            )}
          </div>
        </form>
        <footer>
          <ShieldCheck />
          登录有效期 1 小时 · 刷新页面需重新登录
        </footer>
      </section>
    </main>
  );
}
