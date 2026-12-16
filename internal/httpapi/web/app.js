"use strict";
const $ = id => document.getElementById(id);
let session, historyItems = [], evidence, timer;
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
      cell.append(value ?? "—");
      tr.append(cell);
    }
  }
  $(id).replaceChildren(rows.length ? grid : element("p","暂无记录"));
}
$("login").onsubmit = e => {
  e.preventDefault();
  const form = e.currentTarget;
  if (form.inert) return;
  form.inert = true;
  run(e.submitter, async () => {
    session = await api("/api/v1/" + e.submitter.value, {name:$("name").value.trim(), password:$("password").value});
    $("identity").textContent = $("name").value + " · 管理员 · " + session.tenant_id;
    $("userID").textContent = "人员 ID · " + session.user_id;
    form.reset();
    form.hidden = true;
    $("logout").hidden = $("console").hidden = false;
    document.querySelector("nav button").click();
  }).finally(() => form.inert = false);
};
$("logout").onclick = () => run($("logout"), async () => {
  await admin("logout",{});
  location.replace("/");
});
const tabs = [...document.querySelectorAll("nav button")];
tabs.forEach((btn,i) => btn.onclick = () => {
  tabs.forEach((b,j) => b.classList.toggle("active",i === j));
  document.querySelectorAll("section").forEach((s,j) => s.hidden = i !== j);
  if (i === 1) keys().catch(report);
  if (i === 0 || i === 2) billing().catch(report);
});
async function billing() {
  const {account, rows, models} = await admin("billing");
  const previous = $("model").value;
  $("model").replaceChildren(...models.map(m => new Option(m,m,false,m === previous)));
  $("balance").textContent = "可用额度 " + account.Available.toLocaleString();
  $("account").replaceChildren(...["初始","可用","预留","已消费"].map((label,i) =>
    element("article", label + "\n" + [account.Initial,account.Available,account.Held,account.Spent][i].toLocaleString())));
  table("entries",["时间","模型","状态","输入 / 输出","预留","实扣","账本 ID"],(rows || []).map(r =>
    [new Date(r.CreatedAt).toLocaleString(),r.Model,r.State,(r.InputTokens ?? "—")+" / "+(r.OutputTokens ?? "—"),r.Amount,r.Charge,r.RequestID]));
}
$("refresh").onclick = () => run($("refresh"),billing);
function reveal(data) {
  $("key").value = $("secret").value = data.key;
  document.querySelector("dialog").showModal();
  $("secret").select();
}
$("close").onclick = () => document.querySelector("dialog").close();
document.querySelector("dialog").onclose = () => $("secret").value = "";
const scopes = ["models:read","chat:completions"];
$("create").onclick = () => run($("create"),async () => reveal(await admin("keys",{scopes})));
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
      if (data) reveal(data);
      await keys();
    });
    return btn;
  }
  table("keys",["前缀","权限","到期","状态","",""],(result.keys || []).map(k =>
    [k.prefix,k.scopes.join(", "),new Date(k.expires_at).toLocaleString(),k.status,
    k.status === "active" ? action(k,"rotate","轮换") : "", k.status !== "revoked" ? action(k,"revoke","撤销") : ""]));
}
$("reset").onclick = $("model").onchange = () => {
  historyItems = [];
  $("messages").replaceChildren();
};
$("prompt").onkeydown = e => { if (e.ctrlKey && e.key === "Enter") $("chat").requestSubmit($("chat").querySelector("button.primary")); };
$("chat").onsubmit = e => {
  e.preventDefault();
  run(e.submitter,async () => {
    const content = $("prompt").value.trim(), token = $("key").value.trim(), model = $("model").value;
    if (!token || !content || !model) throw Error("请选择模型并填写消息和业务 Key");
    const id = crypto.randomUUID(), box = $("messages");
    const messages = [...historyItems,{role:"user",content}];
    if (!historyItems.length) box.replaceChildren();
    const status = element("article","正在推理…");
    box.append(element("article",content,"user"),status);
    box.scrollTop = box.scrollHeight;
    $("prompt").value = "";
    $("reset").disabled = $("model").disabled = true;
    try {
      const result = await api("/v1/chat/completions",{model,messages},token,{"Idempotency-Key":id,"X-Tenant-ID":session.tenant_id});
      const reply = result.choices[0].message;
      historyItems = [...messages,reply];
      status.textContent = reply.content;
      box.append(element("p",model+" · "+result.usage.total_tokens+" tokens · idem-"+id));
    } catch (err) {
      status.textContent = err.message+" · idem-"+id+"\n请核对账单，未自动重发。";
    } finally {
      $("reset").disabled = $("model").disabled = false;
      box.scrollTop = box.scrollHeight;
      await billing();
    }
  });
};
$("control").onsubmit = e => {
  e.preventDefault();
  run(e.submitter,async () => {
    const action = e.submitter.value;
    let input = {};
    if (action === "get_change") input.ID = $("change").value.trim();
    if (["evaluate_weights","submit_proposal"].includes(action)) {
      if (!evidence) throw Error("请先读取路由与证据");
      input = {Base:evidence.Target,Evidence:evidence.Evidence.ID,A:+$("a").value,B:+$("b").value};
      if (action === "submit_proposal") input.Nonce = crypto.randomUUID();
    }
    const data = await api("/api/v1/admin/routes/"+action,input,$("grant").value.trim());
    if (action === "compare_instances") evidence = data;
    if (data.Change) $("change").value = data.Change.ID;
    $("result").textContent = JSON.stringify(data,null,2);
  });
};
