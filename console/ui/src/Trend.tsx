import { useEffect, useRef } from "react";
import { init, use } from "echarts/core";
import { LineChart } from "echarts/charts";
import { TooltipComponent, GridComponent } from "echarts/components";
import { SVGRenderer } from "echarts/renderers";
import type { report } from "./snapshot";
use([LineChart, TooltipComponent, GridComponent, SVGRenderer]);
export default function Trend({
  data,
  light,
}: {
  data: Pick<ReturnType<typeof report>, "dates" | "points" | "previous">;
  light: boolean;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const chart = init(ref.current!, undefined, { renderer: "svg" });
    const text = light ? "#46596f" : "#a6b6c7",
      green = light ? "#097159" : "#5ee2bc";
    const series = (
      name: string,
      points: (number | null)[],
      color: string,
      previous = false,
    ) => ({
      name,
      type: "line",
      smooth: 0.2,
      showSymbol: true,
      symbol: "circle",
      symbolSize: 7,
      data: points,
      itemStyle: { color },
      lineStyle: { type: previous ? "dashed" : "solid", width: 2.5 },
      areaStyle: previous
        ? undefined
        : {
            color: {
              type: "linear",
              x: 0,
              y: 0,
              x2: 0,
              y2: 1,
              colorStops: [
                { offset: 0, color: green + "45" },
                { offset: 1, color: green + "00" },
              ],
            },
          },
    });
    chart.setOption({
      animation: false,
      tooltip: { trigger: "axis", confine: true, renderMode: "richText" },
      grid: { left: 8, right: 18, bottom: 6, top: 16, containLabel: true },
      xAxis: {
        type: "category",
        boundaryGap: false,
        data: data.dates.map((d) => d.slice(5)),
        axisLabel: { color: text, hideOverlap: true },
        axisTick: { show: false },
        axisLine: { show: false },
      },
      yAxis: {
        type: "value",
        minInterval: 1,
        axisLabel: { color: text },
        splitLine: {
          lineStyle: { color: light ? "#dae1e9" : "#2b3745", type: "dashed" },
        },
      },
      series: [
        series("本期", data.points, green),
        ...(data.previous.some((v) => v !== null)
          ? [
              series(
                "上期同期",
                data.previous,
                light ? "#6442b0" : "#ae9bf9",
                true,
              ),
            ]
          : []),
      ],
    });
    const observer = new ResizeObserver(() => chart.resize());
    observer.observe(ref.current!);
    return () => {
      observer.disconnect();
      chart.dispose();
    };
  }, [data, light]);
  return <div ref={ref} className="h-60" aria-hidden="true" />;
}
