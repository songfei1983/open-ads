# SPEC-04 · 流量质量、可见度与品牌安全

状态：Draft（待实施）｜阶段 B｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-03](03-measurement-contracts.md)｜用户差距维度：2｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

P6 已有曝光拒绝/重复指标、复核记录与 Web IntersectionObserver 50% 连续 1 秒采样（ssp/internal/ssp/render/viewability.js），暂无第三方认证或有标注在线 IVT 拦截。

首期严格限定 Web Banner：先分类/观察，再按证据拦截。04 只交付通用测量状态/验证口契约及 Web Banner 采样；视频、移动端、app-ads.txt、OM SDK 适配及合规/真机测试归 [SPEC-15](15-creative-ecosystem.md)，不进入 04 的 FR/AC 分母。

## 2. FR · 需求与架构契约

- SSP 入口/事件消费层引入 QualityEvaluator 与 VerificationProvider，返回 allow/review/block/unknown、原因类别、证据引用、有效期及版本。GIVT 风险规则（已知机器人/授权供应链/协议异常）、SIVT 离线信号（高度异常重复、频率、跨来源一致性、难以解释的设备声明）分开统计；重复回调本身是幂等现象，不能直接认定欺诈。禁止以未授权设备指纹或敏感推断建立身份。
- Web 供应链校验结合 ads.txt、sellers.json 和 [SPEC-03.2](03-measurement-contracts.md) 已交付的单 imp source.schain；缓存可信清单并限时刷新，区分自报链与验证结果。06 不涉及供应链，13 复用字段扩展多 imp/pod；app-ads.txt 归 15；不可访问明确 unknown，保留站点例外、规则版本与人工复核。MRC IVT 是标准参考，内部规则≠认证。
- 通用测量契约：measurement_id、event_ref、format、provider、policy_version、measurable/viewable/not_viewable/unmeasurable、observed_at、reason；与 billable 分离。04 只实现 Web Banner 一般 50%/1s（大尺寸等适用类别单列，未支持不擅用阈值），跨域 iframe、隐藏 tab、失败/未知单列。VerificationProvider 在此交付输入输出及 fake contract；15 按格式扩展，不另造计量入口或计费事件。自报 JS 不能称第三方验证。
- 品牌安全按内容分类及广告主适宜度策略，采用版本化 IAB Content Taxonomy、风险级别、Web 域名白名单和未知策略（应用类别随 15 扩展）。内容分类异步缓存，不在竞价同步调用外部 AI；规则/供应链/模型评价独立。DSP/SSP 都消费必要的、许可的安全结果。
- 复核工单：待审→已判定→申诉→关闭，限定角色，保存证据与规则版本。影子标记→合成流量→小规模灰度；后置无效曝光调整交给 07，不删除底账。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 04.1 事件质量分类与供应链 adapter；独立验证及记录证据。
2. [ ] 04.2 可见度/分类影子；独立验证及记录证据。
3. [ ] 04.3 有标注评估、工单；独立验证及记录证据。
4. [ ] 04.4 灰度与回退；独立验证及记录证据。

## 4. AC · 验收测试

- A 独立标注集按来源和时间切割，估计代表性自然流量 IVT 基准率及 CI；训练可重采样但不能把平衡验收样本的原始 precision 当线上值。分层抽样须公开抽样概率并加权回自然分布，报告 TP/FP/TN/FN、precision/recall/FPR、各层样本量与 95% CI（按独立单位聚类，预注册最小样本与 power）。自动拦截候选需 precision 95% 下界 ≥99%、FPR 95% 上界 ≤0.5%，同时报告自然基准率敏感性（非 MRC 阈值）；基准率未知、样本不足或未达则仅观察/人工复核，Web 观察子项可验收，自动拦截保持 blocked。
- B Web Banner 49%/50%、999/1000ms、隐藏页、中断、不可测、迟到重复均有测试；可见率分母为可测量，另报 measurement rate，不多扣费。视频 1999/2000ms、OM SDK 失败和合规/真机 AC 归 15，不计入 04 分母。
- C 可信/伪造 schain、未授权卖方、分类 unknown/过期、上下文策略差异、人工申诉，验证不影响合法回放；现有 16 E2E 全过。
- D 记录规则命中、疑似 IVT、拦截与误报、审核时间；启用前双样本压力对比，通过 SPEC-01 性能门禁。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

误报护栏或未知率超阈值退回观察；保留安全硬拒绝与授权策略。按规则版本撤回，已入账只以授权调整分录纠正。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
