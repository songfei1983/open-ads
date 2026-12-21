import { defineConfig } from "@playwright/test";
import path from "node:path";

const output = process.env.CONSOLE_E2E_OUTPUT;
const real = Boolean(process.env.CONSOLE_REAL_FIXTURE);
if (!output || !path.isAbsolute(output))
  throw new Error(
    "CONSOLE_E2E_OUTPUT must be an absolute private output directory",
  );

export default defineConfig({
  testDir: "./tests",
  testMatch: real ? "**/*.e2e.spec.mjs" : "**/*.spec.mjs",
  testIgnore: real ? [] : ["**/*.e2e.spec.mjs"],
  outputDir: path.join(output, "results"),
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: real ? 120_000 : 20_000,
  expect: { timeout: 4_000 },
  reporter: [
    ["line"],
    ["json", { outputFile: path.join(output, "ui-report.json") }],
  ],
  use: {
    baseURL: "http://127.0.0.1:8083",
    browserName: "chromium",
    trace: "off",
    video: "off",
    screenshot: "off",
  },
  webServer: real
    ? undefined
    : [8083, 18083].map((port) => ({
        command: "node tests/serve.mjs " + port,
        url: "http://127.0.0.1:" + port + "/healthz",
        reuseExistingServer: false,
        timeout: 15_000,
        gracefulShutdown: { signal: "SIGTERM", timeout: 5_000 },
      })),
});
