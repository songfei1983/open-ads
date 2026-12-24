import { test, expect } from "@playwright/test";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const sdk = path.resolve(here, "../../ssp/internal/ssp/adapter/http/sdk/openads-video.js");
const clip = path.join(here, "fixtures/video-test.mp4");
const vast = '<VAST version="4.2"><Ad><InLine><Creatives><Creative><Linear><Duration>00:00:02</Duration><MediaFiles><MediaFile type="video/mp4" delivery="progressive">https://video.example/clip.mp4</MediaFile></MediaFiles></Linear></Creative></Creatives></InLine></Ad></VAST>';

test("inline VAST plays and emits ordered milestones once", async ({ page }) => {
  await page.route("https://video.example/clip.mp4", route =>
    route.fulfill({ path: clip, contentType: "video/mp4" }));
  await page.setContent("<main id='player'></main>");
  await page.addScriptTag({ path: sdk });
  await page.evaluate(xml => {
    window.events = [];
    window.player = window.OpenAdsVideo.mount(document.querySelector("main"), xml, event => window.events.push(event));
    window.player.video.muted = true;
    return window.player.video.play();
  }, vast);
  await expect.poll(() => page.evaluate(() => window.events)).toEqual([
    "start", "firstQuartile", "midpoint", "thirdQuartile", "complete",
  ]);
  await page.evaluate(() => window.player.destroy());
  await expect(page.locator("video")).toHaveCount(0);
});

test("malformed and unsupported VAST do not mount", async ({ page }) => {
  await page.setContent("<main></main>");
  await page.addScriptTag({ path: sdk });
  for (const xml of ["<VAST", '<VAST version="4.2"><Ad><Wrapper/></Ad></VAST>']) {
    expect(await page.evaluate(xml => {
      try { window.OpenAdsVideo.mount(document.querySelector("main"), xml); return false; }
      catch { return true; }
    }, xml)).toBe(true);
  }
  await expect(page.locator("video")).toHaveCount(0);
});
