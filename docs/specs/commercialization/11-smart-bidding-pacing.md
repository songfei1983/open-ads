# SPEC-11 · 在线智能排序、oCPM、tCPA、tROAS 与投放节奏

状态：Draft（待实施）｜阶段 D｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-05](05-targeting-frequency.md)、[SPEC-07](07-finance-reconciliation.md)、[SPEC-09](09-experiments-lift.md)、[SPEC-10](10-prediction-platform.md)｜用户差距维度：1｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

现有 DSP fixed CPM、候选召回、日/生命周期预算和日内节奏，以及 P4.5 离线 target CPA/ROAS 回放；当前无模型在线决策。

先 CPC/转换目标价值排序，再逐个策略（oCPM/tCPA/tROAS）小流量试验；本阶段仍按合法 CPM 曝光计费，非 CPC/CPA 结算。

## 2. FR · 需求与架构契约

- BidStrategy 算子 FixedCPM、OptimizedCPM、TargetCPA、TargetROAS，与候选 Predicate、Predictor、PacingController 独立；LineItem 增加 versioned objective,target,max_cpm,min_cpm,exploration_bound,fallback。p=Pr(click|imp)×Pr(conv|click)（点击后一次目标转化假设）；若按 CPC 价值，期望千次价值=1000×pCTR×单点击价值；按 CPA 目标，CPM ceiling=1000×p×目标 CPA；tROAS ceiling=1000×p×预期每单净收入/目标 ROAS 倍数。评分与出价分离，所有量纲一致，ROAS 不除以转化价值。直接曝光转化另模型，不能重复相乘。
- 期望价值上限与实际报价分离：受 maxCPM、合同、market win-probability、pace multiplier 及风控约束，候选排序用受限预计收益/成本，不宣称适用于所有目标。原 SSP first-price 仍按合法报价裁决；向下取整微单位，防溢出/NaN；floor 大于策略上限则 no-bid，不能任意抬高。
- 节奏采用历史流量曲线+限幅 PID/比例控制等可解释策略，对日/生命周期目标、消耗、赢率、转化延迟进行异步调节；提供 warmup、低样本冷启动、跨日切换和暂停恢复。预算租约仍是硬上限；07 的唯一 DSP funding grant 同时约束日/生命周期/授信或预付，探索仅在其内独立预算分配，不新增余额分配者。
- 先复用 dsp/internal/dsp/simulation replay 验证固定、目标策略和异常；反事实回放不知落败结果，不声称 ROI 提升。再影子+SPEC-09 预注册在线对照，按成熟窗证据逐步 1%→5%→25%→50%，每一档手动批准。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 11.1 目标策略纯函数/回放；独立验证及记录证据。
2. [ ] 11.2 pacing 与风险约束；独立验证及记录证据。
3. [ ] 11.3 在线影子；独立验证及记录证据。
4. [ ] 11.4 按实验晋级；独立验证及记录证据。

## 4. AC · 验收测试

- A pCTR=.02、pCVR=.05、tCPA=20 USD 时 ceiling=20 USD CPM；同 p=.001、期望净收入 100 USD、tROAS=4 时 25 USD CPM；max=10 USD CPM 时分别 min(20,10)=10、min(25,10)=10。0/缺失/极值、退款收入、不同币种和舍入金样。
- B 预算不足、cap/隐私/质量不符、共享存储故障、模型超时及并发/重放，超支/重复扣费=0；全部 existing E2E 通过。
- C 纯离线结果不批准全流量。每策略预定义 CPA 或 ROAS 主指标、最小提升、预算完成率、收益/填充/延迟护栏，95% CI 满足事前目标且无重大劣化；缺真实数据维持影子。
- D 对 1k/10k 候选和流量日曲线变动验证反馈稳定、不会持续振荡；策略切回 fixed CPM 账本与在途租约正确。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

独立策略开关、暂停新增实验分流；固定 CPM 安全回退仅用批准配置，已有预占继续结算。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
