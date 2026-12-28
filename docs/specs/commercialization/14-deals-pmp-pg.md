# SPEC-14 · PMP、Preferred Deal 与 Programmatic Guaranteed

状态：Draft（待实施）｜阶段 E｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-02](02-tenant-rbac.md)、[SPEC-07](07-finance-reconciliation.md)、[SPEC-12](12-yield-header-bidding.md)、[SPEC-13](13-openrtb-multi-imp-pods.md)｜用户差距维度：1,4｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

当前仅公开一价拍卖+已发布 placement policy/endpoint allowlist，未见 deal 交易与保量计划。

PMP 私有竞价→preferred 固定价非保量→PG 保量单独验收，先沙箱合同，真实商务条款/违约责任另批。

## 2. FR · 需求与架构契约

- Deal aggregate：tenant、seller_org、buyer_seat、deal_id、eligible_inventory、currency/price/floor、priority、validity、creative restrictions、contract_version、guaranteed_qty、pacing/forecast；draft→negotiated→approved→active→paused/expired/completed。双方授权、审计及变更版本；不同租户跨组织交易只能显式关系。
- OpenRTB imp.pmp/private_auction/deals 与响应 bid.dealid，wseat/wadomain 匹配；未授权 seat、日期、库存、币种、底价不参与，高价公网不能绕过 private_auction。优先级明确：保量预留（批准后）、preferred 按合同机会、private vs open auction 有版本策略；不把所有 Deal 当成保量，不从广告主预算透支保量。
- PG：预估可售库存/合同占用、安全 buffer，保量库存预占和交付单独权威状态、节奏和补量/暂停规则；资金预占一律走 07 同一 DSP funding grant，合同系统不得另分配信用；无法保量须拒签/预警，而非硬撑超预算。PG 的有效曝光结算按 07，计费版本、迟到/IVT 与 makegood 独立。预估模型与实际交付偏差持续输出。
- Console 合同、可售库存模拟、审批、交付曲线、未完成/争议、续期；先内部合成租户。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 14.1 PMP 私有拍卖；独立验证及记录证据。
2. [ ] 14.2 Preferred 合同；独立验证及记录证据。
3. [ ] 14.3 PG 预测/预留；独立验证及记录证据。
4. [ ] 14.4 真实沙箱与账务对照；独立验证及记录证据。

## 4. AC · 验收测试

- A private auction fixture：未授权更高价不得赢，错 dealid/seat、过期、currency、创意不合规拒绝；preferred 固定价和 open fallback 按合同且可审计。
- B PG 模拟 1000 合法曝光目标，库存不足、并发竞争、预算不足、暂停/恢复、迟到/冲正，权威预占不超库存/预算，实际有效交付和差额可数。
- C 金样验证 deal floor、佣金与合同币种、优先级、重复通知；三方对账逐笔解释；旧 open auction 不变。
- D 真实 E2E 供应侧发起→授权 DSP 出价→成交→计费/结算→周期报告；真实 PG 合同及库存预测误差门槛需商业方批准。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

关闭新 deal 流量或暂停合同，已有交付和预算继续结算；无法满足 PG 的合同走人工处置，不默默转公开拍卖。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
