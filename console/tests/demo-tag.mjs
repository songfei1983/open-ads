// Explicit local smoke against make demo. Never follow the external landing URL.
import { chromium } from "playwright";
import assert from "node:assert/strict";
const browser = await chromium.launch();
try {
  const page = await browser.newPage();
  page.setDefaultTimeout(9000);
  await page.context().grantPermissions(["local-network-access"], {origin: "https://publisher.test"});
  await page.route("https://fonts.**", route => route.abort());
  await page.goto("http://127.0.0.1:8083/ssp.html#placements");
  await page.getByRole("button", {name: /^获取 Tag demo 01/}).click();
  const tag = await page.getByRole("dialog").locator("textarea").inputValue();
  assert.ok(tag.includes("http://127.0.0.1:8080/sdk/v1/openads-tag.js"));
  let auctions = 0;
  page.on("request", r => {
    if (r.url().endsWith("/sdk/v1/ad-requests") && r.method() === "POST") auctions++;
  });
  await page.route("https://publisher.test/**", route => route.fulfill({
    contentType: "text/html",
    body: `<!DOCTYPE html>${tag}<div style="height:2000px"></div>${tag}`,
  }));
  const impression = () => page.waitForResponse(r => r.url().endsWith("/sdk/v1/impressions") && r.status() === 202);
  const view = () => page.waitForResponse(r => r.url().endsWith("/sdk/v1/viewability") && r.status() === 202);
  const viewed = view();
  const first = impression();
  await page.goto("https://publisher.test/demo");
  await first;
  const signal = await viewed;
  const payload = signal.request().postDataJSON();
  assert.equal(payload.visible, true);
  const replay = await page.request.post(signal.url(), {data: {...payload, visible: false}});
  assert.equal(replay.status(), 200);
  assert.equal((await replay.json()).status, "unmatched");
  assert.equal(auctions, 1);
  const slots = page.locator("[data-openads-placement]");
  assert.equal(await slots.last().getAttribute("data-openads-status"), "waiting");
  const click = await page.frameLocator("iframe").first().locator("a").getAttribute("href");
  assert.match(click, /^\/click\/v1\/[A-Za-z0-9_-]+$/);
  let previous;
  for (let i = 0; i < 2; i++) {
    const response = await page.request.get("http://127.0.0.1:8080" + click, {maxRedirects: 0});
    assert.equal(response.status(), 302);
    const url = new URL(response.headers().location);
    assert.equal(url.origin + url.pathname, "https://example.com/demo/728");
    assert.ok(/^[a-f0-9]{32}$/.test(url.searchParams.get("oa_click")));
    if (i) assert.ok(previous === url.href);
    previous = url.href;
  }
  const below = view();
  const second = impression();
  await slots.last().scrollIntoViewIfNeeded();
  await second;
  await page.evaluate(() => window.scrollTo(0, 0));
  assert.equal((await below).request().postDataJSON().visible, false);
  assert.equal(auctions, 2);
  await slots.first().evaluate(node => { window.detached = node; node.remove(); });
  await page.waitForFunction(() => !window.detached.querySelector("iframe"));
  console.log("PASS: two lazy slots, two impressions, visible and below-threshold observations, rejected replay, stable replayed click, detached iframe removed");
} finally {
  await browser.close();
}
