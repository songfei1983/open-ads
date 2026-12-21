import { test, expect } from "@playwright/test";
import { audit } from "../ui/audit.mjs";
import path from "node:path";

test.beforeEach(async ({ page }) => {
  const response = await page.request.get("/ui/design/");
  expect(response.status()).toBe(404);
  // Serve only the separate development bundle from the read-only test mount.
  await page.route("**/ui/**", (route) => {
    const pathname = new URL(route.request().url()).pathname;
    const file =
      pathname === "/ui/design/"
        ? "design/index.html"
        : /^\/ui\/assets\/[\w-]+\.(js|css)$/.test(pathname)
          ? pathname.slice(4)
          : null;
    return file
      ? route.fulfill({ path: path.resolve("ui/.design", file) })
      : route.abort();
  });
  await page.goto("/ui/design/");
  await expect(page.getByRole("heading", { name: "组件预览" })).toBeVisible();
});
for (const [width, theme] of [
  [1440, "dark"],
  [390, "light"],
]) {
  test("gallery " + theme, async ({ page }) => {
    await page.setViewportSize({ width, height: 960 });
    if (theme === "light") await page.getByText("切换浅色").click();
    await page.mouse.move(0, 0);
    expect(
      await page.evaluate(() => document.body.scrollWidth <= innerWidth),
    ).toBe(true);
    await expect(page).toHaveScreenshot("gallery-" + theme + ".png", {
      fullPage: true,
      maxDiffPixelRatio: 0.001,
    });
    await audit(page);
  });
}
test("keyboard, focus return, publishing and table filters", async ({
  page,
}) => {
  const trigger = page.getByText("查看详情");
  await trigger.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(trigger).toBeFocused();
  await page.getByLabel("模拟发布失败").check();
  await page.getByRole("button", { name: "发布", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByText("确认发布", { exact: true }).last().click();
  await expect(dialog.getByRole("alert")).toBeVisible();
  await page.keyboard.press("Escape");
  await page.getByLabel("模拟发布失败").uncheck();
  await page.getByRole("button", { name: "发布", exact: true }).click();
  await dialog.getByRole("button", { name: "确认发布" }).click();
  await expect(page.getByText("示例已发布")).toBeVisible();
  await page.getByText("下一页").click();
  await page.getByRole("searchbox").fill("plc-01");
  await expect(page.locator("tbody tr")).toHaveCount(1);
  await expect(page.locator("tbody")).toContainText("plc-01");
  await page.getByRole("searchbox").fill("missing");
  await expect(page.getByText(/没有匹配记录/)).toBeVisible();
});
test("gallery form, feedback, sortable header and pinned first column", async ({
  page,
}) => {
  const save = page.getByRole("button", { name: "保存示例" });
  await expect(save).toBeDisabled();
  await page.getByLabel("广告位名称", { exact: true }).fill("首屏横幅");
  await save.click();
  await expect(page.getByText("已保存示例")).toBeVisible();
  await page.getByLabel("关闭通知").click();
  await page.getByText("发布说明").focus();
  await expect(page.getByRole("tooltip")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("tooltip")).not.toBeVisible();
  await page.getByRole("button", { name: "资源 ID" }).click();
  await expect(page.locator("tbody tr").first()).toContainText("plc-01");
  await page.setViewportSize({ width: 360, height: 800 });
  const table = page.getByRole("region", { name: "广告位", exact: true });
  expect(
    await table.evaluate((el) => {
      const x = () => el.querySelector("td").getBoundingClientRect().left;
      const initial = x();
      el.scrollLeft = 200;
      return el.scrollLeft > 0 && Math.abs(x() - initial) < 2;
    }),
  ).toBe(true);
});
