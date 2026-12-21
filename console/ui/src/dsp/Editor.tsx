import { Button, Field, Input, Select } from "../components/ui";
import { WriteDialog } from "../components/WriteDialog";
import {
  kinds,
  localTime,
  payload,
  request,
  type Item,
  type Kind,
  type Data,
} from "./api";
export type Controls = {
  busy: boolean;
  update: (
    message: string,
    publication?: { kind: Kind; row: Item; response: unknown },
  ) => Promise<void>;
};
export function Editor({
  kind,
  row: r,
  data,
  busy,
  update,
}: Controls & { kind: Kind | "advertisers"; row?: Item; data: Data }) {
  const title = kind === "advertisers" ? "广告主" : kinds[kind];
  const t = r?.targeting;
  const amount = (label: string, name: string, n?: number) => (
    <Field label={label}>
      <Input
        type="number"
        name={name}
        required
        min={1}
        step={1}
        defaultValue={n}
      />
    </Field>
  );
  const rule = (label: string, name: string, list?: string[] | null) => (
    <Field label={label}>
      <Input name={name} defaultValue={list?.join(", ")} />
    </Field>
  );
  return (
    <WriteDialog
      drawer
      title={(r ? "编辑 " : "新建 ") + title}
      description={
        r
          ? "保存 " + r.id + " 的新草稿，当前版本 v" + r.version
          : kind === "advertisers"
            ? "创建后可在广告活动中选择该广告主。"
            : "保存为草稿后，需单独发布。"
      }
      trigger={
        <Button
          disabled={busy}
          variant={r ? "ghost" : kind === "advertisers" ? "default" : "primary"}
        >
          {r ? "编辑" : "新建 " + title}
        </Button>
      }
      confirm={r ? "保存草稿" : "创建 " + title}
      save={async (f) => {
        const body = await payload(kind, f, r);
        await request(kind + (r ? "/" + r.id : ""), r ? "PUT" : "POST", body);
        return () =>
          update(
            kind === "advertisers"
              ? "广告主已创建。"
              : "草稿已保存，请核对后发布。",
          );
      }}
    >
      <Field label="状态">
        <Select name="status" defaultValue={r?.status ?? "active"}>
          <option value="active">运行中</option>
          <option value="paused">暂停</option>
        </Select>
      </Field>
      {kind === "campaigns" && (
        <>
          <Field label="Advertiser">
            <Select
              name="advertiser_id"
              required
              defaultValue={r?.advertiser_id ?? ""}
            >
              <option value="">请选择广告主</option>
              {data.advertisers.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.id} · {a.default_currency}
                </option>
              ))}
            </Select>
          </Field>
          <Field label="开始时间（本地）">
            <Input
              name="starts_at"
              type="datetime-local"
              step={1}
              required
              defaultValue={localTime(r?.starts_at ?? new Date().toISOString())}
            />
          </Field>
          <Field label="结束时间（可选）">
            <Input
              name="ends_at"
              type="datetime-local"
              step={1}
              defaultValue={r?.ends_at ? localTime(r.ends_at) : ""}
            />
          </Field>
        </>
      )}
      {kind === "creatives" && (
        <>
          <Field
            label="图片文件"
            hint={r ? "不选文件则保留原图" : "PNG、JPEG 或 WebP，最多 10 MB"}
          >
            <Input
              type="file"
              name="asset"
              accept="image/png,image/jpeg,image/webp"
              required={!r}
            />
          </Field>
          <Field label="HTTPS 落地页">
            <Input
              type="url"
              required
              name="landing_url"
              defaultValue={r?.landing_url}
            />
          </Field>
        </>
      )}
      {kind === "line-items" && (
        <Field label="所属活动">
          <Select
            required
            disabled={!!r}
            name="campaign_id"
            defaultValue={r?.campaign_id ?? ""}
          >
            <option value="">请选择活动</option>
            {data.campaigns.map((a) => (
              <option key={a.id}>{a.id}</option>
            ))}
          </Select>
        </Field>
      )}
      {(kind === "line-items" || kind === "advertisers") && (
        <Field label="币种">
          <Select name="currency" defaultValue={r?.currency ?? "USD"}>
            {Array.from(new Set(["USD", "JPY", r?.currency ?? "USD"])).map(
              (c) => (
                <option key={c}>{c}</option>
              ),
            )}
          </Select>
        </Field>
      )}
      {kind === "line-items" && (
        <>
          {amount("CPM 出价（微单位）", "bid", r?.bid_cpm_micros)}
          <div className="ssp-pair">
            {amount("每日预算（微单位）", "daily", r?.daily_budget_micros)}
            {amount(
              "累计预算（微单位）",
              "lifetime",
              r?.lifetime_budget_micros,
            )}
          </div>
          <label className="block my-3">
            <input
              type="checkbox"
              name="pace_daily"
              defaultChecked={t?.pace_daily}
            />{" "}
            每日匀速投放
          </label>
          <fieldset>
            <legend>关联素材（至少一项）</legend>
            {!data.creatives.length && <p>请先创建素材。</p>}
            {data.creatives.map((c) => (
              <label key={c.id} className="block my-2 break-all">
                <input
                  type="checkbox"
                  name="creative_ids"
                  value={c.id}
                  defaultChecked={r?.creative_ids?.includes(c.id)}
                />{" "}
                {c.width_px} × {c.height_px} · {c.id}
              </label>
            ))}
          </fieldset>
          <p className="mt-4">定向条件可选，多项用逗号分隔。</p>
          {rule("网站域名", "site_domains", t?.site_domains)}
          {rule("页面路径前缀", "page_path_prefixes", t?.page_path_prefixes)}
          {rule(
            "广告尺寸（如 728x90）",
            "banner_sizes",
            t?.banner_sizes?.map((s) => s.w + "x" + s.h),
          )}
          {rule("包含人群", "include_segments", t?.include_segments)}
          {rule("排除人群", "exclude_segments", t?.exclude_segments)}
        </>
      )}
    </WriteDialog>
  );
}
