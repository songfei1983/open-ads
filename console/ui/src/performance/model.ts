import { z } from "zod";
import { deliveryRow } from "../snapshot";
const count = z.int().nonnegative();
const delivery = deliveryRow
  .extend({ mature: count, converted: count, purchases: count })
  .refine(
    (r) =>
      r.converted <= r.mature &&
      r.mature <= r.clicks &&
      r.converted <= r.purchases,
  );
const cohort = deliveryRow
  .pick({ advertiser: true, campaign: true, currency: true, day: true })
  .extend({
    kind: z.enum(["cohort", "example"]),
    customers: count,
    mature_customers: count,
    contribution_micros: z.int(),
  })
  .refine((r) => r.mature_customers <= r.customers);
type Delivery = z.infer<typeof delivery>;
type Cohort = z.infer<typeof cohort>;
export type Scope = {
  key: string;
  campaign: string;
  advertiser: string;
  currency: string;
  example: boolean;
  delivery: Delivery[];
  cohorts: Cohort[];
};
const schema = z.object({
  as_of: z.iso.datetime({ offset: true }),
  rows: z.array(z.union([delivery, cohort])),
});
export function parseSnapshot(value: unknown) {
  const result = schema.safeParse(value);
  if (!result.success) throw Error("快照字段或样本数量异常，请重新生成。");
  const groups = new Map<string, Scope>(),
    seen = new Set<string>();
  for (const row of result.data.rows) {
    const { campaign, advertiser, currency, day, kind } = row;
    const example = kind === "example";
    const key = JSON.stringify([example, advertiser, campaign, currency]);
    const unique = JSON.stringify([key, kind, day]);
    if (seen.has(unique)) throw Error("快照存在重复日记录，请核对来源。");
    seen.add(unique);
    if (!groups.has(key))
      groups.set(key, {
        key,
        advertiser,
        campaign,
        currency,
        example,
        delivery: [],
        cohorts: [],
      });
    const group = groups.get(key)!;
    if (row.kind === "delivery") group.delivery.push(row);
    else group.cohorts.push(row);
  }
  const scopes = Array.from(groups.values()).sort(
    (a, b) =>
      Number(a.example) - Number(b.example) ||
      Number(!a.delivery.length) - Number(!b.delivery.length) ||
      a.key.localeCompare(b.key),
  );
  for (const scope of scopes) {
    scope.delivery.sort((a, b) => a.day.localeCompare(b.day));
    scope.cohorts.sort((a, b) => b.day.localeCompare(a.day));
  }
  return {
    stamp:
      new Date(result.data.as_of).toISOString().slice(0, 19).replace("T", " ") +
      " UTC",
    scopes,
  };
}
export const missing = "暂无可计算数据";
const unit = 1000000n;
export function ratio(n: bigint, d: bigint, suffix = "") {
  if (d <= 0n) return missing;
  const scaled = ((n < 0n ? -n : n) * unit + d / 2n) / d;
  const frac = String(scaled % unit)
    .padStart(6, "0")
    .replace(/0+$/, "");
  return (
    (n < 0n && scaled ? "-" : "") +
    (scaled / unit).toLocaleString("en-US") +
    (frac ? "." + frac : "") +
    suffix
  );
}
export function summary(scope: Scope) {
  const sum = (
    key:
      | "clicks"
      | "mature"
      | "converted"
      | "purchases"
      | "impressions"
      | "spend_micros"
      | "net_revenue_micros",
  ) => scope.delivery.reduce((n, r) => n + BigInt(r[key]), 0n);
  const customers = (
    key: "customers" | "mature_customers" | "contribution_micros",
  ) => scope.cohorts.reduce((n, r) => n + BigInt(r[key]), 0n);
  const clicks = sum("clicks"),
    mature = sum("mature"),
    converted = sum("converted"),
    purchases = sum("purchases"),
    impressions = sum("impressions"),
    spend = sum("spend_micros"),
    revenue = sum("net_revenue_micros");
  const matureCustomers = customers("mature_customers"),
    totalCustomers = customers("customers"),
    currency = " " + scope.currency;
  return {
    clicks,
    mature,
    converted,
    purchases,
    impressions,
    spend,
    revenue,
    matureCustomers,
    totalCustomers,
    ctr: ratio(clicks * 100n, impressions, "%"),
    cvr: ratio(converted * 100n, mature, "%"),
    roas: ratio(revenue, spend, " ×"),
    ecpm: ratio(spend * 1000n, unit * impressions, currency),
    cpc: ratio(spend, unit * clicks, currency),
    cpa: ratio(spend, unit * purchases, currency),
    ltv: ratio(
      customers("contribution_micros"),
      unit * matureCustomers,
      currency,
    ),
  };
}
export function trend(rows: Delivery[], days: number) {
  const points = new Map(rows.map((r) => [r.day, r.impressions]));
  const end = Date.parse(rows.at(-1)!.day);
  const dates = Array.from({ length: days }, (_, i) =>
    new Date(end - (days - 1 - i) * 86400000).toISOString().slice(0, 10),
  );
  return {
    dates,
    points: dates.map((day) => points.get(day) ?? null),
    previous: [],
  };
}
export async function read(signal: AbortSignal) {
  const r = await fetch("/local-performance.json", {
    signal,
    cache: "no-store",
    credentials: "omit",
    redirect: "error",
  }).catch(() => {
    throw Error("读取本地快照失败，请检查连接。");
  });
  if (!r.ok)
    throw Error(
      "快照不可用（HTTP " +
        r.status +
        "）。请在仓库根目录运行 make analytics 后重新读取。",
    );
  return parseSnapshot(await r.json().catch(() => null));
}
