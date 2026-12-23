import { useState, useEffect, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { useLocation } from "react-router-dom";
import { RefreshCw } from "lucide-react";
import { Button, Alert, Skeleton } from "../components/ui";
import { type DataColumn, MetricCard, DataTable } from "../components/data";
import { WriteDialog } from "../components/WriteDialog";
import { Editor, type Controls } from "./Editor";
import {
  pages,
  editable,
  load,
  request,
  verify,
  type Data,
  type Page,
  type Kind,
  type Item,
} from "./api";
import "../ssp/ssp.css";
const stamp = (s?: string) =>
  s ? new Date(s).toLocaleString("zh-CN", { hour12: false }) : "—";
function money(n?: number, c?: string) {
  if (n === undefined) return "—";
  const digits = String(Math.abs(n)).padStart(7, "0");
  const fraction = digits.slice(-6).replace(/0+$/, "");
  return (
    (n < 0 ? "-" : "") +
    Number(digits.slice(0, -6)).toLocaleString("zh-CN") +
    (fraction ? "." + fraction : "") +
    " " +
    c
  );
}
function Resources({
  kind,
  data,
  ...controls
}: Controls & { kind: Kind; data: Data }) {
  const columns: Record<Kind, DataColumn<Item>[]> = {
    campaigns: [
      { header: "广告主", accessorKey: "advertiser_id" },
      {
        header: "投放周期（本地）",
        accessorFn: (r) =>
          stamp(r.starts_at) + " 至 " + (r.ends_at ? stamp(r.ends_at) : "长期"),
      },
    ],
    creatives: [
      {
        header: "格式与尺寸",
        accessorFn: (r) => r.format + " · " + r.width_px + " × " + r.height_px,
      },
      { header: "落地页", accessorKey: "landing_url" },
    ],
    "line-items": [
      { header: "活动", accessorKey: "campaign_id" },
      { header: "CPM", accessorFn: (r) => money(r.bid_cpm_micros, r.currency) },
      {
        header: "每日 / 累计",
        accessorFn: (r) =>
          money(r.daily_budget_micros, r.currency) +
          " / " +
          money(r.lifetime_budget_micros, r.currency),
      },
      {
        header: "定向",
        accessorFn: (r) =>
          [
            ...(r.targeting?.site_domains ?? []),
            ...(r.targeting?.banner_sizes?.map((s) => s.w + "×" + s.h) ?? []),
            ...(r.targeting?.page_path_prefixes ?? []),
            r.targeting?.include_segments?.length
              ? "包含 " + r.targeting.include_segments.length + " 组"
              : "",
            r.targeting?.exclude_segments?.length
              ? "排除 " + r.targeting.exclude_segments.length + " 组"
              : "",
          ]
            .filter(Boolean)
            .join(" · ") || "不限",
      },
      { header: "素材数", accessorFn: (r) => r.creative_ids?.length ?? 0 },
    ],
  };
  return (
    <DataTable
      label={pages[kind][0]}
      data={data[kind]}
      rowId={(r) => r.id}
      pin
      columns={[
        { header: "资源 ID", accessorKey: "id" },
        {
          header: "状态",
          accessorFn: (r) =>
            r.status === "active"
              ? "运行中"
              : r.status === "paused"
                ? "暂停"
                : r.status,
        },
        ...columns[kind],
        {
          header: "发布状态",
          accessorFn: (r) =>
            (r.publish_status === "published"
              ? "已发布"
              : r.publish_status === "draft"
                ? "草稿"
                : (r.publish_status ?? "待发布")) +
            " v" +
            r.version,
        },
        {
          header: "操作",
          cell: ({ row: { original: r } }) => (
            <div className="ssp-actions">
              <Editor {...controls} data={data} kind={kind} row={r} />
              <WriteDialog
                title="发布配置"
                description={
                  "发布 " +
                  r.id +
                  " 的草稿 v" +
                  r.version +
                  "？请核对投放状态及关联资源。"
                }
                trigger={
                  <Button
                    variant="primary"
                    aria-label={"发布 " + r.id}
                    disabled={controls.busy || r.publish_status === "published"}
                  >
                    发布
                  </Button>
                }
                confirm={"确认发布 v" + r.version}
                save={async () => {
                  const response = await request(
                    kind + "/" + r.id + "/publish",
                    "POST",
                    { version: r.version },
                  );
                  return () =>
                    controls.update("已提交发布，正在核对竞价实例…", {
                      kind,
                      row: r,
                      response,
                    });
                }}
              />
            </div>
          ),
        },
      ]}
    />
  );
}
function VASTCatalog() {
  const query = useQuery({
    queryKey: ["vast-creatives"],
    queryFn: async () => {
      const response = await fetch("/api/dsp/admin/v1/vast-creatives");
      if (!response.ok) throw new Error("无法读取 VAST 素材");
      return await response.json() as { id: string; title: string; width: number; height: number; duration_seconds: number }[];
    },
  });
  return (
    <section className="panel pad">
      <h2>VAST 视频素材</h2>
      {query.isError ? <p role="alert">无法读取 VAST 素材。</p> :
        query.isPending ? <p>加载中…</p> :
        !query.data?.length ? <p>暂无视频素材。</p> :
        <ul>{query.data.map(c => <li key={c.id}>
          {c.title} · {c.width} × {c.height} · {c.duration_seconds} 秒{" "}
          <a className="accent" href={"/api/dsp/admin/v1/vast-creatives/" + c.id + "/vast"}>查看 VAST XML</a>
        </li>)}</ul>}
    </section>
  );
}
function Contents({
  data,
  page,
  ...controls
}: Controls & { data: Data; page: Page }) {
  if (page === "creatives")
    return <><Resources kind={page} data={data} {...controls} /><VASTCatalog /></>;
  if (editable(page))
    return <Resources kind={page} data={data} {...controls} />;
  if (page === "dashboard")
    return (
      <section className="panel stats">
        <MetricCard
          label="已发布活动"
          value={
            data.campaigns.filter((r) => r.publish_status === "published")
              .length
          }
          note={data.campaigns.length + " 个活动"}
        />
        <MetricCard
          label="运行中单元"
          value={data["line-items"].filter((r) => r.status === "active").length}
          note={data.creatives.length + " 个素材"}
        />
        <MetricCard
          label="健康预算"
          value={data.budgets.filter((r) => r.status === "healthy").length}
          note={data.budgets.length + " 个预算账户"}
        />
        <MetricCard
          label="待处理隔离"
          value={data.quarantine.filter((r) => r.status === "open").length}
          note="核对通知与账本"
        />
      </section>
    );
  if (page === "budgets")
    return (
      <DataTable
        label="预算与租约"
        data={data.budgets}
        rowId={(r) =>
          [r.line_item_id, r.budget_scope, r.period_start, r.currency].join(":")
        }
        pin
        columns={[
          { header: "投放单元", accessorKey: "line_item_id" },
          {
            header: "周期",
            accessorFn: (r) =>
              r.budget_scope === "daily"
                ? "每日 " + (r.period_start ?? "").slice(0, 10)
                : "累计",
          },
          {
            header: "预算上限",
            accessorFn: (r) => money(r.budget_limit_micros, r.currency),
          },
          {
            header: "已消耗",
            accessorFn: (r) => money(r.spent_micros, r.currency),
          },
          {
            header: "租约占用",
            accessorFn: (r) => money(r.leased_micros, r.currency),
          },
          {
            header: "其中待回收",
            accessorFn: (r) => money(r.grace_held_micros, r.currency),
          },
          { header: "最早回收", accessorFn: (r) => stamp(r.first_reclaim_at) },
          {
            header: "可分配",
            accessorFn: (r) => money(r.available_micros, r.currency),
          },
          { header: "状态", accessorKey: "status" },
        ]}
      />
    );
  return (
    <DataTable
      label="账务隔离"
      data={data.quarantine}
      rowId={(r) => r.quarantine_id}
      pin
      columns={[
        {
          header: "预留 ID",
          accessorFn: (r) => r.reservation_id || r.quarantine_id,
        },
        { header: "事件", accessorKey: "source_event_key" },
        { header: "原因", accessorFn: (r) => r.reason_code || r.outcome },
        { header: "接收时间", accessorFn: (r) => stamp(r.received_at) },
        { header: "状态", accessorKey: "status" },
        {
          header: "操作",
          cell: ({ row: { original: r } }) =>
            r.status === "open" ? (
              <WriteDialog
                title="标记已处理"
                description={
                  "请确认隔离记录 " +
                  r.quarantine_id +
                  " 已核对，通知不可重放。"
                }
                trigger={<Button disabled={controls.busy}>处置</Button>}
                confirm="确认标记已处理"
                save={async () => {
                  await request(
                    "quarantine/" + r.quarantine_id + "/resolve",
                    "POST",
                  );
                  return () => controls.update("处置已提交。");
                }}
              />
            ) : (
              "—"
            ),
        },
      ]}
    />
  );
}
export default function DSP() {
  const hash = useLocation().hash.slice(1);
  const page: Page = Object.hasOwn(pages, hash) ? (hash as Page) : "dashboard";
  const query = useQuery({
    queryKey: ["dsp", "admin"],
    queryFn: ({ signal }) => load(signal),
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    gcTime: 0,
  });
  const [notice, setNotice] = useState(""),
    [pending, setPending] = useState(false);
  const poll = useRef<AbortController | null>(null);
  useEffect(() => () => poll.current?.abort(), []);
  const data = query.isError ? undefined : query.data;
  const busy = pending || query.isFetching;
  const update: Controls["update"] = async (message, pub) => {
    setPending(true);
    setNotice(message);
    const c = new AbortController();
    poll.current = c;
    try {
      if (pub)
        message = (await verify(pub.kind, pub.row, pub.response, c.signal))
          ? "发布已确认 · 竞价实例已加载配置"
          : "已提交，尚未确认加载，请核对版本，勿重复发布。";
      if (c.signal.aborted) return;
      const result = await query.refetch();
      setNotice(
        result.isError ? "写入已提交，刷新失败，请先核对状态。" : message,
      );
    } finally {
      setPending(false);
    }
  };
  return (
    <div className="ssp" id="main-content">
      <div className="ssp-heading">
        <div>
          <h1>DSP 投放</h1>
          <p className="manifest-chip">
            {data
              ? "manifest v" +
                data.info.manifest_version +
                " · 已加载 v" +
                (data.info.loaded_snapshot_version || "—") +
                " · 待发布 " +
                data.info.outbox_pending_count
              : "管理 API"}
          </p>
        </div>
        <div className="ssp-actions">
          <a className="accent" href="/ui/performance">
            投放效果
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
      <nav className="ssp-tabs" aria-label="投放管理">
        {Object.entries(pages).map(([k, [title]]) => (
          <a
            key={k}
            href={"#" + k}
            aria-current={k === page ? "page" : undefined}
          >
            {title}
          </a>
        ))}
      </nav>
      <div id="console-toast" role="status">
        {notice}
      </div>
      {query.isPending && <Skeleton label="读取投放配置…" />}
      {query.isError && (
        <Alert title="无法读取 DSP 配置">{query.error.message}</Alert>
      )}
      {data && (
        <>
          <div className="ssp-heading">
            <div>
              <h2>{pages[page][0]}</h2>
              <p>{pages[page][1]}</p>
            </div>
            {editable(page) && (
              <div className="ssp-actions">
                {page === "campaigns" && (
                  <Editor kind="advertisers" {...{ busy, update, data }} />
                )}
                <Editor key={page} kind={page} {...{ busy, update, data }} />
              </div>
            )}
          </div>
          <Contents key={page} {...{ data, page, busy, update }} />
          <a
            className="accent inline-block mt-4"
            href="/ui/ledger?view=spend"
          >
            消耗账本 ↗
          </a>
        </>
      )}
    </div>
  );
}
