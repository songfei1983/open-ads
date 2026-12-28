# 商业化 Roadmap 与 16 份 SPEC 审核 · 2026-12-28

审核对象：本地 `feature/commercialization-roadmap`，HEAD `df89189`（2026-12-28）；工作区中未提交的 [Roadmap](../plan/commercialization-roadmap.md)、[统一交付标准](../specs/commercialization/README.md) 与 [16 份 SPEC](../specs/commercialization/README.md)。本文只做文档审核和最小代码抽查，没有重跑测试、性能门禁或端到端场景，也没有修改被审文档。

结论：**作为规划草案保留；本轮不建议把任何一份改为 Ready。** 结构、状态、阶段和依赖表总体自洽，AC 多数可测，但 SPEC-04、SPEC-07、SPEC-15 在冻结前必须修正；SPEC-05、SPEC-03/06、SPEC-12、SPEC-16 有一处会影响实现或验收的关键歧义。历史性能与覆盖率数字在 Roadmap 中已区分受测候选，并未冒充当前生产结论，这一点应保留。

## 1. 审核范围

- 读取 Roadmap、统一交付标准、16 份 SPEC，逐项核对状态、阶段、前置、FR、四个 PR 顺序、AC、上线回退和放行记录。
- 用脚本核对相对 Markdown 链接；全部存在。16 份均为 `Draft`，每份均保留 4 个未勾选 PR 项和 3 个未勾选放行项。这是草案状态，不是缺陷。
- 对照 [核心验收指南](../guides/core-acceptance.md)、[中间件迁移检查表](../guides/middleware-migration.md)、[发布门禁](../plan/iteration-9/release-gate.md) 及关键代码，核实“现状”和依赖描述。
- 抽查的代码包括：DSP 入站 seat nonce（`dsp/internal/dsp/adapter/http/server.go:345–360`，进程内 map）、SSP 单 imp 限制（`ssp/internal/ssp/adapter/http/server.go:355`，`len(request.Imp) != 1`）、现有实验分桶（`dsp/internal/dsp/simulation/experiment.go:31`）、7 天购买窗（`deployments/demo/performance.sql:18,24–25`）。当前 Go 代码中未搜索到 `schain`、`sellers.json` 或 `ads.txt` 实现。

## 2. 冻结前必须修正

### P1-1　SPEC-04 的范围、AC 和依赖相互冲突

- [SPEC-04 L11](../specs/commercialization/04-ivt-viewability-brand-safety.md#L11) 写“首期 Web Banner，视频、移动 OM 接口随 15 扩展”；但 [L17](../specs/commercialization/04-ivt-viewability-brand-safety.md#L17) 的 FR 已经要求视频 50%/2s 与 OM SDK，[L33](../specs/commercialization/04-ivt-viewability-brand-safety.md#L33) 的 AC 又要求视频 1999/2000ms 和 OM 失败测试。[SPEC-15 L34](../specs/commercialization/15-creative-ecosystem.md#L34) 又把 OM compliance 与 SKAdNetwork/AdAttributionKit 真机测试放在 15。
- [SPEC-04 L16](../specs/commercialization/04-ivt-viewability-brand-safety.md#L16) 要读取 `schain`，并写“06/13 扩充协议”。SPEC-06 是身份图谱，不含供应链协议；新增 `source/schain` 字段的是 [SPEC-13 L15](../specs/commercialization/13-openrtb-multi-imp-pods.md#L15)，而 13 在 D 阶段、且不依赖 04。04 的前置只有 03，04.1 却要交付供应链 adapter，时间上早于真正定义字段的 13。
- 影响：04 的 AC 无论按 Web Banner 子集验收还是按完整 AC 验收都有矛盾；供应链 adapter 也没有可依赖的协议契约。
- 建议：二选一。要么把 04 限定为 banner 的通用测量契约，把视频/OM 的真机 AC 移到 15；要么明确 04 只先交付纯函数/回放 fixture，并将 15 与协议扩展改为可执行的前置。`schain` 行应改指实际新增它的 SPEC，并把 13.1 的单 imp 兼容部分拆成可提前的独立项。不要留下“契约在 04、字段在 13、消费在 15”的循环。

### P1-2　SPEC-07 的授信/预付“硬门禁”没有落到预算预留路径

[SPEC-07 L18](../specs/commercialization/07-finance-reconciliation.md#L18) 一边要求“额度硬门禁、信用暴露/账龄、预付余额、冻结/恢复”，一边写“预算仍由 DSP lease 保证”。但全文没有说明额度如何进入 DSP 的 lease 分配、是否包含在途预占、何时释放、跨活动如何共享，以及授信账期变化后如何取回尚未花掉的租约。若只在财务侧做只读对账和告警，DSP 仍可依据现有预算租约透支；若直接把 `credit_limit` 当余额扣，又会与营销预算的 lease 形成两个非原子的额度分配者。

建议在进入实现前指定唯一的额度执行点：把“信用可用额 = 额度 − 已用 − 在途预占”的消息边界、预留/提交/释放、租约到期与回溯、负分录（退款/冲正）计入规则、争议冻结和恢复写清楚；否则本阶段只能把授信留作报表能力，不能称“硬门禁”。

### P1-3　SPEC-05 对 hold 过期后的有效曝光没有可执行定义

[SPEC-05 L17](../specs/commercialization/05-targeting-frequency.md#L17) 的流程是“临时 hold + 有效曝光 commit + 输标/过期 release”，[L32](../specs/commercialization/05-targeting-frequency.md#L32) 又要求迟到曝光与 hold TTL 下 cap=3 时“最终有效计数不超过 3”。

存在一个简单反例：cap=3，三个 hold 用满额度；第一个 hold 到期被 release，第四个机会获得 hold 并填充；随后第一笔有效曝光迟到。若 commit 计入，则实际有效曝光可达 4；若忽略迟到曝光，则计数不再等于有效曝光。现有文字没有选择哪种语义，也没有规定 token/fence、过期边界、迟到窗口与重复提交。仅说“Valkey 原子 TTL”无法解决。

建议明确：过期 hold 的释放是否有栅栏；有效曝光在释放后到达是“仍然入账并允许超 cap（重述超额和原因）”，还是设置有界迟到缓冲并暂停/回滚；重复曝光与不同机会的幂等键如何区分。相应的 AC 应断言可实现的结果，而不是笼统要求任何时序都不超过 cap。

## 3. 应在开工前闭环的歧义

1. **ConsentDecision 的权威所有者和跨服务版本协议未定。** [SPEC-03 L15](../specs/commercialization/03-measurement-contracts.md#L15) 定义“可信 ConsentDecision”并写入事件信封，[SPEC-06 L15](../specs/commercialization/06-identity-graph.md#L15) 让 DMP 新增 `ConsentGate`；但 03 的前置没有 06，也没有说明决定由谁签发、SSP/DSP 如何拿到、缓存多久、撤回如何以版本/时间推翻在途决策。应在跨 SPEC 契约表中指定 owner、签名/摘要、TTL、撤回版本和“缺失=拒绝”的边界。这是隐私边界，不能留给每个服务各自实现。
2. **SPEC-12 未定义 Prebid 集成的角色。** [L17](../specs/commercialization/12-yield-header-bidding.md#L17) 提到“先 S2S adapter（测试 `/openrtb2/auction`）……或官方衔接”，又要求“清楚标注本平台是否作为最终 seller”。但未选定我方是 bidder adapter、Prebid Server 的模块/外部 SSP，还是最终 seller，也没写是谁提供该端点、谁承担 bid request 的计费/缓存/广告服务器胜出。角色不同，floor 生效时点、计费前置条件和 sandbox 验收都不同。先补一张端到端角色图再冻结 12.1。
3. **SPEC-15 的原生归因测试依赖 SPEC-08，但前置表没有 08。** [SPEC-15 L5](../specs/commercialization/15-creative-ecosystem.md#L5) 的前置是 02、04、06、09、13；[L34](../specs/commercialization/15-creative-ecosystem.md#L34) 却要求 SKAdNetwork/AdAttributionKit 官方测试，而两个 adapter 在 [SPEC-08 L18](../specs/commercialization/08-attribution.md#L18)。应补 08（或把该 AC 标为 blocked-only 并从正常验收剥离），避免 15 依赖一份未列入前置的产物。
4. **SPEC-16 的 R0 验收窗口不一致。** [L18](../specs/commercialization/16-production-scale-ha.md#L18) 要求每档都先跑 30 分钟 steady 再跑 4h+ soak，[L33](../specs/commercialization/16-production-scale-ha.md#L33) 的 R0 AC 只要求“按现行发布门禁全绿”，Roadmap [L80](../plan/commercialization-roadmap.md#L80) 也只写 R0 300QPS×30min。需说明 4h soak 是 R0 的强制门、E 阶段额外证据还是生产试点条件；同时写清新的 50ms/20ms/99.9% 是替代旧 150/250ms 草案，还是仅在 R3 使用。否则不同的验收人会得到不同结论。
5. **Roadmap 的“主关键路径”漏了 06。** [L63](../plan/commercialization-roadmap.md#L63) 写 `01→02→03→04→07→08→09→10→11`，但 08 的前置包含 06，06 又依赖 05 和 03。若只是示意，可改成“04/07 与 05/06 两支在 08 汇合”；若要称关键路径，应把 06 纳入。
6. **SPEC-04 的自动封禁指标要先定义样本基准率。** [L32](../specs/commercialization/04-ivt-viewability-brand-safety.md#L32) 同时要求独立样本上 precision≥99%、FPR≤0.5%。在 IVT 实际占比很低时，即便 TPR 很高，precision 也会受基准率上限约束；只看一个重新平衡的样本更会把 precision 抬高。需要写清自然基准率、采样/加权校正、置信下界与样本量；达不到就只保留“高置信规则观察”，不能让一个不可达到的数值成为阶段门槛。

## 4. 逐份意见

| SPEC | 结论 | 说明 |
|---|---|---|
| [01 发布与安全](../specs/commercialization/01-release-security.md) | 草案可通过 | 重放顺序、查询失败不可当健康、审计和发布门禁都有可测结果。540,000 固定正向夹具与 [发布门禁](../plan/iteration-9/release-gate.md) 的 30min/300QPS 一致；文中已说明独立机不可得时标 `release-blocked`，需保持这一区分；“完整通过”应指门禁各项测量通过，不等于 `release_approved` 已为 true。 |
| [02 租户与 RBAC](../specs/commercialization/02-tenant-rbac.md) | 草案可通过 | 租户边界、角色和“不信任自报 actor”清楚。开工时补既有默认租户/旧 admin token 的迁移清单和权限矩阵责任人即可。 |
| [03 事件契约](../specs/commercialization/03-measurement-contracts.md) | 需补所有权 | 事件信封、去重、撤回和回放 AC 可测；先解决 ConsentDecision 的签发者、版本和实现前置（见第 3 节）。 |
| [04 IVT/可见度/品牌安全](../specs/commercialization/04-ivt-viewability-brand-safety.md) | 冻结前必须改 | 首期范围、视频/OM AC、schain 字段和 15 的分工冲突；自动封禁指标需补基准率定义。 |
| [05 定向与频控](../specs/commercialization/05-targeting-frequency.md) | 需补语义 | 地理/设备/时段规则和 DST/全量对照充分；hold TTL 后迟到曝光的可验收语义缺失。 |
| [06 身份图谱](../specs/commercialization/06-identity-graph.md) | 草案可通过 | 目的/许可、可撤边、实时 DMP gate 与离线边的地位讲清楚；与 03 的 ConsentDecision owner 一起闭环即可。 |
| [07 账期与对账](../specs/commercialization/07-finance-reconciliation.md) | 冻结前必须改 | 金额金样、退款/拒付、冻结和双人复核足够具体；“额度硬门禁”没有明确的预算执行路径。 |
| [08 归因](../specs/commercialization/08-attribution.md) | 草案可通过 | 现有 24h 点击/7 天购买基线、权重守恒、退款重算和 Apple sandbox 边界清楚。 |
| [09 实验与增量](../specs/commercialization/09-experiments-lift.md) | 草案可通过 | 分配/exposure 分开、互斥层、预注册、SRM 和暂停回退都有对应 AC；在线部分未冒充现有能力。 |
| [10 预测平台](../specs/commercialization/10-prediction-platform.md) | 草案可通过 | 特征时点、成熟标签、离线同 artifact 对照、影子不改价和回退边界清楚。 |
| [11 智能出价与节奏](../specs/commercialization/11-smart-bidding-pacing.md) | 草案可通过 | 价值公式量纲正确（pCTR×pCVR 后 tCPA 20、p=0.001 时 CPM 20；tROAS=4、净收入 100 时 CPM 25）。AC 最好重述“同 p=.001”，并把 `max=10` 是两个 ceiling 的最小值写明。 |
| [12 流量分层与 HB](../specs/commercialization/12-yield-header-bidding.md) | 需补角色 | 动态 floor、观察偏差、分桶和净收入口径都可以验收；先定 Prebid 集成角色/端点归属。 |
| [13 多 imp 与 pod](../specs/commercialization/13-openrtb-multi-imp-pods.md) | 草案可通过 | 单 imp 限制和每 imp 预算/通知/计费键都有明确 AC；将被 04 提前引用的协议字段顺序修正好。 |
| [14 PMP/保量](../specs/commercialization/14-deals-pmp-pg.md) | 草案可通过 | 权限、private auction、preferred 与 PG 分流，库存/预算/补偿边界有明确验收，真实合同另行阻断。 |
| [15 创意生态](../specs/commercialization/15-creative-ecosystem.md) | 冻结前必须改 | DCO/HTML5/审核/回退范围完整；原生 attribution 测试缺 08 前置，视频/OM 与 04 的归属要划开。 |
| [16 规模与高可用](../specs/commercialization/16-production-scale-ha.md) | 需补口径 | 档位、SLO、DR 和 fencing 的可测结果完整；统一 R0 的 30min 与 4h soak 以及新旧 SLO 的采用时点。 |

## 5. 合并建议

1. 先把 P1-1～P1-3 和上表“冻结前必须改”的 SPEC-15 修成新版本；同时在统一交付标准补一张跨 SPEC 契约表（ConsentDecision、AttributionRevision、账本事件/水位、预算 lease、质量决定的 owner、版本、存储和失败边界）。这些对象的 AC 已散在各 SPEC，但没有一张表能防止两个阶段各自实现。
2. 把“主关键路径”和有关 soak 的门口径写死，避免 Roadmap 与 SPEC/发布门禁各用一套数字。
3. 修正后只重审改动和被引用段，不对全文重复做一次形式审核。进入实现时，每份 SPEC 的 4 个 PR 项和放行记录仍需填负责人、候选 SHA、契约和原始证据；当前都是 `[ ]`，所以即使本轮“草案可通过”也不等于已具备开工/发布证据。
4. 本轮没有运行任何会改变结论的验收命令；文中 40/40、34/34、16/16、540,000、300 QPS×30min 等均是已有文档的历史候选证据，不是对 `df89189` 的重新验证，也不是生产认证。
