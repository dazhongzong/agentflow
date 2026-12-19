import {createWorkspace} from "./workspace.mjs";
const $ = id => document.getElementById(id);
let session, timer, workspace, office;
function report(error) {
  $("notice").textContent = error.message;
  $("notice").hidden = false;
  clearTimeout(timer);
  timer = setTimeout(() => $("notice").hidden = true, 8000);
}
async function run(button, task) {
  if (button.disabled) return;
  button.disabled = true;
  $("notice").hidden = true;
  try { await task(); } catch (e) { report(e); }
  finally { button.disabled = false; }
}
async function api(path, body, token = session?.credential, extra = {}) {
  const headers = {"Content-Type":"application/json", ...extra};
  if (token) headers.Authorization = "Bearer " + token;
  const response = await fetch(path, {
    method: body === undefined ? "GET" : "POST", headers,
    body: JSON.stringify(body), cache:"no-store", redirect:"error"
  });
  if (response.status === 204) return;
  const data = await response.json().catch(() => null);
  if (!response.ok) throw Error(data?.error?.message || "请求失败 · " + response.status);
  return data;
}
const admin = (path, body) => api("/api/v1/" + path + "?tenant_id=" + session.tenant_id, body);
function element(tag, text, cls = "") {
  const node = document.createElement(tag);
  node.textContent = text;
  node.className = cls;
  return node;
}
function table(id, titles, rows) {
  const grid = element("table","");
  for (const [i, values] of [titles, ...rows].entries()) {
    const tr = grid.insertRow();
    for (const value of values) {
      const cell = element(i ? "td":"th","");
      if (i && id === "entries") cell.dataset.label = titles[tr.cells.length];
      cell.append(value ?? "—");
      tr.append(cell);
    }
  }
  $(id).replaceChildren(rows.length ? grid : element("p","暂无记录"));
}
function copy(button,text) {
  return run(button,async () => {
    await navigator.clipboard.writeText(text);
    const label = button.textContent;
    button.textContent = "已复制";
    setTimeout(()=>button.textContent=label,1500);
  });
}

function drawer(open) {
  $("console").classList.toggle("expanded",open);
  $("shade").hidden = !open;
  $("menu").setAttribute("aria-expanded",String(open));
}
$("menu").onclick = () => drawer($("shade").hidden);
$("shade").onclick = () => drawer(false);
document.addEventListener("keydown",e=>{if(e.key==="Escape") drawer(false);});

let platform = false, routeVersion = 0;
function show(page) {
  for (const section of document.querySelectorAll("#pages > section")) section.hidden = section.id !== page;
  for (const button of document.querySelectorAll("[data-page]")) button.classList.toggle("active",button.dataset.page === page);
  drawer(false);
  $("pages").scrollTop = 0;
}
function personal(page) {
  if (location.pathname !== "/") return navigate("/");
  show(page);
  if (page === "credentials") keys().catch(report);
  if (["catalog","ledger","conversation"].includes(page)) billing().catch(report);
}

async function route() {
  const version = ++routeVersion;
  const path = location.pathname;
  office?.stop();
  drawer(false);
  const managing = path !== "/";
  $("console").classList.toggle("managing",managing);
  $("officeNav").hidden = !managing;
  for (const id of ["userNav","recent","userFoot"]) $(id).hidden = managing;
  $("area").textContent = path === "/admin" ? "管理后台" : managing ? "Agent 治理" : "个人工作台";
  document.title = $("area").textContent+" · AgentFlow";
  if (!managing) {
    show("conversation");
    return;
  }
  show("");
  if (path === "/admin" && !platform) {
    history.replaceState(null,"","/");
    await route();
    report(Error("此账号没有平台管理权限，已返回个人工作台"));
    return;
  }
  try {
    const module = await import("./backoffice.mjs");
    if (version !== routeVersion) return;
    office ??= module.initOffice({$,api,admin,run,report,element,table,session,navigate,copy});
    const tab = history.state?.panel;
    office.open(path === "/governance" ? "governance" :
      ["members","permissions","budgets","audit"].includes(tab) ? tab : "monitor",platform);
  } catch (e) {
    history.replaceState(null,"","/");
    await route();
    report(e);
  }
}
function navigate(path,panel) {
  history.pushState({panel},"",path);
  route().catch(report);
}
window.onpopstate = () => { if (session) route().catch(report); };
$("platform").onclick = () => navigate("/admin");
$("govern").onclick = () => navigate("/governance");
for (const button of document.querySelectorAll("[data-page]")) button.onclick = () => personal(button.dataset.page);
$("manageHistory").onclick = () => personal("settings");

if (location.pathname !== "/") {
  const title = location.pathname === "/admin" ? "平台管理后台" : "Agent 治理中心";
  document.querySelector(".intro h1").textContent = title;
  document.querySelector(".intro p").textContent = location.pathname === "/admin" ?
    "使用平台管理员账号查看运行状态、管理访问权限与核对账单。" : "治理操作需要独立授权，登录不会自动授予审批权限。";
  document.querySelector("#login h2").textContent = "登录"+title;
  document.querySelector("#login p").textContent = "请使用已有账号登录。";
  document.querySelector('[value="register"]').hidden = true;
  const link = element("a","返回个人工作台");
  link.href = "/";
  document.querySelector("#login p:last-child").replaceChildren(link);
}
$("login").onsubmit = e => {
  e.preventDefault();
  const form = e.currentTarget;
  if (form.inert || !e.submitter) return;
  form.inert = true;
  run(e.submitter, async () => {
    const name = $("name").value.trim();
    session = await api("/api/v1/" + e.submitter.value, {name,password:$("password").value});
    form.reset();
    $("identity").textContent = name;
    for (const [label,value] of [["用户名",name],["人员 ID",session.user_id],["租户 ID",session.tenant_id]]) {
      const line=element("div","","row"), button=element("button","复制");
      button.onclick=()=>copy(button,value);
      line.append(element("span",label),element("code",value),button);
      $("profile").append(line);
    }
    workspace=createWorkspace({$,session,billing,copy,element,report,show});
    $("welcome").hidden = true;
    for (const id of ["logout","console","area","menu"]) $(id).hidden=false;
    document.body.classList.add("signed");
    await billing().catch(report);
    await route();
  }).finally(() => form.inert = false);
};
$("logout").onclick = () => run($("logout"), async () => {
  if (workspace.busy()) throw Error("请先停止生成或等待对话完成");
  await admin("logout",{});
  location.replace("/");
});
let billRows = [], billVersion = 0;
async function billing() {
  const version = ++billVersion;
  const state = $("billState").value;
  const path = "/api/v1/billing?tenant_id="+session.tenant_id+"&state="+encodeURIComponent(state);
  const {account, rows, models, platform:allowed, paused} = await api(path);
  if (version !== billVersion) return;
  platform = allowed === true;
  $("platform").hidden = !platform;
  workspace.updateModels(models || [], paused);
  if (!platform && location.pathname === "/admin" && office) route().catch(report);
  $("balance").textContent = paused ? "租户已暂停推理" : !models?.length ? "暂无可用模型" : "可用额度 " + account.Available.toLocaleString();
  $("updated").textContent = "更新于 "+new Date().toLocaleTimeString();
  $("account").replaceChildren(...[["可用额度",account.Available],["预留中",account.Held],
    ["已消费",account.Spent],["初始额度",account.Initial]].map(([label,value]) => {
    const card = element("article","");
    card.append(element("span",label),element("strong",value.toLocaleString()));
    return card;
  }));
  $("heldHint").hidden = !account.Held && state !== "pending";
  billRows = rows || [];
  renderBills();
}

const states = {reserved:"已预留",pending:"待核对",settled:"已结算",released:"已释放"};
const reasons = {unknown_usage:"用量未知",over_reservation:"超出预留",recovery:"恢复核对",not_executed:"未执行"};
function renderBills() {
  const term = $("billSearch").value.trim().toLowerCase(), day = $("billDate").value;
  const rows = billRows.filter(r => {
    const d = new Date(r.CreatedAt);
    const date = [d.getFullYear(),String(d.getMonth()+1).padStart(2,"0"),String(d.getDate()).padStart(2,"0")].join("-");
    return (!day || day === date) && [r.Model,r.RequestID].some(v=>v.toLowerCase().includes(term));
  });
  $("billCount").textContent = "显示 "+rows.length+" / "+billRows.length+" 笔";
  const totals = rows.reduce((a,r)=>{
    a.tokens+=(r.InputTokens??0)+(r.OutputTokens??0);
    a.spent+=r.Charge??0;
    return a;
  },{tokens:0,spent:0});
  $("usageSummary").textContent = "当前筛选 · 已知用量 "+totals.tokens.toLocaleString()+" tokens · 已实扣 "+totals.spent.toLocaleString()+" 模拟额度";
  table("entries",["时间","模型","状态","输入 / 输出","预留","实扣","账本 ID"],rows.map(r => {
    const badge = element("span",states[r.State] || r.State,"badge "+r.State);
    if (reasons[r.Reason]) badge.append(" · "+reasons[r.Reason]);
    return [new Date(r.CreatedAt).toLocaleString(),r.Model,badge,
      (r.InputTokens ?? "—")+" / "+(r.OutputTokens ?? "—"),r.Amount,r.Charge,r.RequestID];
  }));
}
$("billSearch").oninput = $("billDate").oninput = renderBills;
$("billState").onchange = () => {
  billRows = [];
  renderBills();
  $("updated").textContent = "正在更新…";
  billing().catch(error => {
    $("updated").textContent = "更新失败，请刷新";
    report(error);
  });
};
$("billClear").onclick = () => {
  $("billSearch").value = $("billDate").value = "";
  if (!$("billState").value) return renderBills();
  $("billState").value = "";
  $("billState").onchange();
};
$("refresh").onclick = () => run($("refresh"),billing);
function reveal(data) {
  $("secret").value = data.key;
  if (data.metadata?.scopes?.includes("chat:completions")) workspace.connect(data.key,data.metadata?.id);
  document.querySelector("dialog").showModal();
  $("secret").select();
}
$("copySecret").onclick = () => copy($("copySecret"),$("secret").value);
$("close").onclick = () => document.querySelector("dialog").close();
document.querySelector("dialog").onclose = () => $("secret").value = "";
const scopes = ["models:read","chat:completions"];
$("create").onclick = () => run($("create"),async () => {
  if ($("key").value && !confirm("创建新密钥并替换当前输入？旧密钥不会被撤销。")) return;
  const data = await admin("keys",{scopes:["chat:completions"],ttl_seconds:3600});
  workspace.connect(data.key,data.metadata?.id,data.metadata?.expires_at);
  $("prompt").focus();
});
$("issue").onsubmit = e => {
  e.preventDefault();
  run(e.submitter,async () => {
    const selected = scopes.filter((_,i) => $(["read","infer"][i]).checked);
    if (!selected.length) throw Error("请至少选择一项权限");
    reveal(await admin("keys",{scopes:selected}));
    await keys();
  });
};
async function keys() {
  const result = await admin("keys");
  function action(k,op,label) {
    const btn = element("button",label);
    btn.onclick = () => run(btn,async () => {
      if (!confirm(label+" "+k.prefix+"？旧密钥将立即失效。")) return;
      const data = await admin("keys/"+k.id+"/"+op,op === "rotate" ? {grace_seconds:0} : {});
      if (k.id===workspace.keyID()) workspace.connect("");
      if (data) reveal(data);
      await keys();
    });
    return btn;
  }
  table("keys",["密钥标识","权限","到期","状态","",""],(result.keys || []).map(k =>
    [k.prefix+" · "+k.id.slice(0,8),k.scopes.map(s=>s==="chat:completions"?"推理":s==="models:read"?"模型列表":s).join("、"),new Date(k.expires_at).toLocaleString(),k.id===workspace.keyID()?"当前使用":k.status,
    k.status === "active" ? action(k,"rotate","轮换") : "", k.status !== "revoked" ? action(k,"revoke","撤销") : ""]));
}
