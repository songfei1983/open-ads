import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Drawer } from "../components/overlays";
import { useLocation, useNavigate } from "react-router-dom";
import type { ColumnDef } from "@tanstack/react-table";
import { RefreshCw } from "lucide-react";
import {
  Button,
  Select,
  Input,
  Alert,
  Skeleton,
  EmptyState,
} from "../components/ui";
import { DataTable, ResourceID, MetricCard } from "../components/data";
import { ledgerView, views, type View } from "./views";
import { load, decimal, totals, limits, type Row } from "./api";
import "../ssp/ssp.css";
import "./ledger.css";

const states = new Map([
  ["delivered", "已送达"],
  ["sending", "发送中"],
  ["pending", "待投递"],
  ["quarantined", "已隔离"],
  ["rejected", "已拒绝"],
]);
const waiting = (s: string) => s === "pending" || s === "sending";
type Lookup = (view: View, id: string) => void;
function columns(view: View, lookup: Lookup): ColumnDef<Row>[] {
  const outbox = view === "outbox";
  const amount: ColumnDef<Row> = {
    header: "金额",
    accessorKey: "amount",
    sortingFn: "basic",
    cell: ({ row: { original: r } }) => (
      <div className="ledger-amount">
        <b>
          {decimal(r.amount)} {r.currency}
        </b>
        <small>{String(r.amount)} 微单位</small>
      </div>
    ),
  };
  const extra: ColumnDef<Row>[] = outbox
    ? [
        {
          header: "状态",
          accessorKey: "type",
          cell: ({ row: { original: r } }) => (
            <span className={r.type === "delivered" ? "accent" : "draft"}>
              {states.get(r.type) ?? "未知"}
              <small className="block">{r.type}</small>
            </span>
          ),
        },
        amount,
        { header: "尝试次数", accessorKey: "attempts" },
        { header: "最近 HTTP", accessorFn: (r) => r.http ?? "—" },
        {
          header: "下次尝试",
          accessorFn: (r) => (waiting(r.type) ? (r.next ?? "—") : "—"),
        },
      ]
    : [
        amount,
        { header: "分录类型", accessorKey: "type" },
        { header: "记录时间", accessorKey: "recorded" },
        { header: "冲销原分录", accessorFn: (r) => r.reverses ?? "—" },
      ];
  return [
    {
      header: "事件引用",
      accessorKey: "reference",
      cell: ({ row }) => <ResourceID value={row.original.reference} />,
    },
    ...extra,
    {
      header: "核对",
      cell: ({ row: { original: r } }) => {
        const event = outbox ? r.id : r.reference;
        return (
          <Drawer
            title="核对事件"
            description="只在目标账本最近读取的记录中匹配事件 ID。无匹配时可扩大查询范围。"
            trigger={<Button variant="ghost">详情</Button>}
          >
            <h3 className="mt-4">事件 ID</h3>
            <ResourceID value={event} />
            <h3 className="mt-4">{outbox ? "来源事件键" : "分录 ID"}</h3>
            <ResourceID value={outbox ? r.reference : r.id} />
            <p>
              {decimal(r.amount)} {r.currency} · {String(r.amount)} 微单位
            </p>
            <div className="ssp-actions mt-4">
              {(Object.keys(views) as View[])
                .filter((k) => k !== view)
                .map((k) => (
                  <Button key={k} onClick={() => lookup(k, event)}>
                    查{views[k].title}
                  </Button>
                ))}
            </div>
          </Drawer>
        );
      },
    },
  ];
}
function useFilters(initial: string) {
  const [search, setSearch] = useState(initial),
    [currency, setCurrency] = useState(""),
    [state, setState] = useState("");
  return { search, setSearch, currency, setCurrency, state, setState };
}
function Results({
  rows,
  view,
  filters,
  lookup,
}: {
  rows: Row[];
  view: View;
  lookup: Lookup;
  filters: ReturnType<typeof useFilters>;
}) {
  const { search, setSearch, currency, setCurrency, state, setState } = filters;
  const outbox = view === "outbox";
  const types = Array.from(
    new Set([...rows.map((r) => r.type), state].filter(Boolean)),
  ).sort();
  const currencies = Array.from(
    new Set([...rows.map((r) => r.currency), currency].filter(Boolean)),
  ).sort();
  const matches = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return rows.filter(
      (r) =>
        (!currency || r.currency === currency) &&
        (!state || r.type === state) &&
        (r.reference.toLowerCase().includes(needle) ||
          (view === "outbox" && r.id.toLowerCase().includes(needle))),
    );
  }, [rows, search, currency, state, view]);
  const sums = totals(matches);
  const toolbar = (
    <div className="oa-tools">
      <Input
        aria-label="当前结果中的事件引用"
        autoComplete="off"
        type="search"
        placeholder="筛选事件引用"
        value={search}
        onChange={(e) => setSearch(e.target.value)}
      />
      <Select
        aria-label="币种"
        value={currency}
        onChange={(e) => setCurrency(e.target.value)}
      >
        <option value="">全部币种</option>
        {currencies.map((c) => (
          <option key={c}>{c}</option>
        ))}
      </Select>
      <Select
        aria-label={outbox ? "投递状态" : "分录类型"}
        value={state}
        onChange={(e) => setState(e.target.value)}
      >
        <option value="">{outbox ? "全部状态" : "全部类型"}</option>
        {types.map((t) => (
          <option key={t} value={t}>
            {outbox ? (states.get(t) ?? t) : t}
          </option>
        ))}
      </Select>
      <Button
        variant="ghost"
        disabled={!search && !state && !currency}
        onClick={() => {
          setSearch("");
          setCurrency("");
          setState("");
        }}
      >
        清除筛选
      </Button>
      <small role="status">
        匹配 {matches.length} / {rows.length} 条
      </small>
    </div>
  );
  return (
    <>
      {outbox && (
        <section className="panel stats">
          <MetricCard
            label="已送达"
            value={matches.filter((r) => r.type === "delivered").length}
            note="当前筛选"
          />
          <MetricCard
            label="待投递"
            value={matches.filter((r) => waiting(r.type)).length}
            note="含发送中"
          />
          <MetricCard
            label="已隔离"
            value={matches.filter((r) => r.type === "quarantined").length}
            note="需核对通知"
          />
          <MetricCard
            label="已拒绝"
            value={matches.filter((r) => r.type === "rejected").length}
            note="终止投递"
          />
        </section>
      )}
      <section className="panel">
        <div className="ledger-totals">
          <div>
            <h2>{outbox ? "通知金额" : "分录净额"}</h2>
            <small>当前筛选 · 按币种汇总</small>
          </div>
          {sums.length ? (
            sums.map(([code, value]) => (
              <div key={code}>
                <small>{code}</small>
                <strong>{decimal(value)}</strong>
              </div>
            ))
          ) : (
            <small>无匹配金额</small>
          )}
        </div>
        {!matches.length && (
          <p className="px-5">
            当前 {rows.length} 条中没有匹配项，可扩大读取范围或检查投递进度。
          </p>
        )}
        <DataTable
          toolbar={toolbar}
          data={matches}
          label={views[view].title}
          columns={columns(view, lookup)}
          pin
          rowId={(r) => r.id}
        />
      </section>
    </>
  );
}
function Account({
  view,
  initial,
  lookup,
}: {
  view: View;
  initial: string;
  lookup: Lookup;
}) {
  const filters = useFilters(initial);
  const [limit, setLimit] = useState(50);
  const query = useQuery({
    queryKey: ["ledger", view, limit],
    queryFn: ({ signal }) => load(view, limit, signal),
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  return (
    <div className="ssp ledger">
      <div className="ssp-heading">
        <div>
          <h1>{views[view].title}</h1>
          <p>{views[view].note}</p>
        </div>
        <a className="accent" href={"/ledger.html?view=" + view}>
          旧版账本
        </a>
      </div>
      <nav className="ssp-tabs" aria-label="账务查询">
        {Object.entries(views).map(([k, v]) => (
          <a
            key={k}
            href={"/ui/ledger?view=" + k}
            aria-current={view === k ? "page" : undefined}
          >
            {v.title}
          </a>
        ))}
      </nav>
      <div className="ssp-heading">
        <p>只读查询 · 仅统计最近读取的记录，不代表全量对账。</p>
        <div className="ssp-actions">
          <Select
            aria-label="记录条数"
            disabled={query.isFetching}
            value={limit}
            onChange={(e) => setLimit(Number(e.target.value))}
          >
            {limits.map((n) => (
              <option key={n} value={n}>
                最近 {n} 条
              </option>
            ))}
          </Select>
          <Button
            loading={query.isFetching}
            onClick={() => void query.refetch()}
          >
            <RefreshCw />
            刷新记录
          </Button>
        </div>
      </div>
      {query.isFetching || query.isPending ? (
        <Skeleton label="正在读取账务记录…" />
      ) : query.isError ? (
        <Alert title="账务查询未完成">{query.error.message}</Alert>
      ) : query.data.length ? (
        <Results
          lookup={lookup}
          filters={filters}
          rows={query.data}
          view={view}
        />
      ) : (
        <EmptyState title="暂无账务记录">
          模拟投放不会产生账务。真实曝光后，请等待计费通知投递并刷新。
        </EmptyState>
      )}
    </div>
  );
}
export default function Ledger() {
  const view = ledgerView(useLocation().search);
  const navigate = useNavigate();
  const [target, setTarget] = useState<{ view: View; id: string }>();
  return (
    <Account
      key={view}
      view={view}
      initial={target?.view === view ? target.id : ""}
      lookup={(next, id) => {
        setTarget({ view: next, id });
        navigate("/ledger?view=" + next);
      }}
    />
  );
}
