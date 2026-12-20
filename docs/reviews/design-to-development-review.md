# Open Ads 从设计到开发的项目审查

审查日期 2026-11-23。代码基线为 `main` 的 `e8929ae`。面向产品、研发、测试、运维和财务评审。范围涵盖 HLD、LLD、API、Iteration 0–6 交付记录、Iteration 7 准出计划，以及关键实现、测试、CI 和部署配置。

> 本文回顾 I0～I6。此后 I7～I10 已有独立[实施和验收记录](../plan/README.md)。当前能力请看[文档首页](../README.md)。

## 结论与发布判断

当前版本可以进入 **Iteration 7 沙箱发布候选验证**。SSP 和 DSP 已具备从广告请求、竞价和素材渲染到曝光计费、双方分录及冲正的完整实现路径，DMP 具备受众解析、撤回门禁、物理清除和恢复工具。正式签发 Sandbox RC 前，应以同一提交在明确的拓扑下集成验证。生产接入、真实资金结算和多币种均超出本次评审的发布边界。

优先处理三个会改变准出判断的问题：在超时和重投条件下保护账务状态，在撤回持久化与缓存恢复之间保住拒绝事实，并证明目标部署的管理访问隔离。随后补齐有数据升级、跨服务契约和压测证据。

## 设计到实现的对照

| 领域 | 设计与落地 | 发布需补的证据 |
| --- | --- | --- |
| 产品与计划 | HLD、LLD、API、开发计划以供给、需求、数据平台拆分职责。Iteration 0–6 有分阶段决策与验收，Iteration 7 明确列出系统准出项。 | 在同一发布清单区分决策已定、实现已合并、环境已验、风险已接受。 |
| SSP 投放 | SDK 和 OpenRTB 入口进入拍卖，读取发布配置，调用下游 bidder，返回可渲染素材。SDK 与 Supply 曝光入口归一到账本。胜负通知和曝光计费承担不同职责。 | 在 CI 内覆盖 no-bid、下游超时、重复曝光、素材不可用以及发布回滚，用同一事件串起请求和对账。 |
| DSP 决策 | 管理面维护 advertiser、campaign、line item 和 creative。已发布快照供决策热路径读取，Valkey 管理预算租约，MariaDB 持久化多 scope 结算和支出账。 | 在多实例、Valkey 重启、租约过期和重放场景下量化预算偏差，并验证服务恢复后还能对账。 |
| DMP 数据与隐私 | ClickHouse 承载快照、事件和撤回记录。Valkey gate 执行在线准入和返回前复核。留存 worker 执行清除，配置与脚本覆盖恢复与备份到期操作。 | 用实际依赖验证重启、多副本、部分失败和恢复中的行为，分别记录在线拒绝、物理删除和备份到期。 |
| 账务 | SSP 事务同时写曝光事实、应付和 outbox。DSP 以结算约束处理重试与终态互斥。双方使用整数 micros 并通过追加分录冲正，审计与冲正同事务。 | 建立跨服务对账和差异队列，并验证 DSP 已提交但 SSP 未收到确认、过期隔离、分录冲正和恢复。 |
| Console 与运维 | Console 代理三套管理 API，Compose 启用开发镜像并绑定本机端口。三个业务服务具备健康、就绪和指标接口，仓库已有告警与 Dashboard 配置。 | 对 RC 管理入口明确认证与权限边界，验证监控实际采集、告警路由、操作手册和升级路径。 |

依据：[HLD](../design/HLD.md) · [LLD](../design/LLD.md) · [API](../design/API.md) · [首期开发计划](../plan/implementation-plan.md) · [Iteration 6](../plan/iteration-6/baseline-decisions.md)。

## 关键发现与处置

优先级为本次审查建议。P0 是共享 Sandbox RC 的准出门槛，P1 应在 Iteration 7 交付或由责任人批准例外，P2 可在不影响准出时排入后续。

### R1 · P0 · 撤回拒绝状态存在恢复窗口

撤回处理先对 Valkey 写入 deny，再用请求上下文写入 ClickHouse 墓碑。墓碑写失败时响应将在线状态标为 pending。随后如果 Valkey 键空间丢失，恢复流程只从持久化墓碑重建，未写入的拒绝事实可能随缓存一起丢失。此结论来自代码路径，尚未在本次故障演练复现。在线拒绝已完成与状态记录持久化失败也可以同时从响应返回，调用方需要有明确的查询与重试语义。

建议由 DMP 与数据负责人共同定义可重放的撤回意图，明确何时视为已受理、如何在后台补录、何时允许 gate 重开。优先复用已有的撤回标识和状态查询。验收覆盖 GC 或重启带来的延迟、ClickHouse 写失败、客户端取消、批量部分成功、Valkey 清空后并发恢复，以及恢复后一致的拒绝及可追踪状态。分别测量在线拒绝 P99、在途排空时间和物理删除完成时间。 [撤回处理](../../dmp/internal/dmp/internalapi/handler.go#L601) · [Gate 恢复](../../dmp/internal/dmp/gate/gate.go#L123) · [D-07](../plan/iteration-0/baseline-decisions.md)。

### R2 · P0 · 账务 outbox 更新缺少当前认领校验

认领事务用 `SKIP LOCKED` 拆分并发发送，超时后可被新 sender 接管。发送结果写回仅按租户和事件 ID 定位行。认领过期、发送进程暂停后恢复时，旧 sender 的迟到结果可能覆盖较新状态。当前批次为 20 条、认领 60 秒、单次网络超时 2 秒，这降低了常规超时概率，对进程暂停和数据库延迟仍需状态保护。现有并发测试证明正常抢占条件下每条发送一次，跨进程故障时仍应按至少一次交付、接收端幂等记账来验收。

建议使用认领版本做条件更新，限制终态转换，让失效认领的结果只产生可观测事件。验收要求模拟发送后进程退出、租约过期后新实例接手、旧结果迟到、DSP 已入账但响应丢失。终态不得回退，双方每个有效业务事件各有一份正确分录，重试和隔离原因可查。 [认领及状态更新](../../ssp/internal/ssp/ledger/outbox.go#L63) · [发送流程](../../ssp/internal/ssp/ledger/outbox.go#L252) · [并发测试](../../ssp/internal/ssp/ledger/outbox_integration_test.go#L20)。

### R3 · P0 · 共享部署需要落实管理边界

D-01 基线写明内部 mTLS 和管理网关。仓库的 Compose 是 loopback 开发配置，内部连接使用 HTTP。Console 将服务端配置的管理凭据附到上游请求，代理处理器按方法和路径过滤，并以本地沙箱使用为前提。共享 RC 部署需要落实调用者身份和授权，否则可访问代理的调用者会继承代理上游权限。第 6 轮账务接口支持专用财务凭据，并在未配置时回落到管理凭据，适合保留在本地开发场景。

建议先签定共享 RC 拓扑、入口和身份模型。管理入口在可信网关后认证并按角色授权，财务凭据单独分发，数据面保持私网，运行身份和发布身份分开。验收覆盖无会话管理请求被拒、跨租户访问被拒、凭据轮换和服务身份验证，并保存目标环境配置证据。如果 RC 只服务单机本地验证，把范围和准出依据写到发布决策。 [D-01](../plan/iteration-0/baseline-decisions.md) · [开发 Compose](../../deployments/docker-compose.yml) · [Console 管理代理](../../console/main.go#L153)。

### R4 · P1 · 令牌篡改用例可偶发失败

五模块 `-race` 检查在 SSP token 测试失败。该用例修改编码末尾的字符，修改落在 Base64 未使用尾位时可能解码成相同字节，AEAD 因此仍校验通过。这支持测试构造不稳定的判断。现有结果没有证明 AEAD 接受了被改写的密文。单测重复 30 次，28 次通过、2 次失败。

将测试对象明确为密文字节，修改一个密文字节后再编码，独立测试 audience、过期、密钥版本和编码规范。只有在契约需要唯一字符串形式时，才收紧解码并评估兼容性。验收要求篡改测试连续运行 100 次且全工作区 race 通过。 [测试构造](../../ssp/internal/ssp/token/codec_test.go#L40) · [解码与认证](../../ssp/internal/ssp/token/codec.go#L79)。

### R5 · P1 · 预算与财务需要跨服务对账

DSP 结算对运行态 lease 与 SQL 账面之间的差异已有 `leased_underflow` 隔离记录，策略允许继续按实际金额记账。SSP 已有应付侧汇总导出，DSP 有支出查询与冲正审计。要签发账务 RC，还需以事件和币种贯通双方，给出延迟、重复、隔离、冲正后的净额解释。

建议先给出只读对账报告，按 `tenant + source_event_key + currency` 关联原始计费事实，展示发送状态、支出入账状态及差异原因。分别汇总双方原分录、冲正和净额。金额差由明确的舍入与费用规则解释，隔离项不得通过直接改余额销账。验收用正常、重复、迟到、失联和冲正样本检查输出。租约权威存储的调整另由财务和技术负责人决策，依据实际偏差和恢复数据评估。 [DSP 结算](../../dsp/internal/dsp/lease/sql_allocator.go#L208) · [Iteration 6 账务限制](../plan/iteration-6/baseline-decisions.md)。

### R6 · P1 · 首次建库与有数据升级需要分开验收

开发 Compose 通过数据库初始化目录装载迁移，MariaDB 脚本明确面向新卷。`make migration-check` 校验 Compose 配置和一组显式列出的迁移文件，DMP 清单只列到 000004，Compose 已装载 000007。当前检查无法证明已有数据库卷的升级可执行，也无法发现所有新增迁移遗漏。

建议建立单一版本清单，由 CI 校验三库迁移、顺序和文件校验和，启动生产式升级前记录版本与备份。优先覆盖上一发布版本到当前版本，验证已存在曝光、账本、快照和撤回记录的可读性与完整性。应用回滚应走 schema 向后兼容或前向修复。只有验证数据安全时，才执行破坏性 down。 [迁移检查](../../Makefile#L35) · [MariaDB 初始化](../../deployments/mariadb-init/02-apply-migrations.sql) · [DMP 迁移绑定](../../deployments/docker-compose.yml#L49)。

### R7 · P1 · CI 覆盖偏向 SSP 与 DSP 主链路

根 `make test` 覆盖 SSP、DSP、DMP。CI 的格式、vet、race 矩阵加了 identity，仍缺 Console。集成作业验证建库、SSP 入口、SSP 与 DSP 账本和 filled-path。DMP 有 OpenAPI 测试、真实依赖测试、集成脚本与 gate drills，但当前 CI 没有自动执行完整 DMP 验收。账务 MariaDB 测试和 DMP 真实依赖测试受环境变量控制，本地默认测试无法代替这些场景。

建议将五模块纳入同一测试入口，拆出必须显式启用且有执行证据的真库测试。为三服务加跨边界契约回归，包含 OpenRTB profile、曝光与 billable 成功和错误语义、DMP resolve 和撤回，以及 Console 管理代理的兼容行为。优先使用已有 fixtures、DMP OpenAPI、shell 流程和测试环境。 [CI](../../.github/workflows/go.yml) · [DMP OpenAPI](../../dmp/docs/openapi.yaml) · [DMP 演练](../../dmp/scripts/gate-drills.sh)。

### R8 · P1 · 容量与发布运行证据尚未齐备

DMP 有 2026-10-27 单节点 POC，记录 10 万行样本的 resolve P95 为 37.1 ms、P99 为 44.8 ms。Iteration 7 的目标是 SSP 入口负载 3,000 QPS 时端到端 P95/P99 均 ≤100 ms，且需说明资源、错误率和瓶颈。两项测量的入口和拓扑不同，应分别保留。

建议由性能与运维共同定义固定负载窗口、流量构成、DSP fan-out、缓存冷热比例和失败计入方式，保留请求数、延迟分位数、超时、no-bid 比例、outbox 积压及最老待发年龄、数据库资源、撤回状态积压。对 MariaDB、Valkey、ClickHouse、DSP 和 outbox 做故障恢复演练。恢复时间和数据损失目标在演练前由负责人确认。 [DMP POC](../plan/iteration-4/poc/README.md) · [I7-01 至 I7-06](../plan/implementation-plan.md#iteration-7--系统级验证与-sandbox-发布候选2-周) · [告警配置](../../deployments/observability/alerts.yml)。

### R9 · P2 · 决策状态与开发文档出现漂移

D-01 在 Iteration 0 中已封板，DMP POC 和后续迭代仍把它作为环境或 mTLS 的前置项，实际混用了“决策完成”和“部署验证完成”。README 的本地开发命令直接启动所有 Compose 服务，根 Makefile 则把相同操作描述为启动数据基础设施。建议把架构决策、实现状态、验收证据分别维护，每件事有单一入口。优先修正会影响启动、迁移和发布的说明，避免大规模重写已有设计。 [Iteration 0](../plan/iteration-0/baseline-decisions.md) · [README](../../README.md) · [Makefile](../../Makefile#L76)。

## 审查验证记录

| 检查 | 结果 |
| --- | --- |
| 五模块 `go vet` | 通过。 |
| 五模块 `go test -race -count=1` | SSP token 篡改用例失败，本次输出中的其他包通过或无测试。 |
| SSP 令牌单测重复 30 次 | 28 次通过，2 次失败。 |
| `make migration-check` | 通过，覆盖 Compose 配置解析和显式文件检查。 |
| 真库、跨服务流量、升级与故障恢复 | 本次以代码、CI 与历史验收记录评估。未启动整套环境复跑，也未运行 I7 压测。 |

评审采用关键路径抽样和设计到实现的对照，未对每个 handler 逐行审计。R1、R2 属于代码支持的故障假设，建议由修复任务用确定性测试验证。已归档的迭代证据保留其原有环境和覆盖范围。
