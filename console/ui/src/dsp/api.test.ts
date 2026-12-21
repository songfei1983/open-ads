import { it, expect } from "vitest";
import { confirmed, payload, localTime } from "./api";
const info = {
  manifest_version: 12,
  outbox_pending_count: 0,
  loaded_snapshot_version: "12",
};
const row = {
  id: "demo",
  version: 2,
  status: "active",
  config_version: "cfg",
  publish_status: "published",
};
it("requires the submitted version, config, empty outbox and loaded manifest", () => {
  expect(confirmed(info, [row], row, "cfg")).toBe(true);
  for (const patch of [
    { version: 1 },
    { id: "other" },
    { publish_status: "draft" },
    { config_version: "old" },
  ])
    expect(confirmed(info, [{ ...row, ...patch }], row, "cfg")).toBe(false);
  for (const patch of [
    { outbox_pending_count: 1 },
    { loaded_snapshot_version: "11" },
    { loaded_snapshot_version: "12e1" },
    { manifest_version: 0 },
  ])
    expect(confirmed({ ...info, ...patch }, [row], row, "cfg")).toBe(false);
});
it("campaign dates use local display and require a forward interval", async () => {
  const f = new FormData();
  const iso = "2026-12-12T01:02:03.000Z";
  f.set("starts_at", localTime(iso));
  expect(await payload("campaigns", f, row)).toMatchObject({
    starts_at: iso,
    version: 2,
  });
  f.set("ends_at", localTime(iso));
  await expect(payload("campaigns", f)).rejects.toThrow("晚于");
});
it("retains campaign, budget and targeting on line item edits", async () => {
  const f = new FormData();
  for (const [k, v] of Object.entries({
    bid: "4200000",
    daily: "10000000",
    lifetime: "30000000",
    currency: "USD",
    banner_sizes: "728x90,300×250",
    include_segments: "a,b",
    pace_daily: "on",
    creative_ids: "asset",
  }))
    f.set(k, v);
  expect(
    await payload("line-items", f, { ...row, campaign_id: "parent" }),
  ).toMatchObject({
    campaign_id: "parent",
    version: 2,
    bid_cpm_micros: 4200000,
    daily_budget_micros: 10000000,
    lifetime_budget_micros: 30000000,
    creative_ids: ["asset"],
    targeting: {
      pace_daily: true,
      include_segments: ["a", "b"],
      banner_sizes: [
        { w: 728, h: 90 },
        { w: 300, h: 250 },
      ],
    },
  });
  f.set("banner_sizes", "0x1");
  await expect(payload("line-items", f)).rejects.toThrow("宽高");
  f.delete("banner_sizes");
  f.set("bid", "9007199254740993");
  await expect(payload("line-items", f)).rejects.toThrow("正整数");
});
it("keeps the asset on metadata-only edits and rejects unsafe links", async () => {
  const f = new FormData();
  f.set("landing_url", "https://example.test/");
  expect(
    await payload("creatives", f, { ...row, asset_ref: "img" }),
  ).toMatchObject({ version: 2, asset_ref: "img" });
  f.set("landing_url", "http://example.test/");
  await expect(payload("creatives", f, row)).rejects.toThrow("HTTPS");
});
