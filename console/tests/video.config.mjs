import { defineConfig } from "@playwright/test";
export default defineConfig({
  testDir: ".",
  testMatch: "video.browser.mjs",
  workers: 1,
  retries: 0,
  timeout: 15000,
  use: { browserName: "chromium" },
});
