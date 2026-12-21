import { useState, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { Alert, Button, EmptyState, Select, Skeleton } from "../components/ui";
import { DataTable, MetricCard, MoneyDisplay } from "../components/data";
import Trend from "../Trend";
import { read, summary, trend, ratio, type Scope } from "./model";
import "./performance.css";
function count(n: bigint) {
  return n.toLocaleString("en-US");
}
function Report({ scope, light }: { scope: Scope; light: boolean }) {
  const [days, setDays] = useState(7);
  const { delivery, cohorts, currency } = scope;
  const metrics = useMemo(() => summary(scope), [scope]);
  const graph = useMemo(
    () => (delivery.length ? trend(delivery, days) : null),
    [delivery, days],
  );
  const waiting = metrics.clicks - metrics.mature;
  return (
    <>
      {graph && (
        <>
          <p>
            全部投放日 · {delivery[0].day} 至 {delivery.at(-1)!.day} UTC ·
            按曝光日汇总
          </p>
          <section aria-label="投放指标" className="panel stats">
            <MetricCard
              label="归因净收入"
              value={<MoneyDisplay micros={metrics.revenue} />}
              note={currency + " · 已扣退款"}
            />
            <MetricCard
              label="广告消耗"
              value={<MoneyDisplay micros={metrics.spend} />}
              note={currency + " · 账本净额"}
            />
            <MetricCard
              label="ROAS"
              value={metrics.roas}
              note="归因净收入 / 消耗"
            />
            <MetricCard
              label="点击率 CTR"
              value={metrics.ctr}
              note={
                count(metrics.clicks) +
                " 次点击 / " +
                count(metrics.impressions) +
                " 次曝光"
              }
            />
          </section>
          <div className="effect-grid">
            <section className="panel pad">
              <div className="effect-head">
                <h2>每日曝光</h2>
                <Select
                  aria-label="曝光趋势窗口"
                  value={days}
                  onChange={(e) => setDays(Number(e.target.value))}
                >
                  <option value={7}>7 天</option>
                  <option value={30}>30 天</option>
                </Select>
              </div>
              <p>
                {graph.dates[0]} 至 {graph.dates.at(-1)} UTC · 缺失日期留空
              </p>
              <Trend data={graph} light={light} />
              <details>
                <summary>查看每日数据</summary>
                {graph.dates.map((day, i) => (
                  <div className="effect-head mt-2" key={day}>
                    <time>{day}</time>
                    <span>
                      {graph.points[i]?.toLocaleString("en-US") ?? "无记录"}
                    </span>
                  </div>
                ))}
              </details>
            </section>
            <section aria-label="转化质量" className="panel pad">
              <h2>转化质量</h2>
              <p>点击后 7 天内的购买计入归因</p>
              <dl>
                {[
                  ["成熟 CVR", metrics.cvr],
                  [
                    "转化点击 / 成熟点击",
                    count(metrics.converted) + " / " + count(metrics.mature),
                  ],
                  ["购买订单", count(metrics.purchases)],
                  ["千次曝光成本 eCPM", metrics.ecpm],
                  ["单次点击成本 CPC", metrics.cpc],
                  ["单次购买成本 CPA", metrics.cpa],
                ].map(([label, value]) => (
                  <div key={label}>
                    <dt>{label}</dt>
                    <dd>{value}</dd>
                  </div>
                ))}
              </dl>
              <p className={waiting ? "effect-warning" : ""}>
                {waiting
                  ? count(waiting) +
                    " 次点击未满 7 天，已排除在 CVR 外。近期 ROAS 和 CPA 仍可能变化。"
                  : "成熟 CVR 按发生过购买的点击计数，同一点击只计一次。"}
              </p>
            </section>
          </div>
        </>
      )}
      <section className="panel">
        <div className="pad">
          <h2>{scope.example ? "演示 · 合成订单 · " : ""}90 天贡献 LTV</h2>
          {cohorts.length ? (
            <>
              <p>
                {scope.example ? "合成示例与实际投放分开统计。" : ""}
                按首购日分组，只统计已观察满 90 天的客户。
              </p>
              <div className="effect-head mt-3">
                <strong>{metrics.ltv}</strong>
                <span>
                  成熟客户 {count(metrics.matureCustomers)} /{" "}
                  {count(metrics.totalCustomers)} · 未满 90 天{" "}
                  {count(metrics.totalCustomers - metrics.matureCustomers)} 人
                </span>
              </div>
            </>
          ) : (
            <p>当前活动和币种暂无客户订单与成本数据，无法计算 LTV。</p>
          )}
        </div>
        {!!cohorts.length && (
          <DataTable
            label="首购客户分组"
            pin
            rowId={(r) => r.day}
            data={cohorts}
            columns={[
              { header: "首购日 UTC", accessorKey: "day" },
              { header: "客户数", accessorKey: "customers" },
              { header: "成熟客户", accessorKey: "mature_customers" },
              {
                header: "贡献 LTV",
                accessorFn: (r) =>
                  ratio(
                    BigInt(r.contribution_micros),
                    1000000n * BigInt(r.mature_customers),
                    " " + currency,
                  ),
                enableSorting: false,
              },
            ]}
          />
        )}
      </section>
    </>
  );
}
export default function PerformancePage({ light }: { light: boolean }) {
  const [selected, setSelected] = useState("");
  const query = useQuery({
    queryKey: ["performance", "snapshot"],
    queryFn: ({ signal }) => read(signal),
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    gcTime: 0,
  });
  const data = query.isFetching || query.isError ? undefined : query.data;
  const current =
    data?.scopes.find((s) => s.key === selected) ?? data?.scopes[0];
  return (
    <div className="effects">
      <div className="effect-head">
        <div>
          <h1>投放效果</h1>
          <p role="status">
            ClickHouse 本地快照{data ? " · " + data.stamp : ""}
          </p>
        </div>
        <div className="flex gap-4 items-center flex-wrap">
          <a className="accent" href="/ui/ledger?view=spend">
            消耗账本
          </a>
          <Button
            loading={query.isFetching}
            onClick={() => void query.refetch()}
          >
            <RefreshCw />
            重新读取快照
          </Button>
        </div>
      </div>
      {query.isFetching || query.isPending ? (
        <Skeleton label="读取本地快照…" />
      ) : query.isError ? (
        <Alert title="无法展示投放效果">{query.error.message}</Alert>
      ) : current && data ? (
        <>
          <label className="effect-picker">
            活动与币种
            <Select
              value={current.key}
              onChange={(e) => setSelected(e.target.value)}
            >
              {data.scopes.map((s) => (
                <option key={s.key} value={s.key}>
                  {s.example ? "演示 · 合成订单 · " : ""}
                  {s.campaign === "01a26f9b7ba07945862c707bc98e65fc"
                    ? "demo 品牌推广"
                    : s.campaign}{" "}
                  · {s.currency} · 广告主 {s.advertiser}
                </option>
              ))}
            </Select>
          </label>
          <Report key={current.key} scope={current} light={light} />
        </>
      ) : (
        <EmptyState title="快照内暂无活动">
          请核对数据来源并重新生成分析快照。
        </EmptyState>
      )}
    </div>
  );
}
