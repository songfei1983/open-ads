# 商业化演进 SPEC · 统一交付标准

状态：规划草案；基线 main @ df89189，2026-12-28 JST。阅读 [Roadmap](../../plan/commercialization-roadmap.md) 确定阶段，再只读取当前 SPEC 和直接依赖结果。现有历史迭代、设计和指南仍是已实现行为的依据，不以本提案覆盖接口现状。

- [SPEC-01 发布基线与跨副本安全](01-release-security.md)
- [SPEC-02 多租户、组织与细粒度 RBAC](02-tenant-rbac.md)
- [SPEC-03 隐私信号与可追溯事件基础](03-measurement-contracts.md)
- [SPEC-04 流量质量、可见度与品牌安全](04-ivt-viewability-brand-safety.md)
- [SPEC-05 上下文定向、Dayparting 与频控](05-targeting-frequency.md)
- [SPEC-06 许可驱动的身份解析与 CRM 匹配](06-identity-graph.md)
- [SPEC-07 账期、多币种、发票与风控](07-finance-reconciliation.md)
- [SPEC-08 归因模型、订单修订与隐私归因](08-attribution.md)
- [SPEC-09 在线实验、互斥层与增量评估](09-experiments-lift.md)
- [SPEC-10 pCTR/pCVR 特征、训练与在线预测](10-prediction-platform.md)
- [SPEC-11 在线智能排序、oCPM、tCPA、tROAS 与投放节奏](11-smart-bidding-pacing.md)
- [SPEC-12 动态底价、收益管理与 Prebid](12-yield-header-bidding.md)
- [SPEC-13 OpenRTB 多展示位、视频 Pod 与协议一致性](13-openrtb-multi-imp-pods.md)
- [SPEC-14 PMP、Preferred Deal 与 Programmatic Guaranteed](14-deals-pmp-pg.md)
- [SPEC-15 DCO、HTML5/MRAID、视频与自动审核](15-creative-ecosystem.md)
- [SPEC-16 生产级容量、HA、多地域与供应生态](16-production-scale-ha.md)

## 共通架构与资金约束（所有 SPEC 的 MUST）

- 继续当前 Go 多模块及 SSP/DSP/DMP/Console 边界。domain 不依赖 SQL、Valkey、HTTP DTO、云 SDK；application 持用例与事务边界，ports 定义使用方窄接口，adapter 实现。构造注入、Strategy（出价/底价/归因）、Predicate（定向）、Adapter（外部协议/身份/支付），仅在真实差异处抽象。禁止跨服务直接写其他服务的权威表；不建万能共享服务或一开始就换中间件。
- SSP 拥有竞价/供给、素材审核与应付；DSP 拥有需求、决策、预算、消耗、转化；DMP 拥有身份许可、受众和撤回；新增财务子账/实验/分析按明确逻辑所有权，优先在现有模块内落地，实际独立部署需 ADR。ClickHouse 投影不是资金事实源；消息至少一次，事务 outbox + 业务幂等，不承诺传输 exactly-once。
- 计价 USD 等货币统一整数 micros（币种小数位规则显式），CPM 是每千次曝光的报价，单次账本微单位沿用现有舍入契约，FX/费率/税版本入账。未知写入先查证；超支、重复扣费、越权、未授权使用身份或不可解释账差均为硬停止。旧活动 fixed CPM、单 imp、既有 API 在新开关未启用时保持行为。
- 租户边界源于可信鉴权，严格区分匿名上下文、许可身份和财务审计。token、PII、原始订单、用户标识不得进入日志/指标标签。无授权不采集、不推断、不出站、不训练；撤回优先于缓存；敏感写入故障策略需负责人批准。
- 所有新增 I/O 有 deadline、最大 body/批量/连接/并发、取消与错误分类；行情/模型/内容/天气等外部查询在后台获取，热路径读有界快照。无 silent fallback；区分技术失败、no-bid、预期 no-fill、未知结果。
- API/schema 版本、向后兼容、expand-migrate-contract、默认关的新特性与租户/placement 灰度；保存旧格式读者直到在途 token/任务过期。生产切写后回退按 [迁移指南](../../guides/middleware-migration.md)，不覆盖新账或撤销事实。
- 不新增有费用/真实合作账号、云资源、真实支付或改变生产鉴权，无正式批准不得签 SLA、不发送真实身份数据。对税/账务、平台政策和第三方认证按市场/合同另审。

## 跨 SPEC 契约与唯一权威

| 契约/生产者 | 唯一权威、版本与存储 | 消费者/失败边界 |
|---|---|---|
| ConsentDecision（03.1/03.2） | DMP consent application，签发短期断言、policy_version/consent_revision/deny_epoch；持久化许可/撤回与共享 gate | SSP/DSP、05/06/08/10/15；每用途实时 admission/finalize，未知/过期/fence 后拒绝身份，06 不另签发 |
| 单 imp source.schain（03.2） | SSP adapter 负责结构与许可字段，来源/完整性保留，禁止补造；04 QualityEvaluator 独立校验 seller | 04 Web 供应链依赖 03.2；13 扩展多 imp/pod；15 App 扩展 app-ads.txt；06 无关 |
| Measurement/QualityDecision（04） | SSP 质量域，规则/分类/证据/测量版本，measurement_id 关联权威事件；测量非计费 | 07/10/12/15；unknown 单列，自动封禁未达标 observe；15 实现视频/OM/移动，04 不承担其 AC |
| FrequencyHold（05） | DSP 频控域；hold_id、fence、实际窗口；耐久 hold/terminal/tombstone 与原子热适配器 | 新准入约束 committed+active+uncertain≤cap；非任意时序的展示硬上限。SSP accepted 迟到计一次，异常超额冻结、未知不释放；不删账 |
| 预算、授信/预付与 FundingGrant（07） | DSP lease/ledger 唯一分配，SQL 权威 grant 与结算、Valkey 仅消费；同事务占日/生命周期/advertiser funding，版本/fence/幂等；财务审批命令、子账只读 | 09/11/12/13/14/16 单一入口；07.4 §2.1 为强制契约，freeze pending 不确认新 epoch，未知保留 exposure，不另建分配者 |
| EventEnvelope/权威账本水位（03/07） | SSP payable 与 DSP spend/转化各自权威；事务 outbox、event_id/version/occurred_at、水位、FX/佣金版本 | 分析/财务子账/08/09/10；重复等价 no-op、未知查证，投影不可发钱，账差逐事件核对 |
| AttributionRevision（08） | DSP 转化/归因域；order+revision+model_version，退款重算，Apple adapter 只聚合 | 09/10/11/15；旧窗口/版本保留，未成熟/匿名分离，15 真机不重建服务端 adapter |
| Header bid lifecycle（12） | SSP partner profile 只返回 tentative bid，PBS/媒体广告服务器为外部最终裁决者；上游状态与 SSP accepted exposure 幂等绑定 | 07/05 hold 依据已证结果释放，外层选中本身不计费，未知保留；旧直连不可复用提前 finalize 副作用 |
| 容量 profile（01/16） | 01 R0 原 strict 300×30min；16 R1+ 同 SHA 30min+≥4h，各有报告；R3 内部 API SLO 与旧外部草案分别维护 | 所有热路径；无独立证据 blocked，短窗/旧 SHA 不代替生产 SLA |

## 验收与证据 DoD（每个独立 PR）

1. 开工前记录范围、依赖完成 SHA、目标与非目标、数据所有权、实际 API/配置/schema、兼容矩阵、状态机与 RACI（执行/复核/批准）；新 ADR 只针对未定决策。
2. 开发前冻结 AC 与 E2E 业务场景分母。原固定清单逐包门禁不能降低：默认核心 40/40、真实依赖共测 34/34，每包语句覆盖 ≥85%；新增核心包纳入明确受控清单、同样 ≥85%。全仓覆盖辅助，不用总平均掩盖低覆盖。真实 E2E 原 16/16 必须持续通过；新业务场景至少 85% 覆盖、关键资金/授权/隐私/安全/失败恢复全部实现并通过；已实现用例 100% 通过，不隐藏 skip。Mock UI、单测、真实集成、第三方认证各单列。
3. 以 [核心验收](../../guides/core-acceptance.md) 和 [质量指南](../../guides/code-quality.md) 为准，现有执行入口：`make coverage COVERAGE_FLAGS=--check`、`make coverage-integration COVERAGE_FLAGS=--check`、`make lint`、`make test`、各模块 go vet、race、migration-check；受影响前端运行 npm test/build 和 Playwright；真实 E2E 用 `python3 console/scripts/run-e2e.py --label <unique> --revision HEAD --output <isolated-evidence> --check-scenarios`。需配置独立测试库/端口及凭据，不写日常数据。未提交候选不能冒充已提交 SHA。
4. 新路径执行金样、边界、属性/模糊、并发、真实依赖故障注入以及兼容性对照；受影响热路径跑固定同硬件的基线/候选 benchmark，现有门禁不得退化。本机持续负载最多 10 分钟，R0 strict 正式 300 QPS × 30min 独立服务器（120 秒预热另计，4h 不属于 R0）；R1+ 扩容另行按 16 每档 30min + ≥4h soak，实际月可用率另测。现有 [release-gate](../../plan/iteration-9/release-gate.md) 不降级。新规模需独立负载 profile。
5. 验收证据模板：candidate SHA/image digest、测试脚本版本、配置/feature/模型/规则/币种、硬件、隔离环境、是否模拟依赖、请求与场景分母、通过/失败/跳过、原始 JSON 链接、与 baseline 的差异、资金逐事件对账、已验证回退、未完成/负责人。禁止删失败轮或把历史候选结果称为本次通过。
6. 按 main PR 与 CI 门禁审查；每次只做一个小 PR，先测试再修改实现；草稿默认关闭且仅文档不会启动开发。公开互操作、模型商业收益、账单资质、生产容量必须分别验收；任何测试未执行或前置不满足记录 blocked。

## 状态管理与 Codex 执行

SPEC 状态：Draft → Ready（前置和关键 ADR 获批，AC 冻结）→ In progress → Verified（独立可复验）→ Released（另行批准）。子项可部分 Ready，不等于整份通过。新会话使用目标 SPEC、直接依赖已验收摘要和目标代码，不继承整个历史。默认 Astra Low Standard，有边界地逐 PR 执行，遵循现有全局分流/额度策略；不无故启用高并发、重复全仓扫描或持续压测。每次在该 SPEC 的放行记录引用验收报告；Roadmap 状态表只按实际证据更新。
