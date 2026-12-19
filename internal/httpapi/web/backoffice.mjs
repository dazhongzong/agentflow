// Only these static templates are parsed as HTML. Server values use text nodes.
const panels = `<section hidden id="governance">
<small>GOVERNANCE</small>
<h2>Agent 治理中心</h2><div class="row"><p id="userID"></p><button id="copyID">复制人员 ID</button></div>
<div class="row"><button id="agentMode" class="primary">Agent 委托</button><button id="reviewMode">人工审批</button></div>
<form id="control">
<div id="proposal"><label for="grant">共享路由池 · 委托令牌</label>
<input type="password" required autocomplete="off" id="grant" placeholder="由部署者签发的只读或提案委托令牌">
<div class="row"><button value="compare_instances">读取路由与证据</button><label>权重 A<input aria-label="权重 A" type="number" min="1" max="1000" required id="a" value="1"></label><label>权重 B<input aria-label="权重 B" type="number" min="1" max="1000" required id="b" value="1"></label><button value="evaluate_weights">评估</button><button value="submit_proposal" class="primary">提交提案</button></div></div>
<p id="reviewInfo" hidden>使用当前登录身份的独立审批授权。操作影响共享池的所有租户，请先核对提案、两窗证据与生效版本。</p>
<div class="row"><input id="change" placeholder="变更 UUID"><button value="get_change">查看变更</button></div>
<div id="routeSummary"></div><div class="scroll" id="windows"></div><div id="changeSummary"></div>
<div id="decisions" hidden><div class="row"><button value="approve" class="primary">批准</button><button value="reject">拒绝</button><button value="apply">执行</button><button value="verify">验证复测</button></div></div>
</form><details><summary>完整证据与变更记录</summary><pre id="result"></pre></details>
</section>
<section hidden id="operations">
<small>OPERATIONS</small><div class="row"><h2 id="officeTitle">监控与诊断</h2><button id="reload">刷新数据</button></div>

<div id="monitor">
<p id="interval"></p><div id="charts"></div>
<div class="row"><h3>实例状态</h3><span id="routeVersion"></span></div>
<div id="instances"></div>
<h3>模型耗时与异常</h3>
<p id="diagnosticTime"></p>
<div id="latencies" class="scroll"></div>
<div id="issues"></div>
</div><div hidden id="accessPanel">
<p>Web 用户独占租户。停用账户会撤销登录并阻断业务 Key，暂停推理保留登录。模型开关受部署授权限制。</p>
<input id="search" type="search" placeholder="筛选用户名、人员 ID 或租户">
<p id="limit"></p><div class="scroll" id="members"></div>
<div class="scroll" id="permissions"></div>
<div class="scroll" id="budgets"></div></div><div class="scroll" id="audit" hidden></div>
</section>
`;
const navigation = `<button data-panel="monitor"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><path d="M3 20h18 M5 16V9 M12 16V4 M19 16v-5"/></svg>监控与诊断</button>
<button data-panel="members"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><path d="M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0 M4 21a8 7 0 0 1 16 0"/></svg>用户与租户</button>
<button data-panel="permissions"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><path d="m12 3 10 5-10 5L2 8z M2 12l10 5 10-5 M2 16l10 5 10-5"/></svg>模型访问</button>
<button data-panel="budgets"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><path d="M5 3h14v18l-3.5-2-3.5 2-3.5-2L5 21z M9 8h6 M9 12h5"/></svg>额度与消费</button>
<button data-panel="audit"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><path d="M12 3a9 9 0 1 1-9 9 M3 4v6h6 M12 7v5l4 3"/></svg>操作审计</button>
<button data-panel="governance"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><path d="M4 4h6v6H4z M14 14h6v6h-6z M7 10v7h7 M14 7h6 M17 4v6"/></svg>Agent 治理</button>
<button id="backHome"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><path d="M20 12H4 M11 5l-7 7 7 7"/></svg>返回工作台</button>`;

export function initOffice({$,api,admin,run,report,element,table,session,navigate,copy}) {
  $("pages").insertAdjacentHTML("beforeend",panels);
  $("officeNav").insertAdjacentHTML("beforeend",navigation);
  $("userID").textContent = "人员 ID · "+session.user_id;
  $("copyID").onclick = () => copy($("copyID"),session.user_id);
  $("backHome").onclick = () => navigate("/");
  for (const button of document.querySelectorAll("[data-panel]")) {
    button.onclick = () => navigate(button.dataset.panel==="governance" ? "/governance" : "/admin",button.dataset.panel);
  }
  let evidence;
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
      if ($("governance").hidden) return;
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
    table("budgets",["用户","租户","可用额度","预留","已消费"],users.map(u=>[
      u.Name,pair(u.Slug,u.TenantID),u.Available.toLocaleString(),u.Held.toLocaleString(),u.Spent.toLocaleString()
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
      const [data,diagnosis] = await Promise.all([admin("platform/traffic"),admin("platform/diagnostics")]);
      renderDiagnostics(diagnosis);
      const sum = k => data.reduce((n,p) => n+p[k],0);
      const count = sum("Requests");
      $("interval").textContent = "当前网关 · 近 5 分钟（含拒绝和错误） · 每 5 秒更新 · 截至 "+new Date((data.at(-1).Start+5)*1000).toLocaleTimeString();
      $("charts").replaceChildren(
        chart("完成请求",count+" 次",data.map(p=>p.Requests),"#076c58"),
        chart("失败请求",sum("Errors")+" 次",data.map(p=>p.Errors),"#bc534d"),
        chart("平均请求耗时",count?(sum("TotalMS")/count).toFixed(1)+" ms":"—",data.map(p=>p.Requests?p.TotalMS/p.Requests:0),"#385db4"),
        chart("输出吞吐量",(sum("Output")/300).toFixed(2)+" tok/s",data.map(p=>p.Output/5),"#8b5ca6")
      );
    } catch (err) {
      $("interval").textContent = "更新失败 · 以下数据可能已过期";
      throw err;
    } finally { fetching = false; }
  }
  let polling;
  function stop() {
    clearInterval(polling);
    $("grant").value = "";
    clearReview();
  }
  function open(panel,platform) {
    if (!platform && panel !== "governance") return;
    stop();
    const selected = document.querySelector('[data-panel="'+panel+'"]');
    for (const button of document.querySelectorAll("[data-panel]")) {
      button.hidden = !platform && button.dataset.panel !== "governance";
      button.classList.toggle("active",button === selected);
    }
    $("governance").hidden = panel !== "governance";
    $("operations").hidden = panel === "governance";
    if (panel === "governance") return;
    $("officeTitle").textContent = selected.textContent.trim()+(panel==="audit"?" · 最近 20 条":"");
    $("monitor").hidden = panel !== "monitor";
    $("audit").hidden = panel !== "audit";
    $("accessPanel").hidden = ["monitor","audit"].includes(panel);
    for (const id of ["permissions","budgets","members"]) $(id).hidden = id !== panel;
    const refresh = panel === "monitor" ? traffic : overview;
    $("reload").onclick = () => run($("reload"),refresh);
    refresh().catch(report);
    if (panel === "monitor") polling = setInterval(()=>{
      if (!document.hidden) traffic().catch(report);
    },5000);
  }

  function instanceCard(name, status, info, instance, warning) {
    const card = element("article","");
    const heading = element("div","","row");
    const full = instance.Inflight >= instance.Capacity;
    const tone = warning ? "pending" : full ? "reserved" : status === "就绪" ? "settled" : "";
    heading.append(element("strong",name),element("span",status+(full?" · 已满":""),"badge "+tone));
    const meter = document.createElement("progress");
    meter.max = instance.Capacity;
    meter.value = instance.Inflight;
    meter.setAttribute("aria-label",name+" 槽位占用");
    card.append(heading,element("span","在用槽位 "+meter.value+" / "+meter.max),meter,element("span",info));
    return card;
  }

  const advice = {
    quota_exceeded:"超过配额或并发上限，检查租户配额和在途请求",
    quota_unavailable:"配额服务不可用，检查 Redis 连接及响应时间",
    insufficient_budget:"预算不足，核对可用额度与预留",
    billing_unavailable:"计费异常，先核对账本，避免重复提交",
    duplicate_request:"重复请求，按账本 ID 核对原请求",
    upstream_timeout:"上游超时，检查模型进程、设备负载和首段耗时",
    upstream_error:"上游响应异常，检查模型进程与流结束状态",
    model_unavailable:"模型不可用，检查实例健康、熔断状态与槽位",
    canceled:"客户端取消或断开，检查网络和未结算请求",
    write_error:"响应写入失败，检查客户端连接和读取速度"
  };
  function renderDiagnostics({Route,Workers,Models,End}) {
    $("routeVersion").textContent = "Mock 路由 v"+Route.Version+" · "+Route.Strategy;
    const cards = (Route.Instances || []).map(i=>{
      const probed = Date.parse(i.LastProbe)>0;
      const status = i.Open?"熔断":i.Trial?"试探中":i.HalfOpen?"半开":!i.Healthy?"异常":probed?"就绪":"等待探测";
      const info = "权重 "+i.Weight+(probed?" · 最近探测 "+new Date(i.LastProbe).toLocaleTimeString():"");
      return instanceCard(i.ID,status,info,i,i.Open || !i.Healthy);
    });
    for (const [id,w] of Object.entries(Workers).sort()) {
      const cold = w.State==="cold";
      cards.push(instanceCard(id,cold?"按需启动":w.State==="ready"?"就绪":"恢复中",
        cold?"非常驻 · 无持续健康探测":"本地常驻进程",w,w.State==="recovering"));
    }
    $("instances").replaceChildren(...cards);
    $("diagnosticTime").textContent = "近 5 分钟 · 截至 "+new Date(End*1000).toLocaleTimeString()+
      " · 仅统计已匹配模型的完成请求。首段只计已送出正文的流式请求，P95 显示分桶上界，其余耗时为平均值。";
    const mean = (total,n) => n ? (total/n).toFixed(2)+" ms" : "—";
    const issues = [];
    const rows = Object.entries(Models).sort().map(([id,s])=>{
      const errors = Object.entries(s.Errors).sort((a,b)=>b[1]-a[1]);
      for (const [code,n] of errors) {
        const row = element("article","");
        row.append(element("b",id+" · "+code+" × "+n),element("p",advice[code] || "请结合网关日志核对错误码"));
        issues.push(row);
      }
      const p95 = !s.FirstCount ? "—" : s.FirstP95UpperMS ? "≤ "+s.FirstP95UpperMS+" ms" : "> 120 s";
      return [id,s.Requests,errors.reduce((sum,[,n])=>sum+n,0),mean(s.TotalMS,s.Requests),
        mean(s.FirstMS,s.FirstCount),p95,s.FirstCount,mean(s.ReserveMS,s.ReserveCount),mean(s.FinishMS,s.FinishCount)];
    });
    table("latencies",["模型","请求","异常","全程","首段均值","首段 P95","首段样本","预留","结算"],rows);
    $("issues").replaceChildren(...issues);
  }
  return {open,stop};
}
