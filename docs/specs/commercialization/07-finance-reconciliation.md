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

### 2.1 07.4 实施前必须冻结的资金执行协议

本节是强制契约，不是实现已完成。07.1–07.3 可先只读/合成；07.4 开工前要冻结状态机、请求键、选用适配器和真实故障测试，不得按“先独立扣授信、再扣预算”的方案实现。

**单一权威及不变量**：

- 权威 SQL 状态含 funding_account/授信策略版本、funding_epoch、grant、已确认账本及审批命令；grant 绑定 (tenant,advertiser,currency,day_budget_id,lifetime_budget_id,experiment/deal 子范围可选,owner fence)。实验与 Deal 子限制只可缩小 grant 可用额度；融资账户键不含 campaign/experiment/deal，切日不重建 funding account。首期不混币，不混授信/预付。
- 以整数 micros 预占合同可产生的最高广告主毛费用（包含已约定需同时扣减的费用/税，若不能确定上界则 no-bid）。未变更且未冻结的授信账户必须满足 U+R+F≤L、预付账户满足 R+F≤P；F 是额外未被 U/R 包含的独立冻结额。更严格的日/生命周期预算约束同样成立。不可把已开票应收与未开票合并时重复计 U。
- U、P 由 DSP 同一权威事务中的已确认财务过账调整；R 是所有不可再发放的余额，包括 grant 中未使用可预留额度、未结 bid hold、待结/隔离无法确认项，三个互斥分桶，未知不是 0。运行时原子移动分桶永不增加 SQL 已授予的总 R。SQL grant 只由 DSP allocator 发放，Valkey 仅消费已单独划拨的一份 grant，不从账户自行授予额度。若跨 key/分片不能实现原子移动，改用单权威事务适配器，不能拆成多次扣款。

| 操作 / 幂等键 | 原子边界与状态推进（同一账户序列化） | 必须保持 / 失败行为 |
|---|---|---|
| AllocateGrant：account+request_id | SQL 同一事务固定锁序：funding account→日 budget→生命周期 budget→可选子范围→grant；查等价重放优先，校验 active/version/fence 和各范围可用额；同 grant_id 同时扣可用、记 R、写持久化结果 | 失败三范围及子范围均不变；commit/安装回执未知时 grant 全额仍占 R。不能重发新 grant，按 grant_id 查证；运行时未安装不准出价 |
| Install / Hold / AuthorizeBid：grant_id+generation+opportunity_key | 单账户同一原子运行时命令域（同槽键或等价单权威事务）：校验当前 epoch、owner/version、grant 状态及有界期限，把额度由 unused→held，绑定各范围；出价对外授权线性化前重新检查 fence，原子记录 issued。只在明确成功后发送；不得为同机会生成第二 token | hold 不增加总 R、不能超任一 grant/子份额；未授权不发送，对外发送失败/回包未知保留 held；旧 generation 不能签发新的 bid，已授权但是否送达未知照在途记账 |
| Settle：tenant+opportunity_key+authoritative event_id | DSP SQL 同事务锁账户及原 grant/预算范围，校验等价/冲突重放，再写权威 spend/event/审计；if billable，按实际毛额将 held/待结 R 转 U（授信）或扣 P（预付），同时更新原日/生命周期预算的已支出；未用差额仅在终态已证且运行时失效后释放 | actual≤held；异常实际费用超 hold 时留权威事件证据、冻结并隔离待人工调整，不静默补发或丢账；SQL 结果未知保留 R、下游重试查证；运行时只能按确认回执更新、不得提前复用 |
| Loss / Reclaim：grant_id+hold_id+generation+terminal version | 可信终态证明无有效展示，或 token acceptance horizon 已过且权威水位确认无 accepted，先 atomically 标记不可再用/关闭 owner，再经 SQL 同锁序回收三范围的剩余额度一次；只在 SQL 成功确认后能重新 Allocate | TTL 到期、日切、进程重启、单侧确认、Valkey 状态丢失均不是安全释放证明；隔离未知 exposure，旧 owner/旧回执不能回收或恢复已回收余额，重复回收 no-op |
| Funding update / Freeze / Unfreeze：command_id+expected_version | 财务审批只提交命令，DSP SQL 按 funding account 锁 CAS 和审计，进入 fencing，停新 grant；运行时以同一命令原子提升 account epoch、拒绝旧 epoch 的 Hold/AuthorizeBid，并停旧 owner。验证所有在途授权/unused 区间已 fenced 或持久隔离后，DSP SQL 确认新 policy 和状态 | 两存储不是分布式原子事务；冻结请求到有效确认期间明确 fencing/pending，旧 grant 上限已计 R、在运行时 fence 生效前可能继续消耗已授权 grant，fence 生效后只允许先前已获授权的在途结算，不能声称即时停止；命令重试等价 no-op，丢回复/断联不确认解冻、不新发授权 |

**下调/争议/故障语义**：

1. 上限下调、预付撤回、拒付、争议冻结及解除均走上述版本命令，同一账户 freeze 先于新的额度分配；冻结/调整请求在 SQL 接受后禁止新 grant，运行时 fence 生效前已有授权仍由既有 R 覆盖；若不能证明 fence 已生效，状态保持 pending 且禁止解冻/重发 grant。有效状态对外仅在 fence 确认后显示；不假定 SQL 与缓存同步成功。已签承诺继续按原 token/价格范围验签结算，不能用新 fence 拒绝真实旧账；fence 只阻止新的授权或旧 owner 的余额操作。
2. 新 L 或 P 低于既有承诺、或新增 F 导致超额时，记为已授权在途/既有债务暴露，available=0；先回收已证安全的 unused，不撤销有效 hold、不抹账。争议金额如果已经在 U/R 中，F 不重复增加；额外冻结 F 只覆盖独立未计入的义务，保留 dispute_id、金额及审批版本。不可解释差异/无法确定风险时整账户冻结；只有核销凭据、审批及新 epoch 已确认后按剩余可用额恢复新 grant，旧 epoch 永不解冻复活。
3. 日切/活动删除/实验结束/Deal 暂停只停止新准入，不释放已签承诺。旧日 grant 不可供新日发 bid，全部活动仍共用 advertiser funding account；迟到结算按签发 grant 所绑定的原日预算记入，财务发生日按权威 occurred_at 单报；跨日 R 持续占用直至终态。预算日与资金账期不可混用。
4. SQL 是资金守恒事实源。运行时丢状态后暂停该账户新授权，找回 grant、持久化授权记录与权威事件水位逐机会核对；未证明 unused/held 的部分完整保留 R，不能通过重建缓存补发。重建使用新 epoch 与单 writer fencing，恢复审批/冻结状态、再开放。任何一侧未知，优先保留已授权上界。

**07.4 的精确验收矩阵（真实 SQL + 运行时适配器，多副本）**

| 编号 | 竞态 / 条件 | 精确断言 |
|---|---|---|
| F1 | L=100、U=40、R=30、F=0；跨 campaign、A/B 组、Deal、两个 replica 合计申请 50 | 新 grant 合计至多 30；按允许部分申请的夹具强制合计 30，R=60、available=0；任一预算约束失败均不留下其他范围占用；重复 grant/hold 不增加 R |
| F2 | 上例 10 已授权 held 正常 settle；确认付款20；重复付款与全额冲正重放 | settle 后 U=50、R=50、available=0；付款后 U=30、R=50、available=20，等价重放不再变化；冲正仅按原单扣 U 或产生已清偿贷项，不能重复释放 |
| F3 | L 由100下调至50（U=40、R=30），并发旧 writer 授权；F 单独测试已在 U 中的争议10与独立冻结10 | 请求后无新 grant；runtime fence 之后无旧 epoch 新授权；旧在途照结，回收已证 unused 前 available=0、暴露20；争议已在 U 时 F=0，独立冻结时 F=10；解除后只使用权威新余额，新 epoch 不复活旧 grant |
| F4 | 预付 P=100、R=80，再授20，授权其中20并 settle | settle 后 P=80、R=80、available=0；消费不是新增额度；实际确认退/入金按版本命令更新，重复不变化 |
| F5 | 日切、实验暂停、Deal 结束、失联、TTL、SQL/Valkey commit 丢回复与旧 owner 复活 | 不重发余额；未证终态的 R 保留；迟到真实接受结算原 grant 日，异键/异额冲突隔离；全部未知查证/安全回收后逐事件差异为零 |

每项记录账户/日/生命周期/子范围的变更前后数值、epoch、幂等键与权威账本事件；必须通过并发属性测试、故障注入、真实多副本 E2E。若 07.4 无法提供上述证据，仅 07.1–07.3 只读子账可验收，**禁止宣称授信/预付硬门禁已实现或 Verified**。

## 3. 可独立交付的 PR 顺序

1. [ ] 07.1 金额/交易/合同口径；独立验证及记录证据。
2. [ ] 07.2 读模型与复式子账；独立验证及记录证据。
3. [ ] 07.3 对账工单/账期/审批；独立验证及记录证据。
4. [ ] 07.4 按 §2.1 冻结资金执行协议及 F1–F5；实现 DSP 单一资金事务、运行时三约束/回收与风控沙箱（未完成不得称硬门禁）；独立验证及记录证据。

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
