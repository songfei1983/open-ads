# 云与中间件迁移检查表

适用于 6c3fc5a 的生产代码。当前可以结束架构盘点，不能据此批准切流。尚未接入替代数据库、消息代理、对象存储或云平台，也未实测双运行、回切或目标环境性能。下列复选框是未来每次变更的放行条件。

[最近验收记录](../reviews/core-acceptance-2026-12-27.md#核心门禁收口2026-12-28c5d2cd8--57ff271) 的受测候选为 57ff271。固定核心包逐包 ≥85%，默认 40/40、集成 34/34，两个全量值分别为 81.52%、83.37%。集成 race 608 项无跳过。真实 E2E 16/16，含 13 项必测。下次替换沿用[固定口径与分链路契约](core-acceptance.md)，保留全部通过结果。

## 从入口判断替换范围

以下包名相对于各服务的 internal/服务名。先在使用方确认需要的操作，再在入口选择实现。相同协议、认证、网络和持久性条件都成立时可先试改配置。构造器能接收连接只说明可以换连接。

| 入口与调用链 | 已隔离的行为 | 更换实现时仍需处理 |
|---|---|---|
| [SSP](../../ssp/cmd/ssp/main.go) 和 [DSP](../../dsp/cmd/dsp/main.go) 用 go-sql-driver/mysql、database/sql 连接 MariaDB，分别组装 control.NewSQLStore、ledger.NewStore、noticeoutbox.NewStore 和 lease.NewSQLBudgetStore | [DSP HTTP](../../dsp/internal/dsp/adapter/http/server.go) 经 Decisioner、SettlementStore 调决策和结算，转化入口注入记录函数 | SSP SetLedger、SetNoticeOutbox 仍收具体 Store。两端发布依赖 SQL 行锁、版本、投影与 outbox 同事务。换方言须移植迁移脚本、隔离级别、唯一键和错误分类，不能只换驱动 |
| [DMP](../../dmp/cmd/dmp/main.go) 将 clickhouse-go/v2 的 Conn 传给 control、snapshot、revocation、internalapi 幂等存储 | [HandlerOptions](../../dmp/internal/dmp/internalapi/handler.go) 使用 SnapshotService、DenyGate、Revocations、RetentionService、IdempotencyStoreAPI，snapshot 通过 Definitions 读定义 | 启动、就绪检查和后台任务仍持有具体类型。需移植批写、排序选胜、追加可见性、删除确认和中断恢复，不能假定跨表提交 |
| 三服务各有 valkey.Client。DSP 经 NewValkeyBudgetAllocator → NewValkeyReserver，SSP 经 SetSharedValkey、刷新和心跳，DMP 经 [gate.New](../../dmp/internal/dmp/gate/gate.go) 和 retention.LockerValkey | 门禁私有 Do 接口和心跳命令函数可注入故障 | 公开装配仍用具体客户端。核对 RESP 类型、认证、取消后弃连接、多键脚本是否同槽、TTL、故障转移丢写和脚本整数范围。不得自动重发结果未知的写 |
| SSP [胜负发送器](../../ssp/internal/ssp/noticeoutbox/sender.go) 与 [计费发送器](../../ssp/internal/ssp/ledger/outbox.go) 领取 SQL 记录后发 HTTP | Queue、OutboxStore 隔离领取和回写 | 无独立消息代理可直接换地址。若引入代理，用提交后的 outbox 转发，保留事件 ID，下游幂等。代理确认不代表 DSP 已结算。发布清单的 outbox 另走 Valkey |
| DSP [NewFileStore](../../dsp/internal/dsp/assets/filesystem.go) 同时供管理与渲染，SSP NewReadStore 供渲染与[上传](../../ssp/internal/ssp/render/upload.go) | 可配根目录，DSP Open 返回流和长度 | 具体文件类型、os.Root、临时文件与重命名仍在。对象存储需分别适配条件创建、完整性校验和流式读取。[撤回日志](../../dmp/internal/dmp/revocation/journal.go) 另依赖 Flock、临时文件和原子替换，不可直接指向对象桶 |
| [Console](../../console/main.go) 的 NewServer 使用静态目录及三个 ADMIN_URL。三服务通过 [telemetry.Init](../../identity/telemetry/telemetry.go) 导出 OTLP/gRPC，HTTP 暴露 /metrics，日志用 slog | 上游地址、采集端、采样和日志收集可分开调整 | [部署配置](../../deployments/docker-compose.yml) 与 [观测配置](../../deployments/observability/) 仍需映射到目标网络、凭据、卷和探针。上述入口未绑定云厂商 SDK，不能推断托管服务已兼容 |

## 建议顺序与逐项停机条件

每次只换一个边界。迁云优先保留原引擎和协议。以下步骤可独立演练，尚未通过前保留原权威端。

1. [ ] **网络与观测**。先用合成租户验证 DNS、证书、时钟、密钥版本和出站白名单。穿过 Console 和三服务检查签名 Host、权限、Cookie 剥离、就绪探针、追踪关联、指标增量及日志脱敏。断开采集端检查请求与退出行为。证据缺失先恢复采集。
2. [ ] **不可变素材**。按租户和摘要复制，核对长度、实际字节、格式、尺寸、VAST 引用及缓存头。并发上传同摘要、中断后重试、损坏对象和跨租户访问均按[渲染及发布契约](core-acceptance.md#dsp-入口与-valkey-替换契约)验证。先影子读，再切读，最后切写。新写未补齐旧端前禁止回切旧读。
3. [ ] **可重建投影与心跳**。从已发布 SQL 投影重建，交错发布与刷新，核对同一版本对应同一摘要，损坏时保留上次有效清单。验证心跳 30 秒过期及索引残留。禁止将 nonce、租约、撤回键按普通缓存清空。
4. [ ] **通知**。先让影子消费者写隔离接收器。按[两种队列契约](core-acceptance.md#ssp-通知和应付账务替换验收)注入 204 后回写失败、429、403、领取过期与旧领取者回写。核对尝试次数、隔离和处置。胜负通知持久化失败会退到进程内发送，须模拟此时重启并统计丢失。切换前停旧发送器，核清在途和重试，禁止两端同时外发。
5. [ ] **DMP 数据与撤回**。依次核对[定义](core-acceptance.md#dmp-管理面存储替换验收)的意图、版本赢家和结果，[快照](core-acceptance.md#dmp-快照存储替换验收)的成员摘要、发布标记和封存状态，以及[撤回](core-acceptance.md#dmp-撤回日志与存储替换验收)的首次时间、密钥版本、清理与幂等记录。分别在定义已写、标记已写、日志已落盘后断开并恢复。按逻辑键比较，允许重复底行，禁止已完成状态倒退。旧日志写者关闭后才能接管，初始化仅用于新目录。门禁重建第二批失败不得发布 epoch，全部拒绝项可见后再开放查询。切换期间持续接收撤回并追平两端，无法保证时关闭相关查询。
6. [ ] **有状态 Valkey**。先独立验证限流与防重放，再分别演练 DMP 在途排空、保留锁和 DSP 双范围预占。冻结新准入，处理在途、未确认写及尚有效的令牌，迁移剩余 TTL 或等到安全过期。保持单一锁和额度分配方。丢回复后按请求核实结果，禁止重新发放同一余额。
7. [ ] **MariaDB 写入权最后迁移**。分服务演练[SSP 发布](core-acceptance.md#ssp-管理发布与存储替换验收)、[DSP 发布](core-acceptance.md#dsp-管理发布与存储替换验收)和[预算结算](core-acceptance.md#dsp-租约和支出替换验收)。锁等待、死锁、提交成功后断连均须查证。普通 DSP 活动同版再发可新增事件，视频同版冲突。展示、应付与可选计费 outbox 必须同成同败。核对 1062 重放查证、1305 过程缺失与 30001 业务错误的不同分支。冻结分配和回收后同步 SQL 租约与运行时预占，恢复前确认不存在第二个分配者。

## 双运行、对账和回滚

- [ ] 记录候选提交、配置版本、租户范围、负责人、可接受停写时间和恢复点。先还原一次备份。源端独写，记录一致快照位置及其后增量。没有可靠增量来源时安排停写全量校验。影子写只用隔离副本和合成凭据，关闭真实回调、定时清理和对外投递。
- [ ] 固定时钟、输入和请求 ID，按租户比较响应码、赢家、金额、拒绝原因及副作用。按相同截止位置逐事件核对两侧账、币种、冲正、回执、隔离与待发状态。日和生命周期分别核对限额、已支出、租出及租约冻结，另查逐笔预占。禁止用 SQL 冻结总量代替 Valkey 明细。未知提交、跨租户可见、撤回失效、重复计费或未解释差异任一出现即停止。
- [ ] 切换时暂停入口写入及相关后台写者，排空在途，记录末位点，追平并复核差异为零。隔离旧端写权限后才启用新端。仅在租户、共享键和队列可独立隔离时按租户灰度。留存脱敏差异表、位点、发送记录和放行人。
- [ ] **新端首写前**可撤销路由并恢复旧写者。**首写后**先停新写，反向补齐已确认变化、撤回、去重键和队列状态，逐项查证未知结果并重新对账，再移交写权。已发送通知不能撤销，禁止盲目重发或恢复旧备份覆盖新账。无法证明一致时保持受影响写入暂停，向前修复。

## 独立审批与验证设计

| 待定事项 | 建议与放行证据 |
|---|---|
| SSP 共享 nonce 故障 | 本机回退可能再次接受共享端已见值。建议敏感写入故障时拒绝，先审批可用性影响。双副本依次重放同一签名，覆盖共享端中断、恢复及 TTL 边界，记录业务调用次数 |
| DSP 全额冲正 | 当前累计上限先于幂等查询。建议锁定原单后先识别等价重放，再对新键检查上限。验证全额同键、同键异额、异键并发及审计失败，负分录只能生效一次 |
| DSP GetStatus | 版本或积压查询失败可返回零值和 nil。建议约定字段不可用标识及旧客户端兼容方式。分别中断两个查询及同时中断，对照直接查询和告警 |
| 25 ms 预占期限 | 维持期限。独立机多轮新卷冷启动，固定场景 11 的 8 并发，按单请求对齐等待、建连、写读、CPU 限流与慢日志，另做预热对照。保留失败轮，勿用累计时间推断单次超时 |
| 隔离处置操作者 | 当前原因和时间无法独立归人。先审批可信身份来源、保留期和历史空值。验证未授权拒绝、伪造字段无效、并发重复处置保留首次身份和时间、账目不变 |

## 候选复验

在仓库根使用已提交候选。先按[验收指南](core-acceptance.md)配置独立测试库和凭据，确认 28080–28084 空闲。下列命令验证现有栈。替代实现必须另接入相同场景，保存实际连接目标的脱敏证明，防止只测到旧服务。

```sh
set -eu
make coverage COVERAGE_FLAGS=--check
make coverage-integration COVERAGE_FLAGS=--check
make lint
for module in console identity ssp dsp dmp; do (cd "$module" && go vet ./...); done
make test
go test -race -tags integration -count=3 -v ./dsp/internal/dsp/lease -run '^(TestReserveScriptDeadline|TestRuntimeReserveLostReply)$'
evidence=$(mktemp -d /private/tmp/oa-migration.XXXXXXXX)
python3 console/scripts/run-e2e.py --label "mig$(date +%s)" --revision HEAD --output "$evidence/e2e" --check-scenarios
```

检查定向测试无跳过、双门禁 40/40 与 34/34、summary.json 中 16/16 且 scenarios.mandatory_missing 为空，复核场景 11 和 16 的账务证据。对受影响路径用相同负载比较吞吐、尾延迟和超时率，按事前批准的性能预算判断。30 分钟压测留独立机。归档证据后仅清理本轮独立资源。
