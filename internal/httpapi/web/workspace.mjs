import {readChat} from "./stream.mjs";
import {renderAnswer} from "./format.mjs";

export function createWorkspace({$,session,billing,copy,element,report,show}) {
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

  const storage = "agentflow.chats.v1."+session.tenant_id+"."+session.user_id;
  const box = $("messages"), promptBox = $("prompt"), model = $("model");
  let chats = [], current, active, models = [], paused = false;
  const remember = $("remember");
  // Persist only explicit conversation fields, never session or key state.
  function save() {
    if (!remember.checked) return;
    try {
      localStorage.setItem(storage,JSON.stringify(chats.slice(0,30)));
    } catch {
      report(Error("本机保存失败，请检查存储空间。本次对话仍在当前页面中。"));
    }
  }
  try {
    const raw = localStorage.getItem(storage);
    if (raw !== null) {
      remember.checked = true;
      chats = JSON.parse(raw).filter(c=>typeof c?.title==="string" && typeof c.model==="string" &&
        Array.isArray(c.turns) && c.turns.every(t=>typeof t?.question==="string" &&
        typeof t.answer==="string" && typeof t.meta==="string" && typeof t.complete==="boolean")).slice(0,30);
    }
  } catch { report(Error("本机历史不可用，仍可在当前页面对话")); }
  remember.onchange = () => {
    if (remember.checked) {
      if (!confirm("将最近 30 个会话的明文保存在此浏览器？请勿在共享设备开启。")) {
        remember.checked = false;
        return;
      }
      save();
    } else {
      try { localStorage.removeItem(storage); }
      catch { remember.checked=true; report(Error("无法删除本机记录，请检查浏览器的存储设置")); }
    }
  };

  function action(text,fn) {
    const button = element("button",text);
    button.type = "button";
    button.onclick = ()=>fn(button);
    return button;
  }
  function copyControl(text) { return action("复制",btn=>copy(btn,text)); }
  function available() {
    if (!active) return true;
    report(Error("请先停止生成或等待当前请求完成"));
    return false;
  }
  function renderHistory() {
    const term = $("findChat").value.trim().toLowerCase();
    const visible = chats.filter(c=>[c.title,c.model].some(v=>v.toLowerCase().includes(term)));
    $("threads").replaceChildren(...visible.map(c=>{
      const row = element("div","",c===current?"thread chosen":"thread");
      const open = action(c.title,()=>{ if(available()) select(c); });
      open.title = c.model+" · "+c.title;
      const rename = action("✎",()=>{
        const title = prompt("会话名称",c.title)?.trim();
        if (title) { c.title=title.slice(0,60); renderHistory(); save(); }
      });
      rename.setAttribute("aria-label","重命名 "+c.title);
      const remove = action("×",()=>{
        if (!available() || !confirm("删除会话「"+c.title+"」？这不会改变账本。")) return;
        chats=chats.filter(item=>item!==c);
        if (current===c) select(null);
        renderHistory();
        save();
      });
      remove.setAttribute("aria-label","删除 "+c.title);
      row.append(open,rename,remove);
      return row;
    }));
    if (!visible.length) $("threads").append(element("p",term?"没有匹配的会话":"发送消息后，会话会出现在这里。"));
  }
  $("findChat").oninput=renderHistory;
  $("clearChats").onclick=()=>{
    if (!available() || !confirm("清空当前账号在此浏览器中的所有对话？这不会改变账本。")) return;
    chats=[];
    select(null);
    save();
  };
  function renderTurn(turn,index,waiting=false) {
    const pair=element("div","","turn");
    const question=element("article",turn.question,"user");
    const tools=element("div","","tools");
    tools.append(copyControl(turn.question),action("编辑为新对话",()=>{
      if (!available() || (promptBox.value && !confirm("替换当前草稿？"))) return;
      const branch={model:current.model,turns:current.turns.slice(0,index),title:""};
      select(branch);
      promptBox.value=turn.question;
      promptBox.focus();
    }));
    const answer=element("article",waiting?"正在等待首段内容…":turn.answer,"answer");
    if (turn.complete) renderAnswer(answer,turn.answer,copyControl);
    const meta=element("div","","tools meta");
    if (!waiting) {
      if (turn.answer) meta.append(copyControl(turn.answer));
      meta.append(element("span",turn.meta));
      if (!turn.complete) meta.classList.add("interrupted");
    }
    pair.append(question,tools,answer,meta);
    box.append(pair);
    return answer;
  }
  function switchModel(id) {
    const draft=promptBox.value;
    select(null,id);
    promptBox.value=draft;
  }
  function select(chat,id=model.value) {
    current=chat;
    model.value=chat ? chat.model : id;
    if (!chat && !model.value && models.length) model.value=models[0];
    updateModels(models,paused);
    promptBox.value="";
    show("conversation");
    box.replaceChildren();
    if (chat?.turns.length) chat.turns.forEach((turn,i)=>renderTurn(turn,i));
    else box.append($("emptyChat").content.cloneNode(true));
    updateNote();
    renderHistory();
    box.scrollTop=box.scrollHeight;
  }
  function updateNote() {
    const note=$("modelNote");
    const disabled=paused || !model.value;
    if (note) note.textContent=disabled?"当前没有可用模型":model.value==="mock"?
      "当前为 Mock 测试模型，返回固定示例。":"与 "+model.value+" 对话，从一个问题开始。";
    $("send").disabled=!!active || disabled;
    $("prompt").disabled=disabled;
    $("chatHint").textContent=disabled ? "当前模型不可用，请在模型中心选择其他模型。" :
      "密钥只在本页使用 · "+(remember.checked?"历史保存在本机":"刷新或退出将清空对话");
  }
  remember.addEventListener("change",updateNote);
  function updateModels(ids,isPaused) {
    models=ids;
    paused=isPaused;
    const previous=current?.model || model.value;
    if (!active) {
      model.replaceChildren(...ids.map(id=>new Option(id,id,false,id===previous)));
      if (current && !ids.includes(previous)) {
        const unavailable=new Option(previous+" · 不可用","",false,true);
        unavailable.disabled=true;
        model.add(unavailable);
      }
    }
    $("modelCards").replaceChildren(...ids.map(id=>{
      const card=element("article","");
      const use=action("开始对话 ↗",()=>{ if(available()) switchModel(id); });
      card.append(element("small",id==="mock"?"测试模型":"本地模型"),element("h3",id),
        element("p",id==="mock"?"返回固定内容，用于验证对话和计费。":"Qwen 系列，支持多轮对话与流式输出。"),use);
      return card;
    }));
    if (!ids.length) $("modelCards").append(element("p",paused?"租户已暂停推理":"暂无已授权模型"));
    updateNote();
  }
  model.onchange=()=>{ if(available()) switchModel(model.value); };
  $("reset").onclick=$("newMobile").onclick=()=>{ if(available()) select(null); };
  box.onclick = e=>{
    const button=e.target.closest(".suggestions button");
    if (!button || promptBox.disabled) return;
    promptBox.setRangeText(button.dataset.text,promptBox.selectionStart,promptBox.selectionEnd,"end");
    promptBox.focus();
  };
  function keyPanel(open) {
    $("keyPanel").hidden=!open;
    $("keyToggle").setAttribute("aria-expanded",String(open));
  }
  let connectedID;
  function connect(key,keyID,expires) {
    connectedID=keyID;
    $("key").value=key;
    $("keyToggle").lastChild.textContent=expires ? new Date(expires).toLocaleTimeString()+" 到期" : key?"已填入密钥":"连接密钥";
    keyPanel(!key);
  }
  $("keyToggle").onclick=()=>keyPanel($("keyPanel").hidden);
  $("key").oninput=()=>{ connectedID=undefined; $("keyToggle").lastChild.textContent="连接密钥"; };
  $("connect").onclick=()=>{
    const value=$("key").value.trim();
    if (!value) return report(Error("请粘贴业务密钥，或创建一把临时密钥"));
    connect(value);
    promptBox.focus();
  };
  $("enterSend").onchange=()=>{
    try { localStorage.setItem(storage+".enter",String($("enterSend").checked)); } catch {}
    $("shortcut").textContent=$("enterSend").checked?"Enter 发送":"Ctrl / ⌘ + Enter 发送";
    promptBox.placeholder=$("enterSend").checked?"输入消息，Shift + Enter 换行":"输入消息，Ctrl / ⌘ + Enter 发送";
  };
  try {
    if (localStorage.getItem(storage+".enter")==="false") {
      $("enterSend").checked=false;
      $("enterSend").onchange();
    }
  } catch {}
  promptBox.onkeydown=e=>{
    if (e.key!=="Enter" || e.isComposing || e.shiftKey || e.repeat) return;
    if (e.ctrlKey || e.metaKey || $("enterSend").checked) {
      e.preventDefault();
      if (!active && !$("send").disabled) $("chat").requestSubmit($("send"));
    }
  };
  $("stop").onclick=()=>active?.abort();
  $("chat").onsubmit=async e=>{
    e.preventDefault();
    if (active || $("send").disabled) return;
    const question=promptBox.value.trim(), token=$("key").value.trim(), id=model.value;
    if (!token) {
      keyPanel(true);
      $("key").focus();
      return report(Error("请先粘贴业务密钥，或创建一把 1 小时密钥。草稿已保留。"));
    }
    if (!id || !question) return report(Error("请选择模型并填写消息"));
    const uuid=crypto.randomUUID();
    current ??= {model:id,title:"",turns:[]};
    if (!current.title) current.title=question.replace(/\s+/g," ").slice(0,32);
    chats=[current,...chats.filter(c=>c!==current)];
    $("findChat").value="";
    renderHistory();
    const messages=current.turns.filter(t=>t.complete).flatMap(t=>[
      {role:"user",content:t.question},{role:"assistant",content:t.answer}
    ]);
    messages.push({role:"user",content:question});
    const turn={question,answer:"",complete:false,meta:id+" · idem-"+uuid};
    current.turns.push(turn);
    if (box.querySelector(".empty")) box.replaceChildren();
    const answer=renderTurn(turn,current.turns.length-1,true);
    box.scrollTop=box.scrollHeight;
    promptBox.value="";
    model.disabled=$("send").disabled=true;
    $("send").hidden=true;
    $("stop").hidden=false;
    const controller=active=new AbortController();
    const deadline=setTimeout(()=>controller.abort(new DOMException("超时","TimeoutError")),130000);
    const started=performance.now();
    try {
      const result=await streamChat(id,messages,token,uuid,controller.signal,text=>{
        if (!turn.answer && text) turn.meta+=" · 首段 "+Math.round(performance.now()-started)+" ms";
        const atBottom=box.scrollHeight-box.scrollTop-box.clientHeight<70;
        turn.answer=answer.textContent=text;
        if(atBottom) box.scrollTop=box.scrollHeight;
      });
      turn.complete=!!result.text;
      turn.answer=result.text || "模型没有返回文本";
      turn.meta+=" · "+result.usage.total_tokens+" tokens"+(result.finish==="length"?" · 达到输出上限":"");
    } catch (err) {
      const reason=controller.signal.aborted?(controller.signal.reason.name==="TimeoutError"?"请求超时":"已停止接收"):
        err instanceof TypeError || err instanceof SyntaxError?"网络或数据流中断":err.message;
      if (!controller.signal.aborted && reason.includes("密钥失效")) keyPanel(true);
      if(!turn.answer) turn.answer=reason;
      turn.meta+=" · "+reason+"。本轮未加入上下文，未自动重发。请按账本 ID 核对结算或预留。";
    } finally {
      clearTimeout(deadline);
      active=null;
      model.disabled=$("send").hidden=false;
      $("stop").hidden=true;
      const atBottom=box.scrollHeight-box.scrollTop-box.clientHeight<70;
      answer.parentElement.remove();
      renderTurn(turn,current.turns.length-1);
      if(atBottom) box.scrollTop=box.scrollHeight;
      save();
      updateModels(models,paused);
      billing().catch(report);
    }
  };
  box.append($("emptyChat").content.cloneNode(true));
  renderHistory();
  updateNote();
  return {connect,updateModels,keyID:()=>connectedID,busy:()=>!!active};
}
