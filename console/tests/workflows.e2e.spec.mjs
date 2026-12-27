import { test, expect } from "@playwright/test";
import { randomBytes } from "node:crypto";
import fs from "node:fs";
import path from "node:path";

// This suite never fulfills API requests: all business responses are real.
const fixture = process.env.CONSOLE_REAL_FIXTURE ? JSON.parse(fs.readFileSync(process.env.CONSOLE_REAL_FIXTURE, "utf8")) : null;
const evidence = process.env.CONSOLE_E2E_OUTPUT;
const picture = (page, name) => page.screenshot({ path: path.join(evidence, `${name}.png`), fullPage: true });

function verified(...ids) {
  for (const id of ids) fs.writeFileSync(path.join(evidence, `scenario-${id}.ok`), "passed\n");
}

test.beforeEach(async ({ context }) => {
  await context.route("**/*", route => {
    const url = new URL(route.request().url());
    return ["127.0.0.1", "localhost"].includes(url.hostname) ? route.continue() : route.abort();
  });
});

async function records(request, source) {
  const response = await request.get(`/api/${source}/admin/v1/${source === "ssp" ? "publisher-payable" : "spend-ledger"}?limit=200`);
  expect(response.ok()).toBeTruthy();
  const body = await response.json();
  expect(Array.isArray(body)).toBeTruthy();
  return body;
}

test("SSP UI draft -> explicit publish -> real SDK impression -> both ledgers", async ({ page, request }) => {
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  const beforeSSP = await records(request, "ssp");
  const beforeDSP = await records(request, "dsp");
  const name = `I10 UI Leaderboard ${fixture.label}`;
  await page.goto("/ui/overview");
  await expect(page.getByRole("heading", { name: "投放总览" })).toBeVisible();
  // Local analytics snapshots are deliberately excluded from release archives.
  await expect(page.getByRole("alert")).toContainText("make analytics");
  await picture(page, "00-react-overview");
  await page.getByRole("link", { name: "投放效果", exact: true }).click();
  await expect(page).toHaveURL(/\/ui\/performance$/);
  await expect(page.getByRole("alert")).toContainText("make analytics");
  await expect(page.getByRole("table")).toHaveCount(0);
  await page.getByRole("link", { name: "SSP 供给" }).click();
  await page.locator('a[href="#placements"]').click();
  await page.getByRole("button", { name: "新建 Placement", exact: true }).click();
  await expect(page).toHaveURL(/\/ui\/ssp#placements$/);
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("名称", { exact: true }).fill(name);
  await dialog.getByLabel("隐私策略", { exact: true }).selectOption("no_identity");
  await dialog.getByLabel("允许的页面 Origin（逗号分隔）", { exact: true }).fill(`${fixture.origin}, http://127.0.0.1:8083, http://127.0.0.1:28083`);
  await picture(page, "01-placement-form");
  await dialog.getByRole("button", { name: "创建", exact: true }).click();
  await expect(dialog).not.toBeVisible();
  let row = page.getByRole("row").filter({ hasText: name });
  await expect(row).toBeVisible();
  await row.getByRole("button", { name: "发布", exact: true }).click();
  await expect(dialog).toContainText("草稿 v1");
  await dialog.getByRole("button", { name: "确认发布 v1", exact: true }).click();
  await expect(page.locator("#console-toast")).toContainText("加载至本次版本", { timeout: 20_000 });
  await picture(page, "02-placement-published");
  row = page.getByRole("row").filter({ hasText: name });
  await row.getByRole("link", { name: `测试投放 ${name}`, exact: true }).click();
  await expect(page).toHaveURL(/\/ui\/test\?/);
  await expect(page.getByLabel("页面 Origin", { exact: true })).toHaveValue(fixture.origin);
  await expect(page.getByLabel("真实 Placement ID", { exact: true })).toHaveValue(/^[0-9a-f]{32}$/);
  await page.getByLabel("SSP Sandbox 地址", { exact: true }).fill("http://127.0.0.1:8080");
  await expect(page.locator("#consent")).not.toBeChecked();
  const endpoint = "http://127.0.0.1:8080/sdk/v1/impressions";
  await page.route(endpoint, async route => {
    if (route.request().method() === "POST") {
      fs.writeFileSync(path.join(evidence, "impression-ready"), "");
      await expect.poll(() => fs.existsSync(path.join(evidence, "dsp-paused")), { timeout: 10000 }).toBe(true);
    }
    await route.continue();
  });
  const impression = page.waitForRequest(req =>
    req.method() === "POST" && new URL(req.url()).pathname === "/sdk/v1/impressions");
  await page.getByRole("button", { name: /发送广告请求/ }).click();
  await expect(page.locator("#result-badge")).toContainText("真实API · 广告已填充");
  await page.locator("#render-frame").scrollIntoViewIfNeeded();
  await expect.poll(async () => (await records(request, "ssp")).length, { timeout: 20_000 }).toBe(beforeSSP.length + 1);
  const payable = (await records(request, "ssp")).find(row =>
    !beforeSSP.some(old => old.entry_id === row.entry_id));
  const eventStatus = async () => {
    const result = await request.get("/api/ssp/admin/v1/billable-outbox?limit=200");
    expect(result.status()).toBe(200);
    return (await result.json()).find(row => row.event_id === payable.source_event_id);
  };
  await expect.poll(async () => {
    const row = await eventStatus();
    return row?.status === "pending" && row.attempt_count >= 1 && Boolean(row.last_error);
  }, { timeout: 12000, intervals: [100, 200] }).toBe(true);
  fs.writeFileSync(path.join(evidence, "retry-recorded"), "");
  await expect.poll(async () => (await records(request, "dsp")).length, { timeout: 20_000 }).toBe(beforeDSP.length + 1);
  const afterSSP = await records(request, "ssp");
  const afterDSP = await records(request, "dsp");
  const added = (before, after) => after.filter(row => !before.some(old => old.entry_id === row.entry_id));
  const ssp = added(beforeSSP, afterSSP), dsp = added(beforeDSP, afterDSP);
  expect(ssp).toHaveLength(1); expect(dsp).toHaveLength(1);
  expect(ssp[0].amount_micros).toBe(4200); expect(dsp[0].amount_micros).toBe(4200);
  expect(ssp[0].currency).toBe("USD"); expect(dsp[0].currency).toBe("USD");
  const original = await impression;
  expect(original.url()).toBe(endpoint);
  // Never include the event token in screenshots or the result summary.
  const replay = () => request.post(endpoint, { data: original.postDataBuffer() });
  for (const duplicate of await Promise.all([replay(), replay()])) {
    expect(duplicate.status()).toBe(200);
    expect(await duplicate.json()).toEqual({ status: "duplicate" });
  }
  const rejected = await request.post(endpoint, { data: { event_token: "invalid" } });
  expect(rejected.status()).toBe(400);
  expect(await rejected.json()).toEqual({ status: "rejected" });
  await picture(page, "03-real-filled");
  await page.setViewportSize({ width: 390, height: 844 });
  await picture(page, "04-mobile-portal");
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBeTruthy();
  await page.setViewportSize({ width: 1440, height: 1000 });
  for (const [view, entry] of [["payable", ssp[0]], ["spend", dsp[0]]]) {
    await page.goto(`/ui/ledger?view=${view}`);
    const posting = page.getByRole("row").filter({ hasText: entry.source_event_id || entry.source_event_key });
    await expect(posting).toContainText("4200 微单位");
    await expect(posting).toContainText("0.0042 USD");
    await picture(page, `05-ledger-${view}`);
  }
  await expect.poll(async () => {
    const response = await request.get("/api/ssp/admin/v1/billable-outbox?limit=200");
    expect(response.ok()).toBeTruthy();
    const rows = await response.json();
    return rows.length > 0 && rows.every(row => row.status === "delivered");
  }, { timeout: 30_000 }).toBeTruthy();
  await page.goto("/ui/ledger?view=outbox");
  const delivered = page.getByRole("row").filter({ hasText: "delivered" });
  await expect(delivered.first()).toBeVisible();
  await picture(page, "06-outbox-delivered");
  expect(ssp[0].source_event_id).toBe(dsp[0].source_event_id);
  await page.getByLabel("当前结果中的事件引用").fill(ssp[0].source_event_id);
  await delivered.getByRole("button", { name: "详情" }).click();
  await page.getByRole("button", { name: "查DSP 消耗账本" }).click();
  await expect(page.getByLabel("当前结果中的事件引用")).toHaveValue(ssp[0].source_event_id);
  await expect(page.getByRole("table")).toContainText("0.0042 USD");
  expect(await records(request, "ssp")).toEqual(afterSSP);
  expect(await records(request, "dsp")).toEqual(afterDSP);
  fs.writeFileSync(path.join(evidence, "ledger-check.json"), JSON.stringify({ ssp_added: ssp.length, dsp_added: dsp.length, amount_micros: 4200, currency: "USD", outbox_delivered: true }));
  expect(errors).toEqual([]);
  fs.writeFileSync(path.join(evidence, "booking.json"), JSON.stringify({
    ssp: ssp[0].entry_id, dsp: dsp[0].entry_id,
  }));
  const recovered = await eventStatus();
  expect(recovered.status).toBe("delivered");
  expect(recovered.attempt_count).toBeGreaterThanOrEqual(2);
  verified(1, 2, 3, 7, 8, 12);
});

test("DSP UI creates and publishes a real campaign; all read menus render", async ({ page, request }) => {
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.goto("/ui/dsp#campaigns");
  await page.getByRole("button", { name: /新建 Campaign/ }).click();
  const dialog = page.getByRole("dialog");
  const options = await dialog.getByLabel("Advertiser", { exact: true }).locator("option").evaluateAll(nodes => nodes.map(node => node.value).filter(Boolean));
  expect(options.length).toBeGreaterThan(0);
  await dialog.getByLabel("Advertiser", { exact: true }).selectOption(options[0]);
  const created = page.waitForResponse(response => response.request().method() === "POST" && new URL(response.url()).pathname === "/api/dsp/admin/v1/campaigns");
  await dialog.getByRole("button", { name: "创建 Campaign", exact: true }).click();
  const response = await created;
  expect(response.status()).toBe(201);
  const campaign = await response.json();
  await expect(dialog).not.toBeVisible();
  // Time-ordered IDs can share their prefix; use the full ID shown in the row.
  const row = page.getByRole("row").filter({ hasText: campaign.id });
  await expect(row).toHaveCount(1);
  await row.getByRole("button", { name: /^发布 / }).click();
  await dialog.getByRole("button", { name: "确认发布 v1", exact: true }).click();
  await expect(page.locator("#console-toast")).toContainText("发布已确认", { timeout: 20_000 });
  await expect(row).toContainText("已发布");
  const campaigns = async () => {
    const result = await request.get("/api/dsp/admin/v1/campaigns");
    expect(result.status()).toBe(200);
    return result.json();
  };
  const published = await campaigns();
  const denied = await request.post("http://127.0.0.1:8081/admin/v1/campaigns", {
    data: { advertiser_id: options[0], starts_at: new Date().toISOString(), status: "active" },
  });
  expect(denied.status()).toBe(401);
  expect((await denied.json()).code).toBe("unauthenticated");
  const conflict = await request.post(`/api/dsp/admin/v1/campaigns/${campaign.id}/publish`, {
    data: { version: campaign.version + 1 },
  });
  expect(conflict.status()).toBe(409);
  expect((await conflict.json()).code).toBe("version_conflict");
  expect(await campaigns()).toEqual(published);
  await picture(page, "07-dsp-campaign-published");
  for (const [menu, heading] of [
    ["dashboard", "投放总览"], ["line-items", "投放单元"],
    ["creatives", "广告素材"], ["budgets", "预算与租约"], ["quarantine", "账务隔离"],
  ]) {
    await page.goto(`/ui/dsp#${menu}`);
    await expect(page.locator(".manifest-chip")).toContainText("manifest v");
    await expect(page.locator(".ssp-heading").getByRole("heading", { name: heading, level: 2 })).toBeVisible();
  }
  expect(errors).toEqual([]);
  verified(4, 9, 10);
});

test("DMP creates definitions, verifies and publishes a snapshot, then revokes a synthetic subject", async ({ page, request }) => {
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  const provider = `i10-provider-${fixture.label}`, segment = `i10-segment-${fixture.label}`;
  await page.goto("/ui/dmp#providers");
  await page.getByRole("button", { name: /新建/ }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Provider ID", { exact: true }).fill(provider);
  await dialog.getByLabel("显示名", { exact: true }).fill("I10 Browser Provider");
  await dialog.getByLabel("Namespace", { exact: true }).selectOption(fixture.namespace);
  await dialog.getByRole("button", { name: "创建 Provider", exact: true }).click();
  await expect(dialog).not.toBeVisible();
  await expect(page.getByRole("table")).toContainText(provider);
  await page.goto("/ui/dmp#segments");
  await page.getByRole("button", { name: /新建/ }).click();
  await dialog.getByLabel("Segment ID", { exact: true }).fill(segment);
  await dialog.getByLabel("名称", { exact: true }).fill("I10 Browser Segment");
  await dialog.getByLabel("Provider", { exact: true }).selectOption(provider);
  await dialog.getByRole("button", { name: "创建 Segment", exact: true }).click();
  await expect(dialog).not.toBeVisible();
  await expect(page.getByRole("table")).toContainText(segment);
  await picture(page, "08-dmp-segment-created");
  const token = randomBytes(32).toString("hex");
  await page.goto("/ui/dmp#snapshots");
  await page.getByRole("button", { name: "新建导入" }).click();
  await dialog.getByLabel("提供方与命名空间").selectOption(provider);
  await dialog.getByLabel("来源版本").fill("feed-" + fixture.label);
  await dialog.getByLabel("成员行（JSON 数组）").fill(JSON.stringify([
    { subject_token: token, subject_key_version: 1, segment_ids: [segment] },
  ]));
  await dialog.getByRole("button", { name: "导入并校验" }).click();
  const job = page.getByRole("row").filter({ hasText: provider });
  await expect(job).toContainText("已校验", { timeout: 15000 });
  await job.getByRole("button", { name: "发布" }).click();
  await dialog.getByRole("button", { name: "确认发布" }).click();
  await expect(job).toContainText("当前服务", { timeout: 15000 });
  await page.goto("/ui/dmp#overview");
  await expect(page.getByRole("table")).toContainText(provider);
  const publications = async () => {
    const response = await request.get("/api/dmp/internal/v1/publications");
    expect(response.status()).toBe(200);
    return (await response.json()).filter(row => row.provider_id === provider);
  };
  const serving = await publications();
  expect(serving).toHaveLength(1);
  const snapshots = "/api/dmp/internal/v1/snapshots";
  const invalid = await request.post(snapshots, { data: {
    provider_id: provider, namespace: fixture.namespace, schema_version: 1,
    source_version: "incomplete", expected_rows: 1,
  } });
  expect(invalid.status()).toBe(201);
  const pending = (await invalid.json()).snapshot_id;
  expect(pending).toBeTruthy();
  const verification = await request.post(`${snapshots}/${pending}/verify`);
  expect(verification.status()).toBe(422);
  expect((await verification.json()).code).toBe("verification_failed");
  const rejected = await request.post(`${snapshots}/${pending}/publish`);
  expect(rejected.status()).toBe(409);
  expect((await rejected.json()).code).toBe("invalid_state");
  expect(await publications()).toEqual(serving);
  verified(14);
  await page.goto("/ui/dmp#revocations");
  await page.getByRole("button", { name: "登记撤回" }).click();
  await dialog.getByLabel("Namespace").selectOption(fixture.namespace);
  await dialog.getByLabel("伪名标识").fill(token);
  const accepted = page.waitForResponse(r => r.url().endsWith("/identity:revoke") && r.request().method() === "POST");
  await dialog.getByRole("button", { name: "确认撤回" }).click();
  const response = await accepted;
  expect(response.status()).toBe(202);
  const receipt = await response.json();
  expect(receipt.revocation_id).toBeTruthy();
  await expect(page.getByRole("row").filter({ hasText: receipt.revocation_id })).toContainText("denied", { timeout: 15000 });
  await page.goto("/ui/dmp#retention");
  await expect(page.getByText("物理删除期限", { exact: true })).toBeVisible();
  expect(errors).toEqual([]);
  verified(5, 6);
});
