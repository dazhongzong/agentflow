import test from "node:test";
import assert from "node:assert/strict";
import {blocks,tokens} from "../../internal/httpapi/web/format.mjs";

test("headings, lists, quotes and fenced code remain separate",()=>{
  const parts=blocks("# 说明\r\n- 一\n- 二\n> 备注\n```go\nfunc main() {\n  // 示例\n}\n```\n结束");
  assert.deepEqual(parts.map(b=>b.tag),["h3","ul","blockquote","pre","p"]);
  assert.deepEqual(parts[1].lines,["一","二"]);
  assert.equal(parts[3].lang,"go");
  assert.equal(parts[3].lines[1],"  // 示例");
});

test("markup stays text and an unfinished fence preserves the last line",()=>{
  const html="<img src=x onerror=alert(1)>";
  assert.deepEqual(blocks(html),[{tag:"p",text:html}]);
  assert.deepEqual(blocks("```html\n"+html),[{tag:"pre",lang:"html",lines:[html]}]);
});

test("highlighting preserves code for copying",()=>{
  const source='const count = 42; // 示例\nreturn "你好 🌍";';
  const parts=tokens(source);
  assert.equal(parts.map(t=>t.text).join(""),source);
  assert.deepEqual(parts.filter(t=>t.kind).map(t=>t.kind),["keyword","number","comment","keyword","literal"]);
});
