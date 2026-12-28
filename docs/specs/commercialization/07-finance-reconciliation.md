# SPEC-07 · 账期、多币种、发票与风控

状态：Draft（待实施）｜阶段 B｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-01](01-release-security.md)、[SPEC-02](02-tenant-rbac.md)、[SPEC-03](03-measurement-contracts.md)、[SPEC-04](04-ivt-viewability-brand-safety.md)｜用户差距维度：4｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

SSP payable、DSP spend、预算租约、通知 outbox、冲正和 P13 事件级核对已有；目前等额沙箱账，SLA 文档对外对账工单与正式账期仍未建。

先内部商业财务子账和对账导出，不发真实发票、不收付款、不自动划款；真实支付/税务以市场和资质独立批准。

## 2. FR · 需求与架构契约

- Ledger 继续为各服务权威源；新 finance application 读有水位的明细与签名摘要，建立不可变复式分录/科目映射。amount_micros int64、ISO 币种、币种精度/舍入政策与 FX snapshot(provider,rate,as_of,version)，原始交易币与结算币分别保存；绝不跨币种相加或按实时汇率重算历史。汇率/佣金/税率为版本化合同，保留舍入差额科目。
- 计费规则版本、合同生效时刻、credit_limit/预付/授信、invoice_cycle、statement、dispute、adjustment、tax_invoice draft。状态 draft→reconciled→approved→issued→paid/overdue/void（真实支付由适配器门禁）；冻结争议部分，未争议独立。广告主费用、平台佣金、媒体应付各自平衡；不是继续假定 SSP=DSP。
- 按 tenant+partner+day+event_id+currency 三方文件/账本对账；区分 missing、duplicate、amount、FX、tax、late 等，支持签名导出、工单、双人审批、附件与审计。退款（订单价值）和账单退款/拒付（实际资金）不同；后置 IVT 通过币种一致的负分录，引用原单/幂等键，禁止删除已结账记录。
- 风控：财务负责审批合同、credit_limit、到账/退款/冻结等命令及审计；**DSP lease/ledger 是唯一投放资金执行与额度分配者**（复用 sql_allocator/valkey_allocator，finance 子账只读对账，不独立扣余额或发 lease）。定义 advertiser funding account（tenant, advertiser, funding_currency, mode, policy_version）：首期预付或授信二选一，不共享币种、不叠加两个可用额；投放预算、结算与 funding_currency 同币种。跨币种结算可先只做版本化报表；跨币种授信池/预留另立 ADR 和有界汇率风险，未验收禁止放行。
- 定义 U 为该账户已确认未清偿的毛费用（含未开票+已开票未付，不能重算两次），P 为已确认净入金减已确认净消费及实际退回/外付（预付模式），R 为所有活动未最终释放的 exposure（未使用 grant 余额 + 已 bid hold + 未确认结算，互斥子状态）；credit_available = max(0, approved_credit_limit − U − R − 额外冻结金额)，prepaid_available = max(0, P − R − 额外冻结金额)。冻结金额只计尚未计入 U/R 的义务，不重复扣减。未到账、未批准争议/退款不增可用额度；确认付款减少 U，确认合法冲正仅按原单减少未结债务 U（下界零），已清偿部分进入经批准的待退/贷项，不再减少 U，实际退款或抵扣入账才影响相应义务；预付已确认计费冲正恢复 P、后续实际退款出账再减 P，不能双倍释放。不可解释差异冻结准入。
- SQL 授予 grant 时在同一事务按固定顺序锁账户、日预算、生命周期预算，取三者可用额最小值；同一 grant_id 同时占用三范围，增加 R，跨活动共用 funding account；任何失败全部回滚。记录 funding policy_version 与 fence；运行时将同一已授权 grant 的三个额度绑定，原子预留/释放（同槽或使用可靠的单权威原子实现），绝不把三类独立租约发放给三个分配者。超过任一额度 no-bid，确认 grant/预留后才签发出价；新旧 writer 不可并行分配同一信用。实验组和 deal/PG 也必须走同一 grant。
- 状态 grant reserved → bid held → settled / released / quarantined。已用 hold 与未用 grant 相互转换不重复占 R；最终结算的毛金额在 DSP SQL 同一事务写 spend/事件/审计并把该部分 R 转 U（授信）或扣 P（预付），释放剩余须在三范围同时回收；loss、到期逐条按 fence/在途 token、终态和确认水位处理，不能只凭 TTL 重放余额。响应或提交丢失按 grant/settlement 幂等键查证，未知保留 R 并阻断进一步发放。拒付/逾期/冻结或削减 credit_limit 时先 fence 新授权，回收未用且已证安全的 grant，已签承诺继续计/隔离、不能抹账；降低后的额度小于既有 U+R 时新准入=0，明确超额暴露与审批，不追溯声称从未超限。额度配置与冻结由 DSP 权威应用经幂等版本命令写入，财务只读取提交结果，拒绝过期命令/双人自批。
- 税务、发票号码、税率、证据保留、地区及支付渠道需会计/法务审查；沙箱用 fake payment 与税务适配器。拟议 /admin/v2/statements、/reconciliations、/disputes、/adjustments，独立 finance role。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 07.1 金额/交易/合同口径；独立验证及记录证据。
2. [ ] 07.2 读模型与复式子账；独立验证及记录证据。
3. [ ] 07.3 对账工单/账期/审批；独立验证及记录证据。
4. [ ] 07.4 DSP 单一资金分配事务、运行时三约束/回收与风控沙箱（未完成不得称硬门禁）；独立验证及记录证据。

## 4. AC · 验收测试

- A 金样：10,000 imp × 4.20 USD CPM=42 USD；示例 20% 平台费时媒体应付 33.60、平台 8.40、广告主 42，借贷平衡；USD/JPY、舍入、不同 FX 版本复核精确金额，拒绝浮点入账。
- B 迟到跨期、重复对账/导入、同键异额、全额冲正/拒付并发、汇率异常、commit 丢回复、复核人重复身份，证据完整、无重复支付/超支。冻结争议单金额正确，不通过恢复旧备份抹账。
- C 三方事件差异必须逐笔可解释；完整周期关闭后未解释差异=0（对外容忍阈值需签约），导出与原表一致且越权拒绝。
- D 真实 E2E 至少一期合成账期、生成草稿、对账冲突、调整审批、逾期限制与解除；没有支付/税务接入标识 sandbox。资金金样：credit_limit=100 USD、U=40、两个活动已有 R=30（未用20/held10），两副本同时申请 25+25，合计新 grant≤30，失败事务不占任一预算；其中 10 settle 后 U=50、R 减10、可用额不变；确认付款 20 后可用额增20；重复账单/付款/全额冲正 no-op。预付模式 P=100、R=80 时总新 grant≤20；settle 20 同时减 P/R，不能再增20。并发 across campaign/experiment/deal、日切、终态 loss、grant expiry/回收、丢回复、冻结及额度下调至既有承诺以下，断言无重复发放、无未授权透支、无旧 fence 出价；未知状态不能释放。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

先只读影子对账，资金门禁开关仅在三范围原子性及真实故障测试通过后按合成租户开启。旧版不认识资金 grant 时必须排空/隔离投放，不能以回退为由绕过授信；已批准分录仅补偿/调整，不覆盖已写入的结算。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
