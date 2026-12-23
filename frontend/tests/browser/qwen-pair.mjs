// Only spawned by TestQwenPair against its disposable loopback server.
import { chromium } from "playwright-core";
import { createInterface } from "node:readline";
import assert from "node:assert/strict";

const browser = await chromium.launch(
  process.env.AF_TEST_CHROMIUM
    ? { executablePath: process.env.AF_TEST_CHROMIUM }
    : { channel: "chrome" },
);
const chat = await browser.newPage();
const review = await browser.newPage();
for (const p of [chat, review]) p.setDefaultTimeout(8000);
let base;
const button = (p, name) => p.getByRole("button", { name, exact: true });
async function login(p, path, user) {
  await p.goto(base + path);
  await p.fill("#name", user.name);
  await p.fill("#password", user.password);
  await p.click("fieldset button.primary");
}
async function action(name, label) {
  const wait = review.waitForResponse(
    (r) => r.url() === base + "/api/v1/admin/routes/" + name,
  );
  await button(review, label).click();
  const response = await wait;
  assert.equal(response.status(), 200, name);
  return response.json();
}
const input = createInterface({ input: process.stdin });
try {
  for await (const line of input) {
    const msg = JSON.parse(line);
    let out = {};
    if (msg.action === "start") {
      base = msg.base;
      assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);
      // Chromium may discard the raw SSE body before DevTools can read it.
      await chat.addInitScript(() => {
        const send = window.fetch.bind(window);
        window.fetch = async (...args) => {
          const response = await send(...args);
          if (response.url.endsWith("/v1/chat/completions"))
            window.capturedStream = response.clone().text();
          return response;
        };
      });
      await login(chat, "/", msg.sender);
      await button(chat, "连接密钥").click();
      await button(chat, "创建 1 小时密钥").click();
      await chat.getByText(/到期$/).first().waitFor();
      await login(review, "/governance", msg.reviewer);
      await button(review, "人工审批").click();
    } else if (msg.action === "infer") {
      await chat.locator("button.new").click();
      await chat.getByLabel("当前模型").selectOption({ label: "qwen3-0.6b" });
      await chat
        .getByLabel("消息", { exact: true })
        .fill("Repeat exactly this word: Hello");
      await chat.evaluate(() => {
        window.capturedStream = null;
      });
      const wait = chat.waitForResponse(
        (r) => r.url() === base + "/v1/chat/completions",
      );
      await chat.locator('button[title="发送"]').click();
      const response = await wait;
      await chat.waitForFunction(() => Boolean(window.capturedStream));
      assert.equal(response.request().postDataJSON().model, "qwen3-0.6b");
      out = {
        status: response.status(),
        id: response.headers()["x-ledger-id"],
        body: await chat.evaluate(() => window.capturedStream),
      };
      await chat.locator('button[title="发送"]').waitFor();
    } else {
      const pools = await action("list_pools", "读取授权池");
      assert.deepEqual(pools.Pools, ["qwen3-0.6b"]);
      await review.getByPlaceholder("变更 UUID").fill(msg.id);
      const current = await action("get_change", "查看变更");
      assert.equal(current.PoolID, "qwen3-0.6b");
      assert.equal(current.Change.ID, msg.id);
      assert.equal(current.Route.Version, msg.version);
      await review
        .getByText(/qwen-a = /)
        .first()
        .waitFor();
      const label = { approve: "批准", apply: "执行", verify: "验证复测" }[
        msg.action
      ];
      review.once("dialog", (dialog) =>
        dialog.accept(msg.action + " " + msg.id),
      );
      out = await action(msg.action, label);
    }
    console.log(JSON.stringify(out));
  }
} finally {
  await browser.close();
}
