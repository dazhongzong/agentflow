import test from "node:test";
import assert from "node:assert/strict";
import { renderToStaticMarkup } from "react-dom/server";
import { authSchema } from "../src/authSchema";
import { context, decodeChats } from "../src/history";
import { decisions } from "../src/Governance";
import { Answer } from "../src/Answer";
import { tokens } from "../src/tokens";

test("registration checks UTF-8 bytes, account syntax and confirmation without trimming passwords", () => {
  const valid = (password: string, confirm = password, name = "a.1") =>
    authSchema(true).safeParse({ name, password, confirm }).success;
  assert.ok(valid("你".repeat(24)));
  assert.ok(!valid("你".repeat(25)));
  assert.ok(!valid("你".repeat(3)));
  assert.ok(!valid("1234567890", "1234567890 "));
  assert.ok(!valid("1234567890", "1234567890", "_bad"));
  assert.ok(
    authSchema(false).safeParse({ name: " user ", password: "a".repeat(10) })
      .success,
  );
});
test("legacy local history is limited to 30 valid threads and never sends unfinished turns", () => {
  const t = { question: "Q", answer: "A", meta: "test", complete: true };
  const c = {
    title: "chat",
    model: "mock",
    turns: [t, { ...t, complete: false }],
  };
  const chats = decodeChats(
    JSON.stringify([null, { ...c, turns: [{}] }, ...Array(40).fill(c)]),
  );
  assert.equal(chats.length, 30);
  assert.deepEqual(context(chats[0].turns, "next"), [
    { role: "user", content: "Q" },
    { role: "assistant", content: "A" },
    { role: "user", content: "next" },
  ]);
});
test("independent reviewer must have read the same change at the correct stage", () => {
  const c = {
    ID: "id",
    ProposerGrant: "grant",
    Rejected: false,
    Approved: false,
    Applied: 0,
  };
  for (const args of [
    [c, false, "id"],
    [c, true, "other"],
    [{ ...c, ProposerGrant: "" }, true, "id"],
    [{ ...c, Rejected: true }, true, "id"],
    [{ ...c, Verification: { Result: "ok" } }, true, "id"],
  ] as const)
    assert.deepEqual(decisions(args[0], args[1], args[2]), []);
  assert.deepEqual(decisions(c, true, "id"), ["approve", "reject"]);
  assert.deepEqual(decisions({ ...c, Approved: true }, true, "id"), ["apply"]);
  assert.deepEqual(decisions({ ...c, Applied: 2 }, true, "id"), ["verify"]);
});
test("Markdown headings, lists, quotes, code and unfinished fences preserve text without activating links or HTML", () => {
  const render = (text: string) => renderToStaticMarkup(<Answer text={text} />);
  const html = render(
    "# 说明\r\n- 一\n- 二\n> 备注\n```go\nfunc main() {\n  // 示例\n}\n```\n结束",
  );
  for (const part of [
    "<h1>说明",
    "<li>一",
    "<li>二",
    "<blockquote>",
    "<pre>",
    "// 示例",
    "结束",
  ])
    assert.ok(html.includes(part), part);
  const markup = "<img src=x onerror=alert(1)>";
  for (const s of [markup, "```html\n" + markup]) {
    assert.ok(render(s).includes("&lt;img"));
    assert.ok(!render(s).includes("<img"));
  }
  assert.doesNotMatch(
    render("[link](https://example.org) ![image](https://example.org)"),
    /<a |<img|href=|src=/,
  );
});
test("highlighting preserves code for copying", () => {
  const source = 'const count = 42; // 示例\nreturn "你好 🌍";';
  const parts = tokens(source);
  assert.equal(parts.map((t) => t.text).join(""), source);
  assert.deepEqual(
    parts.filter((t) => t.kind).map((t) => t.kind),
    ["keyword", "number", "comment", "keyword", "literal"],
  );
});
