import { useState, useEffect, useRef } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useLocation } from "react-router-dom";
import { RefreshCw } from "lucide-react";
import { Button, Alert, Skeleton, Field, Input, Select } from "../components/ui";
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
type VideoCreative = {
  id: string; title: string; media_url: string; impression_url: string; click_url: string;
  width: number; height: number; duration_seconds: number; line_item_id?: string;
  version: number; published_version: number; publish_status: string;
};

function VideoEditor({ video, data, busy, refresh }: {
  video?: VideoCreative; data: Data; busy: boolean; refresh: () => Promise<void>;
}) {
  return <WriteDialog drawer title={video ? "编辑 VAST 视频" : "新建 VAST 视频"}
    description="保存为草稿，发布后同步至 SSP。已发布版本在编辑期间继续使用。"
    trigger={<Button disabled={busy} variant={video ? "ghost" : "default"}>
      {video ? "编辑" : "新建 VAST 视频"}
    </Button>}
    confirm="保存草稿"
    save={async (form) => {
      const value = (name: string) => String(form.get(name) ?? "").trim();
      const width=Number(value("width")), height=Number(value("height")), duration=Number(value("duration"));
      if (![width,height,duration].every(n => Number.isSafeInteger(n) && n>0) ||
          width>4096 || height>4096 || duration>=86400) throw Error("请输入有效的尺寸和时长。");
      await request("vast-creatives" + (video ? "/" + video.id : ""), video ? "PUT" : "POST", {
        title:value("title"), media_url:value("media_url"), impression_url:value("impression_url"),
        click_url:value("click_url"), line_item_id:value("line_item_id"),
        width,height,duration_seconds:duration, version:video?.version,
      });
      return refresh;
    }}>
    {video && <section>
      <h3>视频预览</h3>
      <video src={video.media_url} controls playsInline muted width={320} />
      <p><a className="accent" href={"/api/dsp/admin/v1/vast-creatives/" + video.id + "/vast"}
        target="_blank" rel="noreferrer">查看草稿 VAST XML</a></p>
    </section>}
    <Field label="素材名称"><Input required name="title" defaultValue={video?.title} /></Field>
    {([
      ["MP4 地址","media_url",video?.media_url],
      ["曝光地址","impression_url",video?.impression_url],
      ["点击地址","click_url",video?.click_url],
    ] as const).map(([label,name,initial]) =>
      <Field key={name} label={label}><Input type="url" required name={name} defaultValue={initial} /></Field>)}
    <div className="ssp-pair">
      <Field label="宽度"><Input type="number" min={1} max={4096} required name="width" defaultValue={video?.width ?? 640} /></Field>
      <Field label="高度"><Input type="number" min={1} max={4096} required name="height" defaultValue={video?.height ?? 360} /></Field>
    </div>
    <Field label="时长（秒）"><Input type="number" min={1} required name="duration" defaultValue={video?.duration_seconds ?? 6} /></Field>
    <Field label="关联投放单元"><Select name="line_item_id" defaultValue={video?.line_item_id ?? ""}>
      <option value="">暂不关联</option>
      {data["line-items"].map(line => <option key={line.id} value={line.id}>
        {line.id} · {line.status}
      </option>)}
    </Select></Field>
  </WriteDialog>;
}

type CatalogRow = {
  id: string; kind: string; title: string; dimensions: string; destination: string;
  association: string; publication: string; image?: Item; video?: VideoCreative;
};

function SyncVideoRegistry({ busy, refresh }: { busy: boolean; refresh: () => Promise<void> }) {
  const endpoints=useQuery({
    queryKey:["ssp-dsp-endpoints"],
    queryFn:async () => {
      const res=await fetch("/api/ssp/admin/v1/dsp-endpoints");
      if (!res.ok) throw Error("无法读取 SSP 连接");
      return await res.json() as {id:string; name:string; status:string}[];
    },
  });
  return <WriteDialog title="同步素材至 SSP"
    description="将 DSP 当前图片和视频素材同步到所选 SSP 连接。"
    trigger={<Button disabled={busy}>同步至 SSP</Button>} confirm="确认同步"
    save={async form => {
      const id=String(form.get("endpoint") ?? "");
      if (!id) throw Error("请选择 SSP 连接。");
      await request("ssp/creative-registry/sync","POST",{dsp_endpoint_id:id});
      return refresh;
    }}>
    {endpoints.isError && <p role="alert">无法读取 SSP 连接。</p>}
    <Field label="SSP 连接"><Select required name="endpoint" defaultValue="">
      <option value="">请选择</option>
      {(endpoints.data ?? []).filter(e=>e.status==="active").map(e=>
        <option key={e.id} value={e.id}>{e.name} · {e.id}</option>)}
    </Select></Field>
  </WriteDialog>;
}

function CreativeCatalog({ data, ...controls }: Controls & { data: Data }) {
  const client=useQueryClient();
  const query=useQuery({
    queryKey:["vast-creatives"],
    queryFn:async () => {
      const response=await fetch("/api/dsp/admin/v1/vast-creatives");
      if (!response.ok) throw Error("无法读取 VAST 素材");
      return await response.json() as VideoCreative[];
    },
  });
  const refresh=async () => {
    await client.invalidateQueries({queryKey:["vast-creatives"]});
    await controls.update("视频素材状态已更新。发布后请同步素材至 SSP。");
  };
  const lines=data["line-items"];
  const rows:CatalogRow[]=[
    ...data.creatives.map(image => ({
      id:image.id, kind:"图片", title:image.id, dimensions:image.format + " · " + image.width_px + " × " + image.height_px,
      destination:image.landing_url ?? "—", association:lines.filter(l=>l.creative_ids?.includes(image.id)).map(l=>l.id).join(", ") || "未关联",
      publication:(image.publish_status==="published" ? "已发布" : "草稿") + " v" + image.version, image,
    })),
    ...(query.data ?? []).map(video => {
      const line=lines.find(l=>l.id===video.line_item_id);
      return { id:video.id, kind:"VAST 视频", title:video.title,
        dimensions:"video/mp4 · " + video.width + " × " + video.height + " · " + video.duration_seconds + " 秒",
        destination:video.click_url || "—", association:video.line_item_id || "未关联",
        publication:(video.publish_status==="published" ? "已发布" : "草稿") + " v" + video.version +
          (video.published_version && video.published_version!==video.version ? " · 线上 v" + video.published_version : "") +
          (!line ? " · 未关联单元" : ""), video };
    }),
  ];
  return <section className="panel pad">
    <h2>广告素材</h2>
    <p>统一查看图片与 VAST 视频。视频关联投放单元后需同步至 SSP。</p>
    <div className="ssp-actions">
      <Editor {...controls} kind="creatives" data={data} />
      <VideoEditor data={data} busy={controls.busy} refresh={refresh} />
      <SyncVideoRegistry busy={controls.busy} refresh={async () => {
        await controls.update("素材已同步至 SSP。");
      }} />
    </div>
    {query.isError && <p role="alert">无法读取 VAST 素材。</p>}
    <DataTable label="广告素材" data={rows} rowId={r=>r.id} columns={[
      {header:"资源 / 名称", accessorFn:r=>r.title + " · " + r.id},
      {header:"类型", accessorKey:"kind"},
      {header:"格式与尺寸", accessorKey:"dimensions"},
      {header:"落地页", accessorKey:"destination"},
      {header:"关联投放单元", accessorKey:"association"},
      {header:"发布状态", accessorKey:"publication"},
      {header:"操作", cell:({row:{original:r}})=> <div className="ssp-actions">
        {r.image && <>
          <Editor {...controls} kind="creatives" data={data} row={r.image} />
          <WriteDialog title="发布图片素材" description={"发布 " + r.id + " v" + r.image.version}
            trigger={<Button variant="primary" disabled={controls.busy || r.image.publish_status==="published"}>发布</Button>}
            confirm="确认发布" save={async () => {
              const image=r.image!;
              const response=await request("creatives/" + image.id + "/publish","POST",{version:image.version});
              return ()=>controls.update("已提交发布。",{kind:"creatives",row:image,response});
            }} />
        </>}
        {r.video && <>
          <VideoEditor video={r.video} data={data} busy={controls.busy} refresh={refresh} />
          <WriteDialog title="发布视频素材" description={"发布 " + r.id + " v" + r.video.version + "？"}
            trigger={<Button variant="primary" disabled={controls.busy || r.video.publish_status==="published"}>发布</Button>}
            confirm="确认发布" save={async () => {
              await request("vast-creatives/" + r.id + "/publish","POST",{version:r.video!.version});
              return refresh;
            }} />
        </>}
      </div>},
    ]} />
  </section>;
}
function Contents({
  data,
  page,
  ...controls
}: Controls & { data: Data; page: Page }) {
  if (page === "creatives")
    return <CreativeCatalog data={data} {...controls} />;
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
