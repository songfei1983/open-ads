# SPEC-03 · 隐私信号与可追溯事件基础

状态：Draft（03.1 合成契约已冻结）｜阶段 A｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-01](01-release-security.md)、[SPEC-02](02-tenant-rbac.md)｜用户差距维度：2,3,5｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

已有 identity.Policy、DMP gate/revocation、SSP user/device/regs 原始透传给 allowlisted DSP、曝光/点击/转化及 Outbox。当前透传不能等同目的限制和完整 GPP 解析。

建立统一的目的授权、事件版本和分析投影，服务原有权威表不重建；首期合成数据，不改变 CPM 计费。

## 2. FR · 需求与架构契约

- 输入分成传输 DTO、可信 ConsentDecision、最小化 ContextSignal。校验 GPP/适用 section、TCF 信号及 no_identity/撤回，未知、缺失或拒绝时只走经允许的无身份上下文投放；不把 GPP 当合规证明。
- 权威所有者为 DMP consent application。03.1 定义策略及决定；03.2 基于现有 DMP gate/revocation 实现 ConsentAuthority/ConsentGate，不依赖 06 图谱。identity 包只承载类型及验证器。DMP 持有授权来源、策略版本、撤回 tombstone 与可重建共享门禁 epoch；CMP/伙伴信号只是输入，SSP/DSP 不得自行签发 allow。
- 决定为短期签名断言（初拟 TTL ≤60s、且不超过上游许可有效期），含 tenant、purpose、region、provider、受控 subject_ref（匿名可空）、policy_version、consent_revision、deny_epoch、audience/recipient、issued_at、expires_at、key_id、request binding 与规范化摘要；mTLS 服务身份及签名校验，缓存按租户/用途/recipient/revision 隔离，不延长 TTL。事件只写 consent_decision_ref，不记录可重用断言。
- 每次身份相关使用/出站须在 DMP 共享实时门禁 admission + finalize 检查 epoch、撤回版本、用途及有效期；缓存不能替代最后检查。撤回先建立 deny fence 再排空在途、持久化确认。以 finalize 授权提交作为线性化点，fence 前已获准的外部披露不可撤回但禁止后续使用；fence 后尚未 finalize 的拒绝。授权提交后到真正交付的有界 lease 须追踪至交付/安全取消；撤回确认须等待此前所有在途 handoff 完成或可证明取消，不因 finalize 先返回或 TTL 到期而提前确认，未知保持 pending。跨服务新用途重新检查。门禁失联、版本/签名/时间不符、未知均 deny identity，允许的上下文独立处理；已确认财务事实不删除。
- 首期单 imp 供应链字段归 03.2：定义并交付 OpenRTB 2.6 source.schain（ver、complete、顺序 nodes、asi/sid/hp 及许可的可选字段），有界节点/长度、类型、非法域名/重复环路校验，保留来源与完整性，缺失/未验证显式 unknown，不把自报链视为可信或补造节点；授权下最小透传。04 消费规范化结果验证卖方，06 不负责 schain，13 复用契约扩展多 imp/pod。
- 事件 envelope（逻辑契约，不强制全库重构）：schema_version、tenant、event_id、event_type、auction_id、imp_id、bid_id、source、occurred_at/received_at UTC、currency & amount_micros（若适用）、config/policy/model/experiment_version、consent_decision_ref；可选有期限伪名仅在授权时存在。机会/出价/胜负/加载/计费/可见/点击/转化/退款分类型且互不隐式生成。
- SSP/DSP 各自事务 Outbox→独立分析库 ClickHouse；消费按 tenant+source+event_id 去重，版本冲突隔离，checkpoint、水位线、迟到修订、DLQ；不以 ClickHouse 去重引擎作为账本正确性保证。定义不可逆匿名聚合、保留期、删除/撤回传播和审计；不采原始邮箱/手机/IP 或高基数标识进日志。
- 用版本化 schema/金样跨服务契约；双读/影子投影对比现有统计。拟议导出 API 仅经 02 资源授权、按水位线异步分页。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [x] 03.1 [数据字典、隐私矩阵与合成金样验证](../../reviews/spec-03-1.md)。
2. [ ] 03.2 DMP ConsentAuthority/实时门禁、入口最小化与单 imp source.schain 契约测试；独立验证及记录证据。
3. [ ] 03.3 Outbox 投影及水位；独立验证及记录证据。
4. [ ] 03.4 撤回与分析一致性；独立验证及记录证据。

## 4. AC · 验收测试

- A 两副本同 revision 缓存，撤回先建立 fence；旧断言、过期/错签名/错 recipient/tenant/purpose、epoch 变化、门禁失联及在途 finalize 顺序均测试，撤回确认后不能使用旧标签。未授权字段不出现在 bid、事件、训练或日志。单 imp schain 有效、缺失、错版本、越限/成环及合法透传金样交付给 04，无需等 13。
- B 重复、乱序、丢回复、坏 schema、迟到退款、消费者崩溃恢复，权威事实只记一次；逐事件对账而非总额抵消。
- C 验证数据截止、分母、成熟窗口和保留删除；同一币种 fixture 与现有 CTR/CPC/ROAS 输出一致，零分母显示未知；合成事件不得混入真实指标。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

新投影可停并重放旧事件；新权限决策未知时只允许合同规定的上下文流量，不回退到失效授权。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
