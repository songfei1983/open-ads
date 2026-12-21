import { chromium } from "@playwright/test";
import assert from "node:assert/strict";
const base = process.env.UI_TEST_ORIGIN || "http://127.0.0.1:18083";
const browser = await chromium.launch();
try {
  const page = await browser.newPage({ baseURL: base });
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
  page.setDefaultTimeout(6000);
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
  await page.getByText("0.0294").first().waitFor();
  await page
    .locator('main svg path[stroke="#5ee2bc"]')
    .first()
    .waitFor({ state: "attached" });
  for (const width of [1440, 1024, 390, 360]) {
    await page.setViewportSize({ width, height: 960 });
    await page.waitForTimeout(160);
    assert(await page.evaluate(() => document.body.scrollWidth <= innerWidth));
    if (process.env.UI_SHOTS)
      await page.screenshot({
        path: process.env.UI_SHOTS + "/ui-" + width + ".png",
        fullPage: true,
      });
  }
  await page.getByRole("button", { name: "菜单" }).click();
  await page.keyboard.press("Escape");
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
  assert.deepEqual(errors, []);
  console.log("Console overview browser checks passed");
} finally {
  await browser.close();
}
