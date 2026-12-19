import test from "node:test";
import assert from "node:assert/strict";
import { readChat } from "../src/stream";

const event = (data: object) =>
  "data: " + JSON.stringify({ model: "mock", ...data }) + "\r\n\r\n";
const first = event({ choices: [{ index: 0, delta: { content: "你好🌍" } }] });
const choices = [{ index: 0, delta: {}, finish_reason: "stop" }];
const usage = { prompt_tokens: 1, completion_tokens: 2, total_tokens: 3 };
const finish = event({ choices });
const totals = event({ choices: [], usage });
const done = "data: [DONE]\n\n";

function parse(data: string, onText: (part: string) => void = () => {}) {
  return readChat(
    new ReadableStream({
      start(controller) {
        for (const byte of new TextEncoder().encode(data))
          controller.enqueue(Uint8Array.of(byte));
        controller.close();
      },
    }),
    "mock",
    onText,
  );
}

test("split UTF-8, CRLF, combined or separate usage", async () => {
  for (const end of [finish + totals, event({ choices, usage })]) {
    const received: string[] = [];
    const result = await parse(first + end + done, (s) => received.push(s));
    assert.deepEqual(received, ["你好🌍"]);
    assert.deepEqual(result, { text: "你好🌍", finish: "stop", usage });
  }
});

test("incomplete, malformed, out-of-order or failed streams never complete", async () => {
  for (const tail of [
    "",
    done,
    finish + totals,
    finish + done,
    finish + totals + first + done,
    finish + totals + totals + done,
    "data: {oops}\n\n",
    event({ error: { code: "billing_unavailable" } }),
    event({ choices, usage: { ...usage, total_tokens: 7 } }) + done,
  ]) {
    await assert.rejects(parse(first + tail));
  }
});

test("malformed choices cannot be hidden by a valid ending", async () => {
  for (const invalid of [
    { choices: [null] },
    { choices: [] },
    { choices: [{ index: 0, delta: null }] },
    { choices: [{ index: 0, delta: {}, finish_reason: false }] },
  ]) {
    await assert.rejects(
      parse(first + event(invalid) + finish + totals + done),
      /响应模型或选项异常/,
    );
  }
});
