import { z } from "zod";
export const pages = {
  dashboard: [
    "投放总览",
    "核对已发布的活动、投放单元与素材，再检查预算和隔离记录。",
  ],
  campaigns: [
    "广告活动",
    "活动决定投放时间。保存为草稿后，需发布才会更新在线配置。",
  ],
  "line-items": [
    "投放单元",
    "设置 CPM、预算、素材和定向。金额使用微单位，1,000,000 微单位等于 1 个货币单位。",
  ],
  creatives: [
    "广告素材",
    "管理图片和 VAST 视频，查看关联投放单元与发布状态。视频保存后需同步至 SSP。",
  ],
  budgets: [
    "预算与租约",
    "租约占用包含待回收金额。请在投放单元调整预算，在消耗账本核对实际支出。",
  ],
  quarantine: [
    "账务隔离",
    "核对预留记录和隔离原因，仅在确认通知不可重放后标记为已处理。",
  ],
} as const;
export type Page = keyof typeof pages;
export const kinds = {
  campaigns: "Campaign",
  "line-items": "Line Item",
  creatives: "Creative",
};
export type Kind = keyof typeof kinds;
export function editable(key: Page): key is Kind {
  return Object.hasOwn(kinds, key);
}
const id = z.string().regex(/^[a-zA-Z0-9_-]+$/),
  str = z.string().optional(),
  num = z.int().optional(),
  list = z.array(z.string()).nullish();
const item = z.object({
  id,
  status: z.string(),
  version: z.int().positive(),
  config_version: str,
  publish_status: str,
  advertiser_id: str,
  campaign_id: str,
  starts_at: str,
  ends_at: str,
  bid_cpm_micros: num,
  currency: str,
  daily_budget_micros: num,
  lifetime_budget_micros: num,
  creative_ids: list,
  targeting: z
    .object({
      pace_daily: z.boolean().optional(),
      include_segments: list,
      exclude_segments: list,
      site_domains: list,
      page_path_prefixes: list,
      banner_sizes: z.array(z.object({ w: z.int(), h: z.int() })).nullish(),
    })
    .nullish(),
  asset_ref: str,
  format: str,
  width_px: num,
  height_px: num,
  landing_url: str,
});
export type Item = z.infer<typeof item>;
const status = z.object({
  manifest_version: z.int().nonnegative(),
  loaded_snapshot_version: z.string(),
  outbox_pending_count: z.int().nonnegative(),
});
const budget = z.object({
  line_item_id: id,
  budget_scope: z.string(),
  period_start: str,
  currency: z.string(),
  budget_limit_micros: z.int(),
  spent_micros: z.int(),
  leased_micros: z.int(),
  available_micros: z.int(),
  grace_held_micros: num,
  first_reclaim_at: str,
  status: z.string(),
});
const record = z.object({
  quarantine_id: id,
  reservation_id: str,
  reason_code: str,
  outcome: str,
  received_at: z.string(),
  status: z.string(),
  resolution_reason: str,
  source_event_key: str,
});
export async function request(
  path: string,
  method = "GET",
  body?: unknown,
  signal?: AbortSignal,
) {
  const form = body instanceof FormData;
  const r = await fetch("/api/dsp/admin/v1/" + path, {
    method,
    signal,
    credentials: "omit",
    cache: "no-store",
    redirect: "error",
    headers:
      form || body === undefined ? {} : { "Content-Type": "application/json" },
    body: form ? body : JSON.stringify(body),
  }).catch(() => {
    throw Error("DSP 连接中断，请核对服务状态后再操作。");
  });
  if (!r.ok) {
    const reason: Record<number, string> = {
      401: "认证失败",
      403: "权限不足",
      409: "版本冲突，请保留输入并刷新核对",
      400: "配置无效，请检查字段",
      503: "服务不可用",
    };
    throw Error((reason[r.status] ?? "请求失败") + "（HTTP " + r.status + "）");
  }
  if (r.status === 204) return null;
  return r.json().catch(() => {
    throw Error("响应无效，请核对状态，勿重复提交。");
  }) as Promise<unknown>;
}
async function read<T>(
  path: string,
  schema: z.ZodType<T>,
  signal: AbortSignal,
) {
  const result = schema.safeParse(
    await request(path, "GET", undefined, signal),
  );
  if (!result.success)
    throw Error("DSP 数据格式异常，请检查 " + path + " 接口。");
  return result.data;
}
export async function load(signal: AbortSignal) {
  const [info, advertisers, campaigns, lines, creatives, budgets, quarantine] =
    await Promise.all([
      read("status", status, signal),
      read(
        "advertisers",
        z.array(
          z.object({ id, status: z.string(), default_currency: z.string() }),
        ),
        signal,
      ),
      read("campaigns", item.array(), signal),
      read("line-items", item.array(), signal),
      read("creatives", item.array(), signal),
      read("budgets", budget.array(), signal),
      read("quarantine", record.array(), signal),
    ]);
  return {
    info,
    advertisers,
    campaigns,
    "line-items": lines,
    creatives,
    budgets,
    quarantine,
  };
}
export type Data = Awaited<ReturnType<typeof load>>;
export function confirmed(
  info: Data["info"],
  items: Item[],
  row: Item,
  target: string,
) {
  return (
    !!target.trim() &&
    info.outbox_pending_count === 0 &&
    info.manifest_version > 0 &&
    /^\d+$/.test(info.loaded_snapshot_version) &&
    BigInt(info.loaded_snapshot_version) >= BigInt(info.manifest_version) &&
    items.some(
      (r) =>
        r.id === row.id &&
        r.version === row.version &&
        r.config_version === target &&
        r.publish_status === "published",
    )
  );
}
export async function verify(
  kind: Kind,
  row: Item,
  response: unknown,
  signal: AbortSignal,
) {
  const result = z
    .object({ config_version: z.string().min(1) })
    .safeParse(response);
  if (!result.success) return false;
  for (let i = 0; i < 8 && !signal.aborted; i++) {
    await new Promise((resolve) => setTimeout(resolve, i ? 2000 : 600));
    if (signal.aborted) return false;
    try {
      const [info, items] = await Promise.all([
        read("status", status, signal),
        read(kind, item.array(), signal),
      ]);
      if (confirmed(info, items, row, result.data.config_version)) return true;
    } catch {
      /* Retry transient reads only. */
    }
  }
  return false;
}
export function localTime(iso: string) {
  const d = new Date(iso);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 19);
}
export async function payload(
  kind: Kind | "advertisers",
  f: FormData,
  row?: Item,
) {
  const get = (k: string) => String(f.get(k) ?? "").trim();
  const common = {
    status: get("status"),
    ...(row ? { version: row.version } : {}),
  };
  if (kind === "advertisers")
    return { ...common, default_currency: get("currency") };
  if (kind === "campaigns") {
    const start = new Date(get("starts_at")),
      end = get("ends_at") ? new Date(get("ends_at")) : null;
    if (!Number.isFinite(start.getTime()) || (end && !(end > start)))
      throw Error("结束时间必须晚于开始时间。");
    return {
      ...common,
      advertiser_id: get("advertiser_id"),
      starts_at: start.toISOString(),
      ends_at: end?.toISOString(),
    };
  }
  if (kind === "creatives") {
    const url = URL.parse(get("landing_url"));
    if (url?.protocol !== "https:" || url.username || url.password)
      throw Error("请输入不含凭据的 HTTPS 落地页。");
    let ref = row?.asset_ref;
    const file = f.get("asset");
    if (file instanceof File && file.name) {
      if (!file.size || file.size > 10485760)
        throw Error("请选择不超过 10 MB 的非空图片。");
      const hash = Array.from(
        new Uint8Array(
          await crypto.subtle.digest("SHA-256", await file.arrayBuffer()),
        ),
        (b) => b.toString(16).padStart(2, "0"),
      ).join("");
      const data = new FormData();
      data.set("file", file);
      data.set("expected_sha256", hash);
      const saved = z
        .object({
          asset_ref: z.string().min(1),
          actual_sha256: z.literal(hash),
        })
        .safeParse(await request("creative-assets", "POST", data));
      if (!saved.success) throw Error("无法确认素材上传结果，请核对文件。");
      ref = saved.data.asset_ref;
    }
    if (!ref) throw Error("请选择素材文件。");
    return { ...common, asset_ref: ref, landing_url: get("landing_url") };
  }
  const amount = (key: string) => {
    const n = Number(get(key));
    if (!Number.isSafeInteger(n) || n <= 0)
      throw Error("金额必须为精确的正整数微单位。");
    return n;
  };
  const creative_ids = f.getAll("creative_ids").map(String);
  if (!creative_ids.length) throw Error("至少关联一个素材。");
  const values = (key: string) =>
    get(key)
      .split(/[,，\n]/)
      .map((v) => v.trim())
      .filter(Boolean);
  const sizes = values("banner_sizes").map((v) => {
    if (!/^\d+[x×]\d+$/.test(v)) throw Error("请按 728x90 格式输入尺寸。");
    const [w, h] = v.split(/[x×]/).map(Number);
    if (![w, h].every((n) => n >= 1 && n <= 10000))
      throw Error("宽高须在 1 到 10000 之间。");
    return { w, h };
  });
  const targeting: Record<string, unknown> = {};
  if (sizes.length) targeting.banner_sizes = sizes;
  if (f.has("pace_daily")) targeting.pace_daily = true;
  for (const k of [
    "include_segments",
    "exclude_segments",
    "site_domains",
    "page_path_prefixes",
  ])
    if (values(k).length) targeting[k] = values(k);
  return {
    ...common,
    campaign_id: row?.campaign_id ?? get("campaign_id"),
    bid_cpm_micros: amount("bid"),
    currency: get("currency"),
    daily_budget_micros: amount("daily"),
    lifetime_budget_micros: amount("lifetime"),
    creative_ids,
    targeting,
    starts_at: row?.starts_at,
    ends_at: row?.ends_at,
  };
}
