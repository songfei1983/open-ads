import { Suspense, lazy, useState, useRef, useEffect, useMemo } from "react";

import { Routes, Route, useLocation } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import {
  LayoutGrid,
  MonitorPlay,
  Layers,
  Megaphone,
  Database,
  ChartLine,
  Wallet,
  ReceiptText,
  Inbox,
  ChevronRight,
  Sun,
  Moon,
  Menu,
  X,
  RefreshCw,
  ArrowUpRight,
  CalendarDays,
} from "lucide-react";
import { report, snapshot, money } from "./snapshot";
import { Button, Select, Skeleton, Alert, EmptyState } from "./components/ui";
import { DataTable, MetricCard, MoneyDisplay } from "./components/data";
import "./style.css";
import { ledgerView, views } from "./ledger/views";
const PerformancePage = lazy(() => import("./performance/Performance"));
const Ledger = lazy(() => import("./ledger/Ledger"));
const DMP = lazy(() => import("./dmp/DMP"));
const DSP = lazy(() => import("./dsp/DSP"));
const SSP = lazy(() => import("./ssp/SSP"));
const Portal = lazy(() => import("./Portal"));
const Trend = lazy(() => import("./Trend"));
const groups = [
  [
    "工作台",
    [
      ["投放总览", "/ui/", LayoutGrid],
      ["测试投放", "/ui/test", MonitorPlay],
    ],
  ],
  [
    "运营管理",
    [
      ["SSP 供给", "/ui/ssp", Layers],
      ["DSP 投放", "/ui/dsp", Megaphone],
      ["DMP 受众", "/ui/dmp", Database],
    ],
  ],
  ["数据分析", [["投放效果", "/ui/performance", ChartLine]]],
  [
    "财务管理",
    [
      ["应付账本", "/ui/ledger?view=payable", Wallet],
      ["消耗账本", "/ui/ledger?view=spend", ReceiptText],
      ["Outbox 投递", "/ui/ledger?view=outbox", Inbox],
    ],
  ],
] as const;
function Nav() {
  const { pathname, search } = useLocation();
  const active =
    pathname === "/ledger"
      ? "/ui/ledger?view=" + ledgerView(search)
      : ["/ssp", "/dsp", "/dmp", "/test", "/performance"].includes(pathname)
        ? "/ui" + pathname
        : "/ui/";
  return (
    <>
      <div className="brand">
        <svg
          width="34"
          height="34"
          viewBox="0 0 36 36"
          fill="currentColor"
          aria-hidden="true"
        >
          <path d="M1 30 15 5h8L9 30Z" />
          <path d="m14 30 11-20 10 20h-8l-3-7-4 7Z" opacity=".72" />
        </svg>
        Open Ads
      </div>
      <nav>
        {groups.map(([title, links]) => (
          <section key={title}>
            <small>{title}</small>
            {links.map(([name, url, Icon]) => (
              <a
                key={url}
                href={url}
                aria-current={url === active ? "page" : undefined}
              >
                <Icon />
                {name}
              </a>
            ))}
          </section>
        ))}
      </nav>
      <div className="workspace">
        <span>OA</span>
        <div>
          本地工作区<small>Open Ads Console</small>
        </div>
      </div>
    </>
  );
}
async function read({ signal }: { signal: AbortSignal }) {
  const res = await fetch("/local-performance.json", {
    signal,
    cache: "no-store",
    credentials: "omit",
  });
  if (!res.ok) throw Error(String(res.status));
  return snapshot.parse(await res.json());
}
function Overview({ light }: { light: boolean }) {
  const query = useQuery({
    queryKey: ["local-performance"],
    queryFn: read,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const [days, setDays] = useState(7),
    [selected, setSelected] = useState("");
  const data = query.data;
  const currencies = useMemo(
    () => [...new Set(data?.rows.map((r) => r.currency))].sort(),
    [data],
  );
  const currency = currencies.includes(selected) ? selected : currencies[0];
  const info = useMemo(
    () => (data && currency ? report(data, currency, days) : null),
    [data, currency, days],
  );
  const sum = info?.summary;
  const comparison = info?.previous.some((n) => n !== null);
  return (
    <>
      <div className="flex flex-wrap justify-between items-center gap-4">
        <div>
          <h1>投放总览</h1>
          <p>
            {data
              ? "ClickHouse 本地快照 · " +
                new Date(data.as_of)
                  .toISOString()
                  .slice(0, 16)
                  .replace("T", " ") +
                " UTC"
              : "本地投放数据 · UTC"}
          </p>
        </div>
        <div className="flex items-center gap-2 flex-wrap">
          {currencies.length > 0 && (
            <Select
              aria-label="币种"
              value={currency}
              onChange={(e) => setSelected(e.target.value)}
            >
              {currencies.map((c) => (
                <option key={c}>{c}</option>
              ))}
            </Select>
          )}
          <label className="flex items-center gap-2">
            <CalendarDays />
            <Select
              aria-label="统计周期"
              value={days}
              onChange={(e) => setDays(Number(e.target.value))}
            >
              <option value="7">最近 7 天</option>
              <option value="30">最近 30 天</option>
            </Select>
          </label>
          <Button loading={query.isFetching} onClick={() => query.refetch()}>
            <RefreshCw size={16} />
            {query.isFetching ? "读取中" : "刷新快照"}
          </Button>
        </div>
      </div>
      {query.isError && (
        <Alert title={data ? "刷新失败，保留上次结果" : "无法读取本地快照"}>
          {query.error.message === "404"
            ? "请在仓库根目录运行 make analytics 生成快照，并确认当前服务可读取该文件。"
            : "请检查服务连接、快照权限及文件格式后重试。"}
        </Alert>
      )}
      {query.isPending && <Skeleton label="正在读取投放数据…" />}
      {data && (!info?.campaigns.length || !sum) ? (
        <EmptyState title="本期没有投放记录">
          可切换时间范围，或在投放效果页查看其他数据。
        </EmptyState>
      ) : (
        info &&
        sum && (
          <>
            <section className="panel">
              <div className="stats">
                {[
                  ["曝光量", sum.impressions.toLocaleString(), "次展示"],
                  [
                    "点击率 CTR",
                    sum.ctr,
                    sum.clicks.toLocaleString() + " 次点击",
                  ],
                  ["广告消耗", money(sum.spend), currency],
                  ["广告回报 ROAS", sum.roas, "归因净收入 / 消耗"],
                ].map(([label, value, note]) => (
                  <MetricCard
                    key={label}
                    label={label}
                    value={value}
                    note={note}
                  />
                ))}
              </div>
              <div className="pad">
                <div className="flex items-center gap-4 flex-wrap">
                  <h2 className="mr-auto">曝光趋势</h2>
                  <span className="dot">本期</span>
                  {comparison && <span className="dot purple">上一周期</span>}
                </div>
                <Suspense fallback={<p>正在加载趋势图…</p>}>
                  <Trend data={info} light={light} />
                </Suspense>
                <details>
                  <summary>每日曝光明细 · 空缺表示无记录</summary>
                  {info.dates.map((d, i) => (
                    <div className="flex justify-between py-1" key={d}>
                      {d}
                      <span>
                        {info.points[i] ?? "—"}
                        {comparison
                          ? " / 上期 " + (info.previous[i] ?? "—")
                          : ""}
                      </span>
                    </div>
                  ))}
                </details>
              </div>
            </section>
            <section className="panel">
              <div className="pad flex justify-between">
                <h2>广告活动</h2>
                <a className="accent flex items-center gap-1" href="/ui/dsp">
                  管理投放
                  <ArrowUpRight size={16} />
                </a>
              </div>
              <DataTable
                key={currency + days}
                data={info.campaigns}
                label="广告活动明细"
                rowId={(r) => r.advertiser + "/" + r.campaign}
                columns={[
                  { header: "活动 ID", accessorKey: "campaign" },
                  { header: "广告主 ID", accessorKey: "advertiser" },
                  {
                    header: "曝光量",
                    accessorKey: "impressions",
                    cell: (c) => c.row.original.impressions.toLocaleString(),
                  },
                  {
                    header: "点击率",
                    accessorKey: "ctr",
                    sortingFn: "basic",
                    sortUndefined: "last",
                    accessorFn: (r) =>
                      r.ctr === "—" ? undefined : parseFloat(r.ctr),
                    cell: (c) => c.row.original.ctr,
                  },
                  {
                    header: "消耗 (" + currency + ")",
                    accessorKey: "spend",
                    sortingFn: "basic",
                    cell: (c) => <MoneyDisplay micros={c.row.original.spend} />,
                  },
                  {
                    header: "ROAS",
                    accessorKey: "roas",
                    sortingFn: "basic",
                    sortUndefined: "last",
                    accessorFn: (r) =>
                      r.roas === "—" ? undefined : parseFloat(r.roas),
                    cell: (c) => c.row.original.roas,
                  },
                ]}
              />
            </section>
          </>
        )
      )}
    </>
  );
}
export function App() {
  const { pathname, search } = useLocation();
  const portal = pathname === "/test";
  const admin =
    pathname === "/dmp"
      ? "DMP 受众"
      : pathname === "/dsp"
        ? "DSP 投放"
        : pathname === "/ssp"
          ? "SSP 供给"
          : "";
  const ledger = pathname === "/ledger";
  const title =
    pathname === "/performance"
      ? "投放效果"
      : ledger
        ? views[ledgerView(search)].title
        : admin || (portal ? "测试投放" : "投放总览");
  useEffect(() => {
    document.title = "Open Ads · " + title;
  }, [title]);
  const [light, setLight] = useState(() => {
    try {
      return localStorage.getItem("oa-theme") === "light";
    } catch {
      return false;
    }
  });
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    try {
      localStorage.setItem("oa-theme", light ? "light" : "dark");
    } catch {
      /* Storage may be disabled. */
    }
  }, [light]);
  return (
    <div className={light ? "app light" : "app"}>
      <aside>
        <Nav />
      </aside>
      <dialog aria-label="工作区导航" ref={dialog}>
        <Button aria-label="关闭菜单" onClick={() => dialog.current?.close()}>
          <X />
        </Button>
        <Nav />
      </dialog>
      <header>
        <Button
          className="mobile"
          aria-label="菜单"
          onClick={() => dialog.current?.showModal()}
        >
          <Menu />
        </Button>
        工作台
        <ChevronRight size={15} />
        {title}
        <span className="dot ml-auto">
          {ledger
            ? "只读账务"
            : admin
              ? "管理 API"
              : portal
                ? "Sandbox"
                : "本地快照"}
        </span>
        <Button
          aria-label={light ? "切换深色" : "切换浅色"}
          onClick={() => setLight(!light)}
        >
          {light ? <Moon /> : <Sun />}
        </Button>
      </header>
      <main>
        <Routes>
          <Route
            path="/performance"
            element={
              <Suspense fallback={<Skeleton label="加载投放效果…" />}>
                <PerformancePage light={light} />
              </Suspense>
            }
          />
          <Route
            path="/ledger"
            element={
              <Suspense fallback={<Skeleton label="加载账务…" />}>
                <Ledger />
              </Suspense>
            }
          />
          <Route
            path="/dmp"
            element={
              <Suspense fallback={<Skeleton label="加载受众管理…" />}>
                <DMP />
              </Suspense>
            }
          />
          <Route
            path="/dsp"
            element={
              <Suspense fallback={<Skeleton label="加载投放管理…" />}>
                <DSP />
              </Suspense>
            }
          />
          <Route
            path="/ssp"
            element={
              <Suspense fallback={<Skeleton label="加载供给管理…" />}>
                <SSP />
              </Suspense>
            }
          />
          <Route
            path="/test"
            element={
              <Suspense fallback={<p>加载测试配置…</p>}>
                <Portal />
              </Suspense>
            }
          />
          <Route path="/" element={<Overview light={light} />} />
          <Route path="/overview" element={<Overview light={light} />} />
          <Route path="*" element={<a href="/ui/">返回投放总览</a>} />
        </Routes>
      </main>
    </div>
  );
}
