import { audit } from "../ui/audit.mjs";
import { test, expect } from "@playwright/test";
test.beforeEach(async ({ page }) => {
  const errors = [];
  await page.addInitScript(() =>
    document.addEventListener("securitypolicyviolation", (e) =>
      console.error(e.blockedURI, e.sourceFile, e.lineNumber, e.columnNumber),
    ),
  );
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (m) => {
    if (m.type() === "error" && !m.text().includes("Failed to load resource"))
      errors.push(m.text());
  });
  test.info().annotations.push({
    type: "policy",
    description: "CSP and browser errors fail the test",
  });
  pageErrors.set(page, errors);
  const rows = Array.from({ length: 14 }, (_, i) => ({
    kind: "delivery",
    day: "2026-12-" + String(7 + i).padStart(2, "0"),
    currency: "USD",
    advertiser: "demo",
    campaign: "demo-brand",
    impressions: [35, 71, 56, 42, 76, 55, 63, 54, 87, 43, 68, 93, 74, 105][i],
    clicks: 1,
    net_revenue_micros: 14000,
    spend_micros: 4200,
  }));
  await page.route("**/local-performance.json", (r) =>
    r.fulfill({ json: { as_of: "2026-12-20T00:00:00Z", rows } }),
  );
  await page.goto("/ui/overview");
  await expect(page.getByRole("cell", { name: "0.0294" })).toBeVisible();
  await page
    .locator('main svg path[stroke="#5ee2bc"]')
    .first()
    .waitFor({ state: "attached" });
});
const pageErrors = new WeakMap();
test.afterEach(async ({ page }) => {
  expect(pageErrors.get(page)).toEqual([]);
});
for (const width of [1440, 1024, 390, 360]) {
  test("overview layout " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 960 });
    await expect
      .poll(() => page.evaluate(() => document.body.scrollWidth <= innerWidth))
      .toBe(true);
    if (width === 1440) await audit(page);
    if (width === 1440 || width === 390)
      await expect(page).toHaveScreenshot("overview-" + width + ".png", {
        fullPage: true,
        maxDiffPixelRatio: 0.001,
      });
  });
}
test("mobile menu, date range, theme persistence and missing snapshot", async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("button", { name: "菜单" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toBeHidden();
  await page.getByLabel("统计周期").selectOption("30");
  await page.getByText("0.0588").first().waitFor();
  await page.getByLabel("切换浅色").click();
  await page.reload();
  await page.getByLabel("切换深色").waitFor();
  await page.unroute("**/local-performance.json");
  await page.route("**/local-performance.json", (r) =>
    r.fulfill({ status: 404 }),
  );
  await page.reload();
  await page.getByText(/make analytics/).waitFor();
});
