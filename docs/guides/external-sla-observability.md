# 对外 SLA 与观测（草案，待签约）

> 适用对象：拟接入的外部 SSP / DSP 及其运维、结算联系人。
> 状态：**内部指标与建议目标，不是合同承诺**。当前没有 7×24 值班、没有已签的赔偿条款，
> 也没有完成容量压测。请先按两份接入手册跑通沙箱闭环；正式上线前由双方确认本页所有阈值、
> 告警路由和联系人。

## 1. 建议的对外目标

| 指标 | 建议目标 | 统计口径 |
|---|---|---|
| 服务可用率 | 月度 ≥ 99.9% | `1 - 5xx 请求数 / 全部 HTTP 请求数`，从 `open_ads_http_requests_total` / `open_ads_http_errors_total` 计算；4xx（客户端错误、限流 429）不计服务不可用 |
| 竞价端到端延迟 P95 | 5 分钟窗口 ≤ 150 ms | `open_ads_ssp_auction_duration_seconds`，覆盖整个 auction engine 耗时（含所有 DSP 的并行询价、校验与选胜），不含 HTTP 排队 |
| 竞价端到端延迟 P99 | 5 分钟窗口 ≤ 250 ms | 同上 |
| DSP 询价超时率 | 5 分钟窗口 < 5% | `rate(open_ads_ssp_dsp_timeouts_total[5m]) / rate(open_ads_ssp_dsp_calls_total[5m])` |
| 填充率 | 运营观察项，**不单独承诺** | `open_ads_ssp_auctions_filled_total / open_ads_ssp_auctions_total`；受底价、需求与流量结构影响 |
| 曝光记账一致率 | 月度对账差异 < 0.1% | 以 `occurred_at` UTC 和首次有效曝光为准；按账户/币种/日粒度核对 SSP payable 与 DSP spend |

可用率和延迟是上架前需要双方确认的**目标值**；如果实际流量使用 `tmax` 小于 100ms，P95/P99
目标应重新约定，不得把内部告警阈值当作已经签约的 SLA。

## 2. 指标从哪里来

Prometheus 从 SSP 私有 `/metrics` 抓取（建议 15 秒间隔），使用
[alerts.yml](../../deployments/observability/alerts.yml) 中的规则。所有指标不包含用户标识、请求
ID 或 endpoint ID 标签，避免高基数；跨实例先 `sum`，直方图先 `sum by (le)`。

| 指标 | 口径 |
|---|---|
| `open_ads_ssp_auctions_total` / `_filled_total` / `_no_fill_total` | 每个 auction 结果计数一次 |
| `open_ads_ssp_auction_duration_seconds_{bucket,sum,count}` | auction engine 端到端耗时直方图；桶边界 10/25/50/75/100/150/200/250/500ms 及 `+Inf` |
| `open_ads_ssp_dsp_calls_total` / `_dsp_errors_total` / `_dsp_timeouts_total` | 每次 DSP 询价的结果；timeout 计入超时率 |
| `open_ads_ssp_dsp_qps_limited_total` | 被 endpoint 的 `qps_limit` 跳过、未发出询价的次数；不计入 `dsp_calls_total` 与超时率 |
| `open_ads_ssp_bids_{invalid_response,below_floor,currency_mismatch,creative_rejected,deadline_expired}_total` | 被拒绝 bid 的原因；不是系统错误 |
| `open_ads_ssp_notices_sent_total` / `_notices_failed_total` / `_notice_retries_total` | nurl/lurl 投递结果 |
| `open_ads_ssp_notice_outbox_pending` / `_oldest_pending_seconds` / `_failed` | 持久化通知 outbox 的待投递数、最老待投递等待时长与终态失败数（每实例 gauge） |
| `open_ads_ssp_impression_reports_total{source,outcome}` | `source=sdk|supply`，`outcome=accepted|duplicate|rejected|unavailable` |
| `open_ads_ssp_snapshot_staleness_seconds` | 本实例快照已过期时长；搭配 `_snapshot_load_errors_total` |
| `open_ads_http_request_duration_seconds_bucket` | 全路由 HTTP 延迟；含 admin/render，不能代替上面的 auction 直方图 |

标准查询：

```promql
# Auction P95 / P99（5 分钟窗口）
histogram_quantile(0.95, sum by (le) (rate(open_ads_ssp_auction_duration_seconds_bucket[5m])))
histogram_quantile(0.99, sum by (le) (rate(open_ads_ssp_auction_duration_seconds_bucket[5m])))

# DSP timeout rate；先检查分母 > 0
sum(rate(open_ads_ssp_dsp_timeouts_total[5m]))
  / sum(rate(open_ads_ssp_dsp_calls_total[5m]))

# Auction fill rate
sum(rate(open_ads_ssp_auctions_filled_total[10m]))
  / sum(rate(open_ads_ssp_auctions_total[10m]))
```

`alerts.yml` 已加入以下运营告警：P95 > 150ms 持续 10m、P99 > 250ms 持续 10m、DSP 超时率
> 5% 持续 5m、10m 填充率 < 5% 且对应 auction 速率 > 0.1/s、快照过期 > 60s 持续 5m、
通知 outbox 最老待投递 > 30s 持续 2m、5m 内出现通知 outbox 终态失败。阈值是
**内部告警信号**，不是合同赔偿标准。用
`docker run --rm --entrypoint promtool -w /work -v "$PWD/deployments/observability:/work" prom/prometheus:v3.5.0 check rules /work/alerts.yml`
校验规则（本次改动已通过，24 条规则成功解析）。

## 2.1 创意审核时限（内部运营目标，不是合同 SLA）

适用于外部 DSP 通过 `/partner/v1` 上传或登记后处于 `review_state=pending` 的创意（含变更后
重新进入待审的创意）。本方审核员在 Console 的 **SSP → 创意审核** 页面处理待审队列，页面
按待审优先排序，并可填写审核人、备注后批准或拒绝；等价的管理接口见
[外部 DSP 接入手册](external-dsp-onboarding.md#创意审核管理员接口)。

| 运营目标 | 建议口径 |
|---|---|
| 首次处理 | 双方约定的工作时间内 4 小时（双方可在启动会上改成更严格的值） |
| 拒绝反馈 | 审核记录的 `note` 写明原因；DSP 修正后可重新登记并重新进入待审 |
| 超时升级 | 超过目标时间由双方接入联系人人工升级；当前没有自动超时通知或审核工单 |

该时限是内部运营目标，**不是已签 SLA**，没有自动超时告警、强制审核截止、双人复核或补充材料
流程；上线前需在合同附件中确定工作时间、联系人与升级渠道。`pending` 或 `rejected` 的创意
不会参与竞价，重新登记/修改会使创意回到 `pending`。

## 3. 对账、差异与争议

1. **时区与粒度**：统一 UTC；按 `occurred_at`（不是收到时间）归属日/月；按 tenant、DSP endpoint、
   currency 与日粒度导出，避免用 `recorded_at` 把跨日事件归错账。
2. **计费触发点**：仅为首次有效曝光写入 SSP payable 与 DSP spend；重复曝光回 200 且不重复
   计费；点击/可见性不是二次计费事件。
3. **日常对账**：双方在每月结束后 5 个自然日内交换按日的 `auction_id/bid_id/impression event
   id/amount_micros/currency` 明细或摘要；差异先按事件 ID 做差集，再判断是传输延迟、重复、金额
   币种还是状态机差异。
4. **差异阈值**：单月不超过 0.1%（或等值 1 个最小货币单位，取较大者）可走补差；超过则冻结
   争议部分结算、双方在 3 个工作日内定位。未提出争议的部分按原账期支付。
5. **争议入口**：当前没有正式工单系统。临时以双方对接人的邮件 + 共享表格登记（争议周期、事件
   ID 列表、期望金额、证据）；签约前应替换为有 SLA 的工单渠道并约定值班电话。
6. **证据查询**：SSP 管理员仍通过内网管理 API / 账本表查询；当前未提供面向外部的对账导出
   接口。对外披露前必须走受限只读运营流程，不能直接开放 admin token 或数据库。

## 4. 当前仍不能对外承诺的部分

- 没有已签合同、赔偿条款、正式值班表和告警通知路由；Prometheus 规则只是本仓库的文件。
- 没做生产级容量压测、跨可用区高可用或故障注入；以上目标需以试点压测结果重新校准。
- 可用率/延迟按实例总和计算；没有按 tenant/endpoint 的 SLA 配额隔离。
- 没有外部自助对账查询/导出；争议仍是人工表格流程。
- 没有客服/值守联系人信息；由双方接入负责人在启动会上填写并写入合同附件。
