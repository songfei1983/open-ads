import { audit } from "../ui/audit.mjs";
import { test, expect } from "@playwright/test";
const id = "a".repeat(32);
const base = {
  id,
  name: "demo 旅行周刊",
  status: "active",
  published_version: 1,
  version: 1,
};
const slot = {
  ...base,
  name: "demo 首页横幅",
  property_id: id,
  auction_policy_id: id,
  width: 728,
  height: 90,
  currency: "USD",
  floor_cpm_micros: 1200000,
  privacy_policy: "no_identity",
  allowed_origins: ["https://publisher.test"],
};
async function mock(page, { write, stale = false, deny = false } = {}) {
  const data = {
    publishers: [base],
    properties: [
      {
        ...base,
        type: "site",
        external_id: "publisher.test",
        publisher_id: id,
      },
    ],
    "auction-policies": [{ ...base, name: "demo 第一价格" }],
    placements: [
      slot,
      {
        ...slot,
        id: "b".repeat(32),
        name: "demo 文章侧栏",
        width: 300,
        height: 250,
        version: 2,
        published_version: 0,
      },
    ],
    "runtime/instances": [
      {
        instance_id: "ssp.local:1",
        ready: true,
        stale,
        observed_version: "12",
      },
    ],
  };
  await page.route("**/api/ssp/**", (route) => {
    const req = route.request(),
      path = new URL(req.url()).pathname.split("/admin/v1/")[1];
    if (deny) return route.fulfill({ status: 403, json: {} });
    if (req.method() === "GET")
      return route.fulfill({ json: data[path] ?? [] });
    if (write) return write(route);
    data.placements[1].published_version = 2;
    return route.fulfill({ status: 202, json: { config_version: "12" } });
  });
  await page.goto("/ui/ssp#placements");
}
const button = (page, name) => page.getByRole("button", { name, exact: true });
for (const width of [1440, 390])
  test("SSP placements " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 960 });
    await mock(page);
    await expect(
      page.getByText(slot.name, { exact: true }).first(),
    ).toBeVisible();
    await audit(page);
    await expect(page).toHaveScreenshot("ssp-" + width + ".png", {
      fullPage: true,
      maxDiffPixelRatio: 0.001,
    });
    await button(page, "新建 Placement").click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await audit(page);
  });
test("version conflict keeps input and blocks duplicate submit", async ({
  page,
}) => {
  let count = 0,
    body;
  await mock(page, {
    write: async (route) => {
      count++;
      body = route.request().postDataJSON();
      await new Promise((resolve) => setTimeout(resolve, 200));
      return route.fulfill({ status: 409, json: {} });
    },
  });
  await page
    .getByRole("row")
    .filter({ hasText: slot.name })
    .getByText("编辑")
    .click();
  const dialog = page.getByRole("dialog"),
    name = dialog.getByLabel("名称", { exact: true });
  await name.fill("修改后");
  await dialog.locator("form").evaluate((f) => {
    f.requestSubmit();
    f.requestSubmit();
  });
  await expect(dialog).toContainText("版本或状态冲突");
  await expect(name).toHaveValue("修改后");
  expect(count).toBe(1);
  expect(body).toMatchObject({
    name: "修改后",
    version: 1,
    floor_cpm_micros: 1200000,
  });
  await page.keyboard.press("Escape");
  await expect(dialog).toContainText("尚未保存");
});
for (const stale of [true, false])
  test("publish confirmation stale=" + stale, async ({ page }) => {
    await mock(page, { stale });
    await button(page, "发布").click();
    await button(page, "确认发布 v2").click();
    await expect(page.locator("#console-toast")).toContainText(
      stale ? "实例同步尚未确认" : "加载至本次版本",
      { timeout: 15000 },
    );
  });
test("no fallback on permission errors", async ({ page }) => {
  await mock(page, { deny: true });
  await expect(page.getByText(/权限不足/)).toBeVisible();
  await expect(button(page, "新建 Placement")).toHaveCount(0);
});
