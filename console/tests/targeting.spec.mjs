import { test, expect } from "@playwright/test";
// Retain the unbundled developer console regression suite.
test.use({ baseURL: "http://127.0.0.1:18083" });

test("line item editor preserves audience IDs, exclusion and opt-in pacing", async ({page}) => {
  const ad = { id: "ad", version: 1, status: "active", format: "image/png", width_px: 300, height_px: 250 };
  const campaign = {id: "campaign", version: 1, status: "active"};
  const item = {id: "item", version: 1, campaign_id: campaign.id, creative_ids: [ad.id], status: "active",
    bid_cpm_micros: 4200000, daily_budget_micros: 100000000, lifetime_budget_micros: 1000000000, currency: "USD",
    targeting: {include_segments: ["demo-readers"], banner_sizes: [{w:300,h:250}]}};
  let saved;
  await page.route("https://**", r => r.abort());
  await page.route("**/api/dsp/**", r => {
    if (r.request().method() === "PUT") {
      saved = r.request().postDataJSON();
      return r.fulfill({json: {}});
    }
    const resource = new URL(r.request().url()).pathname.split("/").at(-1);
    return r.fulfill({json: {"line-items":[item], campaigns:[campaign], creatives:[ad]}[resource] ?? []});
  });
  await page.goto("/dsp.html#line-items");
  await page.getByRole("button", {name: /^编辑 /}).click();
  await expect(page.locator('[name="include_segments"]')).toHaveValue("demo-readers");
  await page.locator('[name="exclude_segments"]').fill("demo-staff");
  const pace = page.locator('[name="pace_daily"]');
  await expect(pace).not.toBeChecked();
  await pace.check();
  await page.getByRole("button", {name:"保存草稿"}).click();
  await expect.poll(() => saved?.targeting).toEqual({...item.targeting, exclude_segments:["demo-staff"], pace_daily:true});
});

test("expired holds are displayed separately from spend", async ({page}) => {
  await page.route("https://**", r => r.abort());
  const account = {line_item_id:"line", budget_scope:"daily", period_start:"2026-12-14T00:00:00Z",
    budget_limit_micros:100000000, spent_micros:0, leased_micros:100000000, available_micros:0,
    grace_held_micros:80000000, first_reclaim_at:"2026-12-14T01:38:00Z", currency:"USD", status:"depleted"};
  await page.route("**/api/dsp/**", r => r.fulfill({json:r.request().url().includes("/budgets") ? [account] : []}));
  await page.goto("/dsp.html#budgets");
  await expect(page.getByText("部分额度等待回收")).toBeVisible();
  await expect(page.locator("tbody")).toContainText("USD 80.00");
  await expect(page.locator("tbody")).toContainText("无可分配额度");
});
