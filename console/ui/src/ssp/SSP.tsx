import { useState, useEffect, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { useLocation } from "react-router-dom";
import { ArrowUpRight, RefreshCw } from "lucide-react";
import { Alert, Button, Skeleton } from "../components/ui";
import {
  type DataColumn,
  MetricCard,
  DataTable,
  ResourceID,
  MoneyDisplay,
} from "../components/data";
import {
  resources,
  isKind,
  load,
  testURL,
  waitForPublish,
  whitelist,
  type Data,
  type Kind,
  type Item,
} from "./api";
import { Editor, Publish, Tag, Retry, Whitelist, type Update } from "./Actions";
import { reviewLabel, ReviewCreative, type ReviewPair } from "./Review";
import "./ssp.css";

const pages = {
  overview: [
    "运营总览",
    "",
    "查看已登记的供给资源与实例同步进度。只有发布后的快照参与竞价。",
  ],
  ...resources,
  reviews: [
    "创意审核",
    "",
    "审核外部 DSP 登记的素材。仅审核通过的素材参与竞价；通过或拒绝都会写入审核记录并刷新快照。",
  ],
  outbox: [
    "配置发布",
    "",
    "待投递和失败事件按服务返回范围显示。快照与清单写入成功后完成发布。",
  ],
  runtime: [
    "实例状态",
    "",
    "核对每个 SSP 实例的配置版本。就绪但版本落后的实例不能确认新配置已生效。",
  ],
};
type Controls = { busy: boolean; update: Update };
function ResourceTable({
  kind,
  data,
  ...controls
}: Controls & { kind: Kind; data: Data }) {
  const property = (r: Item) =>
    data.properties.find((p) => p.id === r.property_id);
  const cols: Record<Kind, DataColumn<Item>[]> = {
    publishers: [
      {
        header: "ID",
        accessorKey: "id",
        cell: (c) => <ResourceID value={c.row.original.id} />,
      },
    ],
    properties: [
      {
        header: "媒体方",
        accessorFn: (r) =>
          data.publishers.find((p) => p.id === r.publisher_id)?.name ??
          r.publisher_id,
      },
      { header: "类型", accessorKey: "type" },
      { header: "外部 ID", accessorKey: "external_id" },
    ],
    policies: [
      { header: "拍卖类型", accessorKey: "at" },
      { header: "同价规则", accessorKey: "tie_breaker" },
    ],
    placements: [
      { header: "广告类型", accessorFn: (r) => r.media_type === "video" ? "视频 · VAST" : "展示" },
      {
        header: "媒体资源",
        accessorFn: (r) => property(r)?.name ?? r.property_id,
      },
      { header: "尺寸", accessorFn: (r) => r.width + " × " + r.height },
      {
        header: "底价 CPM",
        accessorKey: "floor_cpm_micros",
        cell: ({ row: { original: r } }) =>
          r.floor_cpm_micros === undefined ? (
            "—"
          ) : (
            <MoneyDisplay
              micros={BigInt(r.floor_cpm_micros)}
              currency={r.currency}
            />
          ),
      },
      {
        header: "拍卖策略",
        accessorFn: (r) =>
          data.policies.find((p) => p.id === r.auction_policy_id)?.name ??
          r.auction_policy_id,
      },
    ],
    supply: [
      {
        header: "媒体资源",
        accessorFn: (r) => property(r)?.name ?? r.property_id,
      },
      { header: "协议", accessorKey: "protocol_version" },
      {
        header: "凭据",
        accessorFn: (r) => (r.credential_configured ? "已配置" : "未配置"),
      },
      {
        header: "每秒限流",
        accessorFn: (r) =>
          r.rate_limit_per_second === 0 ? "不限" : r.rate_limit_per_second,
      },
    ],
    "dsp-endpoints": [
      {
        header: "竞价主机",
        accessorFn: (r) => URL.parse(r.bid_url ?? "")?.host ?? "—",
      },
      { header: "优先级", accessorKey: "priority" },
      { header: "超时 (ms)", accessorKey: "timeout_ms" },
      { header: "回调域名", accessorFn: (r) => r.callback_hosts?.join(", ") },
    ],
  };
  return (
    <DataTable
      label={resources[kind][0]}
      data={data[kind]}
      rowId={(r) => r.id}
      pin
      columns={[
        { header: "名称", accessorKey: "name" },
        {
          header: "状态",
          accessorKey: "status",
          cell: ({ row: { original: r } }) => (
            <span className={"dot " + (r.status === "active" ? "" : "muted")}>
              {r.status === "active"
                ? "启用"
                : r.status === "paused"
                  ? "暂停"
                  : r.status}
            </span>
          ),
        },
        {
          header: "版本",
          accessorKey: "version",
          cell: ({ row: { original: r } }) =>
            r.published_version === r.version ? (
              "已发布 v" + r.version
            ) : (
              <span className="draft">
                草稿 v{r.version}
                {r.published_version > 0
                  ? " · 在线 v" + r.published_version
                  : ""}
              </span>
            ),
        },
        ...cols[kind],
        {
          header: "操作",
          cell: ({ row: { original: r } }) => (
            <div className="ssp-actions">
              <Editor {...controls} kind={kind} row={r} data={data} />
              <Publish {...controls} kind={kind} row={r} />
              {kind === "placements" && (
                <>
                  <a
                    className="accent"
                    href={testURL(r, property(r))}
                    aria-label={"测试投放 " + r.name}
                  >
                    测试投放
                  </a>
                  {property(r)?.type === "site" &&
                    r.status === "active" &&
                    r.version === r.published_version && <Tag row={r} />}
                </>
              )}
              {kind === "dsp-endpoints" && (
                <Whitelist id={r.id} name={r.name} update={controls.update} />
              )}
            </div>
          ),
        },
      ]}
    />
  );
}
function Runtime({ data }: { data: Data }) {
  return (
    <section className="panel">
      <h2 className="pad">实例同步</h2>
      <DataTable
        label="实例同步"
        data={data.instances}
        rowId={(r) => r.instance_id}
        columns={[
          { header: "实例", accessorKey: "instance_id" },
          { header: "清单版本", accessorKey: "manifest_version" },
          { header: "观测版本", accessorKey: "observed_version" },
          {
            header: "状态",
            accessorFn: (r) => (r.stale ? "陈旧" : r.ready ? "就绪" : "未就绪"),
          },
          {
            header: "最后心跳 (UTC)",
            accessorFn: (r) =>
              r.heartbeat_unix
                ? new Date(r.heartbeat_unix * 1000).toISOString()
                : "—",
          },
        ]}
      />
    </section>
  );
}
function Outbox({ data, ...controls }: Controls & { data: Data }) {
  const events = [...data.failed, ...data.pending];
  return (
    <section className="panel">
      <h2 className="pad">配置事件</h2>
      <DataTable
        label="配置事件"
        data={events}
        rowId={(r) => r.event_id}
        columns={[
          {
            header: "资源",
            accessorFn: (r) => r.aggregate_type + " · " + r.aggregate_id,
          },
          { header: "版本", accessorKey: "aggregate_version" },
          {
            header: "状态",
            accessorFn: (r) => (data.failed.includes(r) ? "失败" : "待投递"),
          },
          { header: "失败次数", accessorKey: "failed_attempts" },
          { header: "创建时间", accessorKey: "created_at" },
          { header: "事件 ID", accessorKey: "event_id" },
          { header: "最近错误", accessorKey: "last_error_sanitized" },
          {
            header: "操作",
            cell: (c) => (
              <Retry eventId={c.row.original.event_id} {...controls} />
            ),
          },
        ]}
      />
    </section>
  );
}

function CreativeReviewQueue({
  data,
  update,
}: {
  data: Data;
  update: Update;
}) {
  const endpointKey = data["dsp-endpoints"].map((e) => e.id).join(",");
  const query = useQuery({
    queryKey: ["ssp", "creative-reviews", endpointKey],
    queryFn: async ({ signal }) =>
      Promise.all(
        data["dsp-endpoints"].map(async (endpoint) => ({
          endpoint: { id: endpoint.id, name: endpoint.name },
          creatives: await whitelist(endpoint.id, signal),
        })),
      ),
    retry: false,
    gcTime: 0,
  });
  if (query.isError) return <Alert title="无法读取创意审核队列">{query.error.message}</Alert>;
  if (!query.data) return <Skeleton label="正在读取 DSP 创意审核队列…" />;
  const pairs: ReviewPair[] = query.data.flatMap(({ endpoint, creatives }) =>
    creatives.map((creative) => ({ endpoint, creative })),
  );
  const ordered = [...pairs].sort(
    (a, b) =>
      Number(b.creative.review_state === "pending") -
      Number(a.creative.review_state === "pending"),
  );
  const count = (state: string) =>
    pairs.filter((p) => p.creative.review_state === state).length;
  const refresh = async () => {
    await query.refetch();
  };
  return (
    <>
      <section className="panel stats">
        <MetricCard label="待审核" value={count("pending")} note="待运营人工审核" />
        <MetricCard label="已通过" value={count("approved")} note="可参与竞价" />
        <MetricCard label="已拒绝" value={count("rejected")} note="已排除出竞价" />
      </section>
      <section className="panel">
        <h2 className="pad">创意审核队列</h2>
        <DataTable
          label="创意审核队列"
          data={ordered}
          rowId={(r) => r.endpoint.id + ":" + r.creative.creative_id}
          columns={[
            { header: "DSP 连接", accessorFn: (r) => r.endpoint.name },
            {
              header: "素材",
              accessorFn: (r) => r.creative.creative_id,
              cell: ({ row: { original: r } }) => (
                <ResourceID value={r.creative.creative_id} />
              ),
            },
            {
              header: "素材资源",
              accessorFn: (r) => r.creative.asset_ref,
            },
            {
              header: "尺寸",
              accessorFn: (r) =>
                r.creative.width_px + " × " + r.creative.height_px,
            },
            { header: "MIME", accessorFn: (r) => r.creative.mime_type },
            {
              header: "落地页域名",
              accessorFn: (r) => r.creative.landing_url_host,
            },
            {
              header: "审核状态",
              accessorFn: (r) => reviewLabel(r.creative.review_state),
            },
            {
              header: "操作",
              cell: ({ row: { original: r } }) => (
                <ReviewCreative
                  endpoint={r.endpoint}
                  creative={r.creative}
                  update={update}
                  refresh={refresh}
                />
              ),
            },
          ]}
        />
      </section>
    </>
  );
}
export default function SSP() {
  const hash = useLocation().hash.slice(1);
  const page = Object.hasOwn(pages, hash)
    ? (hash as keyof typeof pages)
    : "overview";
  const query = useQuery({
    queryKey: ["ssp", "admin"],
    queryFn: ({ signal }) => load(signal),
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    gcTime: 0,
  });
  const [notice, setNotice] = useState("");
  const [pending, setPending] = useState(false);
  const polling = useRef<AbortController | null>(null);
  useEffect(() => () => polling.current?.abort(), []);
  const data = query.isError ? undefined : query.data;
  const busy = pending || query.isFetching;
  const update: Update = async (message, pub) => {
    setPending(true);
    setNotice(message);
    const controller = new AbortController();
    polling.current = controller;
    try {
      if (pub) {
        const count = await waitForPublish(
          pub.kind,
          pub.row,
          pub.response,
          controller.signal,
        ).catch(() => 0);
        message = count
          ? "草稿 v" +
            pub.row.version +
            " 发布已确认 · 已观测 " +
            count +
            " 个实例加载至本次版本"
          : "发布已提交，实例同步尚未确认；请查看配置发布与实例状态，勿重复发布";
      }
      if (controller.signal.aborted) return;
      const refreshed = await query.refetch();
      setNotice(
        refreshed.isError
          ? "操作已提交，但刷新失败，请核对状态，勿重复提交。"
          : message,
      );
    } finally {
      setPending(false);
    }
  };
  return (
    <div className="ssp">
      <div className="ssp-heading">
        <div>
          <h1>SSP 供给</h1>
          <p>管理媒体、竞价规则与发布状态</p>
        </div>
        <div className="ssp-actions">
          <a href="/ui/test" className="accent">
            测试投放
          </a>
          <Button
            loading={busy}
            onClick={() => {
              setNotice("");
              void query.refetch();
            }}
          >
            <RefreshCw />
            刷新
          </Button>
        </div>
      </div>
      <div className="ssp-tabs" role="navigation" aria-label="供给管理">
        {Object.entries(pages).map(([key, [title]]) => (
          <a
            key={key}
            href={"#" + key}
            aria-current={key === page ? "page" : undefined}
          >
            {title}
          </a>
        ))}
      </div>
      <div id="console-toast" role="status">
        {notice}
      </div>
      {query.isPending && <Skeleton label="正在读取 SSP 配置…" />}
      {query.isError && (
        <Alert title="无法读取 SSP 配置">{query.error.message}</Alert>
      )}
      {data && (
        <>
          <div className="ssp-heading">
            <div>
              <h2>{pages[page][0]}</h2>
              <p>{pages[page][2]}</p>
            </div>
            {isKind(page) && (
              <Editor
                key={page}
                kind={page}
                data={data}
                busy={busy}
                update={update}
              />
            )}
          </div>
          {page === "overview" && (
            <section className="panel stats">
              <MetricCard
                label="媒体方"
                value={data.publishers.length}
                note="已登记"
              />
              <MetricCard
                label="广告位"
                value={data.placements.length}
                note={
                  data.placements.filter((r) => r.published_version > 0)
                    .length + " 个有发布版本"
                }
              />
              <MetricCard
                label="DSP 连接"
                value={data["dsp-endpoints"].length}
                note={
                  data["dsp-endpoints"].filter((r) => r.status === "active")
                    .length + " 个启用"
                }
              />
              <MetricCard
                label="在线实例"
                value={data.instances.filter((r) => r.ready && !r.stale).length}
                note={"共 " + data.instances.length + " 个实例"}
              />
            </section>
          )}
          {isKind(page) && (
            <section className="panel">
              <ResourceTable
                key={page}
                kind={page}
                data={data}
                busy={busy}
                update={update}
              />
            </section>
          )}
          {page === "reviews" && (
            <CreativeReviewQueue data={data} update={update} />
          )}
          {(page === "overview" || page === "outbox") && (
            <Outbox data={data} update={update} busy={busy} />
          )}
          {(page === "overview" || page === "runtime") && (
            <Runtime data={data} />
          )}
          <a
            href="/ui/ledger?view=payable"
            className="accent inline-flex items-center gap-1 mt-4"
          >
            应付账本
            <ArrowUpRight />
          </a>
        </>
      )}
    </div>
  );
}
