// Render a small Markdown subset with text nodes only. Model output cannot
// insert markup, load resources, or set links and event handlers.
function node(tag,text="",cls="") {
  const el=document.createElement(tag);
  el.className=cls;
  el.textContent=text;
  return el;
}

export function blocks(source) {
  const result=[];
  let code=null;
  for(const line of source.split(/\r?\n/)) {
    if (code) {
      if (/^\s*```\s*$/.test(line)) code=null;
      else code.lines.push(line);
      continue;
    }
    const fence=line.match(/^\s*```([\w+#.-]*)\s*$/);
    if(fence) {
      code={tag:"pre",lang:fence[1],lines:[]};
      result.push(code);
      continue;
    }
    if (!line.trim()) continue;
    const title=line.match(/^(#{1,4})\s+(.+)/);
    const item=line.match(/^\s*([-+*]|\d+\.)\s+(.+)/);
    if (title) result.push({tag:"h"+(title[1].length+2),text:title[2]});
    else if (item) {
      const tag=item[1].endsWith(".")?"ol":"ul";
      if(result.at(-1)?.tag!==tag) result.push({tag,lines:[]});
      result.at(-1).lines.push(item[2]);
    } else if(line.startsWith("> ")) result.push({tag:"blockquote",text:line.slice(2)});
    else result.push({tag:"p",text:line});
  }
  return result;
}

function inline(parent,text) {
  for (const part of text.split(/(`[^`\n]+`|\*\*[^*\n]+\*\*)/g)) {
    if(part.startsWith("`") && part.endsWith("`") && part.length>2) parent.append(node("code",part.slice(1,-1)));
    else if(part.startsWith("**") && part.endsWith("**") && part.length>4) parent.append(node("b",part.slice(2,-2)));
    else parent.append(part);
  }
}

export function tokens(source) {
  const re=/(\/\/[^\n]*|#[^\n]*|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|\b(?:const|let|var|class|async|await|new|if|else|try|catch|for|while|in|of|break|continue|return|true|false|null|function|export|import|from|func|go|package|defer|type|struct|range|def|True|False|None|SELECT|FROM|WHERE)\b|\b\d+(?:\.\d+)?\b)/g;
  return source.split(re).map((text,i)=>({text,kind:i%2===0?"":/^(?:\/\/|#)/.test(text)?"comment":
    /^["']/.test(text)?"literal":/^\d/.test(text)?"number":"keyword"}));
}

export function renderAnswer(target,text,copyControl) {
  target.replaceChildren();
  for(const block of blocks(text)) {
    const el=node(block.tag);
    if (block.tag==="pre") {
      const code=node("code"), source=block.lines.join("\n");
      const bar=node("div",block.lang || "代码","codebar");
      bar.append(copyControl(source));
      for(const {kind,text} of tokens(source)) code.append(kind?node("span",text,kind):text);
      el.append(bar,code);
    } else if(block.lines) {
      for(const line of block.lines) {
        const item=node("li");
        inline(item,line);
        el.append(item);
      }
    } else inline(el,block.text);
    target.append(el);
  }
}
