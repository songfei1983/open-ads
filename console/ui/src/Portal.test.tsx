// @vitest-environment jsdom
import { expect, test, vi, afterEach } from "vitest";
import { render, screen, fireEvent, cleanup } from "@testing-library/react";
import Portal from "./Portal";
import { eligible, endpoint, validOrigin } from "./delivery";
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
test("only published placements with both origins can be offered", () => {
  const p = {
    id: "1".repeat(32),
    status: "active",
    version: 1,
    published_version: 1,
    width: 728,
    height: 90,
    allowed_origins: ["https://site", "https://console"],
  };
  expect(
    eligible(
      [
        p,
        { ...p, version: 2 },
        { ...p, published_version: 0 },
        { ...p, allowed_origins: ["https://site"] },
        { ...p, allowed_origins: ["https://console"] },
        { ...p, status: "paused" },
        { ...p, width: 0 },
      ],
      "https://site",
      "https://console",
    ),
  ).toEqual([p]);
});
test("endpoint normalizes paths and refuses credentials or remote plaintext", () => {
  expect(
    endpoint("https://ssp.test/sdk/v1/ad-requests/?token=1#bad")?.href,
  ).toBe("https://ssp.test/sdk/v1/ad-requests");
  expect(endpoint("http://localhost:8080")?.pathname).toBe(
    "/sdk/v1/ad-requests",
  );
  for (const url of [
    "https://secret@ssp.test",
    "http://ssp.test",
    "data:,foo",
    "https://a:b@localhost",
  ])
    expect(endpoint(url)).toBeUndefined();
  expect(validOrigin("https://example.org/path")).toBe(false);
});
test("simulation does not use fetch and live mode clears the result", async () => {
  const fetcher = vi.fn().mockResolvedValue(Response.json([]));
  vi.stubGlobal("fetch", fetcher);
  render(<Portal />);
  fireEvent.click(screen.getByText("发送广告请求"));
  await screen.findByText("模拟 · 广告已填充");
  expect(fetcher).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("连接 API"));
  expect(screen.queryByText("复制摘要")).toBeNull();
  fireEvent.click(screen.getByText("发送广告请求"));
  await screen.findByText(/32位小写/);
  expect(fetcher).toHaveBeenCalledTimes(1);
});
