import { test, expect } from "@playwright/test";
// Retain the unbundled developer console regression suite.
test.use({ baseURL: "http://127.0.0.1:18083" });

test("performance separates demo cohorts and clears unavailable results", async ({page}) => {
  const base = {advertiser: "a", campaign: "c", currency: "USD", day: "2026-01-01"};
  const rows = [
    {...base, kind: "delivery", impressions: 10000, clicks: 200, mature: 200, converted: 10,
      spend_micros: 42000000, net_revenue_micros: 210000000, purchases: 10},
    {...base, kind: "example", mature_customers: 10, customers: 10, contribution_micros: 200000000},
  ];
  await page.route("https://**", r => r.abort());
  let fail = false;
  await page.route("**/local-performance.json", r => fail ? r.fulfill({status: 404})
    : r.fulfill({json: {as_of: "2026-01-01T00:00:00Z", rows}}));
  await page.goto("/performance.html");
  await expect(page.locator("#metrics")).toContainText("5 ×");
  await expect(page.locator("#quality")).toContainText("5%");
  await expect(page.locator("#ltv")).toContainText("暂无");
  await page.locator("#scope").selectOption({index: 1});
  await expect(page.locator("#metrics")).toBeHidden();
  await expect(page.locator("#ltv")).toContainText("20 USD");
  fail = true;
  await page.locator("#reload").click();
  await expect(page.locator("#report")).toBeHidden();
  await expect(page.locator("#stamp")).toContainText("快照不可用");
});
