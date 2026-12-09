import { defineConfig } from "@playwright/test";
import path from "node:path";

const output = process.env.CONSOLE_E2E_OUTPUT;
if (!output || !path.isAbsolute(output)) throw new Error("CONSOLE_E2E_OUTPUT must be an absolute private output directory");

export default defineConfig({
  testDir: "./tests",
  testMatch: "**/*.spec.mjs",
  outputDir: path.join(output, "results"),
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 20_000,
  expect: { timeout: 4_000 },
  reporter: [["line"], ["json", { outputFile: path.join(output, "ui-report.json") }]],
  use: { baseURL: "http://127.0.0.1:8083", browserName: "chromium", trace: "off", video: "off", screenshot: "off" },
  webServer: {
    command: "node tests/serve.mjs",
    url: "http://127.0.0.1:8083/healthz",
    reuseExistingServer: false,
    timeout: 15_000,
    gracefulShutdown: { signal: "SIGTERM", timeout: 5_000 },
  },
});
