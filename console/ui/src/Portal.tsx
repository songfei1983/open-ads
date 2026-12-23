import { useState, useEffect, useRef } from "react";
import { useForm } from "react-hook-form";
import { Send, Copy, ArrowUpRight, MonitorPlay } from "lucide-react";
import {
  deliver,
  DEFAULT_SSP,
  eligible,
  endpoint,
  formats,
  idPattern,
  validOrigin,
  type Result,
  type Fields,
  type Placement,
} from "./delivery";
import { Button, Input, Select, Field, Toast } from "./components/ui";
import { DemoVideoPlayer } from "./VideoPreview";
import "./portal.css";

function Preview({
  result,
  live,
  width,
  height,
  loading,
  video,
}: {
  result?: Result;
  live: boolean;
  width: number;
  height: number;
  loading: boolean;
  video: boolean;
}) {
  const [copied, setCopied] = useState("");
  const summary = result && {
    mode: live ? "live" : "simulate",
    request_id: result.requestId,
    outcome: result.status,
    http_status: result.http,
    duration_ms: result.duration,
    stages: result.stages,
  };
  async function copy(text: string, label: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(label + "已复制");
    } catch {
      setCopied("复制失败，请手动选择内容。");
    }
  }
  return (
    <section className="panel pad preview">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <h2>广告预览</h2>
        <span
          role="status"
          id="result-badge"
          className={result?.status === "filled" ? "accent" : ""}
        >
          {loading
            ? "请求中…"
            : result
              ? (live ? "真实API" : "模拟") +
                " · " +
                { filled: "广告已填充", no_fill: "无填充", error: "请求失败" }[
                  result.status
                ]
              : "等待请求"}
        </span>
      </div>
      <div className="stage">
        {!result ? (
          <div>
            <MonitorPlay size={36} />
            <p>{loading ? "等待响应…" : "发送请求后在这里预览广告"}</p>
          </div>
        ) : result.status === "error" ? (
          <div role="alert">
            <h2>{result.http ? "HTTP " + result.http : "请求未完成"}</h2>
            <p>{result.message}</p>
          </div>
        ) : result.status === "no_fill" ? (
          <div>
            <h2>请求成功，本次没有匹配广告</h2>
            <p>
              {live
                ? "请核对广告位发布状态、底价、尺寸和 DSP 连接。"
                : "这是模拟的正常无填充响应，可切换至广告填充场景。"}
            </p>
            {live && (
              <div className="flex gap-4 justify-center mt-3 flex-wrap">
                <a className="accent" href="/ui/ssp#placements">
                  查看广告位
                </a>
                <a className="accent" href="/ui/ssp#dsp-endpoints">
                  检查 DSP 连接
                </a>
              </div>
            )}
          </div>
        ) : video && !live ? (
          <DemoVideoPlayer width={width} height={height} />
        ) : result.render ? (
          <iframe
            id="render-frame"
            title="Sandbox 广告渲染预览"
            src={result.render}
            sandbox="allow-scripts allow-popups allow-popups-to-escape-sandbox"
            referrerPolicy="no-referrer"
            width={width}
            height={height}
          />
        ) : (
          <div
            className={height > width / 2 ? "creative square" : "creative"}
            style={{ width, aspectRatio: width + "/" + height }}
          >
            <div>
              <b>出发，去看夏天</b>
              <br />
              FIELD / 26　户外系列
            </div>
            <svg viewBox="0 0 300 150" aria-hidden="true">
              {Array.from({ length: 13 }, (_, i) => (
                <ellipse
                  key={i}
                  cx={78 + i * 13}
                  cy={75}
                  rx={44}
                  ry={74}
                  fill="none"
                  stroke="#264527"
                  strokeWidth={3}
                  transform={"rotate(26 " + (78 + i * 13) + " 75)"}
                />
              ))}
            </svg>
          </div>
        )}
      </div>
      <div className="flex justify-between items-center flex-wrap gap-2">
        <h2>请求诊断</h2>
        {summary && (
          <Button
            type="button"
            onClick={() => copy(JSON.stringify(summary, null, 2), "摘要")}
          >
            <Copy />
            复制摘要
          </Button>
        )}
      </div>
      {result && summary ? (
        <>
          <dl>
            {[
              ["拍卖结果", result.status],
              ["HTTP 状态", result.http ?? "—"],
              ["总耗时", result.duration + " ms"],
            ].map(([name, value]) => (
              <div key={name}>
                <dt>{name}</dt>
                <dd>{value}</dd>
              </div>
            ))}
            <div>
              <dt>请求 ID</dt>
              <dd>
                <Button
                  type="button"
                  aria-label={"复制请求 ID " + result.requestId}
                  onClick={() => copy(result.requestId, "请求 ID")}
                >
                  {result.requestId}
                  <Copy />
                </Button>
              </dd>
            </div>
          </dl>
          <Toast message={copied} onDismiss={() => setCopied("")} />
          <details>
            <summary>请求阶段与脱敏摘要</summary>
            {result.stages.map(([k, v]) => (
              <p key={k}>
                {k} · {v} ms
              </p>
            ))}
            <pre>{JSON.stringify(summary, null, 2)}</pre>
          </details>
        </>
      ) : (
        <p>请求完成后显示耗时、HTTP 状态和脱敏摘要。</p>
      )}
    </section>
  );
}
export default function Portal() {
  const query = new URLSearchParams(location.search);
  const initial = query.get("placement") ?? "";
  const [live, setLive] = useState(
    query.get("mode") === "live" || idPattern.test(initial),
  );
  const [video, setVideo] = useState(false);
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState<Result>();
  const [list, setList] = useState<Placement[]>([]);
  const otherSize = useRef<[number, number]>([728, 90]);
  const active = useRef<AbortController | null>(null);
  const manual = useRef(!!initial);
  const {
    register,
    watch,
    setValue,
    getValues,
    clearErrors,
    handleSubmit,
    formState: { errors },
  } = useForm<Fields>({
    defaultValues: {
      placement: initial,
      width: Number(query.get("width")) || 728,
      height: Number(query.get("height")) || 90,
      origin: query.get("origin") || "https://publisher.test",
      path: "/demo",
      url: DEFAULT_SSP,
      scenario: "filled",
      consent: false,
    },
  });
  const { placement, width, height, url, origin } = watch();
  function cancel() {
    active.current?.abort();
    active.current = null;
    setLoading(false);
    setResult(undefined);
  }
  useEffect(() => () => active.current?.abort(), []);
  useEffect(() => {
    setList([]);
    if (!live || url !== DEFAULT_SSP || !validOrigin(origin)) return;
    const controller = new AbortController();
    fetch("/api/ssp/admin/v1/placements", {
      signal: controller.signal,
      cache: "no-store",
      credentials: "omit",
    })
      .then((r) => (r.ok ? r.json() : []))
      .then((data) => {
        if (controller.signal.aborted) return;
        const items = eligible(data, origin, location.origin);
        setList(items);
        const fields = getValues();
        const match = items.find(
          (p) => p.width === fields.width && p.height === fields.height,
        );
        if (match && !manual.current && !fields.placement && !active.current)
          setValue("placement", match.id, { shouldValidate: true });
      })
      .catch(() => {
        /* Manual entry remains available without the management API. */
      });
    return () => controller.abort();
  }, [live, url, origin, getValues, setValue]);
  function mode(value: boolean) {
    if (value === live) return;
    cancel();
    clearErrors();
    const [nextWidth, nextHeight] = otherSize.current;
    otherSize.current = [width, height];
    setValue("width", nextWidth);
    setValue("height", nextHeight);
    setLive(value);
    if (value) setVideo(false);
    setValue("consent", false);
  }
  async function submit(fields: Fields) {
    if (active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setResult(undefined);
    setLoading(true);
    try {
      const next = await deliver(fields, live, controller.signal);
      if (!controller.signal.aborted) setResult(next);
    } finally {
      if (active.current === controller) {
        active.current = null;
        setLoading(false);
      }
    }
  }
  const format = formats.findIndex(([, w, h]) => w === width && h === height);
  const chosen = list.find(
    (p) => p.id === placement && p.width === width && p.height === height,
  );
  return (
    <div className="portal">
      <div className="flex justify-between items-center gap-3 flex-wrap">
        <div>
          <h1>测试投放</h1>
          <p>预览广告素材，检查竞价结果与请求耗时。</p>
        </div>
        <div className="modes">
          {[false, true].map((value) => (
            <Button
              key={String(value)}
              aria-pressed={live === value}
              onClick={() => mode(value)}
            >
              {value ? "连接 API" : "模拟响应"}
            </Button>
          ))}
        </div>
      </div>
      <div className="split">
        <form
          noValidate
          className="panel pad"
          onChange={cancel}
          onSubmit={handleSubmit(submit)}
        >
          <h2>请求配置</h2>
          {live ? (
            <>
              <Field label="SSP Sandbox 地址" error={errors["url"]?.message}>
                <Input
                  {...register("url", {
                    validate: (v) =>
                      !live ||
                      !!endpoint(v) ||
                      "请使用 HTTPS，或本机 localhost、127.0.0.1 的 HTTP 地址。",
                  })}
                />
              </Field>
              {!!list.length && (
                <label>
                  已发布广告位
                  <Select
                    value={chosen?.id ?? ""}
                    onChange={(e) => {
                      manual.current = true;
                      cancel();
                      const p = list.find((x) => x.id === e.target.value);
                      setValue("placement", e.target.value);
                      if (p) {
                        setValue("width", p.width);
                        setValue("height", p.height);
                      }
                      clearErrors();
                    }}
                  >
                    <option value="">自定义广告位</option>
                    {list.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name || p.id} · {p.width} × {p.height}
                      </option>
                    ))}
                  </Select>
                </label>
              )}
              {chosen?.floor_cpm_micros !== undefined && (
                <p>
                  底价 {chosen.floor_cpm_micros / 1e6} {chosen.currency} CPM
                </p>
              )}
              <Field
                label="真实 Placement ID"
                error={errors["placement"]?.message}
              >
                <Input
                  {...register("placement", {
                    onChange: () => {
                      manual.current = true;
                    },
                    validate: (v) =>
                      !live ||
                      idPattern.test(v) ||
                      "请输入已发布广告位的32位小写十六进制 Placement ID。",
                  })}
                />
              </Field>
            </>
          ) : (
            <>
              <label>
                广告类型
                <Select value={video ? "video" : "banner"} onChange={e => {
                  const isVideo = e.target.value === "video";
                  cancel();
                  setVideo(isVideo);
                  setValue("width", isVideo ? 640 : 728);
                  setValue("height", isVideo ? 360 : 90);
                }}>
                  <option value="banner">展示广告</option>
                  <option value="video">视频广告 · VAST 4.2</option>
                </Select>
              </label>
              <label>
                广告位
                <Select
                  value={video ? -1 : format}
                  onChange={(e) => {
                    const n = Number(e.target.value);
                    if (n < 0) return;
                    setValue("width", formats[n][1]);
                    setValue("height", formats[n][2]);
                    clearErrors();
                  }}
                >
                  {format < 0 && <option value="-1">自定义尺寸</option>}
                  {video && <option value="-1">视频尺寸 · {width} × {height}</option>}
                  {!video && formats.map(([s, w, h], i) => (
                    <option key={s} value={i}>
                      {s} · {w} × {h}
                    </option>
                  ))}
                </Select>
              </label>
              <label>
                模拟场景
                <Select {...register("scenario")}>
                  <option value="filled">广告填充</option>
                  <option value="no_fill">无匹配广告</option>
                  <option value="error">服务错误</option>
                </Select>
              </label>
            </>
          )}
          <div className="grid grid-cols-2 gap-3">
            {(["width", "height"] as const).map((k) => (
              <div key={k}>
                <Field
                  label={k === "width" ? "宽度 (px)" : "高度 (px)"}
                  error={errors[k]?.message}
                >
                  <Input
                    type="number"
                    {...register(k, {
                      valueAsNumber: true,
                      validate: (v) =>
                        (Number.isInteger(v) && v > 0 && v <= 10000) ||
                        "请输入 1 至 10000 的整数",
                    })}
                  />
                </Field>
              </div>
            ))}
          </div>
          {live && (
            <>
              <Field label="页面 Origin" error={errors["origin"]?.message}>
                <Input
                  {...register("origin", {
                    validate: (v) =>
                      validOrigin(v) || "请填写协议和主机，不含路径。",
                  })}
                />
              </Field>
              <Field label="页面路径" error={errors["path"]?.message}>
                <Input
                  {...register("path", {
                    maxLength: 1024,
                    validate: (v) =>
                      (v.startsWith("/") && !/[?#]/.test(v)) ||
                      "路径须以 / 开头且不含参数或片段。",
                  })}
                  maxLength={1024}
                />
              </Field>
              <label className="consent">
                <Input type="checkbox" id="consent" {...register("consent")} />
                附加 consent 演示令牌
              </label>
            </>
          )}
          <Button
            className="send"
            type="submit"
            loading={loading}
            variant="primary"
          >
            <Send />
            {loading ? "请求中…" : "发送广告请求"}
          </Button>
          <p>
            {live
              ? "真实曝光可能产生测试账务。请核对目标 " +
                (endpoint(url)?.origin ?? "地址") +
                "。"
              : "模拟请求不会连接 SSP 或产生账务。"}
          </p>
          <a href="/ui/ssp#placements" className="accent inline-flex items-center gap-1 mt-3">
            管理广告位
            <ArrowUpRight />
          </a>
        </form>
        <Preview
          key={result?.requestId ?? "empty"}
          result={result}
          live={live}
          loading={loading}
          width={width}
          height={height}
          video={video}
        />
      </div>
    </div>
  );
}
