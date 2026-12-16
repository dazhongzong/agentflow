import {readChat} from "./stream.mjs";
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
    $("identity").textContent = $("name").value + " · 租户 ID · " + session.tenant_id;
    $("userID").textContent = "人员 ID · " + session.user_id;
    $("copyID").onclick = () => run($("copyID"),async()=>{await navigator.clipboard.writeText(session.user_id);$("copyID").textContent="已复制人员 ID";});
    form.reset();
    form.hidden = true;
    $("logout").hidden = $("console").hidden = false;
    show(0);
  }).finally(() => form.inert = false);
};
$("logout").onclick = () => run($("logout"), async () => {
  await admin("logout",{});
  location.replace("/");
});
const tabs = [...document.querySelectorAll("nav button")];
const spaces = [$("desk"),$("govern"),$("platform")];
let polling;
function show(i) {
  clearInterval(polling);
  document.querySelector("nav").hidden = i >= 3;
  spaces.forEach((b,j) => b.classList.toggle("primary", j === Math.max(0,i-2)));
  tabs.forEach((b,j) => b.classList.toggle("active",i === j));
  document.querySelectorAll("section").forEach((s,j) => s.hidden = i !== j);
  if (i === 1) keys().catch(report);
  if (i === 0 || i === 2) billing().catch(report);
  if (i === 4) {
    overview().catch(report);
    traffic().catch(report);
    polling = setInterval(() => {if (!document.hidden) traffic().catch(report)},5000);
  }
}
tabs.forEach((b,i) => b.onclick = () => show(i));
spaces.forEach((b,i) => b.onclick = () => show([0,3,4][i]));
async function billing() {
  const {account, rows, models, platform, paused} = await admin("billing");
  $("platform").hidden = !platform;
  const previous = $("model").value;
  if (!activeChat) $("model").replaceChildren(...(models || []).map(m => new Option(m,m,false,m === previous)));
  if (previous && previous !== $("model").value) historyItems = [];
  $("balance").textContent = paused ? "租户已暂停推理" : !models?.length ? "暂无可用模型" : "可用额度 " + account.Available.toLocaleString();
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
let activeChat;
$("reset").onclick = $("model").onchange = () => {
  historyItems = [];
  $("messages").replaceChildren();
};
$("prompt").onkeydown = e => {
  if (e.ctrlKey && e.key === "Enter" && !activeChat) {
    e.preventDefault();
    $("chat").requestSubmit($("send"));
  }
};
$("stop").onclick = () => activeChat?.abort();

async function streamChat(model,messages,token,id,signal,onText) {
  const response = await fetch("/v1/chat/completions",{
    method:"POST",redirect:"error",cache:"no-store",signal,
    headers:{"Content-Type":"application/json",Accept:"text/event-stream",
      Authorization:"Bearer "+token,"Idempotency-Key":id,"X-Tenant-ID":session.tenant_id},
    body:JSON.stringify({model,messages,stream:true,stream_options:{include_usage:true}})
  });
  if (!response.ok) {
    const body = await response.json().catch(()=>null);
    const hint = {400:"请检查输入长度或新建对话",401:"密钥失效或租户已暂停",402:"可用预算不足",
      403:"业务 Key 无推理权限或租户不匹配",404:"模型未授权",409:"该请求已预留，请勿重复提交",
      429:"超过配额或并发上限",503:"模型或依赖暂不可用",504:"上游超时"};
    throw Error((hint[response.status] || "推理失败")+" · "+(body?.error?.code || response.status));
  }
  if (!response.headers.get("content-type")?.startsWith("text/event-stream") || !response.body)
    throw Error("响应不是 SSE 流");
  return readChat(response.body,model,onText);
}

$("chat").onsubmit = e => {
  e.preventDefault();
  if (activeChat) return;
  run($("send"),async () => {
    const content = $("prompt").value.trim(), token = $("key").value.trim(), model = $("model").value;
    if (!token || !content || !model) throw Error("请选择模型并填写消息和业务 Key");
    const id = crypto.randomUUID(), box = $("messages");
    const messages = [...historyItems,{role:"user",content}];
    if (!box.querySelector("article")) box.replaceChildren();
    const status = element("article","等待首段内容…"), meta = element("p",model+" · idem-"+id);
    box.append(element("article",content,"user"),status,meta);
    box.scrollTop = box.scrollHeight;
    $("prompt").value = "";
    $("reset").disabled = $("model").disabled = true;
    $("stop").hidden = false;
    const controller = activeChat = new AbortController();
    const deadline = setTimeout(()=>controller.abort(new DOMException("超时","TimeoutError")),130000);
    let partial = false;
    try {
      const result = await streamChat(model,messages,token,id,controller.signal,text=>{
        partial = true;
        status.textContent = text;
        box.scrollTop = box.scrollHeight;
      });
      if (result.text) historyItems = [...messages,{role:"assistant",content:result.text}];
      else status.textContent = "模型未返回文本";
      meta.textContent += " · "+result.usage.total_tokens+" tokens"+(result.finish==="length"?" · 达到输出上限":"");
    } catch (err) {
      const reason = controller.signal.aborted ? (controller.signal.reason.name==="TimeoutError"?"请求超时":"已停止接收")
        : err instanceof TypeError ? "网络或数据流中断" : err instanceof SyntaxError ? "流数据解析失败" : err.message;
      if (!partial) status.textContent = reason;
      meta.textContent += " · "+reason+"。本轮未加入上下文，未自动重发。请按账本 ID 核对结算或预留。";
    } finally {
      clearTimeout(deadline);
      $("stop").hidden = true;
      activeChat = null;
      $("reset").disabled = $("model").disabled = false;
      box.scrollTop = box.scrollHeight;
      await billing();
    }
  });
};
let reviewing = false, reviewed;
function clearReview() {
  reviewed = evidence = null;
  $("decisions").hidden = true;
  for (const id of ["routeSummary","changeSummary","windows","result"]) $(id).replaceChildren();
}
function mode(human) {
  clearReview();
  reviewing = human;
  $("proposal").hidden = $("grant").disabled = $("a").disabled = $("b").disabled = human;
  $("reviewInfo").hidden = !human;
  $("agentMode").classList.toggle("primary",!human);
  $("reviewMode").classList.toggle("primary",human);
  $("grant").value = "";
}
$("agentMode").onclick = () => mode(false);
$("reviewMode").onclick = () => mode(true);
$("change").oninput = $("grant").oninput = clearReview;
function routeView(data) {
  const c = data.Change, route = data.Route;
  const instances = route.Instances.map(i => i.ID+" · 权重 "+i.Weight+" · 槽位 "+i.Inflight+"/"+i.Capacity+" · "+(i.Healthy ? "健康":"异常"));
  $("routeSummary").replaceChildren(element("article",["生效 v"+route.Version+" / 目标 v"+data.Target,...instances,data.Reason || ""].join("\n")));
  const windows = [];
  for (const [label,ev] of [["提案",c?.Evidence],["最新",data.Evidence]]) {
    if (!ev?.ID) continue;
    for (const w of ev.Windows) windows.push([label,new Date(w.End).toLocaleTimeString(),w.A.Success+" / "+w.B.Success,w.A.FirstP95MS+" / "+w.B.FirstP95MS,w.A.Peak+" / "+w.B.Peak,w.Errors,w.Invalid?"无效":"有效"]);
  }
  table("windows",["证据","窗口结束","成功 A/B","首内容 P95 ms","峰值槽位","错误","状态"],windows);
  $("changeSummary").replaceChildren();
  $("decisions").hidden = true;
  if (c) {
    $("change").value = c.ID;
    const state = c.Verification ? "已验证 · "+c.Verification.Result : c.Applied ? "已执行 v"+c.Applied : c.Rejected ? "已拒绝" : c.Approved ? "已批准":"待审批";
    $("changeSummary").append(element("article",[
      state+" · "+c.ID,"基线 v"+c.Base+" → A:B = "+c.A+":"+c.B+" · 回滚 "+c.Rollback+" · 恢复 "+c.Recovery,
      "提案授权 "+(c.ProposerGrant || "仅审批人可见"),"提案证据 "+c.Evidence.ID+" · 最新 "+data.Evidence.ID,
      "到期 "+new Date(c.Expires).toLocaleString()
    ].join("\n")));
    if (reviewing && c.ProposerGrant && !c.Rejected && !c.Verification) {
      reviewed = c.ID;
      $("decisions").hidden = false;
      for (const b of $("decisions").querySelectorAll("button"))
        b.hidden = !(c.Applied ? b.value==="verify" : c.Approved ? b.value==="apply" : ["approve","reject"].includes(b.value));
    }
  }
  $("result").textContent = JSON.stringify(data,null,2);
}
$("control").onsubmit = e => {
  e.preventDefault();
  if (!e.submitter || e.currentTarget.inert) return;
  const form = e.currentTarget;
  form.inert = true;
  $("agentMode").disabled = $("reviewMode").disabled = true;
  run(e.submitter,async () => {
    const action = e.submitter.value, id = $("change").value.trim();
    let input = {};
    if (action === "get_change") {
      clearReview();
      input.ID = id;
    } else if (reviewing) {
      if (!reviewed || reviewed !== id) throw Error("请先读取并核对提案");
      const phrase = action+" "+id;
      if (prompt("共享池变更影响所有租户。请输入 "+phrase+" 确认") !== phrase) return;
      input.ID = id;
      clearReview();
    } else if (action === "compare_instances") {
      clearReview();
    } else {
      if (!evidence?.Evidence.ID) throw Error("请先读取有效的两窗证据");
      input = {Base:evidence.Target,Evidence:evidence.Evidence.ID,A:+$("a").value,B:+$("b").value};
      if (action === "submit_proposal") input.Nonce = crypto.randomUUID();
    }
    const data = await api("/api/v1/admin/routes/"+action,input,reviewing ? session.credential : $("grant").value.trim());
    if (action === "compare_instances") evidence = data;
    routeView(data);
  }).finally(() => {form.inert = false; $("agentMode").disabled = $("reviewMode").disabled = false;});
};

let members = [], fetching = false;
function policy(user,resource,blocked,label) {
  if (!user.Web || user.UserID === session.user_id) return "只读";
  const button = element("button",label);
  button.onclick = () => run(button,async () => {
    if (!confirm(user.Name+" · "+user.TenantID+"\n"+label+" "+resource+"？")) return;
    await admin("platform/policy",{tenant:user.TenantID,resource,blocked:!blocked});
    await overview();
  });
  return button;
}
function renderMembers() {
  const term = $("search").value.toLowerCase().trim();
  const users = members.filter(u => [u.Name,u.TenantID,u.UserID,u.Slug].some(v => v.toLowerCase().includes(term)));
  const pair = (title,id) => {
    const cell = element("div",title);
    cell.append(element("p",id));
    return cell;
  };
  table("members",["用户名 / 角色","租户","可用 / 预留 / 消费","账户","推理"], users.map(u => [
    pair(u.Name+" · "+u.Role,u.UserID),pair(u.Slug,u.TenantID),[u.Available,u.Held,u.Spent].join(" / "),
    policy(u,"login",u.Disabled,u.Disabled?"恢复账户":"停用账户"),
    policy(u,"inference",u.Paused,u.Paused?"恢复推理":"暂停推理")
  ]));
  table("permissions",["用户","租户","模型","实际状态","访问控制"],users.flatMap(u => u.Models.map(model => {
    const blocked = u.Blocked.split(",").includes(model);
    return [u.Name,u.Slug,model,u.Disabled || u.Paused ? "账户或租户暂停" : blocked ? "已限制":"允许",
      policy(u,model,blocked,blocked?"恢复模型":"限制模型")];
  })));
}
$("search").oninput = renderMembers;
async function overview() {
  const result = await admin("platform/overview");
  members = result.users || [];
  $("limit").textContent = result.more ? "仅显示前 500 条成员关系" : members.length+" 条成员关系";
  renderMembers();
  table("audit",["时间","目标租户","操作","操作人员"],(result.audit || []).map(a => [
    new Date(a.CreatedAt).toLocaleString(),a.TenantID,(a.Blocked?"限制 ":"恢复 ")+a.Resource,a.Actor
  ]));
}
function chart(title,value,series,color) {
  const card = element("article","");
  const plot = document.createElement("canvas");
  plot.width = 420;
  plot.height = 184;
  const ctx = plot.getContext("2d"), peak = Math.max(...series,0.001);
  ctx.fillStyle = color;
  series.forEach((v,i) => {
    const h = v ? Math.max(3,170*v/peak) : 1;
    ctx.fillRect(i*7,180-h,5,h);
  });
  card.append(element("span",title),element("strong",value),plot,element("span","5 分钟前 → 当前 · 峰值 "+(Math.max(...series)).toFixed(2)));
  return card;
}
async function traffic() {
  if (fetching) return;
  fetching = true;
  try {
    const data = await admin("platform/traffic");
    const sum = k => data.reduce((n,p) => n+p[k],0);
    const count = sum("Requests");
    $("interval").textContent = "每 5 秒更新 · 完成请求含拒绝与错误 · 窗口截至 "+new Date((data.at(-1).Start+5)*1000).toLocaleTimeString();
    $("charts").replaceChildren(
      chart("完成请求 / 5 秒",count+" 次",data.map(p=>p.Requests),"#076c58"),
      chart("失败请求 / 5 秒",sum("Errors")+" 次",data.map(p=>p.Errors),"#bc534d"),
      chart("平均请求耗时",count?(sum("TotalMS")/count).toFixed(1)+" ms":"—",data.map(p=>p.Requests?p.TotalMS/p.Requests:0),"#385db4"),
      chart("输出吞吐量",(sum("Output")/300).toFixed(2)+" tok/s",data.map(p=>p.Output/5),"#8b5ca6")
    );
  } finally { fetching = false; }
}
$("reload").onclick = () => run($("reload"),()=>Promise.all([overview(),traffic()]));
