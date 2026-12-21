// @vitest-environment jsdom
import { afterEach, expect, test, vi } from "vitest";
import { render, screen, cleanup, fireEvent } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { App } from "./App";

vi.mock("./Trend", () => ({ default: () => null }));
function renderApp() {
  const client = new QueryClient({
    defaultOptions: { queries: { gcTime: 0 } },
  });
  render(
    <MemoryRouter>
      <QueryClientProvider client={client}>
        <App />
      </QueryClientProvider>
    </MemoryRouter>,
  );
}
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  localStorage.clear();
});
const delivery = {
  kind: "delivery",
  advertiser: "a",
  campaign: "campaign-usd",
  day: "2026-01-04",
  currency: "USD",
  clicks: 2,
  impressions: 4,
  spend_micros: 4200,
  net_revenue_micros: 8400,
};
function response(rows: unknown[]) {
  return Response.json({ as_of: "2026-01-04T12:00:00Z", rows });
}
test("currency selection isolates campaigns, and a failed refresh preserves the last good data", async () => {
  const get = vi
    .fn()
    .mockResolvedValueOnce(
      response([
        delivery,
        { ...delivery, campaign: "campaign-eur", currency: "EUR" },
      ]),
    )
    .mockResolvedValueOnce(new Response(null, { status: 503 }));
  vi.stubGlobal("fetch", get);
  renderApp();
  await screen.findByText("campaign-eur");
  fireEvent.change(screen.getByLabelText("币种"), { target: { value: "USD" } });
  expect(screen.queryByText("campaign-eur")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "刷新快照" }));
  expect((await screen.findByRole("alert")).textContent).toContain(
    "保留上次结果",
  );
  expect(screen.getByText("campaign-usd")).toBeTruthy();
  expect(get).toHaveBeenCalledTimes(2);
});
test("missing snapshot is distinct from a valid empty report", async () => {
  vi.stubGlobal(
    "fetch",
    vi
      .fn()
      .mockResolvedValueOnce(new Response(null, { status: 404 }))
      .mockResolvedValueOnce(response([])),
  );
  renderApp();
  expect((await screen.findByRole("alert")).textContent).toContain(
    "make analytics",
  );
  fireEvent.click(screen.getByRole("button", { name: "刷新快照" }));
  await screen.findByText("本期没有投放记录");
  expect(screen.queryByRole("alert")).toBeNull();
});
