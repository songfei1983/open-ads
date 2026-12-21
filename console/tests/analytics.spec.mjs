import { test, expect } from "@playwright/test";
import { audit } from "../ui/audit.mjs";
const base = {
  campaign: "demo 品牌推广",
  advertiser: "demo-travel",
  currency: "USD",
  day: "2026-12-01",
};
const rows = [10230, 12410, 11030, 15400, 12600, 17850, 19400].map(
  (impressions, i) => ({
    ...base,
    kind: "delivery",
    day: "2026-12-0" + (i + 1),
    impressions,
    clicks: 200,
    mature: i < 5 ? 200 : 0,
    converted: i < 5 ? 10 : 0,
    purchases: 12,
    spend_micros: 42000000,
    net_revenue_micros: 210000000,
  }),
);
const cohort = {
  ...base,
  day: "2026-08-01",
  kind: "cohort",
  customers: 25,
  mature_customers: 20,
  contribution_micros: 225000000,
};
const snapshot = {
  as_of: "2026-12-12T10:25:00Z",
  rows: [
    ...rows,
    cohort,
    { ...cohort, kind: "example", contribution_micros: 400000000 },
  ],
};
async function open(page, get = () => ({ json: snapshot })) {
  await page.route("**/local-performance.json", (route) =>
    route.fulfill(get()),
  );
  await page.goto("/ui/performance");
}
for (const width of [1440, 390])
  test("campaign results " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 960 });
    await open(page);
    await expect(
      page.locator('main svg path[stroke="#5ee2bc"]').first(),
    ).toBeAttached();
    await expect(page.getByLabel("投放指标")).toContainText("5 ×");
    await expect(page.getByLabel("转化质量")).toContainText(
      "400 次点击未满 7 天",
    );
    await expect(page.getByLabel("转化质量")).toContainText("5%");
    await expect(page.getByText("11.25 USD").first()).toBeVisible();
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBe(true);
    await audit(page);
    await expect(page).toHaveScreenshot("analytics-" + width + ".png", {
      fullPage: true,
      maxDiffPixelRatio: 0.001,
    });
    await page.getByLabel("曝光趋势窗口").selectOption("30");
    await expect(page.getByText(/2026-11-08 至/)).toBeVisible();
    await page.locator("summary").click();
    await expect(page.getByText("无记录").first()).toBeVisible();
  });
test("demo orders remain isolated and reload failures clear the report", async ({
  page,
}) => {
  let response = { json: snapshot };
  await open(page, () => response);
  await page.getByLabel("活动与币种").selectOption({ index: 1 });
  await expect(page.getByText("20 USD").first()).toBeVisible();
  await expect(page.getByLabel("投放指标")).toHaveCount(0);
  response = { status: 404 };
  await page.getByRole("button", { name: "重新读取快照" }).click();
  await expect(page.getByRole("alert")).toContainText("make analytics");
  await expect(page.getByText("20 USD")).toHaveCount(0);
});
test("refresh keeps selected currency and replaces values without mixing", async ({
  page,
}) => {
  const usd = { ...rows[0] },
    jpy = { ...usd, currency: "JPY", net_revenue_micros: 42000000 };
  await open(page, () => ({ json: { ...snapshot, rows: [usd, jpy] } }));
  const picker = page.getByLabel("活动与币种");
  await picker.selectOption({ index: 1 });
  await expect(page.getByLabel("投放指标")).toContainText("5 ×");
  usd.net_revenue_micros = 84000000;
  await page.getByRole("button", { name: "重新读取快照" }).click();
  await expect(page.getByLabel("投放指标")).toContainText("2 ×");
  await expect(page.getByLabel("投放指标")).not.toContainText("JPY");
});
test("empty, malformed and immature samples are distinct", async ({ page }) => {
  let data = { ...snapshot, rows: [] };
  await open(page, () => ({ json: data }));
  await expect(page.getByText("快照内暂无活动")).toBeVisible();
  const refresh = page.getByRole("button", { name: "重新读取快照" });
  data.rows = [{ kind: "delivery" }];
  await refresh.click();
  await expect(page.getByRole("alert")).toContainText("快照字段");
  data.rows = [
    { ...rows[6], spend_micros: 0, purchases: 0, net_revenue_micros: 0 },
  ];
  await refresh.click();
  await expect(page.getByLabel("转化质量")).toContainText("暂无可计算数据");
  await expect(page.getByLabel("投放指标")).toContainText("暂无可计算数据");
  await expect(page.getByText(/暂无客户订单/)).toBeVisible();
});
