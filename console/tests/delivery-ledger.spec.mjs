import { test, expect } from "@playwright/test";
// Retain the unbundled developer console regression suite.
test.use({ baseURL: "http://127.0.0.1:18083" });

test("Placement delivery link selects its site Origin from the sorted allowlist", async ({ page }) => {
  const id = "018f7a3b2c9d7e1fa3b4c5d6e7f89005";
  await page.route("**/api/ssp/**", route => {
    const resource = new URL(route.request().url()).pathname.split("/").at(-1);
    const json = resource === "placements" ? [{ id, name: "I10 Site Placement", property_id: "property", width: 728, height: 90, allowed_origins: ["http://127.0.0.1:18083", "https://publisher.test"] }]
      : resource === "properties" ? [{ id: "property", type: "site", external_id: "publisher.test" }] : [];
    return route.fulfill({ json });
  });
  await page.goto("/ssp.html#placements");
  await page.getByRole("link", { name: "测试投放 I10 Site Placement", exact: true }).click();
  await expect(page.getByLabel("页面 Origin", { exact: true })).toHaveValue("https://publisher.test");
  await expect(page.getByLabel("真实 Placement ID", { exact: true })).toHaveValue(id);
});

test.beforeEach(async ({ page }) => {
  await page.route("https://fonts.googleapis.com/**", route => route.abort());
  await page.route("https://fonts.gstatic.com/**", route => route.abort());
});

test("Portal labels simulation and clears results when switching to real API", async ({ page }) => {
  await page.goto("/index.html");
  await page.getByRole("button", { name: /发送广告请求/ }).click();
  await expect(page.locator("#result-badge")).toContainText("模拟");
  await expect(page.locator("#copy-button")).toBeEnabled();
  await page.getByRole("button", { name: "连接 API", exact: true }).click();
  await expect(page.locator("#result-badge")).toHaveText("等待请求");
  await expect(page.locator("#copy-button")).toBeDisabled();
  await expect(page.getByLabel("真实 Placement ID", { exact: true })).toBeVisible();
  await expect(page.locator("#mode-note")).toContainText("真实API模式");
  expect(await page.locator("#mode-indicator").evaluate(node => node.getBoundingClientRect().width)).toBeGreaterThan(40);
});

test("switching mode invalidates a late simulated response", async ({ page }) => {
  await page.clock.install();
  await page.goto("/index.html");
  await page.getByRole("button", { name: /发送广告请求/ }).click();
  await page.getByRole("button", { name: "连接 API", exact: true }).click();
  await page.clock.runFor(700);
  await expect(page.locator("#result-badge")).toHaveText("等待请求");
  await expect(page.locator("#copy-button")).toBeDisabled();
});

test("live Portal defaults to an active published placement and preserves edits", async ({ page }) => {
  const id = "018f7a3b2c9d7e1fa3b4c5d6e7f89005";
  const match = { id, status: "active", version: 1, published_version: 1, width: 728, height: 90, allowed_origins: ["https://publisher.test", "http://127.0.0.1:18083"] };
  const other = "a".repeat(32);
  await page.route("**/api/ssp/admin/v1/placements", route => route.fulfill({ json: [
    { ...match, id: other, allowed_origins: ["https://publisher.test"] },
    { ...match, id: other, version: 2 },
    { ...match, id: other, published_version: 0 }, { ...match, id: other, width: 300 },
    { ...match, id: other, allowed_origins: ["https://other.test"] }, match
  ] }));
  await page.goto("/index.html");
  await page.locator('[data-mode="live"]').click();
  const input = page.getByLabel("真实 Placement ID", { exact: true });
  await expect(input).toHaveValue(id);
  await input.fill(other);
  await page.locator('[data-mode="simulate"]').click();
  await page.locator('[data-mode="live"]').click();
  await expect(input).toHaveValue(other);
});

test("live Portal rejects demo identifiers before sending any request", async ({ page }) => {
  let calls = 0;
  await page.route("http://127.0.0.1:8080/**", route => { calls++; return route.abort(); });
  await page.goto("/index.html");
  await page.getByRole("button", { name: "连接 API", exact: true }).click();
  await expect(page.getByLabel("SSP Sandbox 地址", { exact: true })).toHaveValue("http://127.0.0.1:8080");
  await page.getByLabel("真实 Placement ID", { exact: true }).fill("plc_demo_leaderboard");
  await page.getByRole("button", { name: /发送广告请求/ }).click();
  await expect(page.locator("#error-message")).toContainText("32位小写十六进制");
  expect(calls).toBe(0);
});

test("live Portal uses explicitly supplied placement and reports its real source", async ({ page }) => {
  const placement = "018f7a3b2c9d7e1fa3b4c5d6e7f89005";
  let body;
  await page.route("http://127.0.0.1:8080/**", route => {
    if (route.request().method() === "POST") body = route.request().postDataJSON();
    return route.fulfill({ status: 200, headers: { "Access-Control-Allow-Origin": "*", "Access-Control-Allow-Methods": "POST, OPTIONS", "Access-Control-Allow-Headers": "Content-Type" }, json: { status: "no_fill", diagnostics: { outcome: "no_bid" } } });
  });
  await page.goto(`/index.html?placement=${placement}&width=728&height=90&origin=https%3A%2F%2Fpublisher.test`);
  expect(body).toBeUndefined();
  await expect(page.getByLabel("SSP Sandbox 地址", { exact: true })).toHaveValue("http://127.0.0.1:8080");
  await page.getByRole("button", { name: /发送广告请求/ }).click();
  await expect(page.locator("#result-badge")).toContainText("真实API");
  expect(body.placement_id).toBe(placement);
  expect(body.slot.id).toBe("portal-live");
});

for (const [view, service, path] of [["payable", "ssp", "publisher-payable"], ["outbox", "ssp", "billable-outbox"], ["spend", "dsp", "spend-ledger"]]) {
  test(`read-only ${view} renders only its selected API and locally filters event references`, async ({ page }) => {
    const calls = [];
    await page.route("**/api/**", route => {
      calls.push({ method: route.request().method(), url: route.request().url(), auth: route.request().headers().authorization });
      return route.fulfill({ json: [{ source_event_id: "fixture-event-1", source_event_key: "fixture-event-1", amount_micros: 4200, currency: "USD", entry_type: "charge", status: "delivered", attempt_count: 1 }] });
    });
    await page.goto(`/ledger.html?view=${view}&endpoint=http://ignored.invalid`);
    await expect(page.getByRole("table")).toContainText("fixture-event-1");
    await expect(page.getByRole("table")).toContainText("4200");
    expect(calls).toHaveLength(1);
    expect(calls[0].method).toBe("GET");
    expect(calls[0].auth).toBeUndefined();
    expect(new URL(calls[0].url).pathname).toBe(`/api/${service}/admin/v1/${path}`);
    await page.getByLabel("当前结果中的事件引用", { exact: true }).fill("no-match");
    await expect(page.getByRole("status")).toContainText("当前筛选 0 条");
    expect(calls).toHaveLength(1);
  });
}

test("ledger forbidden response shows no stale or invented balance", async ({ page }) => {
  let status = 200;
  await page.route("**/api/**", route => route.fulfill({ status, json: status === 200 ? [{ source_event_id: "old-event", amount_micros: 4200 }] : { code: "forbidden", message: "只读查询权限不足" } }));
  await page.goto("/ledger.html?view=spend");
  await expect(page.getByRole("table")).toContainText("old-event");
  status = 403;
  await page.getByRole("button", { name: "刷新记录", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("HTTP 403");
  await expect(page.getByText("old-event", { exact: true })).toHaveCount(0);
  await expect(page.getByRole("status")).toContainText("查询未完成");
});

test("live demo cases select published placements and update dimensions without sending", async ({ page }) => {
  const item = { status: "active", version: 1, published_version: 1, width: 728, height: 90,
    allowed_origins: ["https://publisher.test", "http://127.0.0.1:18083"] };
  const requests = [];
  await page.route("**/sdk/v1/**", route => { requests.push(route.request()); return route.abort(); });
  await page.route("**/api/ssp/admin/v1/placements", route => route.fulfill({ json: [
    { ...item, name: "demo 03 底价", id: "3".repeat(32) },
    { ...item, name: "demo 02 矩形", id: "2".repeat(32), width: 300, height: 250 },
    { ...item, name: "demo 01 横幅", id: "1".repeat(32) },
    { ...item, name: "demo 05 草稿", id: "5".repeat(32), published_version: 0 }
  ] }));
  await page.goto("/?mode=live");
  const cases = page.getByLabel("投放示例");
  await expect(cases).toHaveValue("1".repeat(32));
  await expect(cases.locator("option")).toHaveCount(4);
  await cases.selectOption("2".repeat(32));
  await expect(page.locator("#live-placement")).toHaveValue("2".repeat(32));
  await expect(page.locator("#size-label")).toHaveText("300 × 250 px");
  await page.locator("#width").fill("301");
  await expect(cases).toHaveValue("");
  expect(requests).toHaveLength(0);
});
