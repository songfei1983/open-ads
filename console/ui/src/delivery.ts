import { z } from "zod";
import { beginBrowserTrace } from "./browserTrace";
export const DEFAULT_SSP = "http://127.0.0.1:8080";
export const idPattern = /^[0-9a-f]{32}$/;
export const formats = [
  ["首页顶部横幅", 728, 90],
  ["文章内嵌", 300, 250],
  ["移动端横幅", 320, 50],
] as const;
const dimension = z.int().min(1).max(10000);
const placement = z.object({
  id: z.string().regex(idPattern),
  name: z.string().optional(),
  media_type: z.enum(["banner", "video"]).optional(),
  privacy_policy: z.enum(["no_identity", "consent_required"]).optional(),
  width: dimension,
  height: dimension,
  status: z.literal("active"),
  published_version: z.int().positive(),
  version: z.int(),
  allowed_origins: z.array(z.string()),
  floor_cpm_micros: z.int().optional(),
  currency: z.string().optional(),
});
export type Placement = z.infer<typeof placement>;
export function eligible(data: unknown, origin: string, browser: string) {
  if (!Array.isArray(data)) return [];
  return data
    .flatMap((p) => {
      const { data: r } = placement.safeParse(p);
      return r &&
        r.published_version === r.version &&
        r.allowed_origins.includes(browser) &&
        r.allowed_origins.includes(origin)
        ? [r]
        : [];
    })
    .sort(
      (a, b) =>
        Number(/^demo /i.test(b.name ?? "")) -
          Number(/^demo /i.test(a.name ?? "")) ||
        (a.name ?? "").localeCompare(b.name ?? ""),
    );
}
export function endpoint(value: string) {
  try {
    const url = new URL(value);
    if (
      url.username ||
      url.password ||
      !(
        url.protocol === "https:" ||
        (url.protocol === "http:" &&
          ["localhost", "127.0.0.1"].includes(url.hostname))
      )
    )
      return;
    url.search = "";
    url.hash = "";
    url.pathname = url.pathname.replace(/\/+$/, "");
    if (!url.pathname.endsWith("/sdk/v1/ad-requests"))
      url.pathname = url.pathname.replace(/\/+$/, "") + "/sdk/v1/ad-requests";
    return url;
  } catch {
    return;
  }
}
export function validOrigin(value: string) {
  try {
    const url = new URL(value);
    return /^https?:$/.test(url.protocol) && url.origin === value;
  } catch {
    return false;
  }
}
export type Fields = {
  placement: string;
  width: number;
  height: number;
  origin: string;
  path: string;
  url: string;
  consent: boolean;
  scenario: "filled" | "no_fill" | "error";
};
export type Result = {
  status: Fields["scenario"];
  http: number | null;
  duration: number;
  requestId: string;
  render?: string;
  vast?: string;
  eventToken?: string;
  impressionURL?: string;
  message?: string;
  stages: [string, number][];
};
export async function deliver(
  fields: Fields,
  live: boolean,
  signal: AbortSignal,
): Promise<Result> {
  const requestId = Array.from(
    crypto.getRandomValues(new Uint8Array(16)),
    (b) => b.toString(16).padStart(2, "0"),
  ).join("");
  const started = performance.now();
  if (!live) {
    await new Promise<void>((resolve) => {
      const timer = setTimeout(resolve, 320);
      signal.addEventListener(
        "abort",
        () => {
          clearTimeout(timer);
          resolve();
        },
        { once: true },
      );
    });
    const status = fields.scenario;
    const stages: [string, number][] = [
      ["请求验证", 3],
      ["配置快照", 6],
      ["DSP 竞价", status === "no_fill" ? 30 : 49],
      ["响应处理", 9],
    ];
    return {
      requestId,
      status,
      http: status === "error" ? 503 : 200,
      duration: stages.reduce((n, [, ms]) => n + ms, 0),
      stages,
      message:
        status === "error"
          ? "模拟服务暂时不可用。切换场景后重新发送。"
          : undefined,
    };
  }
  const url = endpoint(fields.url);
  let http: number | null = null;
  function result(
    status: Result["status"],
    message?: string,
    render?: string,
  ): Result {
    const duration = Math.round(performance.now() - started);
    return {
      requestId,
      status,
      http,
      duration,
      message,
      render,
      stages: [["SSP Client API", duration]],
    };
  }
  if (!url) return result("error", "请检查 SSP 地址。");
  const browserTrace = beginBrowserTrace(url);
  const timeout = AbortSignal.timeout(1000);
  try {
    const response = await fetch(browserTrace?.url ?? url, {
      method: "POST",
      credentials: "omit",
      redirect: "error",
      referrerPolicy: "no-referrer",
      cache: "no-store",
      signal: AbortSignal.any([timeout, signal]),
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        request_id: requestId,
        placement_id: fields.placement,
        slot: { id: "portal-live", width: fields.width, height: fields.height },
        page: { origin: fields.origin, path: fields.path },
        consent: {
          source: "test-fixture",
          value: fields.consent ? "sandbox-consent-demo-01" : "",
        },
      }),
    });
    http = response.status;
    if (!response.ok)
      return result(
        "error",
        http === 403
          ? "请检查广告位授权和允许的来源。"
          : "服务返回错误，请核对配置与服务状态。",
      );
    const body = await response.json();
    if (body?.status === "no_fill") return result("no_fill");
    if (body?.status !== "filled")
      return result("error", "响应格式异常，请核对 SSP 接口。");
    if (body.ad?.format === "vast") {
      if (typeof body.ad.vast_xml !== "string" || typeof body.ad.event_token !== "string")
        return result("error", "视频响应缺少 VAST 或曝光凭证。");
      return { ...result("filled"), vast: body.ad.vast_xml,
        eventToken: body.ad.event_token, impressionURL: url.origin === new URL(DEFAULT_SSP).origin
          ? "/api/video-impressions" : new URL("/sdk/v1/impressions", url).href };
    }
    const render = URL.parse(body.ad?.render_url);
    if (
      !render ||
      render.origin !== url.origin ||
      render.protocol !== url.protocol ||
      render.username ||
      render.password
    )
      return result("error", "素材地址无效或与 SSP 不同源，已阻止加载。");
    return result("filled", undefined, render.href);
  } catch {
    return result(
      "error",
      timeout.aborted
        ? "请求超过 1 秒，请检查 SSP 服务。"
        : http
          ? "响应无法解析，请核对接口。"
          : "无法读取响应，请检查地址、服务状态和跨域配置。",
    );
  } finally {
    browserTrace?.finish(http ?? 0);
  }
}
