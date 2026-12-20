# DSP 落败通知漏发复验

基线 `205904e` · [拍卖实现](../../ssp/internal/ssp/auction/engine.go) · [通知策略](../design/LLD.md#胜负通知的实际规则)

## 为什么没有释放预占

原先 SDK 和 Supply 都在成功生成渲染凭据之后才调用 `Notify`。低于底价时引擎已经收集了落败通知，但 HTTP 入口提前返回。凭据生成失败时，原胜者也无法展示，直接发送暂定结果又会误报 win。两条路径都可能让 DSP 继续占用预留额度。这里没有产生曝光，排查计费 Outbox 无法找回这类通知。

## 验证矩阵

[HTTP 测试](../../ssp/internal/ssp/adapter/http/server_test.go)使用本机模拟 DSP，底价为 1 CPM。修复前两个入口分别漏发下表前两行的回调，共四例失败。修复后六例均通过。

| 条件 | SDK | Supply | 期望回调 |
|---|---|---|---|
| 报价 0.5，低于底价 | no_fill | nbr 2 | loss 100 |
| 报价 2.5，未配置签发器 | no_fill | nbr 2 | loss 101，取消 win |
| 报价 2.5，签发正常 | filled | seatbid | win |

测试检查通知 ID 和落败 URL 的 `ref` 参数。[引擎测试](../../ssp/internal/ssp/auction/engine_test.go)另覆盖 win 与 loss 地址有无的四种组合、保留其他落败记录、重复处理和重放标志。

## 复跑

从仓库根目录执行，需允许测试进程监听本机回环地址。

```sh
(
  cd ssp || exit 1
  export GOWORK=off
  go test -count=20 -run 'TestAuctionOutcomeNotice|TestRejectWinnerPreservesOtherLosses' ./internal/ssp/adapter/http ./internal/ssp/auction &&
  go test -race -count=1 ./... &&
  go vet ./...
)
(cd dsp && GOWORK=off go test -race -count=1 ./internal/dsp/adapter/http ./internal/dsp/lease)
```

上述检查通过。验证范围为 SSP 回调发送与 DSP 处理模块。真实双 DSP 和本地容量结果见下文。通知仍是进程内异步任务，进程退出、网络故障或缺少合法回调地址时仍可能需要预算回收。


## 双 DSP 数据库复验与本地容量

2026-12-20 UTC · 修复版 `f17a0ab` · Linux ARM64 · [脱敏数据与全部检查项](dsp-loss-local.json)

**落败释放专项通过。本地 100 QPS 持续验收未通过，32/36 项通过。** 未更改验收门槛。四个运行镜像内的程序摘要与同提交发行包一致。使用隔离 MariaDB、Valkey、ClickHouse、SSP、两个 DSP 实例、DMP 和 Console，启用工作负载 mTLS。应用进程与原演示环境分离。

### 全部低于底价

在[共享沙箱](../../deployments/scripts/shared-sandbox.py)的双端点注册完成后、预热前，用临时测试脚本在同一媒体属性下发布额外的 728×90 广告位，底价 9 USD CPM，两个 DSP 各报 4.2 USD CPM。SDK 与 Supply 各请求 5 次，分别验证 `no_fill` 和 `nbr=2`。每组结束等待 0.5 秒再读库。该步骤没有改动发压器或判定逻辑。

| 采样点 | 账户已租 | 租约 held | 已花费 | 累计 loss 数 | 消耗分录数 |
|---|---:|---:|---:|---:|---:|
| 请求前 | 74,979,000 | 74,979,000 | 21,000 | 0 | 5 |
| SDK 后 | 74,937,000 | 74,937,000 | 21,000 | 10 | 5 |
| Supply 后 | 74,895,000 | 74,895,000 | 21,000 | 20 | 5 |

金额单位均为微单位。日预算和总预算分别查询得到相同数值，不能把两列预算相加。两组累计覆盖两个租约持有者，20 笔预占各释放 4,200，每个范围合计释放 84,000，实际扣费、隔离增量均为零。剩余 held 包含未使用的租额，不能要求清零。签发失败仍由 HTTP 故障注入测试覆盖，本次真实数据库没有注入密钥故障。

### 30 分钟持续观测

按[本地规格](../../deployments/scripts/shared-capacity.md)使用 `--acceptance-profile local-dev --alternate-ports --viewability --sustained 30`。预热 120 秒后，计量从 UTC 10:04:11.751875 到 10:34:11.751875。

| 指标 | 预热 | 计量 |
|---|---:|---:|
| SDK 实发 | 12,000 | 180,000 |
| 接受 / 无填充 | 11,995 / 5 | 179,965 / 35 |
| DSP A 超时 / 取消 | 5 / 0 | 46 / 5 |
| DSP B 超时 / 取消 | 5 / 1 | 29 / 4 |
| SSP 胜负通知失败 | 0 | 0 |

计量期 SSP 发起 360,000 次 DSP 调用，SDK 接受率 99.9806%，SDK 请求 P95 为 2.08 ms，P99 为 3.81 ms。180 次采样中最多待发 3 条，预算越限、下溢和隔离均为 0。排空用时约 97 ms，最终待发 0 条。应付与消耗各增加 179,965 笔，各 755,853,000 微单位。最后一笔计费在窗口结束后 16.626 ms 提交，按排空后账本核对。

按下列 SQL 从计量开始查到本轮隔离库停止，两个范围分别有 179,942 笔 loss，释放 755,756,400 微单位，实际扣费均为零。全库按租户与预占 ID 复核，未发现落败缺少一个预算范围、两范围预占额不等或同笔既落败又计费。不能把全部询价视作已创建预占。

```sql
SELECT outcome, budget_scope, COUNT(DISTINCT reservation_id) AS reservations,
       SUM(reserved_max_micros) AS reserved, SUM(actual_amount_micros) AS charged
FROM dsp_db.budget_reservation_settlement
WHERE settled_at >= '2026-12-20 10:04:11.751875'
GROUP BY outcome, budget_scope;
```

### 未通过原因

本地档允许限额内的已分类决策超时，但取消必须为零。预热 1 次、计量 9 次取消使 `warmup_healthy`、`observed_components_healthy`、`no_unclassified_component_failures`、`warmup_and_window_components` 失败。这四项共享同类原因。持续窗口完整执行，脚本随后以非零状态结束，未执行后续恢复演练。

[决策日志](../../dsp/internal/dsp/adapter/http/server.go)显示计量期 9 次取消均无预占，预热 1 次取消时已有预占。该路径由 DSP 对未发布出价自行释放，日志未见释放失败，但本轮没有逐笔追踪该预占。10 条取消日志的剩余时间都已为负值。下一步应对照 SSP 调用截止、DSP 收到请求及决策开始时间定位延迟来源，现有数据不足以归因于机器或数据库。
