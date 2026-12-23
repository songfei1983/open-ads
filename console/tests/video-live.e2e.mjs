import { test, expect } from "@playwright/test";

const name = "demo E2E VAST publication";
const width = 641, height = 361;

async function json(response) {
  expect(response.ok(), `HTTP ${response.status()}`).toBeTruthy();
  return response.json();
}
const dsp = "/api/dsp/admin/v1/";
const ssp = "/api/ssp/admin/v1/";

test("VAST draft, publication, real playback and both ledgers", async ({ page, request }) => {
  const videos = await json(await request.get(dsp + "vast-creatives"));
  const source = videos.find(v => v.line_item_id && v.title.startsWith("demo"));
  expect(source, "published demo video linked to a line item").toBeTruthy();
  const placements = await json(await request.get(ssp + "placements"));
  const base = placements.find(p => p.media_type === "video" && p.published_version > 0);
  expect(base).toBeTruthy();
  const endpoint = (await json(await request.get(ssp + "dsp-endpoints")))
    .find(e => e.name === "demo DSP" && e.status === "active");
  expect(endpoint).toBeTruthy();

  await page.goto("/ui/dsp#creatives");
  let video = videos.find(v => v.title === name);
  if (!video) {
    await page.getByRole("button", { name: "新建 VAST 视频" }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("素材名称").fill(name);
    await dialog.getByLabel("MP4 地址").fill(source.media_url);
    await dialog.getByLabel("曝光地址").fill(source.impression_url);
    await dialog.getByLabel("点击地址").fill(source.click_url);
    await dialog.getByLabel("宽度", { exact: true }).fill(String(width));
    await dialog.getByLabel("高度", { exact: true }).fill(String(height));
    await dialog.getByLabel("时长（秒）").fill(String(source.duration_seconds));
    await dialog.getByLabel("关联投放单元").selectOption(source.line_item_id);
    await dialog.getByRole("button", { name: "保存草稿" }).click();
    await expect(dialog).not.toBeVisible();
    video = (await json(await request.get(dsp + "vast-creatives"))).find(v => v.title === name);
  }
  expect(video).toBeTruthy();
  let row = page.getByRole("row").filter({ hasText: name });
  await expect(row).toBeVisible();
  await row.getByRole("button", { name: "编辑" }).click();
  const editor = page.getByRole("dialog");
  await expect(editor.locator("video")).toBeVisible();
  await expect(editor.getByRole("link", { name: "查看草稿 VAST XML" })).toBeVisible();
  await editor.getByRole("button", { name: "保存草稿" }).click();
  await expect(editor).not.toBeVisible();
  video = (await json(await request.get(dsp + "vast-creatives"))).find(v => v.id === video.id);
  expect(video.publish_status).toBe("draft");
  await expect(row).toContainText("草稿");
  await row.getByRole("button", { name: "发布", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "确认发布" }).click();
  await expect(page.getByRole("dialog")).not.toBeVisible();
  await expect(row).toContainText("已发布");

  await page.getByRole("button", { name: "同步至 SSP" }).click();
  const sync = page.getByRole("dialog");
  await sync.getByLabel("SSP 连接").selectOption(endpoint.id);
  await sync.getByRole("button", { name: "确认同步" }).click();
  await expect(sync).not.toBeVisible();

  const placementName = name + " placement";
  let placement = placements.find(p => p.name === placementName);
  if (!placement) {
    placement = await json(await request.post(ssp + "placements", { data: {
      property_id: base.property_id, auction_policy_id: base.auction_policy_id,
      name: placementName, media_type: "video", width, height,
      floor_cpm_micros: base.floor_cpm_micros, currency: base.currency,
      privacy_policy: base.privacy_policy, allowed_origins: base.allowed_origins, status: "active",
    }}));
    await json(await request.post(ssp + "placements/" + placement.id + "/publish", {
      data: { version: placement.version },
    }));
  }
  await expect.poll(async () => {
    const all = await json(await request.get(ssp + "placements"));
    const p = all.find(p => p.id === placement.id);
    return p?.status === "active" && p.published_version === p.version && p.published_version > 0;
  }, { timeout: 30_000 }).toBeTruthy();

  const ledger = async (path) => json(await request.get(path + "?limit=200"));
  const payable = ssp + "publisher-payable", spend = dsp + "spend-ledger";
  const beforeS = new Set((await ledger(payable)).map(r => r.entry_id));
  const beforeD = new Set((await ledger(spend)).map(r => r.entry_id));
  await page.goto("/ui/test?mode=live&placement=" + placement.id + "&width=" + width + "&height=" + height);
  await page.getByRole("button", { name: "发送广告请求" }).click();
  await expect(page.locator("#result-badge")).toContainText("真实API · 广告已填充", { timeout: 20_000 });
  const player = page.locator("video");
  await expect(player).toBeVisible();
  await expect.poll(() => player.evaluate(v => v.muted && !v.paused && v.currentTime > 0),
    { timeout: 20_000 }).toBeTruthy();
  await expect(page.getByText("曝光已记录")).toBeVisible({ timeout: 20_000 });
  await page.getByRole("button", { name: "开启声音" }).click();
  expect(await player.evaluate(v => v.muted)).toBe(false);
  let addedS = [], addedD = [];
  await expect.poll(async () => {
    addedS = (await ledger(payable)).filter(r => !beforeS.has(r.entry_id));
    addedD = (await ledger(spend)).filter(r => !beforeD.has(r.entry_id));
    return addedS.length === 1 && addedD.length === 1 &&
      addedS[0].source_event_id === addedD[0].source_event_id;
  }, { timeout: 40_000 }).toBeTruthy();
  expect(addedS[0].amount_micros).toBe(addedD[0].amount_micros);
  expect(addedS[0].amount_micros).toBeGreaterThan(0);
  await expect.poll(async () => {
    const rows = await ledger(ssp + "billable-outbox");
    return rows.find(r => r.auction_id === addedS[0].auction_id)?.status;
  }, { timeout: 30_000 }).toBe("delivered");
});
