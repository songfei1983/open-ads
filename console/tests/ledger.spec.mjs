import { test, expect } from "@playwright/test";
import { audit } from "../ui/audit.mjs";
const ref = "48a2bf10d3f34c5a820b819642c0d7a2";
const entries = [4200, 1250000, -1200, 900000].map((amount_micros, i) => ({
  amount_micros,
  currency: i === 1 ? "JPY" : "USD",
  entry_id: "e" + i,
  entry_type: i === 2 ? "reversal" : "impression",
  recorded_at: "2026-11-30T12:0" + (5 - i) + ":20Z",
  source_event_id: ref.slice(0, -1) + i,
  ...(i === 2 ? { reverses_entry_id: "e0" } : {}),
}));
const notices = [
  "pending",
  "sending",
  "delivered",
  "quarantined",
  "rejected",
].map((status, i) => ({
  status,
  event_id: "n" + i,
  source_event_key: ref + ref.slice(0, -1) + i,
  attempt_count: i + 1,
  next_attempt_at: "2026-11-30T12:05:24Z",
  amount_micros: 4200,
  currency: "USD",
  last_http_status: i === 2 ? 200 : 503,
}));
async function setup(page, view, rows) {
  const calls = [];
  await page.route("**/api/**", (route) => {
    const req = route.request();
    calls.push({
      method: req.method(),
      url: new URL(req.url()),
      headers: req.headers(),
    });
    return route.fulfill(typeof rows === "function" ? rows() : { json: rows });
  });
  await page.goto(
    "/ui/ledger?view=" + view + "&endpoint=https://ignored.invalid",
  );
  return calls;
}
for (const [width, view] of [
  [1440, "payable"],
  [390, "outbox"],
])
  test("ledger " + view + " " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 960 });
    const calls = await setup(
      page,
      view,
      view === "outbox" ? notices : entries,
    );
    const table = page.getByRole("table");
    await expect(table).toContainText(ref.slice(0, -1));
    await expect(page.locator(".ledger-totals")).toContainText(
      view === "outbox" ? "0.021" : "0.903",
    );
    expect(calls[0].url.pathname).toBe(
      "/api/ssp/admin/v1/" +
        (view === "outbox" ? "billable-outbox" : "publisher-payable"),
    );
    expect(calls[0].headers.authorization).toBeUndefined();
    expect(calls[0].method).toBe("GET");
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBe(true);
    await audit(page);
    await expect(page).toHaveScreenshot("ledger-" + width + ".png", {
      fullPage: true,
      maxDiffPixelRatio: 0.001,
    });
  });
test("filters locally, preserves filter on new limit and clears a miss", async ({
  page,
}) => {
  const calls = await setup(page, "spend", entries);
  const table = page.getByRole("table");
  await page.getByLabel("币种", { exact: true }).selectOption("JPY");
  await expect(table).not.toContainText("USD");
  await page.getByLabel("当前结果中的事件引用").fill("missing");
  await expect(page.getByText("无匹配金额")).toBeVisible();
  expect(calls).toHaveLength(1);
  expect(calls[0].url.pathname).toBe("/api/dsp/admin/v1/spend-ledger");
  expect(calls[0].url.search).toBe("?limit=50");
  await page.getByLabel("记录条数").selectOption("200");
  await expect.poll(() => calls.length).toBe(2);
  expect(calls[1].url.search).toBe("?limit=200");
  await expect(page.getByText("无匹配金额")).toBeVisible();
  await page.getByRole("button", { name: "清除筛选" }).click();
  await expect(table).toContainText("-0.0012 USD");
});
test("permission loss removes entries and totals", async ({ page }) => {
  let deny = false;
  await setup(page, "spend", () =>
    deny
      ? { status: 403, json: { message: "private-detail" } }
      : { json: entries },
  );
  await expect(page.getByRole("table")).toBeVisible();
  deny = true;
  await page.getByRole("button", { name: "刷新记录" }).click();
  await expect(page.getByRole("alert")).toContainText("HTTP 403");
  await expect(page.getByRole("table")).toHaveCount(0);
  await expect(page.locator("body")).not.toContainText("private-detail");
  await expect(page.locator(".ledger-totals")).toHaveCount(0);
});
test("exact amounts beyond safe number range", async ({ page }) => {
  await setup(page, "payable", () => ({
    contentType: "application/json",
    body: JSON.stringify([entries[0]]).replace("4200", "9007199254740993"),
  }));
  await expect(page.getByRole("table")).toContainText(
    "9007199254740993 微单位",
  );
  await expect(page.locator(".ledger-totals")).toContainText(
    "9,007,199,254.740993",
  );
});
test("waiting delivery is not spend and long event keys remain searchable", async ({
  page,
}) => {
  const calls = await setup(page, "outbox", notices);
  await page.getByLabel("投递状态").selectOption("pending");
  await page
    .getByLabel("当前结果中的事件引用")
    .fill(notices[0].source_event_key.toUpperCase());
  const table = page.getByRole("table");
  await expect(table).toContainText("待投递");
  await expect(table).toContainText(notices[0].next_attempt_at);
  await expect(table).not.toContainText("delivered");
  expect(calls).toHaveLength(1);
});
test("lookup uses outbox event ID without exposing the reference in the URL", async ({
  page,
}) => {
  const id = entries[0].source_event_id;
  await page.route("**/api/**", (route) =>
    route.fulfill({
      json: route.request().url().includes("billable-outbox")
        ? [{ ...notices[2], event_id: id }]
        : entries,
    }),
  );
  await page.goto("/ui/ledger?view=outbox");
  await page.getByRole("button", { name: "详情" }).click();
  await page.getByRole("button", { name: "查SSP 应付账本" }).click();
  await expect(page).toHaveURL(/^https?:\/\/[^/]+\/ui\/ledger\?view=payable$/);
  await expect(page.getByLabel("当前结果中的事件引用")).toHaveValue(id);
  await expect(page.getByRole("table").getByRole("row")).toHaveCount(2);
});
