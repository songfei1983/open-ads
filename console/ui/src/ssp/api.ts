import { z } from "zod";
import { endpoint, validOrigin, idPattern } from "../delivery";

export const resources = {
  publishers: [
    "媒体方",
    "Publisher",
    "先创建媒体方，再为其关联网站或应用。暂停媒体方将影响下属广告位。",
  ],
  properties: [
    "媒体资源",
    "Property",
    "将网站域名或应用标识关联到媒体方。网站域名应与 DSP 投放定向一致。",
  ],
  policies: [
    "拍卖策略",
    "策略",
    "采用第一价格拍卖、严格底价与币种精确匹配。同价时按 DSP 优先级和 SSP 哈希决定。",
  ],
  placements: [
    "广告位",
    "Placement",
    "配置尺寸、底价与允许的来源。发布后可测试投放，网站广告位可获取 Tag。",
  ],
  supply: [
    "Supply 接入",
    "Supply endpoint",
    "管理服务端 OpenRTB 入口。保存时可轮换凭据，已保存的凭据不会回显。",
  ],
  "dsp-endpoints": [
    "DSP 连接",
    "DSP endpoint",
    "管理竞价地址、超时和回调域名。素材白名单由 DSP 同步。",
  ],
} as const;
export type Kind = keyof typeof resources;
export const paths: Record<Kind, string> = {
  publishers: "publishers",
  properties: "properties",
  policies: "auction-policies",
  placements: "placements",
  supply: "supply-endpoints",
  "dsp-endpoints": "dsp-endpoints",
};
export const isKind = (s: string): s is Kind => Object.hasOwn(resources, s);
const id = z.string().regex(/^[a-zA-Z0-9_-]+$/);
const str = z.string().optional(),
  num = z.int().nonnegative().optional(),
  list = z.array(z.string()).nullish();
const item = z.object({
  id,
  name: z.string(),
  version: z.int().positive(),
  published_version: z.int().nonnegative(),
  status: z.string(),
  publisher_id: str,
  property_id: str,
  media_type: str,
  external_id: str,
  type: str,
  auction_policy_id: str,
  width: num,
  height: num,
  floor_cpm_micros: num,
  currency: str,
  privacy_policy: str,
  allowed_origins: list,
  protocol_version: str,
  credential_configured: z.boolean().optional(),
  rate_limit_per_second: num,
  bid_url: str,
  callback_hosts: list,
  priority: z.int().optional(),
  timeout_ms: num,
  at: num,
  tie_breaker: str,
});
export type Item = z.infer<typeof item>;
const instance = z.object({
  instance_id: z.string().min(1),
  manifest_version: str,
  observed_version: z.string(),
  ready: z.boolean(),
  stale: z.boolean(),
  heartbeat_unix: num,
});
const event = z.object({
  event_id: id,
  aggregate_type: z.string(),
  aggregate_id: z.string(),
  aggregate_version: z.int(),
  created_at: z.string(),
  failed_attempts: z.int(),
  last_error_sanitized: str,
});
const creative = z.object({
  creative_id: id,
  asset_ref: z.string(),
  width_px: z.int(),
  height_px: z.int(),
  mime_type: z.string(),
  landing_url_host: z.string(),
  status: z.string(),
  review_state: z.string().optional(),
  version: z.int(),
});
export type Creative = z.infer<typeof creative>;
export async function request(
  path: string,
  options: RequestInit = {},
): Promise<unknown> {
  const response = await fetch("/api/ssp/admin/v1/" + path, {
    cache: "no-store",
    credentials: "omit",
    redirect: "error",
    ...options,
    headers: { "Content-Type": "application/json" },
  }).catch(() => {
    throw Error("SSP 服务不可达，请检查连接。");
  });
  const body = await response.json().catch(() => undefined);
  if (!response.ok) {
    const reason: Record<number, string> = {
      401: "认证失败",
      403: "权限不足",
      409: "版本或状态冲突，请关闭窗口并刷新",
      429: "请求过于频繁",
      503: "服务不可用",
    };
    const detail =
      typeof body?.message === "string" && !path.startsWith("supply-endpoints")
        ? " · " + body.message.slice(0, 200)
        : "";
    throw Error(
      "SSP " +
        (reason[response.status] ?? "请求失败") +
        "（HTTP " +
        response.status +
        "）" +
        detail,
    );
  }
  if (response.status === 204) return null;
  if (typeof body !== "object" || body === null)
    throw Error("服务返回无效数据，请核对状态，勿重复提交。");
  return body;
}
function parse<T>(schema: z.ZodType<T>, value: unknown) {
  const parsed = schema.safeParse(value);
  if (!parsed.success) throw Error("SSP 响应格式异常，请核对服务版本。");
  return parsed.data;
}
async function read<T>(
  url: string,
  schema: z.ZodType<T>,
  signal?: AbortSignal,
) {
  return parse(z.array(schema), await request(url, { signal }));
}
export async function load(signal?: AbortSignal) {
  const [
    publishers,
    properties,
    policies,
    placements,
    supply,
    dsp,
    pending,
    failed,
    instances,
  ] = await Promise.all([
    read(paths.publishers, item, signal),
    read(paths.properties, item, signal),
    read(paths.policies, item, signal),
    read(paths.placements, item, signal),
    read(paths.supply, item, signal),
    read(paths["dsp-endpoints"], item, signal),
    read("config-outbox?status=pending", event, signal),
    read("config-outbox?status=failed", event, signal),
    read("runtime/instances", instance, signal),
  ]);
  return {
    publishers,
    properties,
    policies,
    placements,
    supply,
    "dsp-endpoints": dsp,
    pending,
    failed,
    instances,
  };
}
export type Data = Awaited<ReturnType<typeof load>>;
export async function whitelist(key: string, signal: AbortSignal) {
  return (
    parse(
      z.object({ whitelist: z.array(creative).nullable() }),
      await request("dsp-endpoints/" + id.parse(key) + "/creative-whitelist", {
        signal,
      }),
    ).whitelist ?? []
  );
}
export async function reviewCreative(
  endpointID: string,
  creativeID: string,
  input: { decision: "approve" | "reject"; reviewer: string; note?: string },
  signal?: AbortSignal,
) {
  return request(
    "dsp-endpoints/" +
      id.parse(endpointID) +
      "/creative-reviews/" +
      id.parse(creativeID),
    { method: "POST", body: JSON.stringify(input), signal },
  );
}
export function loaded(r: Data["instances"][number], version: string) {
  return (
    r.ready &&
    !r.stale &&
    /^\d+$/.test(version) &&
    /^\d+$/.test(r.observed_version) &&
    BigInt(version) > 0n &&
    BigInt(r.observed_version) >= BigInt(version)
  );
}
export async function waitForPublish(
  kind: Kind,
  row: Item,
  value: unknown,
  signal: AbortSignal,
) {
  const target = z
    .object({ config_version: z.string().regex(/^\d+$/) })
    .safeParse(value);
  if (!target.success) return 0;
  for (let i = 0; i < 15 && !signal.aborted; i++) {
    await new Promise((resolve) => setTimeout(resolve, 400));
    const [items, instances] = await Promise.all([
      read(paths[kind], item, signal),
      read("runtime/instances", instance, signal),
    ]);
    const count = instances.filter((r) =>
      loaded(r, target.data.config_version),
    ).length;
    if (
      count &&
      items.some((r) => r.id === row.id && r.published_version >= row.version)
    )
      return count;
  }
  return 0;
}
export function testURL(row: Item, property?: Item) {
  const origins = row.allowed_origins ?? [];
  const origin =
    origins.find(
      (s) =>
        property?.type === "site" &&
        URL.parse(s)?.hostname === property.external_id,
    ) ?? origins[0];
  const q = new URLSearchParams({
    placement: row.id,
    width: String(row.width),
    height: String(row.height),
  });
  if (origin) q.set("origin", origin);
  return "/ui/test?" + q;
}
export function tag(row: Item, base: string) {
  const { width: w, height: h } = row;
  if (
    !validOrigin(base) ||
    !endpoint(base) ||
    !idPattern.test(row.id) ||
    !w ||
    !h ||
    ![w, h].every((n) => Number.isInteger(n) && n > 0 && n <= 10000)
  )
    return "";
  return `<div data-openads-placement="${row.id}" data-width="${w}" data-height="${h}" style="width:${w}px;max-width:100%;aspect-ratio:${w}/${h}"></div>
<script type="module" src="${base}/sdk/v1/openads-tag.js"></script>`;
}
export function payload(kind: Kind, form: FormData, existing?: Item) {
  const field = (k: string) => String(form.get(k) ?? "").trim();
  const values = (k: string) =>
    field(k)
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
  const common = {
    name: field("name"),
    ...(existing ? { version: existing.version } : {}),
  };
  const status = field("status");
  switch (kind) {
    case "publishers":
      return { ...common, status };
    case "properties":
      return {
        ...common,
        status,
        publisher_id: field("publisher_id"),
        type: field("type"),
        external_id: field("external_id"),
      };
    case "policies":
      return {
        ...common,
        at: 1,
        tie_breaker: "dsp_priority_then_ssp_hash",
        floor_enforcement: "strict",
        currency_policy: "exact_match",
      };
    case "placements": {
      const price = field("floor");
      if (!/^\d+(\.\d{1,6})?$/.test(price))
        throw Error("底价须为非负数，最多保留六位小数。");
      const [whole, fraction = ""] = price.split(".");
      const micros = Number(whole + fraction.padEnd(6, "0"));
      if (!Number.isSafeInteger(micros)) throw Error("底价超出精确范围。");
      return {
        ...common,
        status,
        property_id: field("property_id"),
        auction_policy_id: field("auction_policy_id"),
        media_type: field("media_type") || "banner",
        width: Number(field("width")),
        height: Number(field("height")),
        floor_cpm_micros: micros,
        currency: field("currency").toUpperCase(),
        privacy_policy: field("privacy_policy"),
        allowed_origins: values("allowed_origins"),
      };
    }
    case "supply":
      return {
        ...common,
        status,
        property_id: field("property_id"),
        protocol_version: "openrtb2.6",
        allowed_origins: values("allowed_origins"),
        rate_limit_per_second: Number(field("rate_limit_per_second")),
        ...(field("credential") ? { credential: field("credential") } : {}),
      };
    case "dsp-endpoints":
      return {
        ...common,
        status,
        bid_url: field("bid_url"),
        openrtb_profile: "openrtb2.6",
        callback_hosts: values("callback_hosts"),
        priority: Number(field("priority")),
        timeout_ms: Number(field("timeout_ms")),
      };
  }
}
