import { z } from "zod";
// Keep schema validation compatible with the Console script policy.
z.config({ jitless: true });
export const deliveryRow = z.object({
  kind: z.literal("delivery"),
  advertiser: z.string().min(1),
  campaign: z.string().min(1),
  currency: z.string().regex(/^[A-Z]{3}$/),
  day: z.iso.date(),
  clicks: z.int().nonnegative(),
  impressions: z.int().nonnegative(),
  spend_micros: z.int().nonnegative(),
  net_revenue_micros: z.int(),
});
export const snapshot = z.object({
  as_of: z.iso.datetime({ offset: true }),
  rows: z
    .array(z.object({ kind: z.string() }).passthrough())
    .transform((rows) => rows.filter((r) => r.kind === "delivery"))
    .pipe(z.array(deliveryRow)),
});
type Delivery = z.infer<typeof deliveryRow>;
export const money = (v: bigint) =>
  (v / 1000000n).toLocaleString("en-US") +
  "." +
  (v % 1000000n)
    .toString()
    .padStart(6, "0")
    .replace(/0{1,4}$/, "");
export function totals(rows: Delivery[]) {
  let spend = 0n,
    revenue = 0n,
    impressions = 0,
    clicks = 0;
  for (const r of rows) {
    spend += BigInt(r.spend_micros);
    revenue += BigInt(r.net_revenue_micros);
    impressions += r.impressions;
    clicks += r.clicks;
  }
  return {
    impressions,
    clicks,
    spend,
    ctr: impressions ? ((100 * clicks) / impressions).toFixed(2) + "%" : "—",
    roas: spend ? (Number(revenue) / Number(spend)).toFixed(2) + "×" : "—",
  };
}
export function report(
  data: z.infer<typeof snapshot>,
  currency: string,
  days: number,
) {
  const end = Date.parse(data.as_of);
  const dates = Array.from({ length: days * 2 }, (_, i) =>
    new Date(end - (days * 2 - i - 1) * 86400000).toISOString().slice(0, 10),
  );
  const rows = data.rows.filter((r) => r.currency === currency);
  const daily = new Map<string, number>(),
    groups = new Map<string, Delivery[]>();
  for (const r of rows) {
    daily.set(r.day, (daily.get(r.day) ?? 0) + r.impressions);
    if (r.day < dates[days] || r.day > dates.at(-1)!) continue;
    const key = JSON.stringify([r.advertiser, r.campaign]);
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key)!.push(r);
  }
  const campaigns = Array.from(groups.values(), (rs) => ({
    campaign: rs[0].campaign,
    advertiser: rs[0].advertiser,
    ...totals(rs),
  }));
  return {
    campaigns,
    summary: totals([...groups.values()].flat()),
    dates: dates.slice(days),
    points: dates.slice(days).map((d) => daily.get(d) ?? null),
    previous: dates.slice(0, days).map((d) => daily.get(d) ?? null),
  };
}
