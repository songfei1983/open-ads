# Go 重构回归审查与修复记录 · 2026-12-27

审查分支 `refactor/go-lint-cleanup`，对照 `16683c2..836e4de`。工作树共 245 个 Go 文件，提交修改 162 个，增加 8,514 行，删除 6,054 行。下列行号均以 836e4de 为准。参见[执行手册](../guides/go-refactoring.md)。

## 全仓优先问题

| 编号 | 风险与触发条件 | 基线证据 | 决策 |
|---|---|---|---|
| R3-01 高 | SSP 原额 2,500，已冲 1,000，再加 MaxInt64 会回绕。全额冲正后重试先判超额，无法重放 | [原行锁与加法](../../ssp/internal/ssp/ledger/store.go#L307)、[幂等查询](../../ssp/internal/ssp/ledger/store.go#L320)，旧版 284–296 同序 | 已批准先重放、拒绝超额 |
| R3-02 高 | DSP 两个有效预留使用同一事件号和不同来源键。事件冲突只更新接收时间，组合哈希却可生成第二笔消耗 | [结算](../../dsp/internal/dsp/lease/sql_allocator.go#L617)、[事件主键](../../dsp/migrations/000001_init_dsp_schema.up.sql#L201)、[账本唯一键](../../dsp/migrations/000001_init_dsp_schema.up.sql#L222)，旧版 531、541 同逻辑 | 已批准跨预留冲突回滚并返回 409，合法重放仍成功 |
| R3-03 中高 | DMP 成功执行后响应写失败会跳过 Save，请求取消会影响保存。并发请求可同时未命中，表 TTL 24 小时短于契约 7 天 | [中间件](../../dmp/internal/dmp/internalapi/idempotency.go#L164)、[迁移](../../dmp/migrations/000007_dmp_idempotency.up.sql#L17)、[契约](../design/API.md#L101) | [详细方案](dmp-idempotency-plan-2026-12-27.md)待确认，保留现状 |

三项均存在于重构前。R3-02 的触发需要异常上游输入，未发现内置 SSP 正常重发会制造跨预留碰撞。

## 变更影响

- [SSP 回退通知](../../ssp/internal/ssp/adapter/http/server.go#L673)改用 WithoutCancel，启用追踪时可能增加 traceparent。每批并发限制仍不覆盖跨批积压。改变追踪头、丢弃或排队策略需另行确认。
- [DMP 就绪检查](../../dmp/internal/dmp/adapter/http/server.go#L269)在监听前启动，循环无退出条件。监听失败改为返回后，[清理函数](../../dmp/cmd/dmp/main.go#L195)可能在探针仍访问 ClickHouse 时关闭资源。
- DSP 事务拆分和 Valkey 连接移交未发现新增扣款顺序变化或已证实泄漏。Console HTTP transport 参数及 Identity 既有遥测入口保留，新增入口隔离无效父 span。DMP 鉴权、撤销和排序未发现新增偏差。初始化失败清理、错误日志和部分内部错误大小写有变化。

## 修复前验证

Go 1.27.5、golangci-lint 2.16.0、darwin/arm64。五模块 make lint、Console consoleui 和 DSP/DMP integration 标签 lint 均为零，go vet、默认 race -count=1、consoleui race、diff --check 通过。默认 44 包通过、9 包无测试，54 条 SKIP 含子测试。MariaDB、ClickHouse、Valkey 和 Jaeger 场景未覆盖完整。带标签的两个包也有跳过。

默认覆盖 5,646 / 14,615 条语句（38.6%）。DSP decision 87.6%、lease 14.9%、settleTx 0%，SSP auction 83.0%、ledger 14.2%、noticeoutbox 39.1%、control 24.2%、dispatchNotices 30.8%，DMP internalapi 66.0%，Identity RecordBrowserSpanContext 94.1%。覆盖率按语句加权。

## 性能与回归验证

Apple M4，两个提交独立目录交替运行，-cpu=4 -benchmem -benchtime=200ms，各 4 次取中位数。耗时单位 ns/op，短测波动不代表稳定收益。

| 基准 | 16683c2 | 836e4de |
|---|---:|---:|
| SSP CallBidderDecode | 7199 | 6597 |
| DSP scan 100 / 1000 / 10000 | 2607 / 39323 / 460890 | 2563 / 38487 / 459485 |
| DSP index 100 / 1000 / 10000 | 324 / 660 / 572 | 310 / 636 / 598 |

ShadowBid 追加 400ms 各 6 次，开启时 7142 → 7264，关闭时 8346 → 7130，波动较大。DMP 基线缺 ClickHouse 未测，Console、Identity 无现成基准。

### DSP 召回分配

[postings](../../dsp/internal/dsp/snapshot/index.go#L96) 提取后切片逃逸。三个规模各增加 24 B 和 1 次分配。先运行 [TestRecallMissAllocations](../../dsp/internal/dsp/snapshot/index_test.go)，空索引未命中分配 2 次，要求 0 次。改用调用方局部数组，较大分段集合按需扩容，测试连续 3 次通过。索引 100 档从 1504 B / 8 次降至 1432 B / 6 次，1000 与 10000 档从 2880 B / 12 次降至 2808 B / 10 次。五模块和三组标签 lint、全仓 vet、默认及 consoleui race、diff --check 均通过。

### R3-01 · SSP 冲正

隔离 MariaDB 13.1 先运行新增用例。旧版已冲 1000 后仍写入 MaxInt64，出现 3 行账本而非 2 行。并发全额冲正第二次报超额，HTTP 补足尾款再重放从 201 变为 422。审计写入错误 1406 的回滚与重试在旧版已经通过。

保留 ReadCommitted 和原行 FOR UPDATE，先查幂等键，仅新请求检查累计值和剩余额度。修复后 ledger 包 20 个测试通过、零跳过，并发全额重放额外运行 10 次通过。五模块与特殊标签 lint、vet、默认 race、consoleui race 和 diff --check 通过。隔离服务扩展验收执行三模块 integration race，38 包通过，DSP cmd 的 TestDatabaseParametersPreserveValuesWithoutPerCallPrepare 在第 49 行失败。保留原断言，单独追踪。

### 扩展验收发现 · DSP 数据库连接

使用独立 Compose 项目和全新数据卷，MariaDB 13.1、ClickHouse 26.9、Valkey 9.2 仅映射回环高端口。原提交 836e4de 对同一隔离 MariaDB 13.1.2 也触发 [连接断言](../../dsp/cmd/dsp/database_integration_test.go#L49)。client、connection、results 均为 utf8mb4，实际会话排序为 utf8mb4_uca1400_ai_ci，与 [openDatabase](../../dsp/cmd/dsp/main.go#L155) 配置的 utf8mb4_general_ci 不符。只读对照连接显式指定 charset=utf8mb4 后符合预期。每个新连接会增加一次初始化命令，并可能影响使用会话默认排序的比较，需独立确认。

### R3-02 · DSP 账本冲突

隔离 MariaDB 下，[双实例测试](../../dsp/internal/dsp/lease/runtime_grants_integration_test.go#L187)让不同预留共用事件号。旧版不同来源键两笔均成功，相同来源键则返回原始 1062。修复后，收据冲突先回滚并释放连接，再查询是否为合法重放。计费事件使用普通 INSERT，由已有唯一约束裁决，重复键返回 ErrReservationConflict，其他数据库错误保持原传播方式。未改变同预留缓存判定，没有增加正常结算查询。

日预算、终身预算两范围同时校验，断言两条收据、一条投递、一笔消耗、剩余租约与账户金额一致，胜方重放成功，败方重试仍冲突。并发场景 -race -count=5 通过。[HTTP 测试](../../dsp/internal/dsp/adapter/http/server_test.go#L380)验证冲突 409、存储超时 500。全仓五模块与标签 lint、vet、默认 race、consoleui race 和 diff --check 通过。三模块隔离 integration race 38 包通过，唯一失败仍为上述独立排序规则断言。

隔离服务下单独采集资金包覆盖率，DSP lease 71.2%、settleTx 94.1%、recordReceipt 100%、recordBillable 80.6%，SSP ledger 75.5%、AppendPayableReversal 81.8%、applyReversal 75.9%。该口径包含真实数据库测试，不能将与默认基线的差值全部归因于新增用例。

### DMP 就绪探针退出

[回归测试](../../dmp/internal/dmp/adapter/http/server_test.go#L230)以 channel 同步探针启动。监听失败和正常停机在旧版均出现服务已返回但探针仍运行。[修复](../../dmp/internal/dmp/adapter/http/server.go#L281)在服务退出时取消探针并等待完成，停止后忽略迟到的成功报告。等待受调用方期限和 3 秒上限限制。若依赖忽略取消并超过期限，仍可能有未完成的调用，无法强制终止。正常、监听失败、忽略取消场景共重复 25 轮 race 通过。

### 初轮验收（排序规则修复前）

每项修复后单独执行 make lint、三组特殊标签 lint、五模块 go vet、go test -race -count=1、consoleui race 及 git diff --check，均通过。最终默认 race 为 44 包通过、9 包无测试，Jaeger 未接入。补跑隔离环境下的 go test -race -count=1 -tags=integration ./dmp/... ./dsp/... ./ssp/...，38 包通过、1 包失败，未见 SKIP。唯一失败为 DSP 连接排序规则，未放宽测试。修改过的 Go 文件 gofmt -l 无输出。

R3-03、连接排序规则、SSP 回退通知追踪及背压策略均未变更。未修改 CI、lint 配置、依赖或部署文件。

## 后续修复 · DSP 会话字符集

确认后先增强 [数据库回归测试](../../dsp/cmd/dsp/database_integration_test.go#L66)，同时持有两条物理连接。旧版两条连接均报告 utf8mb4_uca1400_ai_ci，三个字符集变量均为 utf8mb4。随后在 [openDatabase](../../dsp/cmd/dsp/main.go#L158) 使用驱动的 mysql.Charset 显式设置 utf8mb4 和 utf8mb4_general_ci。每次新建连接执行初始化，保留插值和连接池配置。依赖会话默认排序的比较可能变化。

两条连接均满足原断言，DEFAULT 与 NO_BACKSLASH_ESCAPES 参数保真及无额外逐次预处理检查连续 3 轮集成 race 通过。五模块 lint、三组标签 lint、全仓 vet、默认 race（44 包）、consoleui race 和 diff --check 通过。三模块隔离 integration race 39 包通过，零跳过。此前记录的排序规则失败已解决。

## R3-03 第一阶段 · 保存与回包

先用 [断连、存储错误和虚拟时钟用例](../../dmp/internal/dmp/internalapi/idempotency_response_test.go) 复现旧版未保存、错误返回 202、日志包含原始错误及保存无独立期限。随后将带键的成功响应改为先保存再写响应头和正文。业务仍用请求上下文，已成功结果使用独立的 2 秒保存期限。失败返回 503 idempotency_unavailable，不发送成功响应头。错误日志保留请求号、阶段及错误类型。跨租户和撤权后的重放被拒绝，原始请求哈希、冲突错误码、非 2xx 和无键路径不变。

五模块与三组标签 lint、vet、默认 race（44 包）、consoleui race、diff --check、隔离 integration race（39 包，无跳过）通过。保存失败时业务操作可能已生效，重试前需核对状态。并发首次请求和业务成功后进程崩溃的重复执行风险仍在。

## R3-03 第一阶段 · ClickHouse 保留期

[保留期测试](../../dmp/internal/dmp/internalapi/idempotency_store_test.go)先复制已部署表结构至随机测试表。旧规则的有效偏移为 86400 秒，强制清理后 25 小时和 167 小时的记录均丢失。新增 [000008 上行](../../dmp/migrations/000008_dmp_idempotency_retention.up.sql) 将偏移设为 604801 秒，以覆盖 recorded_at 毫秒转整秒的截断。保留已发布的 000007。测试验证 .999 秒边界、25 小时及 167 小时记录保留、8 天记录清除。实际删除由后台合并异步执行。

- 已有隔离卷升级前后 3 行记录的校验和一致，已有 3 个数据分片的过期偏移均为 604801 秒。
- 独立空卷按 Compose 顺序初始化后，保留期及读写重放测试通过。仅在此临时卷验证下行恢复 24 小时、重新升级恢复 604801 秒。
- make migration-check、五模块及三组标签 lint、全仓 vet、默认 race（44 包）、consoleui race、diff --check 通过。隔离 MariaDB、ClickHouse 和 Valkey 的三模块 integration race 共 39 包通过，零跳过。默认 race 另有 60 条跳过记录（含子测试），未接入 Jaeger。
- [已有部署升级说明](../guides/local-development.md#dmp-幂等记录保留期升级)。仅测试卷执行迁移，已有非测试卷需单独升级。旧规则已删除的记录无法恢复。第二阶段的持久占位与恢复尚未实施。

## 共享资源压测排查 · 26d0540

原始证据位于本机 `/private/tmp/openads-cap.Az773Lmx/{hostsmoke,ten}/`，时间均为 UTC。原容器已停，未重启。两轮均为 release / strict。20 秒 hostsmoke 仅预热失败（SSP 记录 7 次 DSP 超时）。ten 预热已有 15 次超时。正式窗口 02:05:16–02:15:16，300 QPS，180,000 请求，178,382 接受，1,618 No Fill，操作 P99 581.99 ms，严格门禁失败。

### 账本与排空

- 正式窗口两侧从 35,998 增至 214,380 笔，均增加 749,204,400 micros（178,382 × 4,200）。日预算及总预算 spent 各为 900,396,000 micros。相对严格目标各少 1,618 笔。未降低门槛。
- 停机副本全库按二进制 source_event_id 汇总两侧金额，唯一净差为 02:03:06.831300 的 DSP 单边 4,200 micros，与 report.json 的跨副本检查 spent_delta=1 吻合。全库 SSP 214,382 笔、DSP 214,383 笔，包含独立测试数据。
- shared-capacity.py 的 drain 只等待计费 pending，all_notices_delivered 只比较失败计数。计费 pending 峰值至少 1,901，最终为零。通知末次指标 pending 272,470、最老 474.652 秒。停机库通知 delivered 144,473、pending 281,432，两个采样时点不可混用。

### 两条故障路径

1. 首分钟已有 761 次 No Fill。02:05:30、02:06:14、02:13:48、02:14:46 均出现 Valkey 预算预留失败、DSP 超时和随后成片的 No Fill。正式窗口 SSP 超时 296 次，QPS 限制为零，两端决策增量 178,524 / 178,189。1,312 次 No Fill 的 auction duration_ms 为 0。与 auction/engine.go 的 circuit_open 快速返回及默认连续 5 次失败、冷却 1 秒吻合。缺少独立熔断计数，无法精确归因。首次突发早于持续通知积压，现有采样无法区分 Valkey 服务延迟、网络和调度停顿。
2. 02:06:18 至 02:07:18 通知 pending 从 56 增至 20,976，随后持续增长。02:12:00 起 server.go 的 500 ms 入队路径出现 1,190 次失败并回退到进程内发送。auction/notices.go 记录 15 次最终 deadline_exceeded，对应 ID 在停机通知表均无记录，不能确认接收端是否执行。入队日志未保留具体 SQL 错误。InnoDB 全局行锁累计等待从 10,110 增至 305,184 ms，无法全部归到通知表。

### 隔离验证

在无网络 MariaDB 13.1 停机数据副本、512 MiB 缓冲池、READ COMMITTED 下，对 noticeoutbox/store.go 的 selectDue 执行 ANALYZE，使用当前时间、LIMIT 32 和 FOR UPDATE SKIP LOCKED，最后回滚。原查询按租户扫 PRIMARY 并 filesort，Handler_read_next 增加 425,905，耗时 4,931.976 ms。单独查询 pending 和 sending 均走 idx_notice_outbox_due，分别为 0.714 和 0.095 ms。副本没有 sending 行，对照在同一事务内紧随原查询执行，只证明扫描差异，不能外推并发吞吐。

下一步先验证按状态有序领取并全局归并时的公平性、过期租约恢复及多消费者锁竞争。另补熔断计数和 Valkey 分段耗时，再做短窗口对照。未执行 30 分钟压测。

### 通知领取修复与短窗口对照

[领取查询](../../ssp/internal/ssp/noticeoutbox/store.go) 在同一 READ COMMITTED 事务中分别锁定 pending、sending 的到期候选，每路按 next_attempt_at、notice_id 取至多一个批次，UNION ALL 后由 MariaDB 按相同排序规则取全局前 N 条。未入选的候选仅在事务结束前短暂占锁，最多额外一个批次。保留 SKIP LOCKED、租约及 attempt_count 条件，无需迁移。

证据保存在本机 `/private/tmp/openads-compare.uZmbjeRZ/`。plan.txt 为停机副本 LIMIT 32 对照。原查询 PRIMARY 扫描并排序，Handler_read_next 增量 425,905，6,841.920 ms。新查询两路走 idx_notice_outbox_due，增量 31，8.298 ms。对照顺序为旧后新，存在缓存影响。该副本无 sending 行，混合状态由集成测试单独覆盖。

基线 26d0540 与本地隔离快照 f82854b 均使用同一套宿主机挂载、独立网络、每实例通知路由、5 秒预热与 20 秒 strict / release 300 QPS。快照来自基线源码树加 candidate.patch，未改工作分支历史。结果见 base、fix 下的 capacity-report.json 和 report.json。

| 版本 | 接受 | 操作 P99 | DSP 超时 | 通知成功增量 | 末次通知 pending | 严格门禁 |
|---|---:|---:|---:|---:|---:|---|
| 基线 | 6,000 | 32.86 ms | 0 | 12,000 | 0 | 通过 |
| 修复 | 6,000 | 21.97 ms | 0 | 12,000 | 0 | 通过 |

两轮账本各侧均新增 6,000 笔、25,200,000 micros。候选熔断跳过 0，DSP A/B 的 Valkey read 均值为 0.149 / 0.148 ms，各阶段无失败。单次短测无法确认 P99 改善幅度或长时间稳态。指标口径见[共享压测说明](../../deployments/scripts/shared-capacity.md#dsp-熔断与-valkey-分段)。

[MariaDB 集成测试](../../ssp/internal/ssp/noticeoutbox/store_integration_test.go) 在隔离副本连续 10 次通过，包含双状态同时间排序、未提交事务锁跳过、过期边界、迟到确认、四消费者并发领取 64 条无重复遗漏。parallel.log 保存结果。相对候选追加的仅为并发测试，见 tested.patch。六个相关包的 race 通过，数据库集成另用 Linux 测试二进制执行。

### 故障注入诊断（不计入正常对照）

使用同一候选、同一严格配置和独立实例。暂停确认后等待 100 ms 再发出恢复指令，实际停顿包含容器控制开销，事件见各自的 *-event.log。

- probe 单独暂停 Valkey。两 DSP 各有 39 次决策超时，78 条预算预留失败日志。39 次 No Fill 的竞价耗时为 25–28 ms，与 25 ms 预算操作时限吻合。SSP 超时和熔断跳过均为 0。Valkey 客户端 wait / connect / write / read 的超时增量合计分别为 91 / 8 / 0 / 17，覆盖所有共享命令。连接失效后等待冷连接许可会扩大影响。严格门禁失败，已接受的 5,961 笔两侧金额一致。
- breaker 同时暂停两 DSP。36 次 SSP 端点超时对应 18 次耗时 50–51 ms 的 No Fill。624 次熔断跳过对应 312 次耗时 0 ms 的 No Fill，两 DSP 各收到 5,688 次决策。共 330 次 No Fill，严格门禁失败。已接受的 5,670 笔两侧金额一致，Valkey 各阶段无超时。

两组注入分别验证了预算预留超时和双端熔断放大路径。后者能复现旧日志中的 0 ms 密集失败，但旧窗口缺少跳过计数，无法追溯全部 1,618 次失败或认定最初停顿来自哪个共享资源。后续自然负载应同时对齐熔断、预算预留、Valkey 各阶段与容器调度延迟。未调整任何超时、冷却或验收阈值。

### 修复后 10 分钟严格复测 · f82854b

2026-12-27，沿用上述本地隔离候选与宿主机挂载，新建独立环境，无故障注入。Docker 可用 8 CPU、约 7.72 GiB 内存。证据在 `/private/tmp/openads-compare.uZmbjeRZ/ten/`，上级目录保存 ten-checksums.txt、ten-summary.txt、ten-diagnostic.sql 和 ten-stats.txt。

- strict / release 300 QPS，预热 120 秒和计量 600 秒均通过，恢复检查通过。180,000 次全部接受，操作 P95 8.32 ms、P99 17.29 ms，最差分钟 P99 22.76 ms。两 DSP 各决策 180,000 次，No Fill、SSP 超时、熔断跳过、Valkey 各段失败均为零。两端 read 均值 0.123 / 0.122 ms。
- SSP 应付与 DSP 支出各增 180,000 笔、756,000,000 micros。计费 pending 采样峰值 18，最终为零，无隔离或预算异常。
- 通知未达到稳态。第 120 / 300 / 600 秒采样待发 2,030 / 42,300 / 210,460 条。metrics_after 待发 212,178 条，最老 359.008 秒，发送成功增量 147,854，失败零。采样非原子，停机库实数为已送 220,308、待发 211,698，共 432,006 条（含预热与准备）。当前门禁只检查通知失败增量，不保证排空。
- [发送循环](../../ssp/internal/ssp/noticeoutbox/sender.go) 每批最多 32 条，完成后同步调用 [Stats](../../ssp/internal/ssp/noticeoutbox/store.go)。隔离停机副本 MariaDB 13.1、512 MiB 缓冲池，交替 ANALYZE 四轮。统计每次扫该租户全部 432,006 行，耗时 4.65–5.97 秒。领取 SELECT 走到期索引，耗时 10.98–12.23 ms。副本耗时不能直接代替在线分段耗时。按 600 条/秒，单发送循环每满批总预算仅 53.3 ms。
- 下一步将统计移出逐批发送路径，限制刷新频率并验证指标新鲜度，补充通知积压与排空检查。此次未调整验收条件。单轮结果不足以判定 Mac mini 的硬件极限。

### SSP 通知统计解耦复测 · 2026-12-27 · 未通过

分支 refactor/go-lint-cleanup，基线 26d0540。隔离快照 542d1555，证据在 /private/tmp/notice.lRbhjkMc/，含 src、release、harness、verified、db.log、smoke、ten、summary.txt、checksums.txt 和 replay.txt。沿用前轮 Docker 宿主挂载、独立网段和备用端口。short 因旧网段冲突未启动负载，换网段后使用 smoke。无故障注入。

- 新回归测试在旧 Drain 上失败。候选由 Run 独占统计循环，单次限时 10 秒，结束后间隔 10 秒，退出时取消并等待。查询失败保留上次成功值，暴露年龄和错误计数。未调整发送批次、租约、重试、资金或超时契约。六个相关包 race、vet、lint 通过（SSP 命令包无测试），MariaDB 13.1 三项集成测试带 race 连续三轮通过。验收脚本 21 项单测通过。
- 20 秒 strict 300 QPS 同规格历史对照 fix 与 smoke 均接受 6,000 次，操作 P99 分别为 21.97 和 11.69 ms。smoke 两侧各增 25,200,000 micros，库内交付增量 12,000，待发峰值 18，最老 0.0261 秒，0.186 秒排空，恢复检查通过。单轮差值不能归因于某项变更。
- 120 秒预热通过。600 秒 strict 300 QPS 接受 179,922 次，No Fill 78 次，操作 P95 / P99 为 45.81 / 595.12 ms，最差分钟 P99 960.38 ms。SSP 调 DSP 超时 141 次，熔断跳过 47 次。两 DSP 决策超时 15 / 22 次。应付和支出各增 179,922 笔、755,672,400 micros，符合已接受量，未达到严格目标。计费待发峰值 403，无隔离、下溢或预算错误。
- 61 次采样无采集错误。通知库内待发峰值 1,551，最老 3.3356 秒，指标最大年龄 24.114 秒，刷新错误零。最终约 0.199 秒确认两队列清空，通知终态失败零。通知尝试失败 64 次、重试 618 次，成功计数增 359,777。库内 delivered 从 72,006 增至 429,397，增量 357,391，低于严格目标 360,000。services.log 记录 1,193 次入库失败转进程内发送，涉及 2,386 条，恰等于成功计数与库内交付增量之差。汇总相等不能证明逐条无重漏。原始 notices_drained 同时检查排空与数量，复测后拆开回放，排空通过，durable_notice_count 和原有通知失败门槛未通过。完整失败项见 ten/capacity-report.json。严格门禁失败，未进入恢复阶段，未提交。
- 第 450 秒首次捕获组件异常，ten/database-diagnostic.txt 同时可见通知 Stats 查询，之前 54 秒 InnoDB 平均每秒读 2,819 次。仅有时间相关性。下一步在停机副本对照按状态索引聚合与现有全租户扫描，分别记录扫描行数、耗时和物理读。补充入库耗时与回退原因分类，核对 500 ms 入库时限、连接池和存储等待，再做隔离短测。保留现有 strict、持久化交付和资金检查。

### 通知 Stats 读放大与入库回退定位 · 2026-12-27

证据目录 `/private/tmp/notice.lRbhjkMc/rootcause/`。确认上一轮 ten 的 MariaDB 容器停止后克隆数据目录，副本无网络，MariaDB 13.1，缓冲池 512 MiB。仅在副本将部分行置为 pending 1,500、sending 32、failed 2。每种状态先比较结果，再交替 ANALYZE 三轮。bench.sql、bench.log、table.txt 记录原始计划、耗时和计数差。扫描数取 Handler_read_next 差值，与实际计划 r_rows 一致。物理读取实例级 Innodb_buffer_pool_reads 差值，表示缓冲池未命中的页读，宿主缓存可能命中。

| 数据与查询 | 扫描行数 | 耗时 ms | 物理读页 |
| --- | ---: | ---: | ---: |
| 排空，原查询 | 429,397 | 4,613–4,776 | 37,746 |
| 排空，状态索引 | 0 | 0.171–0.219 | 0 |
| 混合，原查询 | 429,397 | 4,645–4,795 | 37,516–37,517 |
| 混合，状态索引 | 1,534 | 2.823–3.213 | 61 |

旧计划走 PRIMARY 的租户前缀。新计划走 idx_notice_outbox_due 的 tenant_id、status 范围，过滤掉已交付历史，保留原 CASE 聚合。排空均为 0 / 0 / NULL，混合均为 1,532 / 2 / 2026-12-27 11:14:41.277981（待发、失败、最老创建时间）。混合行在副本中集中分布，线上离散行读页数可能更高。新查询开销仍随未交付及终态失败行数增长。

**入库证据**　旧实例 11:24:03–11:26:30 UTC 共 1,193 次回退。首次回退时全库已记录的最长行锁等待为 297 ms，第 490 秒增至 853 ms，最终 1,110 ms，见 events.txt。第 450 秒诊断中有 Stats 在执行，之前 54 秒全库平均读 2,819 次/秒。旧日志仅标记 enqueue，无逐次耗时、驱动错误或 SSP 池等待值。无法将 1,193 次全部归因于 500 ms 截止、锁、连接池或物理读。

**隔离复现**　probe.log 使用原 Enqueue、16 个最大连接、8 个空闲连接及 500 ms 期限，三轮正常双条入库为 2.68–5.70 ms。占满 16 个连接时 begin 超时，耗时 501–502 ms，池等待计数每次加一、等待约 501–502 ms。另一事务锁住相同键时 insert 超时，耗时 501–502 ms，池等待增量为零。此实验只验证两种机制。新失败日志按 begin / insert / commit / validation 记录阶段、elapsed_us、deadline_exceeded、池占用和累计等待量。begin 包含取连接和开启事务，池计数为进程级，insert 也可能包含网络或存储等待。未改时限、池大小、事务、回退策略、租约、重试或资金路径。

**验证**　新增 MariaDB 回归先在旧实现读 263 行失败，修复后统计、连接池超时、领取顺序、并发和生命周期五项带 race 连续三轮通过。通知、HTTP、指标和 SSP 命令包 race / vet / lint 通过，命令包无测试。详见 red2.log、green.log、go.log。

**20 秒对照与交接**　隔离候选 d232637b 与上轮 smoke 同为 strict 300 QPS、预热 5 秒。均接受 6,000 次且恢复通过，操作 P99 为 11.79 / 11.69 ms（本次 / 上次）。本次待发峰值 24，最老 0.0326 秒，0.192 秒确认排空，持久化交付增量 12,000。服务日志入库回退为零，通知失败、重试、DSP 超时和熔断跳过均为零。应付和支出各增 6,000 笔、25,200,000 micros。详见 short-summary.txt、smoke/、checksums.txt。小库短测不能验证第 440 秒后出现的问题。当前 refactor/go-lint-cleanup、HEAD 26d0540，工作区保留未提交改动。后续若决定复测，沿用 strict 300 QPS 原门槛，先对齐回退阶段、截止标志、连接池等待增量和物理读，再判断是否需要进一步处理。未进行新的长测。

### 状态索引修复后 10 分钟严格复测 · d232637b

本地隔离候选基于 26d0540。四个镜像 revision、候选改动源码、统计测试及压测脚本与本轮核对一致。沿用上轮宿主挂载和备用端口，首次建网与 smoke 冲突，未发压。仅在临时启动脚本将网段换成 10.235.180.0/24 和 10.235.181.0/24。未改门槛或 500 ms 时限，未运行 30 分钟测试。

- release / strict 300 QPS，预热 120 秒接受 36,000 次。计量 600 秒接受 180,000 次，No Fill 为零。操作 P95 / P99 为 12.20 / 26.99 ms，最差分钟 P99 为 32.02 ms。全部检查、独立恢复、反向拒绝检查和日志采集通过。
- 应付与支出各增 180,000 笔、756,000,000 micros，预算检查通过。61 个样本无采集错误。计费待发峰值 13，通知待发峰值 47，最老 0.0965 秒，统计最大年龄 1.444 秒，刷新错误零。两队列在 0.233 秒内确认排空，通知终态失败零。成功发送 360,000 条，库内 delivered 从 72,006 增至 432,006，失败、重试、入库回退均为零。
- 两 DSP 各决策 180,000 次，决策超时、SSP 调用超时和熔断跳过均为零。Valkey read 均值 A / B 为 114.41 / 113.32 微秒。12:20:01–12:20:11 UTC 间 B 的 read 失败和超时各增一（超时计入失败），其余阶段无失败。同期服务日志无对应错误，无法定位具体命令。该分段指标未单独设为 strict 否决项。
- 每约 10 秒采集实例级 InnoDB 计数。12:19:25–12:19:35 UTC（约第 444–454 秒）物理读从 120,360 增至 126,369 页，约 596 页/秒。12:20:05–12:20:15 增 6,139 页。12:21:56 已达 219,618 页，停流后继续上升，含边界查询和恢复工作，不计为稳态。全程采样最长行锁等待 109 ms。无回退事件可按 begin / insert / commit 分组，未获得失败日志中的池等待增量，不能推断池等待为零或据此确定上轮全部回退的原因。

本机证据在 /private/tmp/notice.lRbhjkMc/rootcause/ 下的 ten/、ten-summary.txt、ten-detail.txt、db-status.tsv、ten-checksums.txt 和 project-*.log。五模块 make lint、go vet、默认 race（44 个有测试的包）、脚本 21 项单测和 diff --check 通过。复用同一候选 green.log 中五项 MariaDB 13.1 集成 race 各三轮通过的证据。本轮仅为本地复测，正式发布仍需通过发布门禁。

### 696b036 最终功能回归

测试提交 696b03622d9821000a04efe1ced65e6f5fb2df9b。独立 Docker 项目和新数据卷，使用本机已有镜像。原始证据位于本机 /private/tmp/reg696.nCihVgp6/，checksums.txt 校验通过。测试服务已停止。

| 门禁 | 结果 | 证据 |
| --- | --- | --- |
| 真实服务 E2E | 3/3，未替换 API。SSP 应付和 DSP 支出各增 1 笔，金额 4,200 micros USD，Outbox 已交付 | real/summary.json、real/execution.log |
| Console 构建与前端 | 生产及设计构建成功，Vitest 9 文件 37/37，Node 16/16 | ui/execution.log、ui/unit-tests.tap |
| 浏览器交互与截图 | 使用替代 API，88/88，未更新截图基线 | ui/summary.json、ui/ui-report.json |
| 三模块 integration race | MariaDB 13.1、ClickHouse 26.9、Valkey 9.2，39 包通过，379 项顶层测试，零跳过，另 7 包无测试 | integration.log |
| consoleui race | 1 包 14 项顶层测试，零跳过 | console-race.log |
| Jaeger 实际导出 | TestJaegerExport 1/1，经过项目 Collector 配置，按 Trace ID 回查成功 | trace.log |
| 特殊标签 lint 与迁移 | Console consoleui、DSP/DMP integration 三组均 0 问题，make migration-check 通过 | 三份 *-lint.log、migration.log |

本次补测零失败、零跳过。复用上一节同源码候选的五模块 lint、vet、默认 race（44 包通过、9 包无测试）、21 项压测脚本测试和 strict 10 分钟报告。默认 race 原日志未启用详细输出，不能据此统计跳过数。数据库与 Jaeger 以本节显式配置后的结果为准。未重复长测。独立服务器上的正式 30 分钟发布压测尚未执行。
