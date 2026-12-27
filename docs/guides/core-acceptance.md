# 核心业务与可移植性验收

基线为 fe81353。依据 [HLD](../design/HLD.md)、[质量指南](code-quality.md) 和 [首轮实测](../reviews/go-coverage-2026-12-27.md)。生产调用从 SSP 请求、DMP 门禁及解析、DSP 决策与预算预占，经过展示、应付、持久通知到 DSP 结算。管理发布、访问控制、撤回与恢复同样纳入验收。

## 固定口径

运行 `make coverage` 采集五模块默认测试。仅在独立测试库配置完整时运行 `make coverage-integration`，使用 CI 的 DSP/SSP MariaDB、DSP/DMP/SSP Valkey、DMP ClickHouse 测试变量，SSP 发布链需另设 SSP_VALKEY_TEST_ADDR、SSP_VALKEY_TEST_USER 和 SSP_VALKEY_TEST_PASSWORD。三服务含 integration 标签和 race，跳过即失败。两条命令分别加 `COVERAGE_FLAGS=--check` 可强制逐包 85%，报告模式保留所有低覆盖项。原始日志与 atomic profile 在命令输出的独立临时目录。按已执行语句数除以全部语句数，包内插桩，不合并两轮分子。无数据不能通过。不得以四舍五入、模块均值、跨包调用或浏览器断言替代包内结果。

固定清单见 [core-coverage.py](../../deployments/scripts/core-coverage.py) 的 CORE。新增关键包须同步登记。入口命令、配置、遥测及模拟工具仍计入全仓。下表规定更换环境或存储后也必须验证的行为。

| 链路 | 必须保持 | 迁移前后核对 |
|---|---|---|
| 身份、Console、HTTP 入口 | 租户隔离，签名、时效和权限，外发目标限制 | 同一语料的状态码、拒绝后无写入、敏感值不入日志 |
| SSP 竞价、渲染、限流 | 底价、超时、取消、令牌受众、并发上限 | 固定请求和时钟，核对赢家、价格、无填充原因 |
| DSP 决策、预测、租约 | 多范围预占原子性、整数精度、过期与回收 | 比对可用、冻结、支出、回执及重复请求结果 |
| 两侧账务、转化与通知 | 同事务入账与 outbox，重试不重复扣费，冲正有审计 | 按事件对账，模拟锁竞争、旧领取者回写、依赖中断后重启 |
| 管理面、素材、快照 | 草稿隔离、乐观锁、不可变文件、单调发布 | 旧版本冲突、故障后重放、摘要和服务版本一致 |
| DMP 定义、导入、解析、撤回、保留 | 伪名、门禁拒绝优先、封存与删除约束 | 批次及发布分步失败后重试，检查跨租户、撤回后查询和清理 |

现有 MariaDB 行锁、Valkey Lua、ClickHouse 多步追加和本地文件是具体依赖。保留现有适配器；若引入替代实现，在相同输入和故障点运行同一契约，验证后再切换。当前没有引入云 SDK 或变更部署协议。

## 真实服务场景

运行 `python3 console/scripts/run-e2e.py --label <唯一短名> --revision HEAD --output <仓库外新目录>`，使用独立卷及合成凭据。按下列固定场景 ID 去重，分母 16。至少 14 项有通过证据、全部已实现测试通过且所有标 ★ 项通过才达标。跳过、失败、仅替代 API、单元或包集成均不算真实场景通过。基线 696b036 的真实三条工作流证明 01–06，6/16（37.50%）。每次以新候选的证据重算。加 `--check-scenarios` 启用严格验收。只在独立测试环境运行，要求本机 28080–28084 空闲。脚本会暂停并恢复本轮新建的 DSP，在两个 DMP 租户写入同名资源，对新建的合成展示执行冲正。结果读取输出目录的 summary.json，budget 和 quarantine 记录场景 11、16。隔离处置只记录原因和时间，无独立操作者字段。passed 表示执行结果，仍需核对 scenarios.mandatory_missing。

场景 11 的 summary.json 中，budget_probe.statuses 记录并发结果，accounts 按采样顺序保存两范围的限额、支出、租出和 SQL 租约冻结量。并发返回后先记录再判断填充数。before、after 为 DSP 预算及 Valkey 累计指标，比较两次差值，不将并发累计耗时与单请求期限直接比较。SQL 租约冻结不能推算每笔 Valkey 预占。超时复核可在隔离测试库配置 DSP_MARIADB_TEST_DSN 和 DSP_VALKEY_TEST_* 后运行 `go test -race -tags integration -count=3 -v ./dsp/internal/dsp/lease -run '^(TestReserveScriptDeadline|TestRuntimeReserveLostReply)$'`，确认两个测试均执行且未跳过。

| ID | 可观察结果 | 验证方式 |
|---|---|---|
| 01 | SSP 草稿显式发布后真实 SDK 填充 | SSP |
| 02 ★ | 展示后两侧各一笔，事件、金额、币种一致 | SSP |
| 03 ★ | 账务 outbox 已交付，能从事件查看支出 | SSP |
| 04 | DSP 创建并发布 Campaign，管理页显示已发布 | DSP |
| 05 | DMP 建定义、导入校验并发布至当前服务 | DMP |
| 06 ★ | 撤回有回执并进入 denied | DMP |
| 07 ★ | 相同展示并发重放不重复入账 | SSP，两个并发重放 |
| 08 ★ | 无效展示令牌被拒绝且无账务变化 | SSP，无效令牌 |
| 09 ★ | 未授权管理写入被拒绝且资源不变 | DSP，直连无凭据写入 |
| 10 ★ | 版本不匹配的发布被拒绝且当前版本不变 | DSP，发布版本冲突 |
| 11 ★ | 并发请求耗尽预算后不超支，冻结量可核对 | 生命周期限额 25200 micros，剩 3 次时并发 8 次，重放展示并逐事件对账 |
| 12 ★ | 下游中断后恢复，持久通知重试只结算一次 | DSP 暂停期间 SSP 留下重试记录，恢复后交付 |
| 13 ★ | 冲正重放不多退，累计上限和审计一致 | 真实 SSP 和 DSP 财务 API |
| 14 ★ | 失效快照发布失败，原发布指针不变 | DMP 空批校验失败，当前发布指针不变 |
| 15 ★ | 跨租户查询与写入均隔离 | 两个 DMP 实例共用 ClickHouse，同名定义隔离 |
| 16 ★ | 回调冲突进入隔离，人工处理有审计 | 重放真实 outbox 回执并改变金额，验证拒绝未授权处置、管理员处置原因和时间、幂等及双侧账本 |
