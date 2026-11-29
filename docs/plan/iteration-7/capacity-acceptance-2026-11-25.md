# I7-01 本机 300 QPS 容量复验

日期 2026-11-25，应用与压测命令版本 `5a66a3f`。依照 [第 7 轮实施计划](../implementation-plan.md)，验收要求为本机单机沙箱在 20 秒内实际发出 6,000 次请求，并且 SDK 入口端到端 P95/P99 均 ≤100 ms。

## 场景与复测方法

- 使用全新 MariaDB、Valkey、ClickHouse 测试卷。三库端口映射到本机回环，SSP、DSP、DMP 由当前工作区构建后在同一宿主机运行。
- 用 `FILLED_PATH_SITE_DOMAIN=i7-acceptance.test` 运行 `ssp/scripts/filled-path.sh`，发布固定 728×90 placement、测试 PNG、USD 4.20 CPM、日预算 USD 100、总预算 USD 1,000。数据库确认只有一个活动 DSP 端点，端点超时 50 ms。
- 已装载的 SSP 与 DSP 快照和已通过的 filled-path 冒烟作为统一热启动条件。采样只发送匿名 SDK 请求，不叠加曝光流量或 DMP lookup。其容量归 I7-02。
- 采样前后读取 SSP/DSP 指标。命令上限为 512 个并发请求，调度错过或并发受限单独计数。延迟对实际发出的请求统计。

```sh
go run ./ssp/scripts/sdk-load -placement "$PLACEMENT_ID" \
  -origin https://i7-acceptance.test -qps 300 -duration 20s -concurrency 512
```

## 复验结果

| 指标 | 实测 |
| --- | ---: |
| 计划 / 实际发出 | 6,000 / 6,000 |
| 错过调度 / 并发受限 | 0 / 0 |
| HTTP 200 / 其他 HTTP / 传输错误 | 6,000 / 0 / 0 |
| P50 / P95 / P99 | 3.68 / 4.96 / 7.08 ms |
| 发压调度 P99 | 1.74 ms |
| 填充 / no-fill | 3,441 / 2,559 |
| SSP bidder 超时 / 其他错误 | 0 / 0 |
| DSP 决策次数 / 平均耗时 | 6,000 / 2.99 ms |

采样约第 8 秒的进程快照显示 SSP 27.3% CPU、RSS 23.6 MiB，DSP 41.2% CPU、RSS 22.8 MiB，DMP 0.0% CPU、RSS 15.3 MiB，发压端 7.9% CPU、RSS 19.1 MiB。快照为单时点读数。

Valkey 的全实例计数在窗口前后增加 20,707 次命中、3,441 次未命中，综合命中率约 85.75%。该计数包含应用及后台，不代表 DSP lease、DMP lookup 或单一缓存路径。窗口内 DSP 业务 no-bid 为 2,559 次，决策异常和超时无新增。SSP/DSP 的配置快照加载错误计数分别增加 9 和 8，入口请求和 bidder 调用均未报告相应异常。没有分原因日志，无法在本轮归因这些后台错误或断定 no-bid 的具体原因。

**I7-01 本机单机沙箱容量门槛通过。** 6,000 次全部发出，P95/P99 均在门槛内。此结论覆盖一个活动 bidder 的固定 SDK 场景。组件容量、其他发布门槛与签核继续按实施计划独立验收。
