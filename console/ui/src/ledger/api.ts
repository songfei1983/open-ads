import { z } from "zod";
import { views, type View } from "./views";
export const limits = [25, 50, 100, 200];
const text = z.string().min(1);
const common = z.object({
  currency: z.string().regex(/^[A-Z]{3}$/),
  amount_micros: z
    .bigint()
    .min(-(1n << 63n))
    .max((1n << 63n) - 1n),
});
const entry = common.extend({
  entry_id: text,
  source_event_id: text,
  entry_type: text,
  recorded_at: text,
  reverses_entry_id: text.optional(),
});
const notice = common.extend({
  event_id: text,
  source_event_key: text,
  status: text,
  attempt_count: z.int().nonnegative(),
  next_attempt_at: text.optional(),
  last_http_status: z.int().optional(),
});
export type Row = {
  id: string;
  reference: string;
  amount: bigint;
  currency: string;
  type: string;
  recorded?: string;
  reverses?: string;
  attempts?: number;
  next?: string;
  http?: number;
};
export function parseRows(raw: string, view: View): Row[] {
  // Read the original JSON integer before IEEE-754 rounding, or fail closed on older engines.
  const value: unknown = JSON.parse(
    raw,
    (key: string, v: unknown, context?: { source?: string }) => {
      if (key !== "amount_micros" || typeof v !== "number") return v;
      const digits =
        context?.source ?? (Number.isSafeInteger(v) ? String(v) : "");
      if (!/^-?\d{1,19}$/.test(digits)) throw Error("Invalid amount");
      return BigInt(digits);
    },
  );
  const rows: Row[] =
    view === "outbox"
      ? notice
          .array()
          .parse(value)
          .map((r) => ({
            id: r.event_id,
            reference: r.source_event_key,
            amount: r.amount_micros,
            currency: r.currency,
            type: r.status,
            attempts: r.attempt_count,
            next: r.next_attempt_at,
            http: r.last_http_status,
          }))
      : entry
          .array()
          .parse(value)
          .map((r) => ({
            id: r.entry_id,
            reference: r.source_event_id,
            amount: r.amount_micros,
            currency: r.currency,
            type: r.entry_type,
            recorded: r.recorded_at,
            reverses: r.reverses_entry_id,
          }));
  if (new Set(rows.map((r) => r.id)).size !== rows.length)
    throw Error("Duplicate ledger row");
  return rows;
}
export function decimal(amount: bigint) {
  const digits = (amount < 0n ? -amount : amount).toString().padStart(7, "0");
  const fraction = digits.slice(-6).replace(/0+$/, "").padEnd(2, "0");
  return (
    (amount < 0n ? "-" : "") +
    BigInt(digits.slice(0, -6)).toLocaleString("en-US") +
    "." +
    fraction
  );
}
export function totals(rows: Row[]) {
  const sums = new Map<string, bigint>();
  for (const row of rows)
    sums.set(row.currency, (sums.get(row.currency) ?? 0n) + row.amount);
  return Array.from(sums).sort(([a], [b]) => a.localeCompare(b));
}
export async function load(view: View, limit: number, signal: AbortSignal) {
  if (!limits.includes(limit)) throw Error("无效的记录条数。");
  const response = await fetch("/api/" + views[view].path + "?limit=" + limit, {
    method: "GET",
    signal,
    cache: "no-store",
    credentials: "omit",
    redirect: "error",
  }).catch(() => {
    throw Error("账务服务不可达，请检查连接。");
  });
  if (!response.ok) {
    const reason: Record<number, string> = {
      401: "认证失败",
      403: "权限不足",
      429: "请求过于频繁",
      502: "上游不可达",
      503: "服务暂不可用",
    };
    throw Error(
      (reason[response.status] ?? "账务查询失败") +
        "（HTTP " +
        response.status +
        "）",
    );
  }
  try {
    return parseRows(await response.text(), view);
  } catch {
    throw Error("账务记录格式或金额精度异常，请核对服务端记录。");
  }
}
