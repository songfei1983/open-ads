import { test, expect } from "@playwright/test";
const routes = [
  ["/?mode=live", "/ui/test?mode=live", "测试投放"],
  ["/ssp.html#placements", "/ui/ssp#placements", "SSP 供给"],
  ["/dsp.html#campaigns", "/ui/dsp#campaigns", "DSP 投放"],
  ["/dmp.html#segments", "/ui/dmp#segments", "DMP 受众"],
  ["/ledger.html?view=spend", "/ui/ledger?view=spend", "DSP 消耗账本"],
  ["/performance.html", "/ui/performance", "投放效果"],
];
for (const width of [1440, 1024, 390, 360])
  test("legacy routes and viewport " + width, async ({ page, baseURL }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.route("**/api/**", (route) =>
      route.fulfill({
        json: route.request().url().endsWith("/status")
          ? {
              manifest_version: 1,
              loaded_snapshot_version: "1",
              outbox_pending_count: 0,
            }
          : [],
      }),
    );
    await page.route("**/local-performance.json", (route) =>
      route.fulfill({ json: { as_of: "2026-01-01T00:00:00Z", rows: [] } }),
    );
    for (const [from, to, title] of routes) {
      await page.goto(from);
      await expect(page).toHaveURL(baseURL + to);
      await expect(page.getByRole("heading", { level: 1 })).toContainText(
        title,
      );
      await expect(page.locator(".oa-skeleton")).toHaveCount(0);
      await expect(page.getByRole("alert")).toHaveCount(0);
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
        from,
      ).toBe(true);
    }
  });
test("build change does not discard an open draft", async ({ page }) => {
  let ui = "first";
  await page.route("**/revision", (route) => route.fulfill({ json: { ui } }));
  await page.route("**/api/ssp/**", (route) => route.fulfill({ json: [] }));
  await page.goto("/ui/ssp#publishers");
  await page.getByRole("button", { name: "新建 Publisher" }).click();
  const name = page.getByRole("dialog").getByLabel("名称", { exact: true });
  await name.fill("未保存");
  ui = "next";
  await page.evaluate(() =>
    document.dispatchEvent(new Event("visibilitychange")),
  );
  await expect(page.locator(".oa-toast")).toContainText("控制台已更新");
  await expect(name).toHaveValue("未保存");
});
