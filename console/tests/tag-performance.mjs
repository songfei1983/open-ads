// Cold publisher-page comparison. Load checked-in modules and fixture media,
// stub only the transport to avoid budget, auction and network variability.
import { chromium } from "playwright";
import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";

const source = new URL("../../ssp/internal/ssp/adapter/http/sdk/", import.meta.url);
const files = new Map();
for (const name of ["openads-sdk.js", "openads-tag.js"]) {
  files.set("/sdk/v1/" + name, await readFile(new URL(name, source)));
}
const image = await readFile(new URL("../../deployments/demo/demo-728.png", import.meta.url));
const browser = await chromium.launch();
const viewport = { width: 1280, height: 800 };
const origin = "https://ssp.test";
const samples = { baseline: [], tag: [] };
const html = `<!DOCTYPE html><meta charset="utf-8">
<style>body{max-width:800px;margin:24px auto;font:20px system-ui}button{padding:14px}</style>
<h1>Open Ads · 媒体页面性能对照</h1>
<p>冷加载测试包含首屏标题、正文和一次按钮交互。</p>
<button onclick="this.textContent='已读'">标记已读</button>`;
const tag = `<div data-openads-placement="${"a".repeat(32)}" data-width="728" data-height="90" style="width:728px;aspect-ratio:728/90"></div>
<script type="module" src="${origin}/sdk/v1/openads-tag.js"></script>`;

async function trial(mode) {
  const ctx = await browser.newContext({ viewport });
  try {
    const p = await ctx.newPage();
    p.setDefaultTimeout(5000);
    await p.addInitScript(() => {
      window.result = { cls: 0 };
      const observe = (type, accept, options = {}) => new PerformanceObserver(
        list => list.getEntries().forEach(accept)
      ).observe({ type, buffered: true, ...options });
      observe("largest-contentful-paint", e => { result.lcp = e.startTime; });
      observe("layout-shift", e => { if (!e.hadRecentInput) result.cls += e.value; });
      observe("event", e => {
        if (e.interactionId) result.event = Math.max(result.event || 0, e.duration);
      }, {durationThreshold: 16});
    });
    let calls = 0;
    await p.route("**/*", route => {
      const url = new URL(route.request().url());
      const headers = {"Access-Control-Allow-Origin":"https://publisher.test",
        "Access-Control-Allow-Headers":"content-type", "Access-Control-Allow-Methods":"POST, OPTIONS"};
      if (url.origin === "https://publisher.test") {
        return route.fulfill({contentType:"text/html", body:html + (mode === "tag" ? tag : "")});
      }
      if (url.origin !== origin) return route.abort();
      if (files.has(url.pathname)) return route.fulfill({headers, contentType:"text/javascript", body:files.get(url.pathname)});
      if (route.request().method() === "OPTIONS") return route.fulfill({headers, status:204});
      if (url.pathname === "/sdk/v1/ad-requests") {
        calls++;
        return route.fulfill({headers, json:{status:"filled",ad:{render_url:origin + "/render/v1/demo"}}});
      }
      if (url.pathname === "/render/v1/demo") return route.fulfill({contentType:"text/html",
        body:'<body style="margin:0"><img width="728" height="90" src="/ad.png">'});
      if (url.pathname === "/ad.png") return route.fulfill({contentType:"image/png",body:image});
      return route.abort();
    });
    await p.goto("https://publisher.test/");
    if (mode === "tag") {
      const img = p.frameLocator("iframe").locator("img");
      await img.waitFor();
      assert.equal(await img.evaluate(async node => { await node.decode(); return node.naturalWidth; }), 728);
    }
    await p.waitForFunction(() => result.lcp > 0);
    await p.getByRole("button").click();
    await p.getByText("已读", {exact:true}).waitFor();
    await p.waitForTimeout(200); // Event Timing delivers entries asynchronously.
    assert.equal(calls, Number(mode === "tag"));
    return await p.evaluate(() => ({lcp:result.lcp, cls:result.cls, interactionUpper:result.event ?? 16}));
  } finally { await ctx.close(); }
}

try {
  for (let i=0; i<30; i++) {
    for (const mode of i%2 ? ["tag","baseline"] : ["baseline","tag"]) {
      samples[mode].push(await trial(mode));
    }
  }
  const p75 = (group, field) => group.map(s => s[field]).sort((a,b) => a-b)[Math.ceil(group.length * .75)-1];
  const results = {};
  for (const [field, limit] of Object.entries({lcp:200, cls:0.02, interactionUpper:50})) {
    const baseline = p75(samples.baseline, field), tag = p75(samples.tag, field);
    results[field] = {baseline, tag, delta:tag-baseline, limit};
    if (tag-baseline > limit) process.exitCode = 1;
  }
  console.log(JSON.stringify({browser:browser.version(),viewport,results,samples},null,2));
} finally { await browser.close(); }
