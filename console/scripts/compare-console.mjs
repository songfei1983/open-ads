// Run inside the project's network-isolated Playwright image. Only synthetic GETs.
import { chromium } from "playwright";
import { spawn } from "node:child_process";
import { once } from "node:events";
import assert from "node:assert/strict";
const origin = "http://127.0.0.1:8083";
const rows = Array.from({ length: 50 }, (_, i) => ({
  entry_id: "entry-" + i,
  source_event_id: "billing-event-" + String(i).padStart(4, "0"),
  entry_type: "billable",
  amount_micros: 4200,
  currency: "USD",
  recorded_at: "2026-11-30T00:00:00Z",
}));
const browser = await chromium.launch();
async function run(name, legacy, rounds) {
  const dir = "/images/" + name;
  const child = spawn(dir + "/console", [], {
    env: { CONSOLE_WEB_DIR: dir + "/web", CONSOLE_PORT: "8083" },
    stdio: ["ignore", "ignore", "inherit"],
  });
  const closed = once(child, "exit");
  const samples = [];
  try {
    for (let i = 0; i < 60; i++) {
      if (child.exitCode !== null) throw Error("console failed to start");
      if ((await fetch(origin + "/healthz").catch(() => null))?.ok) break;
      await new Promise((r) => setTimeout(r, 100));
    }
    const pageUrl =
      origin + (legacy ? "/ledger.html" : "/ui/ledger") + "?view=payable";
    for (let i = 0; i <= rounds; i++) {
      const context = await browser.newContext({
        viewport: { width: 1440, height: 960 },
      });
      try {
        const page = await context.newPage();
        await page.route("**/api/**", (r) => {
          assert.equal(
            r.request().url(),
            origin + "/api/ssp/admin/v1/publisher-payable?limit=50",
          );
          assert.equal(r.request().method(), "GET");
          return r.fulfill({ json: rows });
        });
        await page.goto(pageUrl);
        const sample = await page.evaluate(async () => {
          const frame = () =>
            new Promise((resolve) => requestAnimationFrame(resolve));
          const wait = async (test) => {
            while (!test()) {
              if (performance.now() > 8000)
                throw Error("render deadline exceeded");
              await frame();
            }
            await frame();
          };
          const hasFirst = () =>
            document
              .querySelector("tbody")
              ?.textContent.includes("billing-event-0000");
          await wait(hasFirst);
          const ready = performance.now();
          const search = document.querySelector(
            '#ledger-search,input[type="search"]',
          );
          const begin = performance.now();
          Object.getOwnPropertyDescriptor(
            HTMLInputElement.prototype,
            "value",
          ).set.call(search, "billing-event-0049");
          search.dispatchEvent(new Event("input", { bubbles: true }));
          await wait(
            () =>
              !hasFirst() &&
              document
                .querySelector("tbody")
                ?.textContent.includes("billing-event-0049"),
          );
          const interaction = performance.now() - begin;
          const bytes = [
            ...performance.getEntriesByType("navigation"),
            ...performance.getEntriesByType("resource"),
          ]
            .filter((e) => !e.name.includes("/api/"))
            .reduce((n, e) => n + e.encodedBodySize, 0);
          return { ready, interaction, bytes };
        });
        if (i) samples.push(sample);
      } finally {
        await context.close();
      }
    }
    if (rounds) {
      const metric = (k) => samples.map((s) => s[k]).sort((a, b) => a - b);
      const median = (k) => +metric(k)[Math.floor(rounds / 2)].toFixed(1);
      console.log(
        JSON.stringify({
          name,
          rounds,
          ready_ms_median: median("ready"),
          filter_ms_median: median("interaction"),
          bytes_median: median("bytes"),
          samples,
        }),
      );
    } else console.log(name + " switch verified");
  } finally {
    child.kill("SIGTERM");
    await closed;
  }
}
try {
  await run("previous", true, 9);
  await run("candidate", false, 9);
  await run("previous", true, 0);
  await run("candidate", false, 0);
} finally {
  await browser.close();
}
