import { defineConfig } from "@playwright/test";
export default defineConfig({
  testDir: ".",
  testMatch: "video-live.e2e.mjs",
  workers: 1,
  retries: 0,
  timeout: 120_000,
  use: { baseURL: "http://127.0.0.1:8083", browserName: "chromium",
    launchOptions: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE
      ? { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE } : {} },
});
