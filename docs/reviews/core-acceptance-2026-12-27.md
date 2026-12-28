# 核心验收阶段记录（2026-12-27）

基线 fe81353，最新候选 57ff271，历史明细表截至 edded2c。参见[固定清单和复测命令](../guides/core-acceptance.md)。Go 1.27.5。下表保留首轮基线，按各包原始语句数计算，变化列单位为百分点。默认与集成分开统计。

## 核心门禁收口（2026-12-28，c5d2cd8 → 57ff271）

两套固定清单首次同时通过逐包 85% 硬门槛。基线达标包数按文末首轮表的起始列回算。全量含非核心代码，百分点按表中展示值相减。

| 口径 | fe81353 | 上轮 | 本轮 | 较基线 |
|---|---:|---:|---:|---:|
| 五模块默认 | 40.65%，4/40 | 79.20%，39/40 | 12015/14739（81.52%），40/40 | +40.87 个百分点 |
| 三服务集成 | 53.56%，3/34 | 82.99%，34/34 | 11707/14042（83.37%），34/34 | +29.81 个百分点 |

- `make coverage COVERAGE_FLAGS=--check` 与 `make coverage-integration COVERAGE_FLAGS=--check` 均退出 0。后者使用独立 MariaDB、Valkey、ClickHouse，43 包、608 项顶层测试通过 race，零跳过。DMP control 默认 303 → 646/691（93.49%），超过最低 588 条 58 条。集成 603 → 654/691（94.65%）。未改 SSP，noticeoutbox 默认少 1 条、集成多 1 条，ledger 集成多 2 条。
- [DMP 管理面替换验收](../guides/core-acceptance.md#dmp-管理面存储替换验收)沿用连接注入。默认轮检查三类资源、不可变引用、租户参数、竞争回读、审计、预取消后恢复及清理部分失败。真实库另通过版本追加、两个租户同名定义、更新中断与重试、取消、未完成意图配对和重复版本清理。结果写入失败时定义可能已生效，仍须读回核对。未模拟服务端成功后丢失确认。
- 五模块 `make lint`、各模块 `go vet ./...` 和 `make test`（race）通过。DMP control 另过 integration 标签 lint、vet。Console 的 run-ui-tests.py 通过替代 API 浏览器 88 项、Vitest 37 项及 Node 16 项，单独计数。
- 严格 E2E（57ff271，--check-scenarios）从 696b036 的 6/16 达到 16/16，13 项必测无缺失。真实浏览器 3/3，零跳过、失败或不稳定项。场景 11 并发 8 次填充 3 次，日和生命周期账户支出从 12600 到 25200 micros，租出和 SQL 租约冻结均从 12600 到 0，生命周期无超支。场景 16 原金额 4200 重放 204，改为 4199 两次均 409，仅一条隔离。未授权处置 401，管理员处置后保留原因和时间，重复处置未覆盖，双方各 6 笔账不变。隔离记录无独立操作者字段。
- 本轮只增测试和文档。生产逻辑、分母、鉴权、资金规则、并发及 25 ms 期限不变。未改热点，未重复 10 分钟压测。30 分钟压测留独立机。单轮场景不能排除历史冷启动预占超时。共享 nonce 存储故障策略、DSP 全额冲正重放顺序和 GetStatus 查询错误语义仍须独立决策。替换 MariaDB 行锁、Valkey Lua、ClickHouse 分步追加或本地快照文件时仍需真实依赖复验。
- 本机临时证据在 /private/tmp/oa28final 的 default、integration、lint、vet-*、race、ui 和 e2e/summary.json。集成 oa28final（10.239.81.0/24）和 E2E openads-i10-oa28final（10.239.82.0/24）使用普通独立卷，已核对本轮容器、网络和卷无残留。

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 12015/14739 81.52% | 11707/14042 83.37% |
| module:console | 224/261 85.82% | — |
| module:dmp | 2779/3268 85.04% | 2840/3268 86.90% |
| module:dsp | 4171/5138 81.18% | 4294/5138 83.57% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 4506/5636 79.95% | 4573/5636 81.14% |
| console | 224/261 85.82% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 646/691 93.49% | 654/691 94.65% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 465/536 86.75% | 481/536 89.74% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 422/482 87.55% | 422/482 87.55% |
| dmp/internal/dmp/snapshot | 459/524 87.60% | 479/524 91.41% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 1218/1380 88.26% | 1263/1380 91.52% |
| dsp/internal/dsp/conversion | 63/69 91.30% | 67/69 97.10% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 1093/1241 88.07% | 1154/1241 92.99% |
| dsp/internal/dsp/prediction | 52/56 92.86% | 52/56 92.86% |
| dsp/internal/dsp/snapshot | 202/220 91.82% | 202/220 91.82% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 182/201 90.55% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 1431/1645 86.99% | 1469/1645 89.30% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 593/667 88.91% | 613/667 91.90% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 216/252 85.71% | 225/252 89.29% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 60/61 98.36% | 60/61 98.36% |
| ssp/internal/ssp/snapshot | 243/264 92.05% | 243/264 92.05% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

其他计入总量的包如下。

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| dmp/cmd/dmp | 0/137 0.00% | 0/137 0.00% |
| dmp/internal/dmp/config | 78/104 75.00% | 78/104 75.00% |
| dmp/internal/dmp/observability | 134/164 81.71% | 134/164 81.71% |
| dsp/cmd/bid-sim | 0/24 0.00% | 0/24 0.00% |
| dsp/cmd/dsp | 4/328 1.22% | 17/328 5.18% |
| dsp/internal/dsp/config | 162/223 72.65% | 162/223 72.65% |
| dsp/internal/dsp/observability | 134/180 74.44% | 134/180 74.44% |
| dsp/internal/dsp/simulation | 118/128 92.19% | 118/128 92.19% |
| identity/telemetry | 169/254 66.54% | — |
| ssp/cmd/ssp | 0/237 0.00% | 0/237 0.00% |
| ssp/internal/ssp/config | 151/223 67.71% | 151/223 67.71% |
| ssp/internal/ssp/observability | 137/217 63.13% | 137/217 63.13% |
| ssp/scripts/sdk-load | 184/355 51.83% | 184/355 51.83% |

</details>

## SSP control（2026-12-28，44a5e63 → 2dba9b6）

- 默认 `make coverage COVERAGE_FLAGS=--check` 测试完成，核心 39/40，全量 11673/14739（79.20%）。仅 DMP control 未达标，门禁退出失败。SSP control 从 887/1645（53.92%）提升到 1431/1645（86.99%），增加 544 条，比 85% 整数门槛多 32 条。
- 真实 `make coverage-integration COVERAGE_FLAGS=--check` 通过，核心 34/34，全量 11653/14042（82.99%）。43 包 601 项顶层测试通过 race，零跳过。SSP control 从 1404/1645（85.35%）提升到 1469/1645（89.30%）。其他命中数变化见下表的 SSP ledger 和 noticeoutbox。SSP control 默认 race、两种标签 vet 和 lint 均通过。
- [SSP 管理发布与存储替换验收](../guides/core-acceptance.md#ssp-管理发布与存储替换验收)沿用 NewSQLStore，覆盖六类资源的租户绑定、更新冲突、发布引用、投影与事件写入故障、素材审核重发及刷新恢复。真实 MariaDB 行锁下取消后无待发事件，另一租户无法更新或发布。解锁后发布商从版本 2 推进到 3，再传 2 冲突。Valkey 与库中清单一致，无事件再次同步未改变原始内容。提交错误仅模拟驱动报错，未验证提交成功后丢失确认。
- 仅改测试及文档，生产逻辑、固定分母及中间件不变。未重跑严格 E2E（最近一次 16/16）、定向性能及长压测。oa28ssp 使用普通独立卷及 10.239.80.0/24，已核对容器、卷、网络无残留。

### 当时的默认门禁缺口（已收口）

| 包 | 命中 | 达到 85% 尚差 | 后续切入点 |
|---|---:|---:|---|
| DMP control | 303/691（43.85%） | 285 | clickhouse_store.go 缺 325 条、maintenance.go 缺 51 条。保留真实追加和版本裁决测试。 |

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 11673/14739 79.20% | 11653/14042 82.99% |
| module:console | 224/261 85.82% | — |
| module:dmp | 2436/3268 74.54% | 2789/3268 85.34% |
| module:dsp | 4171/5138 81.18% | 4294/5138 83.57% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 4507/5636 79.97% | 4570/5636 81.09% |
| console | 224/261 85.82% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 303/691 43.85% | 603/691 87.26% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 465/536 86.75% | 481/536 89.74% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 422/482 87.55% | 422/482 87.55% |
| dmp/internal/dmp/snapshot | 459/524 87.60% | 479/524 91.41% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 1218/1380 88.26% | 1263/1380 91.52% |
| dsp/internal/dsp/conversion | 63/69 91.30% | 67/69 97.10% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 1093/1241 88.07% | 1154/1241 92.99% |
| dsp/internal/dsp/prediction | 52/56 92.86% | 52/56 92.86% |
| dsp/internal/dsp/snapshot | 202/220 91.82% | 202/220 91.82% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 182/201 90.55% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 1431/1645 86.99% | 1469/1645 89.30% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 593/667 88.91% | 611/667 91.60% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 217/252 86.11% | 224/252 88.89% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 60/61 98.36% | 60/61 98.36% |
| ssp/internal/ssp/snapshot | 243/264 92.05% | 243/264 92.05% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

其他计入总量的包如下。

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| dmp/cmd/dmp | 0/137 0.00% | 0/137 0.00% |
| dmp/internal/dmp/config | 78/104 75.00% | 78/104 75.00% |
| dmp/internal/dmp/observability | 134/164 81.71% | 134/164 81.71% |
| dsp/cmd/bid-sim | 0/24 0.00% | 0/24 0.00% |
| dsp/cmd/dsp | 4/328 1.22% | 17/328 5.18% |
| dsp/internal/dsp/config | 162/223 72.65% | 162/223 72.65% |
| dsp/internal/dsp/observability | 134/180 74.44% | 134/180 74.44% |
| dsp/internal/dsp/simulation | 118/128 92.19% | 118/128 92.19% |
| identity/telemetry | 169/254 66.54% | — |
| ssp/cmd/ssp | 0/237 0.00% | 0/237 0.00% |
| ssp/internal/ssp/config | 151/223 67.71% | 151/223 67.71% |
| ssp/internal/ssp/observability | 137/217 63.13% | 137/217 63.13% |
| ssp/scripts/sdk-load | 184/355 51.83% | 184/355 51.83% |

</details>

## DSP control（2026-12-28，53eac02 → 98cb951）

- 默认 `make coverage COVERAGE_FLAGS=--check` 完成测试，核心 38/40，因下表两包未达标退出失败。全量 11128/14739（75.50%）。DSP control 从 516/1380（37.39%）提升到 1218/1380（88.26%），增加 702 条，超过 85% 整数门槛 45 条。
- 真实 `make coverage-integration COVERAGE_FLAGS=--check` 通过，核心 34/34，全量 11591/14042（82.55%）。43 包 591 项顶层测试通过 race，零跳过。DSP control 从 1181/1380（85.58%）提升到 1263/1380（91.52%）。SSP noticeoutbox 集成较上轮多命中 1 条。DSP control 默认 race、两种标签 vet 和 lint 通过。
- [管理发布替换验收](../guides/core-acceptance.md#dsp-管理发布与存储替换验收)复用 NewSQLStore，核对租户和版本绑定、草稿冲突、素材登记、预算与投影写入顺序、逐步失败、隔离处理原因和视频白名单。真实 MariaDB 行锁下取消未改变投影版本和事件数。解锁后同版本活动重发从 1 条事件增至 2 条，当前投影仍为一份。真实跨租户、草稿隔离和 Valkey 投递测试通过。未模拟提交成功后丢失确认。
- GetStatus 查询失败时对应字段为零且错误为 nil，可能掩盖积压或版本读取故障，仅记录风险。仅改测试和文档，固定分母、生产逻辑及中间件不变。未重跑严格 E2E（最近一次 16/16）、定向性能和长压测。oa28ctl 使用普通独立卷与 10.239.79.0/24，已核对容器、卷、网络无残留。

## DMP 快照（2026-12-28，5ae9897 → 3a37c9d）

- 默认 `make coverage COVERAGE_FLAGS=--check` 测试完成，核心 37/40，仍因当时三个 control 包未达标退出失败。全量 10426/14739（70.74%）。snapshot 从 86/524（16.41%）提升至 459/524（87.60%），增加 373 条，比 85% 最低整数门槛多 13 条。
- 真实 `make coverage-integration COVERAGE_FLAGS=--check` 通过，核心 34/34，全量 11508/14042（81.95%）。43 包 581 项顶层测试通过 race，零跳过。包含默认测试的 snapshot 从 447/524 提升至 479/524（91.41%）。SSP noticeoutbox 集成比上轮少命中 1 条，仍达标。snapshot 默认 race、两种标签 vet 和 lint 通过。
- [快照替换验收](../guides/core-acceptance.md#dmp-快照存储替换验收)复用 NewStore。默认回包验证密钥版本、批次回放、5% 重复率边界、状态版本、发布前重算与清理后拒绝、已有标记只补状态、删除残留及读取故障。真实 ClickHouse 通过 TestImportRecoversAcrossWriteBoundaries、TestSnapshotPublishAndResolve 和 TestSealedSnapshotAfterRevocationPurge，覆盖写入前中断恢复、跨租户隔离和清理后封存。未验证真实发送后丢失确认，不承诺跨表原子性。
- 仅新增测试和更新文档，固定分母、生产逻辑和中间件不变。未重跑严格 E2E（最近一次 16/16）、性能对照或长压测。oa28snap 使用普通独立卷和 10.239.78.0/24，已核对容器、卷和网络无残留。

## DMP 撤回（2026-12-28，f5e377d → 930954b）

- 默认 `make coverage COVERAGE_FLAGS=--check` 测试完成，核心 36/40，逐包门禁仍失败。全量 10053/14739（68.21%）。revocation 264/482 → 422/482（54.77% → 87.55%），新增命中 158 条，高于 85% 最低整数门槛 12 条。
- 真实 `make coverage-integration COVERAGE_FLAGS=--check` 通过，核心 34/34，全量 11477/14042（81.73%）。43 包 571 项顶层测试通过 race，零跳过。revocation 由上轮表中 411/482（85.27%）升至 422/482（87.55%），超过交接要求的 85.89%。该口径包含默认测试。包级默认 race 和两种标签 vet、lint 通过。
- [替换验收](../guides/core-acceptance.md#dmp-撤回日志与存储替换验收)沿用 NewStore，驱动回包验证历史导入、首次完成后 90 天边界、状态重试与清理残留。真实 ClickHouse 验证首次准备批次前中断、两次恢复、同 ID 跨租户隔离与毫秒级领取边界。未模拟 SQL 执行，也未验证发送后丢失确认的故障。
- 仅修改测试和文档，固定分母、鉴权、账务、nonce、25 ms 期限与协议不变。未重跑严格 E2E（最近一次 16/16）、性能回归或长压测。oa28rev 使用普通独立卷与 10.239.77.0/24，已核对容器、卷、网络无残留。
- 下一阶段建议从 snapshot/publication.go 的 Publish 开始。发布标记和任务状态分两步追加，先核对已有标记时只补状态，再覆盖行数、摘要和清理后拒绝发布。真实持久化与故障恢复继续用 ClickHouse 验证。

### 默认门禁下一步

下表按可独立测试的行为、风险及存储依赖排序。差额为达到 85% 尚需命中的语句数，文件后为本次默认未命中数。真实锁、批次、队列领取和原子写入仍由集成验证。

| 顺序 | 包 | 差额 | 证据和迁移切入点 |
|---|---|---:|---|
| 1 | DMP snapshot | 360 | store.go 260、publication.go 159。隔离发布步骤，验证失败后可恢复性 |
| 2 | DSP control | 657 | sql_store.go 469、published.go 127。先分离发布校验，评估状态查询失败返回零值的影响 |
| 3 | SSP control | 512 | publish.go 144、resources.go 141。分开资源校验与发布事务，检查发布后刷新 |
| 4 | DMP control | 285 | clickhouse_store.go 325、maintenance.go 51。其余文件合计只缺 12 条，优先保留真实追加和裁决测试 |

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 10053/14739 68.21% | 11477/14042 81.73% |
| module:console | 224/261 85.82% | — |
| module:dmp | 2063/3268 63.13% | 2757/3268 84.36% |
| module:dsp | 3469/5138 67.52% | 4212/5138 81.98% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3962/5636 70.30% | 4508/5636 79.99% |
| console | 224/261 85.82% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 303/691 43.85% | 603/691 87.26% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 465/536 86.75% | 481/536 89.74% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 422/482 87.55% | 422/482 87.55% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1181/1380 85.58% |
| dsp/internal/dsp/conversion | 63/69 91.30% | 67/69 97.10% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 1093/1241 88.07% | 1154/1241 92.99% |
| dsp/internal/dsp/prediction | 52/56 92.86% | 52/56 92.86% |
| dsp/internal/dsp/snapshot | 202/220 91.82% | 202/220 91.82% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 182/201 90.55% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1404/1645 85.35% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 593/667 88.91% | 613/667 91.90% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 216/252 85.71% | 225/252 89.29% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 60/61 98.36% | 60/61 98.36% |
| ssp/internal/ssp/snapshot | 243/264 92.05% | 243/264 92.05% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

其他计入总量的包如下。

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| dmp/cmd/dmp | 0/137 0.00% | 0/137 0.00% |
| dmp/internal/dmp/config | 78/104 75.00% | 78/104 75.00% |
| dmp/internal/dmp/observability | 134/164 81.71% | 134/164 81.71% |
| dsp/cmd/bid-sim | 0/24 0.00% | 0/24 0.00% |
| dsp/cmd/dsp | 4/328 1.22% | 17/328 5.18% |
| dsp/internal/dsp/config | 162/223 72.65% | 162/223 72.65% |
| dsp/internal/dsp/observability | 134/180 74.44% | 134/180 74.44% |
| dsp/internal/dsp/simulation | 118/128 92.19% | 118/128 92.19% |
| identity/telemetry | 169/254 66.54% | — |
| ssp/cmd/ssp | 0/237 0.00% | 0/237 0.00% |
| ssp/internal/ssp/config | 151/223 67.71% | 151/223 67.71% |
| ssp/internal/ssp/observability | 137/217 63.13% | 137/217 63.13% |
| ssp/scripts/sdk-load | 184/355 51.83% | 184/355 51.83% |

</details>

## DSP 租约（2026-12-28，bada4a3 → bf5c2cf）

- 默认 `make coverage COVERAGE_FLAGS=--check` 测试完成，逐包门禁仍失败。核心 35/40，全量 9895/14739（67.13%）。lease 从 387/1241（31.18%）到 1093/1241（88.07%），新增命中 706 条，高于 85% 最低整数门槛 38 条。固定清单及生产分母未变。
- 真实 `make coverage-integration COVERAGE_FLAGS=--check` 通过，34/34，全量 11463/14042（81.63%）。43 包 565 项顶层测试通过 race，零跳过。lease 从 1057/1241（85.17%）到 1154/1241（92.99%）。整理测试切片及断言后，包级两种标签 race 复测命中数一致，两种标签 vet、lint 均通过。
- [替换验收](../guides/core-acceptance.md#dsp-租约和支出替换验收)沿用 database/sql 驱动边界，覆盖预算精度、跨日续租、保留原额度的重放、逐条回收、回执冲突复核、失败隔离与冲正审计。真实库验证行锁、并发及回滚，真实 Valkey 验证 Lua。冲正累计上限先于幂等查询，全额重放存在被拒绝的风险，本轮未改账务。
- 仅改测试和文档，未改鉴权、中间件、重试或 25 ms 期限。未重跑严格 E2E、性能对照及长压测，历史超时根因未确定。集成项目 oa28lease 使用普通独立卷和 10.239.76.0/24，已清理并核对容器、网络、卷无残留。

## SSP 通知和应付账务（2026-12-28，c2272e3 → 4c25811）

- 默认 `make coverage COVERAGE_FLAGS=--check` 测试完成，逐包门禁仍失败。核心 32 → 34/40，全量 9189/14739（62.34%）。noticeoutbox 169/252 → 216/252（67.06% → 85.71%），仅高于最低整数门槛 1 条。ledger 340/653 → 593/667（52.07% → 88.91%）。固定清单不变，冲正拆分增加 14 条生产语句。
- 真实 `make coverage-integration COVERAGE_FLAGS=--check` 通过，34/34，全量 11367/14042（80.95%），43 包 547 项顶层测试通过 race，零跳过。两包默认 race、默认及 integration 标签 vet 和 lint 通过。通知集成 89.29%，账务集成 91.60%。
- [替换验收](../guides/core-acceptance.md#ssp-通知和应付账务替换验收)沿用两个发送器接口。新端口只读取锁内冲正历史。驱动故障测试覆盖领取失败、回写条件、入账及审计错误，实际锁、回滚和持久化由集成核对。未改鉴权和 25 ms 期限。
- 隔离 MariaDB 上交替运行 TestReversalConcurrentFullRefundReplay，旧、新、新、旧各 30 次，旧版通过 Go overlay 使用 f22e4f9 的 store.go。按 go test -json 的 run 到 pass 时间计算，中位数 9.10 → 9.03 ms，P95 15.59 → 15.60 ms。包含建账、并发冲正和结果检查，仅作定向回归。未跑长压测。
- 严格 E2E 使用生产提交 af8ba63，之后仅补测试和文档。3 条浏览器工作流，16/16，mandatory_missing 为空，无 API 替代。两侧各增加 1 笔 4200 micros USD，通知已交付。8 次并发填充 3 次，日及累计支出均为 25200 micros，租出和冻结归零，settlement_conflict 已处置。集成 oac227 和 E2E cvc227 使用普通独立卷及 10.239.66.0/24、10.239.67.0/24，已清理本轮容器、网络和卷。

### 默认门禁下一步

下表按可独立测试的行为、风险及存储依赖排序。差额为达到 85% 尚需命中的语句数，文件后为本次默认未命中数。真实锁、批次、队列领取和原子写入仍由集成验证。

| 顺序 | 包 | 差额 | 证据和迁移切入点 |
|---|---|---:|---|
| 1 | DSP lease | 668 | sql_allocator.go 433、admin.go 140。先测范围及余额不变量，保留真实行锁 |
| 2 | DMP revocation | 146 | store.go 130、journal.go 88。按撤回记录与恢复边界验证中断重放 |
| 3 | DMP snapshot | 360 | store.go 260、publication.go 159。隔离发布步骤，验证失败后可恢复性 |
| 4 | DSP control | 657 | sql_store.go 469、published.go 127。先分离发布校验，评估状态查询失败返回零值的影响 |
| 5 | SSP control | 512 | publish.go 144、resources.go 141。分开资源校验与发布事务，检查发布后刷新 |
| 6 | DMP control | 285 | clickhouse_store.go 325、maintenance.go 51。其余文件合计只缺 12 条，优先保留真实追加和裁决测试 |

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 9189/14739 62.34% | 11367/14042 80.95% |
| module:console | 224/261 85.82% | — |
| module:dmp | 1905/3268 58.29% | 2746/3268 84.03% |
| module:dsp | 2763/5138 53.78% | 4115/5138 80.09% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3962/5636 70.30% | 4506/5636 79.95% |
| console | 224/261 85.82% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 303/691 43.85% | 603/691 87.26% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 465/536 86.75% | 481/536 89.74% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 264/482 54.77% | 411/482 85.27% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1181/1380 85.58% |
| dsp/internal/dsp/conversion | 63/69 91.30% | 67/69 97.10% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 387/1241 31.18% | 1057/1241 85.17% |
| dsp/internal/dsp/prediction | 52/56 92.86% | 52/56 92.86% |
| dsp/internal/dsp/snapshot | 202/220 91.82% | 202/220 91.82% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 182/201 90.55% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1404/1645 85.35% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 593/667 88.91% | 611/667 91.60% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 216/252 85.71% | 225/252 89.29% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 60/61 98.36% | 60/61 98.36% |
| ssp/internal/ssp/snapshot | 243/264 92.05% | 243/264 92.05% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

其他计入总量的包如下。

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| dmp/cmd/dmp | 0/137 0.00% | 0/137 0.00% |
| dmp/internal/dmp/config | 78/104 75.00% | 78/104 75.00% |
| dmp/internal/dmp/observability | 134/164 81.71% | 134/164 81.71% |
| dsp/cmd/bid-sim | 0/24 0.00% | 0/24 0.00% |
| dsp/cmd/dsp | 4/328 1.22% | 17/328 5.18% |
| dsp/internal/dsp/config | 162/223 72.65% | 162/223 72.65% |
| dsp/internal/dsp/observability | 134/180 74.44% | 134/180 74.44% |
| dsp/internal/dsp/simulation | 118/128 92.19% | 118/128 92.19% |
| identity/telemetry | 169/254 66.54% | — |
| ssp/cmd/ssp | 0/237 0.00% | 0/237 0.00% |
| ssp/internal/ssp/config | 151/223 67.71% | 151/223 67.71% |
| ssp/internal/ssp/observability | 137/217 63.13% | 137/217 63.13% |
| ssp/scripts/sdk-load | 184/355 51.83% | 184/355 51.83% |

</details>

## 转化、Console 与 SSP 心跳（2026-12-28，964407d → 640cdcc）

- 默认 `make coverage COVERAGE_FLAGS=--check` 测试完成，逐包门禁仍失败，核心 29 → 32/40，全量 8889/14725（60.37%）。DSP conversion 45.00% → 91.30%，Console 74.33% → 85.82%，SSP runtime 50.85% → 98.36%。Console 比最低整数门槛多 2 条。
- 真实 `make coverage-integration COVERAGE_FLAGS=--check` 通过，核心 34/34，全量 11323/14028（80.72%），43 包 536 项顶层测试通过 race，零跳过。三包默认 race、vet、lint 通过，两个服务包另通过 integration 标签检查。Console 不在集成统计内。
- [替换契约](../guides/core-acceptance.md#转化console-与心跳替换验收)保留 SQL 写入、锁定检查与提交顺序。真实库验证顺序重放、乱序版本和冲突，未专测同订单并发竞争。Console 复用现有目录和上游配置，心跳按调用传入 Valkey 命令。未改生产鉴权、竞价热路径或 25 ms 期限，未另跑性能压测。
- 普通独立卷，集成子网 10.239.64.0/24，严格 E2E 使用 cv9644 和 10.239.65.0/24。3 条浏览器工作流、16/16 场景通过，mandatory_missing 为空，无 API 替代。8 次并发填充 3 次，日及累计支出均为 25200 micros，租出与冻结归零。settlement_conflict 于 2026-12-28T01:13:38Z 收到并处置为 resolved。已清理并核对本轮两项目容器、网络和卷。

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 8889/14725 60.37% | 11323/14028 80.72% |
| module:console | 224/261 85.82% | — |
| module:dmp | 1905/3268 58.29% | 2746/3268 84.03% |
| module:dsp | 2763/5138 53.78% | 4115/5138 80.09% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3662/5622 65.14% | 4462/5622 79.37% |
| console | 224/261 85.82% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 303/691 43.85% | 603/691 87.26% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 465/536 86.75% | 481/536 89.74% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 264/482 54.77% | 411/482 85.27% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1181/1380 85.58% |
| dsp/internal/dsp/conversion | 63/69 91.30% | 67/69 97.10% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 387/1241 31.18% | 1057/1241 85.17% |
| dsp/internal/dsp/prediction | 52/56 92.86% | 52/56 92.86% |
| dsp/internal/dsp/snapshot | 202/220 91.82% | 202/220 91.82% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 182/201 90.55% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1404/1645 85.35% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 340/653 52.07% | 571/653 87.44% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 169/252 67.06% | 221/252 87.70% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 60/61 98.36% | 60/61 98.36% |
| ssp/internal/ssp/snapshot | 243/264 92.05% | 243/264 92.05% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

其他计入总量的包如下。

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| dmp/cmd/dmp | 0/137 0.00% | 0/137 0.00% |
| dmp/internal/dmp/config | 78/104 75.00% | 78/104 75.00% |
| dmp/internal/dmp/observability | 134/164 81.71% | 134/164 81.71% |
| dsp/cmd/bid-sim | 0/24 0.00% | 0/24 0.00% |
| dsp/cmd/dsp | 4/328 1.22% | 17/328 5.18% |
| dsp/internal/dsp/config | 162/223 72.65% | 162/223 72.65% |
| dsp/internal/dsp/observability | 134/180 74.44% | 134/180 74.44% |
| dsp/internal/dsp/simulation | 118/128 92.19% | 118/128 92.19% |
| identity/telemetry | 169/254 66.54% | — |
| ssp/cmd/ssp | 0/237 0.00% | 0/237 0.00% |
| ssp/internal/ssp/config | 151/223 67.71% | 151/223 67.71% |
| ssp/internal/ssp/observability | 137/217 63.13% | 137/217 63.13% |
| ssp/scripts/sdk-load | 184/355 51.83% | 184/355 51.83% |

</details>

## DMP 管理面（2026-12-28，6227ad1 → ff2c0dc）

- `make coverage-integration COVERAGE_FLAGS=--check` 通过，核心 33 → 34/34，全量 11308/14017（80.67%）。43 包 530 项顶层测试通过 race，无跳过。DMP control 483 → 603/691（87.26%），比最低整数门槛多 15 条。未改动的 SSP noticeoutbox 少命中 1 条。
- `make coverage COVERAGE_FLAGS=--check` 测试执行完成，逐包门禁未通过（make 退出 2）。核心 29/40，全量 8794/14714（59.77%）。DMP control 245 → 303/691（43.85%）。两轮均独立采集，85% 仅按各核心包判定。DMP control 带 integration 标签的 vet 和 golangci-lint 均通过。
- 测试通过管理 HTTP 入口覆盖拒绝、错误映射、维护能力、同名租户资源和过期版本。对真实 ClickHouse 在准备写批次前注入故障，验证更新前失败保留原值，结果审计中断时新版本已可见，重试旧版本发生冲突。另测预取消、过期意图跨租户配对。没有证明发送期间断网、并发提交或自动回滚。现有 Store、可选 Maintenance 和连接注入已能隔离这些行为，未新增 repository。见[替换契约](../guides/core-acceptance.md#dmp-管理面存储替换验收)。
- 普通独立卷 `run-e2e.py --label ctl6227 --revision HEAD --output /tmp/oa6227/e2e --subnet 10.239.61.0/24 --check-scenarios` 通过 3 条浏览器工作流，16/16，mandatory_missing 为空，无 API 替代。场景 11 并发 8 次，填充 3、无填充 5，日及累计支出均为 25200 micros，租约与冻结归零。单次冷启动通过仍不能排除历史偶发超时。场景 16 settlement_conflict 已 resolved，收到和处置时间均为 2026-12-28T00:43:02Z，原因是已核对原支出与发布商应付。重复处置和回调后队列及六笔账目不变，无独立操作者字段。已核对两个项目的容器、网络及卷均无残留。
- 仅改测试和文档，未改鉴权、25 ms 期限、业务或资金语义。未重跑长压测。

### 默认门禁下一步

下表按可独立测试的行为、风险及存储依赖排序。差额为达到 85% 尚需命中的语句数，文件后为本次默认未命中数。真实锁、批次、队列领取和原子写入仍由集成验证。

| 顺序 | 包 | 差额 | 证据和迁移切入点 |
|---|---|---:|---|
| 1 | DSP conversion | 24 | handler.go 33。将 record 的持久化边界与 HTTP 分开，保留重放与冲突分类 |
| 2 | Console | 28 | main.go 67。优先测代理失败、静态路径、版本读取，区分启动专用分支 |
| 3 | SSP runtime | 21 | status.go 29。分离心跳读写与 Valkey，核对过期、缺行及取消 |
| 4 | SSP noticeoutbox | 45 | sender.go 18、store.go 64。先用 Queue 测重试，单测发送器不足以达标 |
| 5 | SSP ledger | 216 | store.go 166、outbox.go 117。抽出冲正约束，保持入账和通知同事务 |
| 6 | DSP lease | 668 | sql_allocator.go 433、admin.go 140。先测范围及余额不变量，保留真实行锁 |
| 7 | DMP revocation | 146 | store.go 130、journal.go 88。按撤回记录与恢复边界验证中断重放 |
| 8 | DMP snapshot | 360 | store.go 260、publication.go 159。隔离发布步骤，验证失败后可恢复性 |
| 9 | DSP control | 657 | sql_store.go 469、published.go 127。先分离发布校验，评估状态查询失败返回零值的影响 |
| 10 | SSP control | 512 | publish.go 144、resources.go 141。分开资源校验与发布事务，检查发布后刷新 |
| 11 | DMP control | 285 | clickhouse_store.go 325、maintenance.go 51。其余文件合计只缺 12 条，优先保留真实追加和裁决测试 |

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 8794/14714 59.77% | 11308/14017 80.67% |
| module:console | 194/261 74.33% | — |
| module:dmp | 1905/3268 58.29% | 2749/3268 84.12% |
| module:dsp | 2727/5129 53.17% | 4100/5129 79.94% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3633/5620 64.64% | 4459/5620 79.34% |
| console | 194/261 74.33% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 303/691 43.85% | 603/691 87.26% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 465/536 86.75% | 481/536 89.74% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 264/482 54.77% | 414/482 85.89% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1181/1380 85.58% |
| dsp/internal/dsp/conversion | 27/60 45.00% | 51/60 85.00% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 387/1241 31.18% | 1057/1241 85.17% |
| dsp/internal/dsp/prediction | 52/56 92.86% | 52/56 92.86% |
| dsp/internal/dsp/snapshot | 202/220 91.82% | 202/220 91.82% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 183/201 91.04% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1404/1645 85.35% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 340/653 52.07% | 573/653 87.75% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 170/252 67.46% | 220/252 87.30% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 30/59 50.85% | 56/59 94.92% |
| ssp/internal/ssp/snapshot | 243/264 92.05% | 243/264 92.05% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

其他计入总量的包如下。

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| dmp/cmd/dmp | 0/137 0.00% | 0/137 0.00% |
| dmp/internal/dmp/config | 78/104 75.00% | 78/104 75.00% |
| dmp/internal/dmp/observability | 134/164 81.71% | 134/164 81.71% |
| dsp/cmd/bid-sim | 0/24 0.00% | 0/24 0.00% |
| dsp/cmd/dsp | 4/328 1.22% | 17/328 5.18% |
| dsp/internal/dsp/config | 162/223 72.65% | 162/223 72.65% |
| dsp/internal/dsp/observability | 134/180 74.44% | 134/180 74.44% |
| dsp/internal/dsp/simulation | 118/128 92.19% | 118/128 92.19% |
| identity/telemetry | 169/254 66.54% | — |
| ssp/cmd/ssp | 0/237 0.00% | 0/237 0.00% |
| ssp/internal/ssp/config | 151/223 67.71% | 151/223 67.71% |
| ssp/internal/ssp/observability | 137/217 63.13% | 137/217 63.13% |
| ssp/scripts/sdk-load | 184/355 51.83% | 184/355 51.83% |

</details>

## SSP 快照和 DMP 内部 API（2026-12-28，5c29bcf → ec4464f）

两个目标包双口径均达标。SSP snapshot 从 179/264 升至 243/264（92.05%）。DMP internalapi 默认从 359/536 升至 465/536（86.75%），集成从 375/536 升至 481/536（89.74%）。

- 0ab7faf 覆盖空状态、版本格式、资源引用、竞价约束、凭据及素材校验。拒绝整份清单时旧指针、版本和加载次数不变。并发读取核对投放位和版本，旧读者仍可持有旧清单。
- 8543077 经 MariaDB、Valkey 发布及 RefreshPublished，验证空租户、取消和缺失发布商时保留原投影。沿用 SQLStore、queryer 和进程级清单。未证明并发刷新与发布共用读视图，Activate 不拒绝格式合法的旧版本。
- ec4464f 经 HTTP 验证撤回、租户隔离、门禁失败、排空状态未知、查询失败释放准入、删除保护和保留任务冲突。故障通过现有服务接口注入。ClickHouse 幂等存储已由 IdempotencyStoreAPI 隔离，本轮未新增适配器或模拟 SQL。迁移检查见验收指南。
- 默认 8736/14714（59.37%），核心 27 → 29/40。真实集成 11189/14017（79.82%），核心 31 → 33/34。两轮均为报告模式。集成 43 包 523 项顶层测试通过 race，无跳过。三个相关包带 integration 标签的 vet 和 golangci-lint 通过。未修改的 DSP valkey、SSP ledger 集成分别多命中 1、2 条。下一阶段优先 DMP control，集成 483/691，达到 85% 还需 105 条。
- 使用普通独立卷和子网 10.239.60.0/24，已确认本轮容器、卷和网络无残留。仅改测试和文档，鉴权、25 ms 期限、业务及资金语义不变。未重跑严格 E2E、性能回归或长压测，此前 16/16 对应 d3ce67b。

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 8736/14714 59.37% | 11189/14017 79.82% |
| module:console | 194/261 74.33% | — |
| module:dmp | 1847/3268 56.52% | 2629/3268 80.45% |
| module:dsp | 2727/5129 53.17% | 4100/5129 79.94% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3633/5620 64.64% | 4460/5620 79.36% |
| console | 194/261 74.33% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 245/691 35.46% | 483/691 69.90% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 465/536 86.75% | 481/536 89.74% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 264/482 54.77% | 414/482 85.89% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1181/1380 85.58% |
| dsp/internal/dsp/conversion | 27/60 45.00% | 51/60 85.00% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 387/1241 31.18% | 1057/1241 85.17% |
| dsp/internal/dsp/prediction | 52/56 92.86% | 52/56 92.86% |
| dsp/internal/dsp/snapshot | 202/220 91.82% | 202/220 91.82% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 183/201 91.04% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1404/1645 85.35% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 340/653 52.07% | 573/653 87.75% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 170/252 67.46% | 221/252 87.70% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 30/59 50.85% | 56/59 94.92% |
| ssp/internal/ssp/snapshot | 243/264 92.05% | 243/264 92.05% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

其他计入总量的包如下。

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| dmp/cmd/dmp | 0/137 0.00% | 0/137 0.00% |
| dmp/internal/dmp/config | 78/104 75.00% | 78/104 75.00% |
| dmp/internal/dmp/observability | 134/164 81.71% | 134/164 81.71% |
| dsp/cmd/bid-sim | 0/24 0.00% | 0/24 0.00% |
| dsp/cmd/dsp | 4/328 1.22% | 17/328 5.18% |
| dsp/internal/dsp/config | 162/223 72.65% | 162/223 72.65% |
| dsp/internal/dsp/observability | 134/180 74.44% | 134/180 74.44% |
| dsp/internal/dsp/simulation | 118/128 92.19% | 118/128 92.19% |
| identity/telemetry | 169/254 66.54% | — |
| ssp/cmd/ssp | 0/237 0.00% | 0/237 0.00% |
| ssp/internal/ssp/config | 151/223 67.71% | 151/223 67.71% |
| ssp/internal/ssp/observability | 137/217 63.13% | 137/217 63.13% |
| ssp/scripts/sdk-load | 184/355 51.83% | 184/355 51.83% |

</details>

## DSP 预测和快照（2026-12-28，0157854 → 844c60d）

两个目标包在默认与真实集成下均超过 85%。prediction 从 32/56 升至 52/56（92.86%），snapshot 从 138/220 升至 202/220（91.82%）。

- 413ffb1 验证模型文件缺失、目录、摘要长度、跨租户、合成模型开关、冷热投放位、无效输入及偏置和权重的 ±50 边界。模型同步读取本地文件，Load 接受字节，Score 无取消参数。通过 /openrtb2/bid 验证模型已启用时取消决策释放预占一次、无出价、未计入评分。
- b125394 验证并发读取版本与投影一致，十进制和十六进制旧版本被拒绝，断链发布失败保留旧数据。Activate 后新查询无法访问旧版本，切换前绑定的召回迭代器仍可读取旧投影。覆盖候选副本隔离、尺寸未命中、分群合并去重和排序。
- 844c60d 从管理 HTTP 发布 Campaign，经真实 MariaDB 加载并刷新。另一空租户不能读取该投影，刷新失败保留原版本与 Campaign。snapshot 只有进程级当前版本，租户选择由 SQLStore 执行，未验证同进程同时服务多租户。沿用已有数据库注入和查询接口，未增加客户端或存储抽象。
- make coverage 为 8566/14714（58.22%），核心 25 → 27/40。make coverage-integration 为 11014/14017（78.58%），核心 29 → 31/34。43 包 514 项顶层测试通过 race，零跳过。四个相关包带 integration 标签的 vet 和 golangci-lint 通过。DSP control 集成多命中 2 条，未修改的 SSP noticeoutbox 两轮各多命中 1 条。两轮均为报告模式。
- 普通独立卷，子网 10.239.59.0/24，本轮容器、卷和网络已清理。仅改测试和记录，未变更鉴权、竞价、账务或 25 ms 期限，未重跑严格 E2E、性能回归和长压测。此前 16/16 仅适用于 d3ce67b。集成仍有 SSP snapshot、DMP internalapi 和 control 未达标，建议先补 SSP snapshot，两轮均差 46 条。

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 8566/14714 58.22% | 11014/14017 78.58% |
| module:console | 194/261 74.33% | — |
| module:dmp | 1741/3268 53.27% | 2523/3268 77.20% |
| module:dsp | 2727/5129 53.17% | 4099/5129 79.92% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3569/5620 63.51% | 4392/5620 78.15% |
| console | 194/261 74.33% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 245/691 35.46% | 483/691 69.90% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 359/536 66.98% | 375/536 69.96% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 264/482 54.77% | 414/482 85.89% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1181/1380 85.58% |
| dsp/internal/dsp/conversion | 27/60 45.00% | 51/60 85.00% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 387/1241 31.18% | 1057/1241 85.17% |
| dsp/internal/dsp/prediction | 52/56 92.86% | 52/56 92.86% |
| dsp/internal/dsp/snapshot | 202/220 91.82% | 202/220 91.82% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 182/201 90.55% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1402/1645 85.23% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 340/653 52.07% | 571/653 87.44% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 170/252 67.46% | 221/252 87.70% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 30/59 50.85% | 56/59 94.92% |
| ssp/internal/ssp/snapshot | 179/264 67.80% | 179/264 67.80% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

其他计入总量的包如下。

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| dmp/cmd/dmp | 0/137 0.00% | 0/137 0.00% |
| dmp/internal/dmp/config | 78/104 75.00% | 78/104 75.00% |
| dmp/internal/dmp/observability | 134/164 81.71% | 134/164 81.71% |
| dsp/cmd/bid-sim | 0/24 0.00% | 0/24 0.00% |
| dsp/cmd/dsp | 4/328 1.22% | 17/328 5.18% |
| dsp/internal/dsp/config | 162/223 72.65% | 162/223 72.65% |
| dsp/internal/dsp/observability | 134/180 74.44% | 134/180 74.44% |
| dsp/internal/dsp/simulation | 118/128 92.19% | 118/128 92.19% |
| identity/telemetry | 169/254 66.54% | — |
| ssp/cmd/ssp | 0/237 0.00% | 0/237 0.00% |
| ssp/internal/ssp/config | 151/223 67.71% | 151/223 67.71% |
| ssp/internal/ssp/observability | 137/217 63.13% | 137/217 63.13% |
| ssp/scripts/sdk-load | 184/355 51.83% | 184/355 51.83% |

</details>

## SSP 账务和 DMP 撤回（2026-12-28，cbf0059 → 92ebb0c）

两个包均通过真实集成门槛，默认仍未达标。沿用 ledger 的 *sql.DB、OutboxStore 和 revocation 的 clickhouse.Conn 注入点。生产代码、鉴权、账务语义及 25 ms 期限未变。

- 6512920 经管理 HTTP 入口验证凭据、请求格式、冲正金额和数据库关闭时的错误响应。MariaDB 实测租约被重新领取后，旧领取者的交付、重试和隔离回写均未阻止新领取者隔离。其他租户无法代为交付或处理，人工确认首次 200、重复 404。默认 182 → 340/653，集成 508 → 571/653。
- 92ebb0c 用真实文件验证令牌顺序和时区等价重试、目录暂失后拒绝写入与过期回滚、完成时间倒置拒绝恢复。通过 ClickHouse 驱动拨号失败验证初始化中断、历史查询失败和重放失败释放写锁。真实 ClickHouse 验证同 ID 跨命名空间和完成后追加令牌均阻止初始化，另一租户同 ID 可独立恢复。默认 146 → 264/482，集成 365 → 414/482。
- make coverage 为 8481/14714（57.64%），核心 25/40。make coverage-integration 为 10927/14017（77.96%），核心 27 → 29/34。43 包 507 项顶层测试通过 race，零跳过。两个包带 integration 标签的 vet 和 golangci-lint 通过。两轮均为报告模式，仍有 15 和 5 包低于门槛。未修改的 SSP noticeoutbox 两轮各少命中 1 条。
- 默认 ledger 还需 216 条，store.go 和 outbox.go 分别未命中 166、117 条。revocation 还需 146 条，store.go 和 journal.go 分别未命中 130、88 条。大量路径依赖事务、行扫描和历史导入，未模拟 SQL 成功结果。下一批可先验 DSP prediction 和 snapshot。仅修改测试和记录，未重跑严格 E2E、性能回归或长压测。上轮严格 E2E 16/16 仅适用于 d3ce67b。

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 8481/14714 57.64% | 10927/14017 77.96% |
| module:console | 194/261 74.33% | — |
| module:dmp | 1741/3268 53.27% | 2523/3268 77.20% |
| module:dsp | 2643/5129 51.53% | 4013/5129 78.24% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3568/5620 63.49% | 4391/5620 78.13% |
| console | 194/261 74.33% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 245/691 35.46% | 483/691 69.90% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 359/536 66.98% | 375/536 69.96% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 264/482 54.77% | 414/482 85.89% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1179/1380 85.43% |
| dsp/internal/dsp/conversion | 27/60 45.00% | 51/60 85.00% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 387/1241 31.18% | 1057/1241 85.17% |
| dsp/internal/dsp/prediction | 32/56 57.14% | 32/56 57.14% |
| dsp/internal/dsp/snapshot | 138/220 62.73% | 138/220 62.73% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 182/201 90.55% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1402/1645 85.23% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 340/653 52.07% | 571/653 87.44% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 169/252 67.06% | 220/252 87.30% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 30/59 50.85% | 56/59 94.92% |
| ssp/internal/ssp/snapshot | 179/264 67.80% | 179/264 67.80% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

其他计入总量的包如下。

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| dmp/cmd/dmp | 0/137 0.00% | 0/137 0.00% |
| dmp/internal/dmp/config | 78/104 75.00% | 78/104 75.00% |
| dmp/internal/dmp/observability | 134/164 81.71% | 134/164 81.71% |
| dsp/cmd/bid-sim | 0/24 0.00% | 0/24 0.00% |
| dsp/cmd/dsp | 4/328 1.22% | 17/328 5.18% |
| dsp/internal/dsp/config | 162/223 72.65% | 162/223 72.65% |
| dsp/internal/dsp/observability | 134/180 74.44% | 134/180 74.44% |
| dsp/internal/dsp/simulation | 118/128 92.19% | 118/128 92.19% |
| identity/telemetry | 169/254 66.54% | — |
| ssp/cmd/ssp | 0/237 0.00% | 0/237 0.00% |
| ssp/internal/ssp/config | 151/223 67.71% | 151/223 67.71% |
| ssp/internal/ssp/observability | 137/217 63.13% | 137/217 63.13% |
| ssp/scripts/sdk-load | 184/355 51.83% | 184/355 51.83% |

</details>

## DMP 撤回门禁与 DSP 领域规则（2026-12-28，edffa2e → d3ce67b）

选取两种口径均未通过的包中默认覆盖率最低的 DMP gate 和集成覆盖率最低的 DSP domain，分别覆盖撤回与金额精度。SSP ledger 默认仍需增加 374 条命中，大量路径依赖真实事务，本批未用 SQL 模拟替代。

- 095f295 将 Gate 的私有客户端字段收窄为 Do 接口。公开 New 仍接收 *valkey.Client，未改 Lua、缓存、锁、错误分类、超时或生产鉴权。固定时钟核对键和命令顺序，覆盖 501 条分批恢复、第二批失败后重试、发布竞争回读、缓存失配、异常响应与依赖中断。真实 Valkey 另验租户隔离、拒绝后无新增租约、撤回发生在查询中途时拒绝结果并释放租约。批次故障和发布竞争使用预设响应，未实测真实故障切换。默认 0 → 123/130，集成 86 → 128/130。
- d3ce67b 只加测试。DSP domain 两轮 37 → 68/70。验证 CPM 整数运算、半偶舍入、负数和极大金额、标识输入，以及 VAST 字节摘要与租户引用。未改变账务逻辑。迁移约束见验收指南。
- 五模块默认 8051 → 8206/14714（55.77%），核心 23 → 25/40。三服务真实集成 10742 → 10816/14017（77.16%），核心 25 → 27/34。43 包、499 项顶层测试通过 race，零跳过。两包带 integration 标签的 vet、golangci-lint 通过。两轮报告模式仍有 15 和 7 个核心包低于 85%。未改动的 SSP noticeoutbox 两轮各多命中 1 条。
- d3ce67b 在普通独立卷和固定子网上通过严格 E2E 16/16，必测无缺失，3 项浏览器测试通过，无 API 替代。场景 11 并发 8 次填充 3 次，日与生命周期支出均为 25200 micros，租出和冻结均为 0。reserve 次数 3 → 11，预占超时 0 → 0，Valkey 读超时 1 → 1，其他阶段无超时增量。历史 25 ms 预占超时原因仍未确定，保留原期限。未重跑长压测，30 分钟留独立机。
- 本机证据在 /private/tmp/oaedffa，default、integration 第二行指向原始日志与覆盖文件，e2e/summary.json 记录场景结果。本轮测试容器、网络与数据卷已清理。

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 8206/14714 55.77% | 10816/14017 77.16% |
| module:console | 194/261 74.33% | — |
| module:dmp | 1623/3268 49.66% | 2474/3268 75.70% |
| module:dsp | 2643/5129 51.53% | 4013/5129 78.24% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3411/5620 60.69% | 4329/5620 77.03% |
| console | 194/261 74.33% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 245/691 35.46% | 483/691 69.90% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 123/130 94.62% | 128/130 98.46% |
| dmp/internal/dmp/internalapi | 359/536 66.98% | 375/536 69.96% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 146/482 30.29% | 365/482 75.73% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1179/1380 85.43% |
| dsp/internal/dsp/conversion | 27/60 45.00% | 51/60 85.00% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 68/70 97.14% | 68/70 97.14% |
| dsp/internal/dsp/lease | 387/1241 31.18% | 1057/1241 85.17% |
| dsp/internal/dsp/prediction | 32/56 57.14% | 32/56 57.14% |
| dsp/internal/dsp/snapshot | 138/220 62.73% | 138/220 62.73% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 182/201 90.55% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1402/1645 85.23% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 182/653 27.87% | 508/653 77.79% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 170/252 67.46% | 221/252 87.70% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 30/59 50.85% | 56/59 94.92% |
| ssp/internal/ssp/snapshot | 179/264 67.80% | 179/264 67.80% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

</details>

## DSP HTTP 与 Valkey（2026-12-28，8db66fa → 875e7bf）

五模块默认 7976 → 8051/14714（54.72%），核心达标 21 → 23/40。三服务真实集成 10667 → 10742/14017（76.64%），核心达标 23 → 25/34。43 包 489 项顶层测试通过 race，零跳过。两轮均为报告模式，仍有 17 和 9 个核心包未达标。SSP noticeoutbox 两轮各少命中 1 条，未改该包。原始证据见本机 /private/tmp/oa8db66 下 default、integration 第二行所指目录，另见 replay、overlay.json、db.yml、up 和 down。本轮独立网络、普通卷和容器已清理。

两轮 DSP HTTP 357 → 407/476，Valkey 156 → 182/201。通过带 integration 标签的 vet、golangci-lint。HTTP 经 Handler 验证席位拒绝不决策、令牌或币种拒绝不调用结算、失败后再次送达的参数和状态码，以及真实文件跨租户隔离。保留已有重复扣款冲突、连接复用及冷启动测试。新 TCP 故障测试使用脚本化对端，未做真实 TLS 握手。现有决策和结算接口足够注入，未更换 FileStore、全局快照或连接池。迁移契约见验收指南。

本批只改测试与文档，未重跑严格 E2E 或长压测。上轮 a590a4a 严格 16/16，场景 11 为 3/8、25200 micros、冻结 0，不能计为本候选新实测。历史预占超时仍未定位，保留 25 ms，30 分钟压测留独立机。

### SSP 共享 nonce 回退评估（未修改生产策略）

- 生产装配见 ssp/cmd/ssp/main.go。POST /openrtb2/auction 和 POST /internal/v1/supply/impressions 在强制签名或携带签名头时经过 verifySupplySignature。可选签名且未提供签名时跳过此检查。启用管理入口并安装 Partner 处理器时，/partner/v1/dsp-endpoints/{id}/ 下 creative-assets 的 POST 和 creative-registry 的 GET、POST 都要求签名，经 ConsumePartnerNonce 进入同一 consumeNonce。键按 supply/partner、端点和 nonce 隔离。DSP 入站席位使用另一套进程内记录。
- 共享 SET NX PX 返回空值时拒绝，出错（含 300 ms 上限或回包丢失）时改查本机。共享成功不写本机，本机成功也不补写共享。故障切换、多副本、重启或恢复都可能出现记录缺口。上轮 TestPartnerReplayDuringStoreFailure 第三次调用在第 60 秒，正好到 TTL。仓库外 overlay 仅把时点改成 0、1、2、3、62 秒，race 实测依次接受、拒绝、接受、拒绝、接受。第 2 秒已在原 TTL 内。该测试直接调用 nonce 消费器，使用模拟存储，未通过完整签名入口复现业务写入。
- 风险限于仍能通过凭据、来源、时效和签名等检查的请求。可能重复触发竞价、展示处理或素材操作，不能据此推断绕过 HMAC、跨租户访问或重复扣款。展示令牌与账本幂等仍须独立验证。另有时间边界需评估，identity/requestauth.Verify 按秒接受正负偏差且包含端点，首次消费后固定一个 TTL 可能早于未来时间戳签名失效。
- 建议独立审批后将消费结果区分为首次、重复、依赖不可用，沿现有注入点同步调整 Partner 回调。共享模式出错或缺失时在业务处理前拒绝，重复仍为 401，依赖故障建议 503。代价是故障期间签名流量不可用，写入后丢回复时重新签名仍需保持业务幂等键。仅布尔返回可先拒绝错误，但会误报重放。本地模式只能提供单进程保证。
- 迁移时保留键空间和原共享记录，核算覆盖完整签名有效期的 TTL 与容量。所有副本统一切换，旧本机记录无法合并时需隔离旧流量并等待旧签名全部失效。用两个实例、固定时钟和真实共享库验证并发首用、期限边界、故障前后、写后丢回复、重启、恢复及作用域隔离。逐入口检查拒绝时无下游竞价、账务、通知或素材写入，恢复后新请求正常。保留 300 ms 上限，分开统计重复和依赖错误，不记录密钥或签名。

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 8051/14714 54.72% | 10742/14017 76.64% |
| module:console | 194/261 74.33% | — |
| module:dmp | 1500/3268 45.90% | 2432/3268 74.42% |
| module:dsp | 2612/5129 50.93% | 3982/5129 77.64% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3410/5620 60.68% | 4328/5620 77.01% |
| console | 194/261 74.33% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 245/691 35.46% | 483/691 69.90% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 0/130 0.00% | 86/130 66.15% |
| dmp/internal/dmp/internalapi | 359/536 66.98% | 375/536 69.96% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 146/482 30.29% | 365/482 75.73% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 407/476 85.50% | 407/476 85.50% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1179/1380 85.43% |
| dsp/internal/dsp/conversion | 27/60 45.00% | 51/60 85.00% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 37/70 52.86% | 37/70 52.86% |
| dsp/internal/dsp/lease | 387/1241 31.18% | 1057/1241 85.17% |
| dsp/internal/dsp/prediction | 32/56 57.14% | 32/56 57.14% |
| dsp/internal/dsp/snapshot | 138/220 62.73% | 138/220 62.73% |
| dsp/internal/dsp/valkey | 182/201 90.55% | 182/201 90.55% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1402/1645 85.23% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 182/653 27.87% | 508/653 77.79% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 169/252 67.06% | 220/252 87.30% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 30/59 50.85% | 56/59 94.92% |
| ssp/internal/ssp/snapshot | 179/264 67.80% | 179/264 67.80% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

</details>

## SSP 与 DMP HTTP 入口（2026-12-28，a590a4a → a2c6719）

本批只改测试与记录。cfed0c6 覆盖 SSP 入口，a2c6719 覆盖 DMP 管理授权与关闭顺序。两包分别通过带 integration 标签的 race、vet、golangci-lint。

- SSP 通过 Handler 发送 SDK 和 OpenRTB 请求。无效站点、来源、尺寸、币种、超限、取消等路径核对响应及 DSP、DMP 调用数。Supply 展示上报验证密钥优先级、签名过期、来源地址和重放。来源拒绝后同一签名可继续验证，签名通过但账本未安装时返回 503，再用同一签名返回 401。此处未安装真实账本，拒绝后账本不变由 E2E 08 另验。
- 替换 SSP 共享存储时保留限流键隔离、nonce 作用域、SET NX PX 及 300 ms 调用上限。故障注入复现共享存储已接受的 nonce 在切换到本机检查时可再次被接受，随后本机在 TTL 内拒绝重复。此为已知风险，不能依赖回退提供跨副本防重放。未调整可用性策略。SetLedger 和 SetNoticeOutbox 仍接收具体 Store。通知持久化使用脱离请求取消的 500 ms 上下文，失败转进程内发送。替换时须另验持久化失败与重启后的交付，保持展示和通知幂等。
- DMP 沿用 control.Store，在 HTTP 层注入已验证证书链，未做 TLS 握手。无证书、未知身份、跨租户、只读权限或错误管理令牌均未调用 CreateNamespace。授权成功仅调用一次并传递操作者及请求 ID。存储读取 panic 时响应不含内部详情。Shutdown 早于 Start 后刷新探针仍返回 503。替换存储应保留这些行为，实际写入与审计另由存储层验证。

Docker 根盘可用 175.2 GiB，恢复普通独立卷。首次严格 E2E 因默认地址池耗尽在建网阶段停止。仓库外脚本副本追加仅指定子网的 Compose 覆盖文件，以 a590a4a 构建，开启 --check-scenarios。3 项浏览器测试通过，无 API 替代，场景 16/16，必测无缺失。未验证断电恢复或复跑长压测。

场景 11 并发 8 次填充 3 次，累计支出 25200 micros、冻结 0。reserve 增加 8 次，全部在 10 ms 桶内，5 次失败日志为预算租约不足或不可用，耗时 4.844–5.186 ms。Valkey wait/connect/write/read 分别增加 6/4/8/8 次，累计耗时增量约 7.81/13.86/0.55/3.06 ms。各阶段和预占超时增量均为零，read 超时计数采样前后均为 1。未复现历史超时，保留 25 ms 期限和原预算断言。证据位于本机 /private/tmp/oa590http，见 e2e/execution.log、net.yml、run.py、disk/summary.json、disk/dsp.log 及 default、integration 第二行指向的目录。

五模块默认 7976/14714（54.21%），核心 19 → 21/40。三服务真实集成 10667/14017（76.10%），核心 21 → 23/34。43 包 483 项顶层测试通过 race，零跳过。两轮 SSP HTTP 368 → 495/576（85.94%），DMP HTTP 133 → 158/181（87.29%）。另有默认 noticeoutbox 多命中 1 条，未改该包。报告模式仍分别有 19、11 个核心包低于 85%。

<details>
<summary>本轮逐包数据（命中语句 / 全部语句）</summary>

| 范围 | 默认 | 真实集成 |
|---|---:|---:|
| total | 7976/14714 54.21% | 10667/14017 76.10% |
| module:console | 194/261 74.33% | — |
| module:dmp | 1500/3268 45.90% | 2432/3268 74.42% |
| module:dsp | 2536/5129 49.44% | 3906/5129 76.16% |
| module:identity | 335/436 76.83% | — |
| module:ssp | 3411/5620 60.69% | 4329/5620 77.03% |
| console | 194/261 74.33% | — |
| dmp/internal/dmp/adapter/http | 158/181 87.29% | 158/181 87.29% |
| dmp/internal/dmp/authn | 46/48 95.83% | 46/48 95.83% |
| dmp/internal/dmp/control | 245/691 35.46% | 483/691 69.90% |
| dmp/internal/dmp/domain | 28/30 93.33% | 28/30 93.33% |
| dmp/internal/dmp/gate | 0/130 0.00% | 86/130 66.15% |
| dmp/internal/dmp/internalapi | 359/536 66.98% | 375/536 69.96% |
| dmp/internal/dmp/retention | 108/115 93.91% | 112/115 97.39% |
| dmp/internal/dmp/revocation | 146/482 30.29% | 365/482 75.73% |
| dmp/internal/dmp/snapshot | 86/524 16.41% | 447/524 85.31% |
| dmp/internal/dmp/valkey | 112/126 88.89% | 120/126 95.24% |
| dsp/internal/dsp/adapter/http | 357/476 75.00% | 357/476 75.00% |
| dsp/internal/dsp/assets | 248/291 85.22% | 248/291 85.22% |
| dsp/internal/dsp/control | 516/1380 37.39% | 1179/1380 85.43% |
| dsp/internal/dsp/conversion | 27/60 45.00% | 51/60 85.00% |
| dsp/internal/dsp/decision | 220/251 87.65% | 220/251 87.65% |
| dsp/internal/dsp/domain | 37/70 52.86% | 37/70 52.86% |
| dsp/internal/dsp/lease | 387/1241 31.18% | 1057/1241 85.17% |
| dsp/internal/dsp/prediction | 32/56 57.14% | 32/56 57.14% |
| dsp/internal/dsp/snapshot | 138/220 62.73% | 138/220 62.73% |
| dsp/internal/dsp/valkey | 156/201 77.61% | 156/201 77.61% |
| identity | 43/47 91.49% | — |
| identity/audience | 15/15 100.00% | — |
| identity/requestauth | 40/41 97.56% | — |
| identity/securehttp | 56/65 86.15% | — |
| identity/vast | 12/14 85.71% | — |
| ssp/internal/ssp/adapter/http | 495/576 85.94% | 495/576 85.94% |
| ssp/internal/ssp/auction | 418/489 85.48% | 418/489 85.48% |
| ssp/internal/ssp/control | 887/1645 53.92% | 1402/1645 85.23% |
| ssp/internal/ssp/dmp | 51/58 87.93% | 51/58 87.93% |
| ssp/internal/ssp/domain | 51/56 91.07% | 51/56 91.07% |
| ssp/internal/ssp/ledger | 182/653 27.87% | 508/653 77.79% |
| ssp/internal/ssp/limiter | 43/44 97.73% | 43/44 97.73% |
| ssp/internal/ssp/netguard | 30/35 85.71% | 30/35 85.71% |
| ssp/internal/ssp/noticeoutbox | 170/252 67.46% | 221/252 87.70% |
| ssp/internal/ssp/render | 261/306 85.29% | 261/306 85.29% |
| ssp/internal/ssp/runtime | 30/59 50.85% | 56/59 94.92% |
| ssp/internal/ssp/snapshot | 179/264 67.80% | 179/264 67.80% |
| ssp/internal/ssp/token | 52/57 91.23% | 52/57 91.23% |
| ssp/internal/ssp/valkey | 90/94 95.74% | 90/94 95.74% |

</details>

## SSP 渲染与请求边界（2026-12-28，基线 f94eb67）

8ed937d 补限流、令牌和网络策略测试，ea4edd8 修复渲染输出并补测。四包带 integration 的 vet、lint 及定向 race 通过。两轮分别按原始语句计算，render 238/305 → 261/306，limiter 34 → 43/44，token 43 → 52/57，netguard 22 → 30/35。

- 修复前 TestShellOutputContexts 用包含换行和脚本结束标签的签名字段复现脚本提前截断。改用标准 JSON 编码，正常 Base64URL 值不变。未证明外部请求能签发异常字段。复测 HTML 属性转义、每次响应的 CSP nonce 与脚本和样式匹配、素材缺失或格式不支持时禁止缓存和无效点击无跳转。迁移保留 Clicks.RecordClick 边界，ReadStore 仍绑定本地目录，替换时复跑摘要、文件及 HTTP 拒绝契约。
- Codec 负责受众、版本及认证，调用方检查租户和到期时间。三类声明在到期前 1 ns 有效，到期即失效。保留事件键顺序、无效配置与截断报文拒绝行为，沿用已有篡改测试。
- Limiter 通过 SetRemote 接入 Do，非整数回包和断开远端沿用本地桶。固定时钟下 64 个竞争者恰放行 4 个，回拨不增发，分段补充不超容量。替换共享桶需另验服务端时间、原子扣减和过期，本地回退不保证全局上限。
- 保留 DialContext 私网开关和拒绝错误，验证映射地址、共享地址段边界、取消和地址解析错误。未覆盖混合 DNS 应答。域名预检与实际拨号仍可分别解析，未验证两次结果一致。

五模块 make coverage 7823/14714（53.17%），核心 15 → 19/40。三服务 make coverage-integration 10515/14017（75.02%），核心 17 → 21/34。43 包 472 项顶层测试通过 race，零跳过。除目标包外仅集成 noticeoutbox 多命中 1 条，未改该包。两轮报告模式仍有 21 和 13 包未达标。下一阶段建议 SSP adapter/http（两轮 368/576），优先从路由验证令牌拒绝后无写入。

Docker 根盘剩余约 215 MiB。隔离项目 oaf94eb67 和严格 E2E 均使用 MariaDB、ClickHouse 各 1 GiB tmpfs。E2E 在仓库外用 run-e2e.py 副本指定该 Compose 文件与原部署目录，保留 HEAD 构建和 --check-scenarios。真实浏览器通过 16/16，必测无缺失，场景 11 八次请求三次填充。未定位历史 25 ms 预占超时，未改期限。未验证磁盘持久性、未压测。原始证据在本机 /private/tmp/oaf94eb67，见 default、integration 第二行所指目录及 e2e/summary.json，临时配置见 c.yml、e2e.py。

## 保留清理与通知恢复（2026-12-28，基线 3f59506）

94c7835 和 51930c6 仅改测试，另更新本报告。五模块默认 make coverage 7774/14713（52.84%），核心 14 → 15/40。DMP retention 77 → 108/115，SSP noticeoutbox 148 → 169/252，后者距最低 215 条还差 46 条。默认 profile 的 store.go 有 64 条未命中，覆盖全部发送逻辑仍不足 85%。保留真实 SQL 契约，不向默认轮引入数据库或模拟 SQL。

- DMP 固定时钟核对保留期等号、晚 1 ns 和已退役快照。发布查询失败不删，撤回在宽限期和 SLA 等号处执行，完成状态写失败不记成功，下一轮重放同一令牌。取消时检查释放租约，获取失败与其他实例持锁分开。默认测试验证调用与统计，未证明 ClickHouse 物理删除的持久性。
- SSP 分开检查 HTTP 成功数和回写结果。交付、重试和终止写失败均留警告，发送途中取消不回写。真实 MariaDB 严格模式下第二行 ID 超过 64 字符触发插入失败，整批回滚，修正后两行入队。租约到期前一秒不可领取，到期可领取，旧尝试重试或报错、当前尝试重复完成及重复入队后，原 URL、状态 delivered、尝试数 2、HTTP 204 均保持。未注入提交时断连。
- 替换路径沿用 NewWorker 的 Snapshots、Revocations 和 WithLocker，以及 Sender.Store 的 Queue。新适配器先复跑 worker 和发送契约，再在独立库替换测试构造器，用后端原生查询核对状态。保留 Valkey 比较令牌释放、MariaDB 同事务锁行领取和租户、状态、尝试数条件更新。Store 的连接池诊断及锁语法留在存储侧，未增加生产接口。
- Docker 根盘只读检查余 216 MiB，隔离项目 oa3f59506 沿用上轮配置，MariaDB、ClickHouse 数据目录各用 1 GiB tmpfs，不能验证磁盘持久性或性能。仅测试变更且空间受限，未重跑严格 E2E 或压测。前轮两次 16/16 仅作历史证据，场景 11 偶发超时仍未定位，保留 25 ms 和下节证据。原始输出见本机 /private/tmp/oa3f59506/{default,integration} 第二行所指目录。

三服务 make coverage-integration 10465/14016（74.66%），核心 15 → 17/34。retention 92 → 112/115，noticeoutbox 198 → 220/252。43 包、462 项顶层测试通过 race，零跳过。其余包命中数不变。两轮均为报告模式，仍有 25 和 17 个核心包未过。拆分 DMP 回放断言后，两包带 integration 的 vet 和 lint 通过。本轮临时容器和网络已移除。

## 输入边界与预占超时（2026-12-28，1428868 → e28268b）

分支 refactor/go-lint-cleanup。f4c428a 补三个包的契约，593a5c0 验证预占响应丢失，e28268b 在场景 11 填充断言前保留状态、账户和 DSP 指标。仅改测试及验收脚本，未调整生产期限、并发、接口或账务。以下两轮分别比对上轮原始 profile，历史表未重算。

| 包 | 之前（两轮） | 默认 | 真实集成 |
|---|---:|---:|---:|
| SSP dmp | 49/58 | 51/58（87.93%） | 51/58（87.93%） |
| DMP domain | 25/30 | 28/30（93.33%） | 28/30（93.33%） |
| SSP auction | 406/489 | 418/489（85.48%） | 418/489（85.48%） |

- 五模块默认 7722/14713（52.48%），核心 11 → 14/40。三服务集成 10423/14016（74.37%），核心 12 → 15/34，43 包 454 项顶层测试通过 race，无跳过。报告模式，未另跑 --check，仍有 26、19 包低于门槛。另有未改的 SSP limiter 默认多 3 条、ledger 集成少 2 条。
- 短密钥拒绝、取消及非法地址不外发，UUID 长度、非法字符和最大 48 位时间戳，竞价过期不派发、错误展示及素材字段拒绝、损失码与回放标志、视频摘要和媒体类型。首轮命令包名被合并，未执行。改正后 auction 84.7%，补视频契约。修正 errorlint、gocyclo、prealloc 后相关四包带 integration 的 vet 和 lint 通过。三个目标包及 DSP 两项预占测试分别通过三轮 race，最终版本另经固定集成。模拟零填充验证脚本仍拒绝并留下两次账户快照。
- 历史失败证据见 /private/tmp/oa3ba028/e2e/dsp.log 第 57–63 行。17:44:28 UTC 同一投放 7 次失败，25.046–28.721 ms，5 次上下文到期、读写各超时 1 次。DSP 每次操作上限 25 ms，父期限可更短。连接池最多并行冷建 4 条，许可延续至首次交换结束，等待、连接认证、读写共享调用剩余时间。错误不能定位 5 次上下文到期的具体阶段。没有该次资源或连接指标，后来发现的 Docker 磁盘耗尽不能倒推为当时原因。
- 只读挂载 openads-i10-hb34416f4_mariadb_data，在临时副本核对日志对应投放。两侧账本各 3 笔共 12600 micros，已交付 3 条，日及生命周期账户各支出 12600、租出及租约冻结 12600，生命周期限额 25200。两范围对应同一支出，不能相加。在副本上向 ReclaimExpiredLeases 传入宽限期终点 17:59:41.292959 UTC 前一秒、终点、后一秒，回收数依次为 0、2、0，冻结及租出归零，支出不变。这是副本验证，原进程已退出，无法恢复原 Valkey 逐请求冻结。
- 真实集成以连接写完 EVAL 后阻塞读取至父期限 25 ms 模拟已提交但未收到回复。两范围各授信 100，申请 60，另一个 60 被拒，同 ID 重放后各剩 40、冻结 60，SQL 仍承担全部 100 租约风险。推进回收时钟后两范围支出均 0，宽限期内不释放，到期仅释放一次。已有过期脚本测试覆盖到达服务端时已过期且不冻结。均未向生产添加重试。
- Docker 虚拟磁盘仅余约 5 MiB，MariaDB 首次初始化报错 28。仅清理本轮临时资源，保留历史卷。集成和 E2E 的 MariaDB、ClickHouse 数据目录分别改用 1 GiB tmpfs，仍运行真实服务，未验证磁盘持久化或性能等价性。E2E 临时入口仅向 Compose 附加 storage.json。first 自动网段耗尽，second 指定 10.244.196.0/24 后通过，third 端口预检失败，fourth 等端口释放后通过。两个启动失败均不计场景通过。
- second 和 fourth 均逐个读取 01–16 标记并核对 summary，16/16，必测无缺失，浏览器 3/3，无替代 API。场景 11 各 8 次预占，3 填充、5 无填充，展示重放对账后支出 25200、冻结 0。场景 16 均已解决。两次窗口内 Valkey 等待分别 5/6 次，累计 4.062/10.696 ms，冷建连均 4 次，累计 16.229/20.391 ms，无新增超时。累计时间不是单请求耗时。fourth 竞价秒级采样应用容器 CPU 约 3.6–3.7%，Valkey 约 0.4–0.5%，不能排除毫秒级停顿。无证据支持调整 25 ms 或预热策略。
- 本机证据 /private/tmp/oa1428868/ 下 default、integration、lease、forensic、recovered、second 和 fourth 的 summary.json、stats。生产热路径未动，不复跑 10 分钟压测，30 分钟留待独立服务器。

## 心跳和 Valkey 契约（2026-12-28，3ba028f → 34416f4）

分支 refactor/go-lint-cleanup。367ecfd 增加两套客户端测试，34416f4 增加 SSP 心跳测试。三个包此前两种口径均为 0。仅新增测试，沿用现有客户端、构造方式和业务协议。未改热路径，未重复 10 分钟压测，正式 30 分钟压测留待独立服务器。

| 包 | 默认 | 真实集成 |
|---|---:|---:|
| SSP runtime | 30/59（50.85%） | 56/59（94.92%） |
| SSP Valkey | 90/94（95.74%） | 90/94（95.74%） |
| DMP Valkey | 112/126（88.89%） | 120/126（95.24%） |

五模块 make coverage 从 7472/14713（50.79%）升至 7702/14713（52.35%），核心 9/40 → 11/40。三服务 make coverage-integration 从 10139/14016（72.34%）升至 10408/14016（74.26%），核心 9/34 → 12/34。43 包、448 项顶层测试通过 race，无跳过。两次均为报告模式，逐包门槛仍有 29 和 22 包未过。对比上轮原始输出，另有 SSP limiter 默认少 3 条、noticeoutbox 两轮各多 1 条、ledger 集成多 2 条，未修改这些包。

- 默认验证 RESP 字节长度、二进制、空串与 nil、整数和嵌套数组、错误和长度上限。回环 TCP 对端不提供响应，用于验证读超时和连接关闭。真实 Valkey 验证错误凭据、ACL 拒绝、NX、MGET、12 路独立键并发。SSP 每次连接 ID 不同。DMP 验证 Lua 返回类型、连接复用、QUIT 后首次请求报错、下一次重新连接成功及 Close 后拒绝请求。
- 心跳按索引 ID 排序，恰好 30 秒仍有效，超时、未就绪、缺失或损坏均标旧。真实验证 TTL、并发写入、过旧索引清理、同名实例跨租户隔离、索引类型错误及修复后重新上报。用删除键模拟过期后的缺失状态。SET 与 ZADD 分步执行，索引失败不保证回滚。
- 取消覆盖拨号前，超时覆盖命令读取和认证等待。DMP 复用空闲连接时未检查 ctx.Err()，两端连接建立后的手动取消也未绑定到套接字。不能据此保证立即中断或取消后无写入。未调整重试、取消或幂等语义。三个目标包带 integration 标签的 vet、golangci-lint 和三轮 race 均通过。

严格 E2E 首轮场景 11 仅 1/8 填充，DSP 日志显示另外 7 次预占超时（约 25–29 ms），原因未定。一次重启在端口预检停止。端口释放后同提交、同断言、新环境复测 16/16，必测无缺失，3 项浏览器工作流通过，无替代 API。8 次填充 3 次，支出 25200 micros、冻结 0，隔离处置成功。复测通过不排除超时复发。本机证据在 /private/tmp/oa3ba028/ 下的 default、integration、e2e/dsp.log、rerun/summary.json。

## 前轮结果（候选 edded2c）

- 五模块默认从 6736/14713（45.78%）升至 7472/14713（50.79%），47 包通过，6 包无测试，核心达标 8/40 → 9/40。SSP noticeoutbox 默认少命中一条语句（148 → 147），未改该包。
- 三服务真实集成从 9236/14016（65.90%）升至 10139/14016（72.34%），核心达标 7/34 → 9/34。40 包、436 项顶层测试通过 race，零跳过。默认和集成两次 --check 均因仍有核心包低于 85% 返回非零。
- SSP control（6d50cf8）默认 398 → 887/1645（24.19% → 53.92%），集成 747 → 1402/1645（45.41% → 85.23%）。真实 MariaDB、Valkey 验证六类资源创建、更新和旧版本冲突，Supply 缺凭据拒绝及补齐后同版本并发发布，DSP 注册前置条件、批量第二条摘要解码失败时第一条回滚、重新同步、审核及变更后回到待审，跨租户拒绝和发布投影一致性。默认测试覆盖管理与内部令牌隔离、合作方请求限制、错误脱敏、取消及关闭数据库后的写入失败。
- DSP assets（edded2c）两轮均从 0 升至 248/291（85.22%）。真实临时目录验证 PNG、JPEG、WebP 读写及摘要，动画与损坏格式拒绝、大小与尺寸限制、8 路同内容写入、跨租户引用、文件替换、符号链接及失败清理。超时和取消限于解码槽位等待，不证明阻塞中的文件读写可中断。
- 两包 race、vet、golangci-lint 通过。严格 E2E 16/16，必测无缺失，3 项浏览器工作流通过，无替代 API。预算并发 8 次填充 3 次，支出 25200 micros，冻结 0。隔离处置复测通过，仍无独立操作者身份。仅增加测试，未改生产逻辑、协议、依赖或中间件，未重复长压测，30 分钟留独立服务器。
- 本机证据位于 /private/tmp/core729unit、/private/tmp/core729int 和 /private/tmp/core729e/summary.json。两份覆盖率输出第二行指向各自原始日志和 profile 目录。

## 上轮结果（候选 7b998e8）

- 默认覆盖率从 6603/14713（44.88%）升至 6736/14713（45.78%）。46 包通过，7 包无测试，核心达标 8/40。真实集成从 8727/14016（62.26%）升至 9236/14016（65.90%）。race 39 包、420 项顶层测试通过，零跳过，核心达标从 6/34 升至 7/34。两轮 --check 都因逐包门槛未满足返回非零。SSP noticeoutbox 集成少命中 1 条语句，198/252 → 197/252。
- DSP lease 集成 896/1241 → 1057/1241（85.17%），默认 254/1241 → 387/1241（31.18%）。验证多范围竞争、第二范围续租失败时第一范围回滚、取消、续租保留预占、重复及冲突结算、并发冲正上限及审计。Valkey 的非运行时租约在 loss 后不直接回补本地可用额度。本轮未修改资金语义。
- SSP control 集成 398/1645 → 747/1645（45.41%），默认仍为 24.19%。独立租户验证发布依赖、旧版本拒绝、草稿隔离、暂停发布、Valkey 客户端配置缺失时持久记录失败、人工重试后真实写入、投影摘要与版本。两个 Go 包通过 vet、golangci-lint 和 race，覆盖脚本 3 项单测及 filled-path.sh 的语法和 ShellCheck 检查通过。
- 严格 E2E 从 14/16（87.50%）升至 16/16（100%），全部重大场景通过。3/3 浏览器工作流通过，无跳过、重试或替代 API。保留 DSP 暂停恢复、双侧冲正、跨租户和失效快照检查。中间一轮在 11 中断，并发前出现额外未填充请求，未确定因果。最终小预算环境改为等待 SSP 配置交付及后续刷新，首次 SDK 请求只允许一次。
- 场景 11 使用独立卷内唯一合成订单。SDK、Supply、浏览器各记 4200 micros USD，剩余 12600。8 个并发请求恰好 3 个获填，提交展示前后追加请求均未填充，3 次展示各重放一次。日和生命周期账户的支出从 12600 到 25200，租出金额与持久租约冻结合计均从 12600 到 0。生命周期余额为 0，超支为 0。双方各 6 笔，逐事件、金额、币种及新增竞价关联一致。
- 场景 16 从已交付 outbox 读取真实回执，原金额重放返回 204，同一回执改为 4199 两次均返回 409，只产生一条 pending 隔离记录。无凭据处置返回 401 且记录不变，管理员处置后状态、原因和时间可查，重复处置未覆盖原记录，双侧账本不变。现有隔离记录不含独立操作者身份，未验证实名审计或并发处置顺序。
- 本机临时证据位于 /private/tmp/core711unit2、/private/tmp/core711int 和 /private/tmp/core718/summary.json。未变更生产逻辑、协议、授权、依赖或门槛。未重复 10 分钟压测，正式 30 分钟留独立服务器。

## 模块及核心包

| 范围 | 默认 % 前→后 | 变化 | 集成 % 前→后 | 变化 |
|---|---:|---:|---:|---:|
| total | 40.65 → 50.79 | +10.14 | 53.56 → 72.34 | +18.78 |
| module:dsp | 32.50 → 49.44 | +16.94 | 46.29 → 76.16 | +29.87 |
| module:ssp | 46.09 → 54.78 | +8.69 | 52.77 → 70.64 | +17.87 |
| module:dmp | 38.34 → 40.67 | +2.33 | 66.34 → 69.28 | +2.94 |
| module:identity | 63.53 → 76.83 | +13.30 | — | — |
| module:console | 74.33 → 74.33 | +0.00 | — | — |
| console | 74.33 → 74.33 | +0.00 | — | — |
| dmp/internal/dmp/adapter/http | 73.48 → 73.48 | +0.00 | 73.48 → 73.48 | +0.00 |
| dmp/internal/dmp/authn | 75.00 → 95.83 | +20.83 | 75.00 → 95.83 | +20.83 |
| dmp/internal/dmp/control | 35.46 → 35.46 | +0.00 | 69.90 → 69.90 | +0.00 |
| dmp/internal/dmp/domain | 83.33 → 83.33 | +0.00 | 83.33 → 83.33 | +0.00 |
| dmp/internal/dmp/gate | 0.00 → 0.00 | +0.00 | 66.15 → 66.15 | +0.00 |
| dmp/internal/dmp/internalapi | 66.98 → 66.98 | +0.00 | 69.96 → 69.96 | +0.00 |
| dmp/internal/dmp/retention | 66.96 → 66.96 | +0.00 | 80.00 → 80.00 | +0.00 |
| dmp/internal/dmp/revocation | 30.29 → 30.29 | +0.00 | 75.73 → 75.73 | +0.00 |
| dmp/internal/dmp/snapshot | 3.82 → 16.41 | +12.60 | 68.89 → 85.31 | +16.41 |
| dmp/internal/dmp/valkey | 0.00 → 0.00 | +0.00 | 0.00 → 0.00 | +0.00 |
| dsp/internal/dsp/adapter/http | 75.00 → 75.00 | +0.00 | 75.00 → 75.00 | +0.00 |
| dsp/internal/dsp/assets | 0.00 → 85.22 | +85.22 | 0.00 → 85.22 | +85.22 |
| dsp/internal/dsp/control | 2.03 → 37.39 | +35.36 | 4.06 → 85.43 | +81.38 |
| dsp/internal/dsp/conversion | 45.00 → 45.00 | +0.00 | 85.00 → 85.00 | +0.00 |
| dsp/internal/dsp/decision | 87.65 → 87.65 | +0.00 | 87.65 → 87.65 | +0.00 |
| dsp/internal/dsp/domain | 52.86 → 52.86 | +0.00 | 52.86 → 52.86 | +0.00 |
| dsp/internal/dsp/lease | 20.47 → 31.18 | +10.72 | 72.20 → 85.17 | +12.97 |
| dsp/internal/dsp/prediction | 57.14 → 57.14 | +0.00 | 57.14 → 57.14 | +0.00 |
| dsp/internal/dsp/snapshot | 62.73 → 62.73 | +0.00 | 62.73 → 62.73 | +0.00 |
| dsp/internal/dsp/valkey | 77.61 → 77.61 | +0.00 | 77.61 → 77.61 | +0.00 |
| identity | 91.49 → 91.49 | +0.00 | — | — |
| identity/audience | 0.00 → 100.00 | +100.00 | — | — |
| identity/requestauth | 0.00 → 97.56 | +97.56 | — | — |
| identity/securehttp | 81.54 → 86.15 | +4.62 | — | — |
| identity/vast | 85.71 → 85.71 | +0.00 | — | — |
| ssp/internal/ssp/adapter/http | 63.89 → 63.89 | +0.00 | 63.89 → 63.89 | +0.00 |
| ssp/internal/ssp/auction | 83.03 → 83.03 | +0.00 | 83.03 → 83.03 | +0.00 |
| ssp/internal/ssp/control | 24.19 → 53.92 | +29.73 | 24.19 → 85.23 | +61.04 |
| ssp/internal/ssp/dmp | 84.48 → 84.48 | +0.00 | 84.48 → 84.48 | +0.00 |
| ssp/internal/ssp/domain | 91.07 → 91.07 | +0.00 | 91.07 → 91.07 | +0.00 |
| ssp/internal/ssp/ledger | 27.87 → 27.87 | +0.00 | 77.79 → 77.79 | +0.00 |
| ssp/internal/ssp/limiter | 77.27 → 77.27 | +0.00 | 77.27 → 77.27 | +0.00 |
| ssp/internal/ssp/netguard | 62.86 → 62.86 | +0.00 | 62.86 → 62.86 | +0.00 |
| ssp/internal/ssp/noticeoutbox | 58.73 → 58.33 | -0.40 | 78.17 → 78.17 | +0.00 |
| ssp/internal/ssp/render | 78.03 → 78.03 | +0.00 | 78.03 → 78.03 | +0.00 |
| ssp/internal/ssp/runtime | 0.00 → 0.00 | +0.00 | 0.00 → 0.00 | +0.00 |
| ssp/internal/ssp/snapshot | 67.80 → 67.80 | +0.00 | 67.80 → 67.80 | +0.00 |
| ssp/internal/ssp/token | 75.44 → 75.44 | +0.00 | 75.44 → 75.44 | +0.00 |
| ssp/internal/ssp/valkey | 0.00 → 0.00 | +0.00 | 0.00 → 0.00 | +0.00 |

## 历史缺口与当时建议（截至 a2c6719）

1. SSP control 集成仅高出约 0.23 个百分点，后续补真实行锁超时、提交失败和恢复后重放。DSP lease 集成仅高于门槛约 0.17 个百分点，继续补真实存储故障和默认可执行的输入边界。Valkey LoadReservation 遇到空结果并伴随读取错误时会返回 ErrInvalidSettlement，可能遮蔽取消或连接故障，ValkeyReserver.Settle 直接透传此错误，调整前需评估通知重试语义。
2. DSP control 的 GetStatus 在查询失败时返回零值和 nil，可能误报积压已清空。getStatus 直接将结果交给 HTTP 响应，当前验收另查数据库确认交付。是否调整接口错误语义须独立评估。ClickHouse 分步写入中断用现有驱动接口注入故障，未新增生产抽象。
3. DSP control 与 DMP snapshot 的正常事务路径依赖真实存储，默认覆盖率仍低。下一轮优先可独立表达的权限、预算、输入校验、取消与协议行为。对真实存储特性保留集成验证，不能以重复模拟 SQL 的方式替代实际事务。
4. 下一批建议核对 DSP adapter/http（357/476）的授权、取消与通知重放，并单独评估 SSP 共享 nonce 存储故障时的防重放策略。场景 11 仍有偶发风险。在空间充足的独立机按指南用新标签、新卷和 --check-scenarios 重复冷启动，保留每次结果。对比 budget_probe 前后 wait/connect/write/read 的计数、耗时桶和超时增量，按 DSP 日志时间对齐容器 CPU 限流、Valkey 慢日志与宿主机调度延迟。若复现，在隔离副本对照预热连接，固定 8 并发、25 ms 和预算，区分排队与已写未读。适配器替换前后重复本轮契约。
