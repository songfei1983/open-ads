import { Dialog, Drawer } from "../components/overlays";
import { useRef, useState, type ReactElement, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button, Field, Input, Select } from "../components/ui";
import { DataTable } from "../components/data";
import {
  paths,
  payload,
  request,
  resources,
  tag,
  whitelist,
  type Data,
  type Item,
  type Kind,
} from "./api";

export type Update = (
  message: string,
  publication?: { kind: Kind; row: Item; response: unknown },
) => Promise<void>;
type Props = {
  kind: Kind;
  row?: Item;
  data: Data;
  update: Update;
  busy: boolean;
};

function Fields({ kind, row: r, data }: Pick<Props, "kind" | "row" | "data">) {
  const numeric = (label: string, name: string, value: number, min = 0) => (
    <Field label={label}>
      <Input
        type="number"
        required
        min={min}
        name={name}
        defaultValue={value}
      />
    </Field>
  );
  function related(label: string, name: string, items: Item[], value?: string) {
    const missing = value && !items.some((i) => i.id === value);
    return (
      <Field
        label={label}
        hint={!items.length ? "请先创建关联资源" : undefined}
      >
        <Select required name={name} defaultValue={value ?? items[0]?.id ?? ""}>
          {missing && <option value={value}>关联资源不可用 · {value}</option>}
          {!items.length && !value && <option value="">暂无资源</option>}
          {items.map((i) => (
            <option key={i.id} value={i.id}>
              {i.name}
            </option>
          ))}
        </Select>
      </Field>
    );
  }
  return (
    <>
      <Field label="名称">
        <Input
          name="name"
          required
          maxLength={128}
          pattern=".*\S.*"
          defaultValue={r?.name}
        />
      </Field>
      {kind === "properties" && (
        <>
          {related(
            "Publisher",
            "publisher_id",
            data.publishers,
            r?.publisher_id,
          )}
          <Field label="类型">
            <Select name="type" defaultValue={r?.type ?? "site"}>
              <option>site</option>
              <option>app</option>
            </Select>
          </Field>
          <Field label="外部 ID / 域名">
            <Input
              required
              name="external_id"
              defaultValue={r?.external_id}
              placeholder="publisher.test"
            />
          </Field>
        </>
      )}
      {kind === "policies" && (
        <p>
          第一价格（at=1） · 同价按优先级与哈希决胜 · 严格底价 · 币种精确匹配
        </p>
      )}
      {(kind === "placements" || kind === "supply") &&
        related("Property", "property_id", data.properties, r?.property_id)}
      {kind === "placements" && (
        <>
          {related(
            "Auction policy",
            "auction_policy_id",
            data.policies,
            r?.auction_policy_id,
          )}
          <div className="ssp-pair">
            {numeric("宽", "width", r?.width ?? 728, 1)}
            {numeric("高", "height", r?.height ?? 90, 1)}
          </div>
          <div className="ssp-pair">
            <Field label="底价 CPM">
              <Input
                name="floor"
                inputMode="decimal"
                required
                defaultValue={
                  r?.floor_cpm_micros === undefined
                    ? "1.20"
                    : String(r.floor_cpm_micros)
                        .padStart(7, "0")
                        .replace(/(.{6})$/, ".$1")
                }
              />
            </Field>
            <Field label="币种">
              <Input
                name="currency"
                required
                maxLength={3}
                defaultValue={r?.currency ?? "USD"}
              />
            </Field>
          </div>
          <Field label="隐私策略">
            <Select
              name="privacy_policy"
              defaultValue={r?.privacy_policy ?? "consent_required"}
            >
              <option>consent_required</option>
              <option>no_identity</option>
            </Select>
          </Field>
        </>
      )}
      {kind === "supply" && (
        <>
          <Field
            label={r ? "轮换 Supply 凭据（可选）" : "Supply 凭据"}
            hint={r ? "留空保留原凭据。" : "至少 24 个字符。"}
          >
            <Input
              autoComplete="new-password"
              name="credential"
              required={!r}
              type="password"
              minLength={24}
            />
          </Field>
          {numeric(
            "每秒限流（0 为不限）",
            "rate_limit_per_second",
            r?.rate_limit_per_second ?? 100,
          )}
        </>
      )}
      {(kind === "supply" || kind === "placements") && (
        <Field label="允许的页面 Origin（逗号分隔）">
          <Input
            name="allowed_origins"
            defaultValue={r?.allowed_origins?.join(", ")}
            placeholder="https://publisher.test"
          />
        </Field>
      )}
      {kind === "dsp-endpoints" && (
        <>
          <Field label="Bid URL">
            <Input
              type="url"
              name="bid_url"
              required
              defaultValue={r?.bid_url}
            />
          </Field>
          <Field label="回调 host 白名单（逗号分隔）">
            <Input
              name="callback_hosts"
              defaultValue={r?.callback_hosts?.join(", ")}
            />
          </Field>
          <div className="ssp-pair">
            {numeric("优先级", "priority", r?.priority ?? 10)}
            {numeric("超时 (ms)", "timeout_ms", r?.timeout_ms ?? 50, 1)}
          </div>
        </>
      )}
      {kind !== "policies" && (
        <Field label="状态">
          <Select name="status" defaultValue={r?.status ?? "active"}>
            <option>active</option>
            <option>paused</option>
            <option>draft</option>
          </Select>
        </Field>
      )}
    </>
  );
}

function WriteDialog({
  title,
  description,
  trigger,
  confirm,
  save,
  children,
  drawer = false,
}: {
  title: string;
  description: string;
  trigger: ReactElement;
  confirm: string;
  save: (f: FormData) => Promise<() => Promise<void>>;
  children?: ReactNode;
  drawer?: boolean;
}) {
  const [open, setOpen] = useState(false),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [dirty, setDirty] = useState(false),
    [discard, setDiscard] = useState(false);
  const lock = useRef(false);
  function change(next: boolean) {
    if (lock.current) return;
    if (!next && dirty) {
      setDiscard(true);
      return;
    }
    setDiscard(false);
    setDirty(false);
    setError("");
    setOpen(next);
  }
  return (
    <Dialog
      title={title}
      description={description}
      trigger={trigger}
      drawer={drawer}
      open={open}
      onOpenChange={change}
    >
      <form
        className="ssp-form"
        onChange={() => {
          setDirty(true);
          setDiscard(false);
        }}
        onSubmit={async (e) => {
          e.preventDefault();
          if (lock.current || discard) return;
          lock.current = true;
          setBusy(true);
          setError("");
          let refresh;
          try {
            refresh = await save(new FormData(e.currentTarget));
            setOpen(false);
            setDirty(false);
          } catch (err) {
            setError(
              err instanceof Error ? err.message : "操作失败，请核对服务状态。",
            );
          } finally {
            lock.current = false;
            setBusy(false);
          }
          if (refresh) await refresh();
        }}
      >
        {children}
        {error && <p role="alert">{error}</p>}
        {discard ? (
          <>
            <p role="alert">有尚未保存的更改。要放弃吗？</p>
            <div className="ssp-actions">
              <Button onClick={() => setDiscard(false)}>继续编辑</Button>
              <Button
                variant="destructive"
                onClick={() => {
                  setDirty(false);
                  setOpen(false);
                }}
              >
                放弃更改
              </Button>
            </div>
          </>
        ) : (
          <div className="ssp-actions">
            <Button disabled={busy} onClick={() => change(false)}>
              取消
            </Button>
            <Button type="submit" loading={busy} variant="primary">
              {busy ? "提交中…" : confirm}
            </Button>
          </div>
        )}
      </form>
    </Dialog>
  );
}
export function Editor(props: Props) {
  const { kind, row, busy, update } = props;
  const title = row ? "编辑 " + row.name : "新建 " + resources[kind][1];
  return (
    <WriteDialog
      drawer
      title={title}
      description="保存为草稿后仍需发布，在线竞价只使用已发布的配置。"
      trigger={
        <Button disabled={busy} variant={row ? "ghost" : "primary"}>
          {row ? "编辑" : title}
        </Button>
      }
      confirm={row ? "保存新版本" : "创建"}
      save={async (form) => {
        await request(paths[kind] + (row ? "/" + row.id : ""), {
          method: row ? "PUT" : "POST",
          body: JSON.stringify(payload(kind, form, row)),
        });
        return () => update("草稿已保存，发布后生效。");
      }}
    >
      <Fields {...props} />
    </WriteDialog>
  );
}
export function Publish({
  kind,
  row,
  busy,
  update,
}: Omit<Props, "data" | "row"> & { row: Item }) {
  const published = row.published_version === row.version;
  return (
    <WriteDialog
      title="发布配置"
      description={`确认提交「${row.name}」的草稿 v${row.version}？入队后还需核对实例加载版本。`}
      trigger={
        <Button
          variant={published ? "ghost" : "primary"}
          disabled={published || busy}
        >
          {published ? "已发布" : "发布"}
        </Button>
      }
      confirm={"确认发布 v" + row.version}
      save={async () => {
        const response = await request(
          paths[kind] + "/" + row.id + ":publish",
          {
            method: "POST",
            body: JSON.stringify({ version: row.version, reason: "console" }),
          },
        );
        return () =>
          update("发布已提交，正在核对实例加载版本…", { kind, row, response });
      }}
    />
  );
}
export function Retry({
  eventId,
  busy,
  update,
}: {
  eventId: string;
  busy: boolean;
  update: Update;
}) {
  return (
    <WriteDialog
      title="重试配置事件"
      description={"确认重新投递 " + eventId + "？此操作不涉及曝光计费。"}
      trigger={<Button disabled={busy}>重试</Button>}
      confirm="确认重试"
      save={async () => {
        await request("config-outbox/" + eventId + ":retry", {
          method: "POST",
          body: "{}",
        });
        return () => update("重试请求已提交。");
      }}
    />
  );
}
function Code({ row }: { row: Item }) {
  const [base, setBase] = useState("http://127.0.0.1:8080"),
    [notice, setNotice] = useState("");
  const code = tag(row, base);
  const ref = useRef<HTMLTextAreaElement>(null);
  return (
    <>
      <Field
        label="SSP 来源"
        error={
          code ? undefined : "请使用 HTTPS 来源或本机开发地址，并核对广告位。"
        }
      >
        <Input
          value={base}
          onChange={(e) => {
            setBase(e.target.value);
            setNotice("");
          }}
        />
      </Field>
      <Field label="网页嵌入代码">
        <textarea ref={ref} rows={8} value={code} readOnly />
      </Field>
      <Button
        disabled={!code}
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(code);
            setNotice("代码已复制");
          } catch {
            ref.current?.select();
            setNotice("请手动复制选中的代码");
          }
        }}
      >
        复制代码
      </Button>
      <p role="status">{notice}</p>
    </>
  );
}
export function Tag({ row }: { row: Item }) {
  return (
    <Drawer
      title="获取广告 Tag"
      description="确认站点来源已获允许。匿名脚本每页只需加载一次。"
      trigger={
        <Button variant="ghost" aria-label={"获取 Tag " + row.name}>
          获取 Tag
        </Button>
      }
    >
      <Code row={row} />
    </Drawer>
  );
}
function CreativeList({ id }: { id: string }) {
  const query = useQuery({
    queryKey: ["ssp", "whitelist", id],
    queryFn: ({ signal }) => whitelist(id, signal),
    retry: false,
    gcTime: 0,
  });
  if (query.isError) return <p role="alert">{query.error.message}</p>;
  if (!query.data) return <p>加载中…</p>;
  return (
    <DataTable
      label="素材白名单"
      data={query.data}
      rowId={(r) => r.creative_id}
      columns={[
        { header: "素材 ID", accessorKey: "creative_id" },
        { header: "资源", accessorKey: "asset_ref" },
        { header: "尺寸", accessorFn: (r) => r.width_px + " × " + r.height_px },
        { header: "MIME", accessorKey: "mime_type" },
        { header: "落地页域名", accessorKey: "landing_url_host" },
        { header: "状态", accessorKey: "status" },
        { header: "版本", accessorKey: "version" },
      ]}
    />
  );
}
export function Whitelist({ id }: { id: string }) {
  return (
    <Drawer
      title="DSP 素材白名单"
      description="只读 · 由 DSP 内部同步更新。"
      trigger={<Button variant="ghost">白名单</Button>}
    >
      <CreativeList id={id} />
    </Drawer>
  );
}
