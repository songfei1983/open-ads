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
