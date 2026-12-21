import { test, expect } from "@playwright/test";
// Retain the unbundled developer console regression suite.
test.use({ baseURL: "http://127.0.0.1:18083" });

for (const current of [false, true]) {
  test(`DSP publication requires this resource's config and refreshes its row (${current})`, async ({ page }) => {
    let submitted = false;
    await page.route("**/api/dsp/**", route => {
      const request = route.request(), resource = new URL(request.url()).pathname.split("/").at(-1);
      if (request.method() === "POST") { submitted = true; return route.fulfill({ status: 202, json: { config_version: "new-config" } }); }
      if (resource === "status") return route.fulfill({ json: { manifest_version: 2, loaded_snapshot_version: "2", outbox_pending_count: 0 } });
      if (resource === "campaigns") return route.fulfill({ json: [{ id: "campaign-fixture", status: "active", version: 1, publish_status: submitted && current ? "published" : "draft", config_version: submitted && current ? "new-config" : "old-config" }] });
      return route.fulfill({ json: [] });
    });
    await page.goto("/dsp.html#campaigns");
    await page.getByRole("button", { name: /^发布 / }).click();
    await page.getByRole("dialog").getByRole("button", { name: "确认发布 v1", exact: true }).click();
    if (current) {
      await expect(page.locator("#console-toast")).toContainText("发布已确认");
      await expect(page.getByRole("row").filter({ hasText: "campaign-fixture" })).toContainText("已发布");
    } else {
      await expect(page.locator("#console-toast")).toContainText("本次配置发布或 bidder 加载尚未确认", { timeout: 17_000 });
      await expect(page.getByRole("row").filter({ hasText: "campaign-fixture" })).toContainText("草稿");
    }
  });
}

for (const service of ["ssp", "dmp"]) {
  test(`${service} waits for initial configuration before enabling create`, async ({ page }) => {
    let finish;
    const gate = new Promise(resolve => { finish = resolve; });
    await page.route(`**/api/${service}/**`, async route => { await gate; await route.fulfill({ json: [] }); });
    await page.goto(`/${service}.html#${service === "ssp" ? "placements" : "providers"}`);
    await expect(page.locator("#main-content .button-primary:enabled")).toHaveCount(0);
    finish();
    await expect(page.getByRole("button", { name: /新建/ })).toBeEnabled();
  });
}

test("SSP placement permits a fractional CPM and submits it in micro-units", async ({ page }) => {
  let body;
  await page.route("**/api/ssp/**", route => {
    if (route.request().method() === "POST") {
      body = route.request().postDataJSON();
      return route.fulfill({ status: 400, json: { message: "测试已收到" } });
    }
    return route.fulfill({ json: [{ id: "fixture", name: "Fixture" }] });
  });
  await page.goto("/ssp.html#placements");
  await page.getByRole("button", { name: "新建 Placement", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("名称", { exact: true }).fill("I10 fractional floor");
  await dialog.getByRole("button", { name: "创建", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText("测试已收到");
  expect(body.floor_cpm_micros).toBe(1_200_000);
});

test("SSP policy create opens the policy form and writes its API resource", async ({ page }) => {
  let path;
  await ssp(page, route => { path = new URL(route.request().url()).pathname; return route.fulfill({ status: 400, json: { message: "校验失败" } }); });
  await page.goto("/ssp.html#policies");
  await page.getByRole("button", { name: "新建策略", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("名称", { exact: true }).fill("I10 policy");
  await dialog.getByRole("button", { name: /创建/ }).click();
  await expect(dialog.getByRole("alert")).toContainText("HTTP 400");
  expect(path).toBe("/api/ssp/admin/v1/auction-policies");
});

for (const [resource, label] of [["providers", "Provider ID"], ["segments", "Segment ID"]]) {
  test(`DMP ${resource} rejected create retains visible error and editable form`, async ({ page }) => {
    await page.route("**/api/dmp/**", route => {
      if (route.request().method() === "POST") return route.fulfill({ status: 409, json: { message: "版本已变化" } });
      return route.fulfill({ json: [] });
    });
    await page.goto(`/dmp.html#${resource}`);
    await page.getByRole("button", { name: /新建/ }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel(label, { exact: true }).fill("i10-fixture");
    await dialog.getByRole("button", { name: /创建/ }).click();
    await expect(dialog.getByRole("alert")).toContainText("HTTP 409");
    await expect(dialog.getByRole("button", { name: /创建/ })).toBeEnabled();
  });
}

// These are UI behavior tests with API substitutes, not real-service acceptance.
test.beforeEach(async ({ page }) => {
  await page.route("https://fonts.googleapis.com/**", route => route.abort());
  await page.route("https://fonts.gstatic.com/**", route => route.abort());
});

async function ssp(page, post) {
  await page.route("**/api/ssp/**", async route => {
    if (route.request().method() === "POST") return post(route);
    return route.fulfill({ json: [] });
  });
}

for (const status of [400, 403, 409]) {
  test(`SSP rejected create (${status}) keeps editable dialog and safe API error`, async ({ page }) => {
    let writes = 0;
    await ssp(page, route => { writes++; return route.fulfill({ status, json: { code: status === 409 ? "version_conflict" : "invalid_request", message: "请修改后重试" } }); });
    await page.goto("/ssp.html#publishers");
    await page.getByRole("button", { name: /新建/ }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("名称", { exact: true }).fill("I10 publisher");
    await dialog.getByRole("button", { name: /创建/ }).click();
    await expect(dialog.getByRole("alert")).toContainText(`HTTP ${status}`);
    await expect(dialog.getByRole("alert")).toContainText("请修改后重试");
    await expect(dialog.getByRole("button", { name: /创建/ })).toBeEnabled();
    expect(writes).toBe(1);
  });
}

test("SSP form rejects a second submit while its write is pending", async ({ page }) => {
  let writes = 0;
  let finish;
  const gate = new Promise(resolve => { finish = resolve; });
  await ssp(page, async route => { writes++; await gate; return route.fulfill({ status: 400, json: { message: "请重试" } }); });
  await page.goto("/ssp.html#publishers");
  await page.getByRole("button", { name: /新建/ }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("名称", { exact: true }).fill("I10 publisher");
  await dialog.getByRole("button", { name: /创建/ }).click();
  await expect.poll(() => writes).toBe(1);
  await dialog.locator("form").evaluate(form => form.requestSubmit());
  await expect(dialog.getByRole("button", { name: /创建/ })).toBeDisabled();
  expect(writes).toBe(1);
  finish();
  await expect(dialog.getByRole("alert")).toBeVisible();
});

test("SSP publish requires confirmation and retains a conflict without claiming success", async ({ page }) => {
  let writes = 0;
  await page.route("**/api/ssp/**", route => {
    if (route.request().method() === "POST") { writes++; return route.fulfill({ status: 409, json: { code: "version_conflict", message: "草稿版本已变化" } }); }
    return route.fulfill({ json: route.request().url().endsWith("/publishers") ? [{ id: "fixture", name: "I10 publisher", version: 2, published_version: 1, status: "active" }] : [] });
  });
  await page.goto("/ssp.html#publishers");
  await page.getByRole("button", { name: "发布", exact: true }).click();
  expect(writes).toBe(0);
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("草稿 v2");
  await dialog.getByRole("button", { name: "确认发布 v2", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText("HTTP 409");
  await expect(dialog.getByRole("alert")).toContainText("草稿版本已变化");
  expect(writes).toBe(1);
});

for (const service of ["ssp", "dsp", "dmp"]) {
  test(`${service} unauthorized or disconnected service never becomes demo success`, async ({ page }) => {
    await page.route(`**/api/${service}/**`, route => route.fulfill({ status: 401, json: { code: "unauthenticated", message: "测试凭据不可用" } }));
    await page.goto(`/${service}.html`);
    await expect(page.locator("#main-content")).toContainText("HTTP 401");
    await expect(page.getByText("Autumn Collection", { exact: true })).toHaveCount(0);
    for (const button of await page.locator("#main-content .button-primary").all()) await expect(button).toBeDisabled();
  });
}

test("DMP provider form with no namespace remains accessible without a script crash", async ({ page }) => {
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.route("**/api/dmp/**", route => route.fulfill({ json: [] }));
  await page.goto("/dmp.html#providers");
  await page.getByRole("button", { name: /新建/ }).click();
  await expect(page.getByRole("dialog").getByLabel("Provider ID", { exact: true })).toBeVisible();
  expect(errors).toEqual([]);
});

for (const service of ["ssp", "dsp", "dmp"]) {
  test(`${service} network failure reports unavailable without fabricated data`, async ({ page }) => {
    await page.route(`**/api/${service}/**`, route => route.abort());
    await page.goto(`/${service}.html`);
    await expect(page.locator("#main-content")).toContainText(/不可达|不可用/);
    await expect(page.getByText("Autumn Collection", { exact: true })).toHaveCount(0);
  });
}

test("SSP old ready instance cannot confirm a newer submitted config", async ({ page }) => {
  let submitted = false;
  await page.route("**/api/ssp/**", route => {
    const request = route.request();
    if (request.method() === "POST") { submitted = true; return route.fulfill({ status: 202, json: { config_version: "00000000000000000003" } }); }
    if (request.url().endsWith("/publishers")) return route.fulfill({ json: [{ id: "fixture", name: "I10 publisher", version: 2, published_version: submitted ? 2 : 1, status: "active" }] });
    if (request.url().endsWith("/instances")) return route.fulfill({ json: [{ ready: true, stale: false, observed_version: "00000000000000000002" }] });
    return route.fulfill({ json: [] });
  });
  await page.goto("/ssp.html#publishers");
  await page.getByRole("button", { name: "发布", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "确认发布 v2", exact: true }).click();
  await expect(page.getByText("发布已提交，实例同步尚未确认；请查看配置发布与实例状态，勿重复发布", { exact: true })).toBeVisible({ timeout: 10_000 });
});
