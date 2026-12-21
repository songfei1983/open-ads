import { test, expect } from "vitest";
import { report, snapshot, money } from "./snapshot";
const example = {
  kind: "delivery",
  advertiser: "a",
  campaign: "1",
  currency: "USD",
  day: "2026-02-01",
  clicks: 1,
  impressions: 4,
  spend_micros: 4200,
  net_revenue_micros: 8400,
};
const data = {
  as_of: "2026-02-02T00:30:00+02:00",
  rows: [
    example,
    { ...example, currency: "EUR" },
    { ...example, day: "2026-01-25" },
    { ...example, day: "2026-02-02" },
    { kind: "example" },
  ],
};
test("UTC periods isolate currencies, advertisers and synthetic rows", () => {
  const d = snapshot.parse(data);
  const r = report(d, "USD", 7);
  expect(r.summary).toEqual({
    impressions: 4,
    clicks: 1,
    spend: 4200n,
    ctr: "25.00%",
    roas: "2.00×",
  });
  expect(r.points).toEqual([null, null, null, null, null, null, 4]);
  expect(r.previous).toEqual(r.points);
  expect(report(d, "USD", 30).summary.impressions).toBe(8);
  expect(report(d, "JPY", 30).summary.roas).toBe("—");
  expect(
    report(
      { ...d, rows: [...d.rows, { ...d.rows[0], advertiser: "b" }] },
      "USD",
      7,
    ).campaigns,
  ).toHaveLength(2);
});
test("reject unsafe input and retain micros", () => {
  expect(
    snapshot.safeParse({
      ...data,
      rows: [{ ...example, spend_micros: 2 ** 53 }],
    }).success,
  ).toBe(false);
  expect(money(9007199254740993n)).toBe("9,007,199,254.740993");
  expect(money(4200n)).toBe("0.0042");
  expect(money(1000000n)).toBe("1.00");
});
