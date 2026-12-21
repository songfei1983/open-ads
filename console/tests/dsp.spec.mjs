import { test, expect } from "@playwright/test";
import { audit } from "../ui/audit.mjs";
const id = "a".repeat(32);
const row = {
  id,
  version: 2,
  status: "active",
  advertiser_id: "b".repeat(32),
  starts_at: "2026-01-01T00:00:00Z",
  publish_status: "draft",
};
async function mock(page, hash = "campaigns", code = 409) {
  const api = {
    status: {
      manifest_version: 12,
      loaded_snapshot_version: "12",
      outbox_pending_count: 0,
    },
    advertisers: [
      { id: row.advertiser_id, status: "active", default_currency: "USD" },
    ],
    campaigns: [
      row,
      { ...row, id: "c".repeat(32), publish_status: "published" },
    ],
    budgets: [
      {
        line_item_id: id,
        budget_scope: "daily",
        period_start: "2026-01-01",
        currency: "USD",
        budget_limit_micros: 100000000,
        spent_micros: 4200,
        leased_micros: 1000000,
        grace_held_micros: 400000,
        available_micros: 98995800,
        status: "healthy",
      },
    ],
  };
  await page.route("**/api/dsp/**", (route) => {
    const req = route.request(),
      path = new URL(req.url()).pathname.split("/admin/v1/")[1];
    if (req.method() === "GET") return route.fulfill({ json: api[path] ?? [] });
    return route.fulfill({ status: code, json: {} });
  });
  await page.goto("/ui/dsp#" + hash);
  await expect(page.locator(".manifest-chip")).toContainText("manifest v12");
}
const button = (p, name) => p.getByRole("button", { name, exact: true });
for (const width of [1440, 390])
  test("DSP campaigns " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 960 });
    await mock(page);
    await audit(page);
    await expect(page).toHaveScreenshot("dsp-" + width + ".png", {
      fullPage: true,
      maxDiffPixelRatio: 0.001,
    });
    await button(page, "新建 Campaign").click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await audit(page);
  });
test("draft conflict preserves changes and warns before exit", async ({
  page,
}) => {
  await mock(page);
  await button(page, "编辑").first().click();
  const d = page.getByRole("dialog");
  await d.getByLabel("状态", { exact: true }).selectOption("paused");
  await button(d, "保存草稿").click();
  await expect(d).toContainText("版本冲突");
  await page.keyboard.press("Escape");
  await button(d, "继续编辑").click();
  await expect(d.getByLabel("状态", { exact: true })).toHaveValue("paused");
});
test("failed publish keeps dialog without confirmation", async ({ page }) => {
  await mock(page, "campaigns", 503);
  await button(page, "发布 " + id).click();
  await button(page, "确认发布 v2").click();
  await expect(page.getByRole("dialog")).toContainText("服务不可用");
  await expect(page.locator("#console-toast")).toBeEmpty();
});
test("budget preserves micros and available lease balance", async ({
  page,
}) => {
  await mock(page, "budgets");
  const table = page.getByRole("table");
  await expect(table).toContainText("0.0042 USD");
  await expect(table).toContainText("98.9958 USD");
  await expect(table).toContainText("0.4 USD");
});
