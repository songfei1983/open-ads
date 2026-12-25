import { afterEach, expect, it, vi } from "vitest";
import {
  loaded,
  isKind,
  payload,
  reviewCreative,
  tag,
  testURL,
} from "./api";
const row = {
  id: "a".repeat(32),
  name: "demo",
  width: 728,
  height: 90,
  status: "active",
  version: 2,
  published_version: 1,
};
it("compares exact runtime versions and rejects stale or invalid evidence", () => {
  const r = {
    instance_id: "ssp",
    observed_version: "9007199254740992",
    ready: true,
    stale: false,
  };
  expect(loaded(r, "9007199254740993")).toBe(false);
  expect(loaded(r, "0001")).toBe(true);
  expect(loaded({ ...r, stale: true }, "1")).toBe(false);
  expect(loaded({ ...r, ready: false }, "1")).toBe(false);
  expect(loaded(r, "0")).toBe(false);
  expect(loaded(r, "1e2")).toBe(false);
});
it("preserves micro CPM without rounding", () => {
  const f = new FormData();
  f.set("floor", "1.000001");
  expect(payload("placements", f, row)).toMatchObject({
    floor_cpm_micros: 1000001,
    version: 2,
  });
  for (const price of ["1.0000001", "-1", "1e2", "9007199254.740992"]) {
    f.set("floor", price);
    expect(() => payload("placements", f)).toThrow();
  }
});
it("only rotates a supplied credential", () => {
  const f = new FormData();
  f.set("credential", " ");
  expect(payload("supply", f, row)).not.toHaveProperty("credential");
  f.set("credential", "rotate");
  expect(payload("supply", f, row)).toMatchObject({
    credential: "rotate",
    version: 2,
  });
});
it("keeps resource-specific fields and rejects inherited routes", () => {
  const f = new FormData();
  f.set("name", "demo");
  f.set("callback_hosts", "a.test, b.test,");
  f.set("publisher_id", row.id);
  expect(payload("publishers", f)).toEqual({ name: "demo", status: "" });
  expect(payload("properties", f)).toMatchObject({ publisher_id: row.id });
  expect(payload("policies", f)).toMatchObject({
    at: 1,
    floor_enforcement: "strict",
    currency_policy: "exact_match",
  });
  expect(payload("dsp-endpoints", f)).toMatchObject({
    callback_hosts: ["a.test", "b.test"],
  });
  expect(isKind("__proto__")).toBe(false);
});
it("matches the publisher origin and only embeds trusted syntax", () => {
  const origin = "https://publisher.test";
  const url = testURL(
    { ...row, allowed_origins: ["https://other.test", origin] },
    { ...row, type: "site", external_id: "publisher.test" },
  );
  expect(new URL(url, origin).searchParams.get("origin")).toBe(origin);
  expect(tag(row, origin)).toContain(origin + "/sdk/v1/openads-tag.js");
  expect(tag(row, "https://user@publisher.test")).toBe("");
  expect(tag({ ...row, id: '" onclick="' }, origin)).toBe("");
});
afterEach(() => vi.restoreAllMocks());
it("posts an audited review decision to the creative-specific route", async () => {
  const spy = vi
    .spyOn(globalThis, "fetch")
    .mockResolvedValue(
      new Response(JSON.stringify({ review_state: "approved" }), {
        status: 200,
        headers: { "content-type": "application/json" },
      }),
    );
  const endpointID = "a".repeat(32),
    creativeID = "b".repeat(32);
  await reviewCreative(endpointID, creativeID, {
    decision: "approve",
    reviewer: "ops@example.test",
    note: "素材合规",
  });
  expect(spy).toHaveBeenCalledOnce();
  const [url, init] = spy.mock.calls[0];
  expect(String(url)).toBe(
    "/api/ssp/admin/v1/dsp-endpoints/" +
      endpointID +
      "/creative-reviews/" +
      creativeID,
  );
  expect(init).toMatchObject({ method: "POST", redirect: "error" });
  expect(JSON.parse(String(init?.body))).toEqual({
    decision: "approve",
    reviewer: "ops@example.test",
    note: "素材合规",
  });
});
