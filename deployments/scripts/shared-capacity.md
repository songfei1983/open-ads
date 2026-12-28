# 共享压测的持续观测模式

本地回归用 **100 QPS**，正式发布用 **300 QPS**。以下参数追加到 `shared-sandbox.py`，发布包、镜像和沙箱参数照旧。

| 用途 | 时长参数 | 预热 | 计量窗口 | 本地目标实发 | 发布速率下目标实发 |
|---|---|---:|---:|---:|---:|
| 冒烟 | 省略 | 5 秒 | 20 秒 | 2,000 | 6,000 |
| 日常回归 | `--sustained` 或 `--sustained 10` | 120 秒 | 10 分钟 | 60,000 | 180,000 |
| 持续验收 | `--sustained 30` | 120 秒 | 30 分钟 | 180,000 | 540,000 |

- 直接调用沙箱并使用 `--acceptance-profile local-dev` 时，报告标记 `capacity_scope=local`，预热与计量均为 100 QPS。30 分钟内至少接受 179,820 次，每分钟接受率至少 99%。每个 DSP 最多允许 180 次已分类的决策超时，取消、未知错误以及通知失败仍不放行。
- 默认的 `strict` 保持 300 QPS。需要在本机复现发布压力时，给 `local-dev` 追加 `--release-capacity`。两个入口均标记 `capacity_scope=release`，仅表示负载规格。
- 统一发布入口 `release-gate.py` 始终指定发布速率，即使选择 `local-dev` 错误判定也要求 300 QPS。它核验两份报告的用途、预热和计量的时长、目标速率及实发量。本地结果不能代替发布验收。12 项独立发布组件仍为 300 QPS × 20 秒。

此前直接调用沙箱的 30 分钟脚本需改用 `--sustained 30`。统一发布入口 `release-gate.py --sustained` 保持原用法，固定调用 30 分钟窗口并校验时长。10 分钟结果不能满足 I9-03 发布门禁。两种持续窗口均保留 8 GiB 数据库可用空间预检，预热和排空时间另计。

strict 和 local-dev 均默认持续观测，无需额外开关。

HTTP 500、通知失败、竞价错误及超时会记录在报告中。第一次超过组件门槛时采集诊断，发压继续。预热业务检查也延后判定，预热与正式窗口独立计数。正式窗口结束后最多等待 60 秒排空 Outbox，获取最终账本和指标，逐项验收。任何未通过的验收项仍会返回非零退出码，不能作为发布通过证据。

预算错误、下溢、预热对账失败、无法建立干净基线、磁盘余量不足、容器内存达到 95%、关键监控失效或发压器故障仍可中止。不会在无法核实资金安全时继续发压。

## 一轮测试如何判定

```mermaid
flowchart TD
    A["预检并预热"] --> B{"基线有效？"}
    B -->|否| X["中止并保留诊断"]
    B -->|是| C["按目标 QPS 持续发压"]
    C -->|业务错误| D["记录增量与首次诊断"]
    D --> E{"窗口结束？"}
    C -->|正常采样| E
    C -->|资金或资源保护触发| X
    E -->|否| C
    E -->|是| F["最多等 60 秒排空并对账"]
    F --> G["合并预热与计量检查，读取 passed"]
```

**先查范围，再看结果。** 比较两个报告前，按 `revision`、`capacity_scope`、`acceptance_profile`、`load.target_qps`、`duration_seconds` 和是否启用可见性分组。例：本地 30 分钟与发布速率 10 分钟都可能实发 180,000 次，二者用途不同。

| 现象 | 下一步 |
|---|---|
| `window_completed=false` | 查中止原因与 `partial_final`，不把部分窗口计为通过 |
| 计量结束但 `passed=false` | 查 `failed_checks`、预热与每分钟结果，再定位首次异常 |
| Outbox 已排空但通知有失败 | 分开查胜负通知与计费回调，核对[结算分段](../observability/README.md#如何定位结算延迟) |
| 本地通过 | 记录候选、环境和输出摘要。正式验收仍走[统一发布门禁](../../docs/plan/iteration-9/release-gate.md) |

## 如何读取输出目录中的 capacity-report.json

- `window_completed` 表示发压器已结束并返回预定窗口的结果。实际发量查 `load.written_in_window`，验收结论查 `passed` 和 `failed_checks`。
- `warmup_checks` 和 `warmup_component_deltas` 记录预热结果。预热流量不计入正式窗口。
- `samples[].component_error_deltas` 是相邻采样间的原始计数器增量。首个采样从正式基线开始。负值可能表示计数器重置。
- `triggered_component_errors` 保存首次采样触发诊断时超出门槛的计数。`component_error_totals` 保存正式基线到排空结束的原始净变化，包含最后一个采样点之后的变化。不同组件可能记录同一个错误，不能直接相加。
- `final` 为窗口结束后的完整快照。提前中止时尽量保存 `partial_final`。原始报告和诊断留在私有输出目录。

回归测试使用模拟时钟和发压器注入故障。执行 `python3 -B -m unittest discover -s deployments/scripts -p 'test_shared*.py'`。

## 可见性回传专项（P6.6）

对 shared-sandbox.py 增加 `--viewability`，可与 `--sustained 10`、`--alternate-ports` 和 `--acceptance-profile local-dev` 组合。缺省行为不变。使用匹配的应用镜像与发布包，按项目分配新标签及私有输出目录。

```sh
umask 077
python3 -Bu deployments/scripts/shared-sandbox.py --label "$LABEL" --output "$RUN" \
  --release "$RELEASE" --image-tag "$TAG" --alternate-ports \
  --acceptance-profile local-dev --viewability --sustained 10
python3 -B deployments/scripts/viewability_summary.py "$RUN/capacity-report.json"
```

只在 SDK 返回 filled 后发送带 measure_viewability 的曝光，只有客户端确认 202 accepted 后才发送两次观测。按发压序号奇偶交替模拟 true 和 false，仅在首次回传明确返回 202 accepted 后重放相反的值，否则计为 skipped_unconfirmed 并判定未通过。完整操作计时包含 SDK、曝光、首次回传与重放。QPS 指主请求，若全部成交，本地和发布速率分别约为每秒 400 和 1,200 个客户端 HTTP 请求，另有内部竞价和结算。没有运行浏览器计时或渲染逻辑，不代表真实可见率。浏览器语义另由 console/tests/viewability.test.mjs 与 demo-tag.mjs 验证。

预热、正式窗口分别验证所有确认曝光的首次回传都返回 202 accepted，第二次都返回 200 unmatched。按 SSP 指标增量核对两种结果和重放计数，要求每次重放都计入 unmatched，缺失、容量溢出及期末待处理均为零。原有预算、账务、延迟和成功率条件均保留。失败时仍可从已结束的正式窗口导出摘要，导出成功不代表门禁通过。报告只保留聚合计数，不要提交原始沙箱目录。

### Outbox 观测与升级

已有 SSP 数据库需先应用 `ssp/migrations/000006_ssp_outbox_observation.up.sql`，新建共享沙箱自动加载。监控的待发统计明确使用覆盖索引，回滚数据库前先切回旧版采样脚本。旧的到期领取索引保留。数据库快照仍在同一只读一致性事务中执行，采样期限 8 秒不变。

在 SSP 的 /metrics 查看 open_ads_ssp_outbox_calls_total、open_ads_ssp_outbox_failures_total、open_ads_ssp_outbox_duration_seconds_sum。stage 为 claim（一次领取，含空批）、callback（逐条 HTTP）、ack（成功后的数据库回写）。阶段平均耗时等于时间增量除以调用增量。回调并发执行，各阶段累计秒数不能直接相加推算排空时间。

### DSP 双预算结算与观测

已有 MariaDB 先用支持 DELIMITER 的 MariaDB 客户端在 dsp_db 执行 `dsp/migrations/000009_runtime_settlement.up.sql`。迁移账号需能创建存储过程，DSP 运行账号需具备该过程的 EXECUTE 和原有表权限。新建共享沙箱自动加载。旧库若缺少过程，实例检测到错误 1305 会停用快速路径直至重启。升级后重启 DSP，验证符合条件的双范围请求有 runtime_pair 增量。降级先回退 DSP，再执行对应 down.sql。

按 outcome 和 stage 查看 `open_ads_dsp_settlement_duration_seconds_sum`、`open_ads_dsp_settlement_duration_seconds_count` 与 `open_ads_dsp_settlement_slow_total`。均值为同一窗口的耗时增量除以调用增量，slow 表示单阶段 ≥25 ms。queue 是获取数据库连接前的租约排队，connection 为获取连接。runtime_pair 合并租约锁定、租约更新、账户更新与回执写入；原路径的 lease_lock、lease_write、account_write、receipt 按范围计数。二者均包含网络往返，不能直接当作数据库内部锁等待。提交单独计为 commit。用 viewability_summary.py 导出聚合结果，比较时核对窗口时长及过程命中情况。

### DSP 熔断与 Valkey 分段

按同一窗口计算 metrics_after 与 metrics_before 的差值。SSP 的 `open_ads_ssp_dsp_circuit_open_skips_total` 每跳过一个已熔断的端点加一，已包含在原有 dsp_calls_total 中。一次拍卖可能跳过两个端点，也可能由另一个端点填充。跳过次数不能等同于 No Fill 数或熔断状态切换次数。

DSP 的 `open_ads_dsp_valkey_duration_seconds_{sum,count,bucket}`、`open_ads_dsp_valkey_failures_total` 和 `open_ads_dsp_valkey_timeouts_total` 按 stage 汇总运行时共享客户端的所有命令。wait 统计空闲连接未命中后等待冷连接许可的耗时，connect 统计调用方等待建连与认证的耗时，write 和 read 分别覆盖命令写入、响应读取与解码。连接复用时可跳过前两段。read 包含网络、服务端与本地调度时间。超时包含在失败中，调用前已经取消的请求可能没有分段记录。报告不保留 bucket，阶段均值用 sum 增量除以非零 count 增量。

### SSP 通知稳态与排空

双 DSP 每次完整竞价产生两条通知。按现有计费队列的 5 秒年龄上限，通知积压上限取 5 × 2 × 目标 QPS，即 300 QPS 下 3,000 条、100 QPS 下 1,000 条。每次采样按租户和状态索引查库，pending 与 sending 合计及最老创建年龄均不得超限，failed 必须为零。包括发送中的租约，避免将领取误判成交付。原计费门槛和通知 HTTP 失败检查继续生效。

预热后和计量后同时等待计费与通知排空，共用原有 60 秒期限。基线、终点均要求通知待发和终态失败为零。strict 还要求 delivered 库存增量等于目标请求数的两倍。local-dev 可出现单端缺席，保留原有可用性条件。只有边界快照统计 delivered，负载中不累计扫描已交付历史。

Sender.Run 启动后立即刷新，查询限时 10 秒，每次完成后再等 10 秒。旧库统计曾耗时近 6 秒，保留约 4 秒余量。刷新失败保留上次成功快照。open_ads_ssp_notice_outbox_stats_age_seconds 从成功查询开始计时，首次成功前为 -1。采样和结束时要求年龄在 0 到 30 秒之间（两次查询时间加一次间隔），独立实例的 open_ads_ssp_notice_outbox_stats_errors_total 必须为零。队列指标表示上次采样状态，停流后的排空以库内实数为准。
