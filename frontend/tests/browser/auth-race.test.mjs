import assert from "node:assert/strict";
import { test, before, after } from "node:test";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright-core";

const dist = new URL("../../../internal/httpapi/web/dist/", import.meta.url);
let browser;
before(async () => {
  browser = await chromium.launch({ channel: "chrome" });
});
after(async () => {
  await browser?.close();
});

async function submit(page, name, signup) {
  await page.fill("#name", name);
  await page.fill("#password", "example-password");
  if (signup) await page.fill("#confirm", "example-password");
  await page.click("fieldset button.primary");
  await page.waitForFunction((name) => window.pending.has(name), name);
}
async function finish(page, name) {
  // Resolve even if navigation already cancelled the request. Deliver the JSON
  // in the page so the test controls completion without real network timing.
  await page.evaluate(async (name) => {
    window.pending.get(name)(
      Response.json({
        credential: "operator-" + name,
        user_id: "user-" + name,
        tenant_id: "tenant-" + name,
        expires_at: new Date(Date.now() + 3600000),
      }),
    );
    await new Promise((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(resolve)),
    );
  }, name);
}

for (const order of ["AB", "BA"]) {
  for (const firstSignup of [false, true]) {
    test(`abandoned ${firstSignup ? "registration" : "login"} cannot switch tenants, response order ${order}`, async (t) => {
      const page = await browser.newPage();
      t.after(() => page.close());
      page.setDefaultTimeout(8000);
      const tenants = [],
        errors = [];
      page.on("pageerror", (err) => errors.push(err.message));
      await page.route("**/*", (route) => {
        const url = new URL(route.request().url()),
          path = url.pathname;
        if (path === "/api/v1/billing") {
          tenants.push([
            url.searchParams.get("tenant_id"),
            route.request().headers().authorization,
          ]);
          return route.fulfill({
            json: {
              platform: false,
              models: ["mock"],
              rows: [],
              account: { Available: 300, Held: 0, Spent: 0, Initial: 300 },
            },
          });
        }
        const file = /^\/assets\/[\w.-]+\.(css|js)$/.test(path)
          ? path.slice(1)
          : "index.html";
        return route.fulfill({
          path: fileURLToPath(new URL(file, dist)),
          contentType: file.endsWith(".css")
            ? "text/css"
            : file.endsWith(".js")
              ? "text/javascript"
              : "text/html; charset=utf-8",
        });
      });
      await page.addInitScript(() => {
        const fetch = window.fetch;
        window.pending = new Map();
        window.fetch = (path, init) => {
          if (path === "/api/v1/login" || path === "/api/v1/register")
            return new Promise((resolve) =>
              window.pending.set(JSON.parse(init.body).name, resolve),
            );
          return fetch(path, init);
        };
        localStorage.setItem(
          "agentflow.chats.v1.tenant-A.user-A",
          JSON.stringify([
            {
              title: "A-private",
              model: "mock",
              turns: [
                {
                  question: "A-question",
                  answer: "A-answer",
                  complete: true,
                  meta: "example",
                },
              ],
            },
          ]),
        );
      });
      await page.goto(
        "https://agentflow.test" + (firstSignup ? "/register" : "/"),
      );
      await submit(page, "A", firstSignup);
      await page.click(".switch a");
      await submit(page, "B", !firstSignup);
      if (order === "AB") {
        await finish(page, "A");
        assert.equal(
          new URL(page.url()).pathname,
          firstSignup ? "/" : "/register",
        );
        assert.equal(await page.locator(".shell").count(), 0);
      }
      await finish(page, "B");
      await page.waitForSelector(".welcome");
      await page.fill("textarea", "B-draft");
      if (order === "BA") {
        await page.click('aside a[href="/settings"]');
        await finish(page, "A");
        assert.equal(new URL(page.url()).pathname, "/settings");
        await page.click('aside a[href="/"]');
      }
      assert.equal(await page.innerText(".identity b"), "B");
      assert.equal(await page.inputValue("textarea"), "B-draft");
      assert.equal(await page.locator(".recent,.connected,.turn").count(), 0);
      assert.ok(tenants.length > 0);
      for (const pair of tenants)
        assert.deepEqual(pair, ["tenant-B", "Bearer operator-B"]);
      await page.click('aside a[href="/settings"]');
      const remember = page.locator("input[type=checkbox]").last();
      assert.equal(await remember.isChecked(), false);
      page.once("dialog", (dialog) => dialog.accept());
      await remember.check();
      const [a, b] = await page.evaluate(() =>
        ["A", "B"].map((name) =>
          localStorage.getItem(
            "agentflow.chats.v1.tenant-" + name + ".user-" + name,
          ),
        ),
      );
      assert.match(a, /A-private/);
      assert.equal(b, "[]");
      assert.deepEqual(errors, []);
    });
  }
}

test("platform editor previews tenant changes and submits the exact reviewed revision", async (t) => {
  const page = await browser.newPage();
  t.after(() => page.close());
  page.setDefaultTimeout(10000);
  const changes = [];
  const ceiling = { RPM: 60, TPM: 300, Inflight: 4 };
  const before = { ...ceiling, Models: [] };
  const user = {
    Name: "sample",
    Slug: "example",
    TenantID: "tenant-B",
    UserID: "user-B",
    Models: [],
    Blocked: "",
  };
  const diff = { Tenant: user.TenantID, Before: before };
  let version = 1;
  await page.route("**/*", (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    if (path === "/api/v1/login")
      return route.fulfill({
        json: {
          credential: "test-session",
          user_id: "user-A",
          tenant_id: "tenant-A",
          expires_at: new Date(Date.now() + 3600000),
        },
      });
    if (path === "/api/v1/billing")
      return route.fulfill({
        json: {
          platform: true,
          business: true,
          models: [],
          rows: [],
          account: {},
        },
      });
    if (path === "/api/v1/platform/overview")
      return route.fulfill({ json: { business: true, users: [user] } });
    if (path === "/api/v1/platform/config")
      return route.fulfill({
        json: {
          Active: version,
          Target: {
            Version: version,
            State: "active",
            Diff: version === 1 ? {} : diff,
          },
          History: [],
          Ceiling: ceiling,
          Config: {
            Members: { mock: { a: true, b: true } },
            Tenants: version === 1 ? {} : { [user.TenantID]: diff.After },
          },
        },
      });
    if (path.startsWith("/api/v1/platform/config/")) {
      const edit = req.postDataJSON();
      changes.push([path, edit]);
      diff.After = edit.Policy;
      if (path.endsWith("/submit")) version++;
      return route.fulfill({ json: diff });
    }
    const file = /^\/assets\/[\w.-]+\.(css|js)$/.test(path)
      ? path.slice(1)
      : "index.html";
    return route.fulfill({ path: fileURLToPath(new URL(file, dist)) });
  });
  await page.goto("https://agentflow.test/admin/permissions");
  await page.fill("#name", "admin");
  await page.fill("#password", "example-password");
  await page.click("fieldset button.primary");
  await page
    .getByRole("combobox", { name: /租户/ })
    .selectOption(user.TenantID);
  await page.getByRole("checkbox", { name: "mock" }).check();
  await page.getByRole("spinbutton", { name: /每分钟请求/ }).fill("25");
  await page.getByText("预览租户变更").click();
  await page.getByText(/未授权.*→.*25 RPM/).waitFor();
  assert.equal(changes.length, 1);
  await page.getByText("确认发布", { exact: true }).click();
  await page.getByRole("heading", { name: /生效 v2/ }).waitFor();
  const expected = {
    Base: 1,
    Tenant: user.TenantID,
    Policy: { ...ceiling, RPM: 25, Models: ["mock"] },
  };
  assert.deepEqual(changes, [
    ["/api/v1/platform/config/preview", expected],
    ["/api/v1/platform/config/submit", expected],
  ]);
});
