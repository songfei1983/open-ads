# Iteration 7 沙箱验收与值班手册

[当前排查指南](../../guides/delivery-troubleshooting.md) · [结算阶段与监控](../../../deployments/observability/README.md#如何定位结算延迟) · [当前发布门禁](../iteration-9/release-gate.md)

以下 I7 演练数据按当时版本保留。现行本地共享验收为 100 QPS × 30 分钟，正式发布为 300 QPS × 30 分钟。独立组件仍按每场景 300 QPS × 20 秒执行。

## 环境与证据

记录源码提交、镜像、主机资源、网络拓扑、租户、依赖版本、测试脚本和 UTC 时间窗口。故障演练使用专用沙箱容器和合成数据。记录每次停启、探针变化、恢复时长及操作前后数据检查。

## 投放与账务

先运行 SSP 控制面冒烟，再运行 filled-path。预期 SDK 和 Supply 各自的首次上报为 accepted，重放为 duplicate。检查 SSP outbox、应付账本、DSP 支出账本与双方审计记录。

发生差异时，先按租户和 `source_event_key` 查看 SSP outbox，记录状态、attempt_count、HTTP 结果与最后错误。随后在 DSP 以相同键查找 billable 事件和支出分录。等待窗口内的 pending 属于在途，delivered 后无 DSP 分录、或同一事件出现多条原始分录，应升级为账务调查。对金额按币种和审批规则逐项解释。冲正以原分录 ID 查询独立的追加记录和审计，保留原始事件。

在共用同一 MariaDB 实例的沙箱中，以下只读查询可定位历史窗口内双边原始分录情况。不同实例分别导出并按相同键关联。查询使用数据库只读身份。

```sql
SET @tenant = UNHEX('00000000000000000000000000000001');
SELECT HEX(o.source_event_key) AS event_key, o.currency, o.status,
       o.amount_micros AS notice_micros,
       p.amount_micros AS payable_micros,
       s.amount_micros AS spend_micros,
       HEX(p.entry_id) AS payable_entry_id, HEX(s.entry_id) AS spend_entry_id
FROM ssp_db.ssp_billable_outbox o
LEFT JOIN ssp_db.publisher_payable_ledger p
  ON p.tenant_id = o.tenant_id AND p.source_event_id = o.event_id
 AND p.currency = o.currency AND p.entry_type = 'billable'
LEFT JOIN dsp_db.dsp_delivery_event e
  ON e.tenant_id = o.tenant_id AND e.source_event_key = o.source_event_key
 AND e.currency COLLATE utf8mb4_bin = o.currency COLLATE utf8mb4_bin AND e.event_type = 'billable'
LEFT JOIN dsp_db.advertiser_spend_ledger s
  ON s.tenant_id = e.tenant_id AND s.source_event_id = e.event_id
 AND s.currency = e.currency AND s.entry_type = 'billable'
WHERE o.tenant_id = @tenant
  AND o.occurred_at >= UTC_TIMESTAMP() - INTERVAL 1 DAY
ORDER BY o.occurred_at DESC, o.event_id
LIMIT 200;
```

隔离记录由有权限的人员复核。确认 DSP 状态和凭据、超时、业务拒绝原因后，按现有 API 记录人工处置。涉及冲正时，记录原始分录、金额、币种、审批人和原因，通过冲正接口追加。禁止直接修改账本分录与余额以消除差异。

## DMP 撤回与恢复

先运行 DMP 独立集成脚本，确认受众可解析、撤回后不再返回分群，以及状态和物理清除可查。随后在独立沙箱演练 Valkey 门禁键丢失与 ClickHouse 停启。门禁状态不确定时探针和受众解析应体现不可用，恢复后分别检查被撤回主体和未撤回对照主体。撤回收到存储不可用错误时，调用方用同一请求重试并核对受理状态。墓碑已持久化但初始状态缺失时，保留任务会按墓碑时间检查删除宽限期，并在物理删除后补写状态。备份恢复需单独证明旧数据恢复后 tombstone 和物理删除策略仍生效。

## 迁移与发布

`make migration-check` 用于静态检查。Compose 初始化脚本在新卷运行。旧卷升级须记录源版本、目标版本、备份可恢复性、适用的 up 脚本和顺序、应用兼容窗口及回滚路径。升级前后核对账本原始分录与冲正、撤回墓碑和已发布快照。开发 DSP 种子脚本只适用于沙箱。

启用 DSP 结算回执缓存的环境在 MariaDB 时间点恢复或切换到尚未追平的数据库后，须为同一数据库的 DSP 副本统一更换 `DSP_SETTLEMENT_CACHE_EPOCH`，再恢复结算流量。详见 [DSP 结算热状态缓存](dsp-valkey-settlement-cache-2026-11-26.md#启用和恢复)。

DSP `000007_runtime_budget_leases` 升级须先停止旧版新出价，并排空旧模式在途通知及 outbox，再迁移和启动新版。回滚前同样须排空托管租约风险。禁止新旧模式混跑。Valkey 缺键、旧快照恢复或进程重启时保守保留风险，可能等待 15 分钟结算宽限后才能复用额度。完整步骤见 [预算生命周期与操作说明](budget-runtime-lifecycle-2026-11-29.md)。

## 本地性能回归

本地 SDK 压测默认 300 QPS、20 秒，共计划发送 6,000 个请求。启动隔离沙箱并发布测试 placement 后运行：

```sh
go run ./ssp/scripts/sdk-load -placement "$PLACEMENT_ID" -origin "$SITE_ORIGIN"
```

需要重复指定负载时传入 `-qps 300`。记录实际发出量、未发数、HTTP 与传输错误、填充和 no-fill、P95/P99 及 bidder 超时。未发数拆分为 `missed_schedule` 和 `concurrency_limited`。窗口内允许补发迟到的计划请求，窗口结束后不补发；正式门禁要求窗口内成功的 WroteRequest 回调为 6,000 次，并记录回调延迟及 100 ms 分桶。WroteRequest 是客户端 HTTP writer 回调时点，服务端到达时间另行取证。响应体读完并通过 JSON 校验后才计入填充或 no-fill。对照运行应固定素材、预算、DSP fan-out 和缓存状态。

## 正式容量验收

容量测试固定请求构成、客户端并发、热身与稳态窗口、DSP fan-out 与缓存状态，记录实际达成吞吐、错误率、P95/P99、服务资源和积压。本轮 I7-01 在本机单机沙箱验收，20 秒内实际发出 6,000 次请求（300 QPS），且 P95/P99 均不超过 100 ms。共享沙箱还需单独验证管理身份、租户边界和内部连接配置。发布清单由技术、运维、测试、产品和财务负责人签核。

发布前组件压测的手动命令、场景定义和报告格式见 [发布前手动压测](release-load.md)。

2026-11-29，本轮十二场景及合并后复核通过，唯一负责人已确认本机 Sandbox 结果并授权合并，见 [最终报告](budget-final-acceptance-2026-11-29.md) 和 [确认记录](security-operations-product.md)。后续发布继续执行本手册。
