import { it, expect } from "vitest";
import { parseSnapshot, summary, trend, ratio, missing } from "./model";
const base = {
  advertiser: "a",
  campaign: "brand",
  currency: "USD",
  day: "2026-01-01",
};
const delivery = {
  ...base,
  kind: "delivery",
  clicks: 200,
  impressions: 10000,
  mature: 150,
  converted: 10,
  purchases: 20,
  net_revenue_micros: 210000000,
  spend_micros: 42000000,
};
const cohort = {
  ...base,
  kind: "cohort",
  customers: 10,
  mature_customers: 5,
  contribution_micros: 100000000,
};
const read = (...rows: unknown[]) =>
  parseSnapshot({ as_of: "2026-01-03T09:00:00+09:00", rows });
it("distinguishes mature converting clicks from total purchases", () => {
  const m = summary(read(delivery, cohort).scopes[0]);
  expect(m).toMatchObject({
    roas: "5 ×",
    ctr: "2%",
    cvr: "6.666667%",
    ecpm: "4.2 USD",
    cpa: "2.1 USD",
    cpc: "0.21 USD",
    ltv: "20 USD",
  });
});
it("isolates advertiser, campaign, currency and example orders", () => {
  const data = read(
    { ...cohort, kind: "example" },
    delivery,
    { ...delivery, currency: "JPY" },
    { ...delivery, campaign: "another" },
    { ...delivery, advertiser: "b" },
  );
  expect(data.scopes).toHaveLength(5);
  expect(
    data.scopes.filter((s) => !s.example).every((s) => s.cohorts.length === 0),
  ).toBe(true);
  expect(data.scopes.at(-1)?.example).toBe(true);
});
it("distinguishes absent denominators from zero outcomes and handles negative contribution", () => {
  expect(ratio(1n, 0n)).toBe(missing);
  expect(ratio(0n, 10n, "%")).toBe("0%");
  expect(ratio(-1n, 1000000n)).toBe("-0.000001");
  expect(
    summary(
      read({ ...cohort, mature_customers: 0, contribution_micros: 0 })
        .scopes[0],
    ).ltv,
  ).toBe(missing);
});
it("uses UTC and preserves gaps and observed zeros", () => {
  const data = read(
    {
      ...delivery,
      day: "2026-01-03",
      impressions: 0,
      clicks: 0,
      mature: 0,
      converted: 0,
      purchases: 0,
    },
    delivery,
  );
  expect(data.stamp).toBe("2026-01-03 00:00:00 UTC");
  expect(trend(data.scopes[0].delivery, 3).points).toEqual([10000, null, 0]);
});
it("rejects duplicate rows and impossible conversion counts", () => {
  expect(() => read(delivery, delivery)).toThrow();
  expect(() => read({ ...delivery, converted: 151 })).toThrow();
  expect(() => read({ ...cohort, mature_customers: 11 })).toThrow();
});
