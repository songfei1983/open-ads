import { test, expect } from "@playwright/test";
import { audit } from "../ui/audit.mjs";
const provider = {
  id: "demo-media",
  display_name: "示例媒体",
  namespace: "demo-site",
  status: "active",
  version: 1,
  license_version: "lic-v1",
};
const segment = {
  id: "demo-sports",
  name: "体育爱好者",
  provider_id: provider.id,
  version: 1,
  status: "active",
};
const jobs = ["importing", "verified", "published", "failed"].map(
  (status, i) => ({
    snapshot_id: "batch-0" + (4 - i),
    source_version: "demo-feed-v" + (4 - i),
    status,
    provider_id: provider.id,
    namespace: provider.namespace,
    stored_rows: i === 0 ? 310 : 1200,
    expected_rows: 1200,
    duplicate_rows: i === 3 ? 130 : 0,
    created_at: "2026-11-0" + (4 - i),
  }),
);
const button = (p, name) => p.getByRole("button", { name, exact: true });
async function setup(page, tab = "snapshots", denied = "") {
  const writes = [];
  const responses = {
    providers: [provider],
    namespaces: [{ id: provider.namespace }],
    segments: [segment],
    snapshots: jobs,
    publications: [
      {
        snapshot_id: jobs[2].snapshot_id,
        provider_id: provider.id,
        namespace: provider.namespace,
      },
    ],
    "identity-revocations": [],
    "retention:policy": {
      membership_retention_hours: 720,
      event_retention_hours: 720,
      physical_delete_sla_hours: 120,
      physical_delete_grace_hours: 12,
      membership_retention_ceiling: "92 days",
      event_retention_ceiling: "365 days",
      physical_delete_sla_ceiling: "30 days",
    },
  };
  await page.route("**/api/dmp/**", (route) => {
    const req = route.request(),
      key = new URL(req.url()).pathname.split("/").pop();
    if (req.method() !== "GET") writes.push(key);
    if (key === denied)
      return route.fulfill({
        status: 403,
        json: { message: "internal-test-detail" },
      });
    if (req.method() === "GET")
      return route.fulfill({ json: responses[key] ?? [] });
    if (key === "snapshots")
      return route.fulfill({ json: { snapshot_id: "batch-new" } });
    return route.fulfill({ status: 503, json: {} });
  });
  await page.goto("/ui/dmp#" + tab);
  return writes;
}
for (const width of [1440, 390])
  test("DMP snapshots " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 960 });
    await setup(page);
    await expect(page.getByText("当前服务", { exact: true })).toBeVisible();
    await expect(button(page, "发布")).toHaveCount(1);
    await expect(
      page.getByRole("row").filter({ hasText: "当前服务" }).getByText("删除"),
    ).toHaveCount(0);
    await audit(page);
    await expect(page).toHaveScreenshot("dmp-" + width + ".png", {
      fullPage: true,
      maxDiffPixelRatio: 0.001,
    });
    await button(page, "新建导入").click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await audit(page);
  });
test("rejected raw input stays local and a partial import does not publish", async ({
  page,
}) => {
  const writes = await setup(page);
  await button(page, "新建导入").click();
  const d = page.getByRole("dialog");
  await d.getByLabel("提供方与命名空间").selectOption(provider.id);
  await d.getByLabel("来源版本").fill("demo");
  const input = d.getByLabel("成员行（JSON 数组）");
  const row = {
    subject_token: "a".repeat(64),
    subject_key_version: 1,
    segment_ids: [segment.id],
  };
  await input.fill(JSON.stringify([{ ...row, email: "ignored@example.test" }]));
  await button(d, "导入并校验").click();
  await expect(d.getByRole("alert")).toContainText("有效成员");
  expect(writes).toEqual([]);
  await input.fill(JSON.stringify([row]));
  await button(d, "导入并校验").click();
  await expect(page.locator("#console-toast")).toContainText("成员写入未确认");
  expect(writes).toEqual(["snapshots", "rows"]);
});
test("forbidden snapshot data is isolated from provider administration", async ({
  page,
}) => {
  await setup(page, "snapshots", "snapshots");
  await expect(page.getByText(/权限不足/)).toBeVisible();
  await expect(page.locator("body")).not.toContainText("internal-test-detail");
  await expect(button(page, "新建导入")).toHaveCount(0);
  await page.locator('a[href="#providers"]').click();
  await expect(page.getByRole("table")).toContainText(provider.id);
});
test("raw identity cannot be revoked", async ({ page }) => {
  const writes = await setup(page, "revocations");
  await button(page, "登记撤回").click();
  const d = page.getByRole("dialog");
  await d.getByLabel("Namespace").selectOption(provider.namespace);
  await d.getByLabel("伪名标识").fill("person@example.test");
  await button(d, "确认撤回").click();
  await expect(d.getByRole("alert")).toContainText("64 位");
  expect(writes).toEqual([]);
});
test("maintenance denied leaves policy readable and sweep requires confirmation", async ({
  page,
}) => {
  const writes = await setup(page, "retention", "duplicate-versions");
  await expect(page.getByText(/巡检不可用/)).toBeVisible();
  await expect(button(page, "清理重复版本")).toHaveCount(0);
  await button(page, "执行保留策略").click();
  await button(page.getByRole("dialog"), "取消").click();
  expect(writes).toEqual([]);
});
