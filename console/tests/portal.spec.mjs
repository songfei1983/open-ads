import { audit } from "../ui/audit.mjs";
import { test, expect } from "@playwright/test";
const id = "a".repeat(32);
const api = "http://127.0.0.1:8080/sdk/v1/ad-requests";
const apiURL = new URL(api);
const isApi = (url) => url.origin === apiURL.origin && url.pathname === apiURL.pathname;
const isApiRequest = (request) => isApi(new URL(request.url()));
const headers = {
  "Access-Control-Allow-Origin": "*",
  "Access-Control-Allow-Headers": "Content-Type",
  "Access-Control-Allow-Methods": "POST, OPTIONS",
};
const live =
  "/ui/test?placement=" + id + "&origin=https%3A%2F%2Fpublisher.test";
const demo = {
  id,
  status: "active",
  version: 1,
  published_version: 1,
  width: 728,
  height: 90,
  allowed_origins: ["http://127.0.0.1:8083", "https://publisher.test"],
  name: "demo 顶部",
};
const send = (page) =>
  page.getByRole("button", { name: "发送广告请求" }).click();
const issues = new WeakMap();
const traceBeacons = new WeakMap();
test.beforeEach(async ({ page }) => {
  const errors = [];
  issues.set(page, errors);
  traceBeacons.set(page, []);
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => {
    if (m.text().startsWith("CSP:")) errors.push(m.text());
  });
  await page.addInitScript(() =>
    document.addEventListener("securitypolicyviolation", (e) =>
      console.error("CSP:" + e.violatedDirective),
    ),
  );
  await page.route("**/api/ssp/admin/v1/placements", (r) =>
    r.fulfill({
      json: [
        demo,
        {
          ...demo,
          id: "b".repeat(32),
          width: 300,
          height: 250,
          name: "demo 矩形",
        },
      ],
    }),
  );
  await page.route("**/sdk/v1/traces", (r) => {
    traceBeacons.get(page).push(JSON.parse(r.request().postData() || "null"));
    return r.fulfill({ status: 204, headers });
  });
});
test.afterEach(({ page }) => expect(issues.get(page)).toEqual([]));
for (const width of [1440, 390]) {
  test("simulated creative and diagnostics " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 960 });
    await page.addInitScript(() =>
      Object.defineProperty(crypto, "getRandomValues", {
        value: (a) => a.fill(17),
      }),
    );
    await page.goto("/ui/test");
    await send(page);
    await expect(page.locator("#result-badge")).toHaveText("模拟 · 广告已填充");
    await page.mouse.move(0, 0);
    if (width === 1440) await audit(page);
    await expect(page).toHaveScreenshot("portal-" + width + ".png", {
      fullPage: true,
      maxDiffPixelRatio: 0.001,
    });
    await page.getByLabel("模拟场景").selectOption("no_fill");
    await expect(page.getByText("复制摘要")).toHaveCount(0);
    await send(page);
    await expect(page.getByText(/本次没有匹配/)).toBeVisible();
    await page.getByLabel("模拟场景").selectOption("error");
    await send(page);
    await expect(page.getByRole("alert")).toContainText("503");
    await page.getByText("连接 API").click();
    await expect(page.getByLabel("真实 Placement ID")).toHaveValue(id);
    await page.getByLabel("已发布广告位").selectOption("b".repeat(32));
    await expect(page.getByLabel("宽度 (px)")).toHaveValue("300");
    await expect(page.getByLabel("高度 (px)")).toHaveValue("250");
    expect(
      await page.evaluate(() => document.body.scrollWidth <= innerWidth),
    ).toBe(true);
  });
}
test("live request only after submit; safe summary, isolated frame and cleanup", async ({
  page,
  context,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  let calls = 0,
    body,
    traceparent;
  await page.route(isApi, async (r) => {
    if (r.request().method() === "POST") {
      calls++;
      body = r.request().postDataJSON();
      traceparent = new URL(r.request().url()).searchParams.get("traceparent");
    }
    return r.fulfill({
      headers,
      json: {
        status: "filled",
        ad: {
          render_url: "http://127.0.0.1:8080/render?token=secret",
          event_token: "secret",
        },
        diagnostics: { stages: [["secret", 3]] },
      },
    });
  });
  await page.route("**/render?token=*", (r) =>
    r.fulfill({ headers, contentType: "text/html", body: "rendered" }),
  );
  await page.goto(live);
  await expect(page.getByLabel("真实 Placement ID")).toHaveValue(id);
  expect(calls).toBe(0);
  await send(page);
  await expect(page.frameLocator("#render-frame").locator("body")).toHaveText(
    "rendered",
  );
  expect(calls).toBe(1);
  expect(traceparent).toMatch(/^00-[0-9a-f]{32}-[0-9a-f]{16}-01$/);
  await expect.poll(() => traceBeacons.get(page).length).toBe(1);
  expect(traceBeacons.get(page)[0]).toMatchObject({ traceparent, status: 200 });
  expect(traceBeacons.get(page)[0].end_ms).toBeGreaterThanOrEqual(
    traceBeacons.get(page)[0].start_ms,
  );
  expect(body).toMatchObject({
    placement_id: id,
    slot: { id: "portal-live", width: 728, height: 90 },
    page: { origin: "https://publisher.test", path: "/demo" },
    consent: { value: "" },
  });
  await expect(page.locator("iframe")).toHaveAttribute(
    "sandbox",
    "allow-scripts allow-popups allow-popups-to-escape-sandbox",
  );
  await page.getByText("复制摘要").click();
  await expect(page.getByText("摘要已复制")).toBeVisible();
  const summary = await page.evaluate(() => navigator.clipboard.readText());
  expect(JSON.parse(summary).request_id).toBe(body.request_id);
  expect(summary).not.toMatch(/secret|token|render_url/);
  await page.getByText("模拟响应").click();
  await expect(page.locator("iframe")).toHaveCount(0);
});
for (const [name, status, json, message] of [
  ["no fill", 200, { status: "no_fill" }, "本次没有匹配"],
  [
    "foreign creative",
    200,
    { status: "filled", ad: { render_url: "https://other.test/render" } },
    "已阻止加载",
  ],
  ["HTTP failure", 403, { message: "secret" }, "请检查广告位授权"],
  ["unknown response", 200, { status: "wrong" }, "响应格式异常"],
]) {
  test(name, async ({ page }) => {
    await page.route(isApi, (r) => r.fulfill({ status, headers, json }));
    await page.goto(live);
    await send(page);
    await expect(page.locator(".stage")).toContainText(message);
    await expect(page.locator("iframe")).toHaveCount(0);
    await expect(page.locator("main")).not.toContainText("secret");
  });
}
test("timeout does not retry", async ({ page }) => {
  let count = 0;
  await page.route(isApi, (r) => {
    count++;
    return new Promise((resolve) => setTimeout(resolve, 1500)).then(() =>
      r.abort(),
    );
  });
  await page.goto(live);
  await send(page);
  await expect(page.getByRole("alert")).toContainText("超过 1 秒");
  expect(count).toBe(1);
});
test("late live response cannot overwrite simulation", async ({ page }) => {
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  await page.route(isApi, async (r) => {
    await gate;
    await r.fulfill({ headers, json: { status: "no_fill" } });
  });
  await page.goto(live);
  const requested = page.waitForRequest(isApiRequest);
  await send(page);
  await requested;
  await page.getByText("模拟响应").click();
  release();
  await send(page);
  await expect(page.locator("#result-badge")).toHaveText("模拟 · 广告已填充");
});
test("live dimensions and explicit IDs survive simulation; editing aborts in-flight delivery", async ({
  page,
}) => {
  await page.goto(live + "&width=300&height=250");
  await page.getByText("模拟响应").click();
  await expect(page.getByLabel("宽度 (px)")).toHaveValue("728");
  await page.getByText("连接 API").click();
  await expect(page.getByLabel("宽度 (px)")).toHaveValue("300");
  await expect(page.getByLabel("真实 Placement ID")).toHaveValue(id);
  let release;
  const gate = new Promise((resolve) => (release = resolve));
  await page.route(isApi, async (r) => {
    await gate;
    await r.fulfill({ headers, json: { status: "no_fill" } });
  });
  const requested = page.waitForRequest(isApiRequest);
  await send(page);
  await requested;
  const failed = page.waitForEvent("requestfailed", isApiRequest);
  await page.getByLabel("宽度 (px)").fill("728");
  release();
  await failed;
  await expect(page.locator("#result-badge")).toHaveText("等待请求");
  await expect(page.getByText("复制摘要")).toHaveCount(0);
});
