# SPEC-10 · pCTR/pCVR 特征、训练与在线预测

状态：Draft（待实施）｜阶段 C｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-03](03-measurement-contracts.md)、[SPEC-04](04-ivt-viewability-brand-safety.md)、[SPEC-08](08-attribution.md)、[SPEC-09](09-experiments-lift.md)｜用户差距维度：1｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

dsp/offline 的 PyTorch 基线、prediction/model.go、离线 bid-sim 以及 HTTP 响应后影子打分已存在，仅以广告位等有限特征打分，不改变在线报价。

从可复现训练 → 候选级影子 → 有限评分发布；首个可用模型采用校准的 LR/轻量模型，比较更复杂 GBDT/深度模型，非必要不增外部服务。

## 2. FR · 需求与架构契约

- FeatureSchema: 请求时可得且获准使用的 placement、format、device class、hour、campaign/creative 历史聚合等，有版本/缺失值/有效期/来源；point-in-time join 禁止未来信息泄露。曝光→点击训练 pCTR；成熟点击→至少一次目标转化训练 pCVR|click；曝光后转化如需另建标签。落败未曝光不得标负。
- 数据集冻结 cutoff、租户、归因/质量版本、样本窗、训练/校准/时间外测试分割；报告 bias（选择偏差、冷启动、样本稀疏）、privacy deletion。模型 registry 记录 feature hash、artifact digest、training commit、指标、校准、有效期、审批、数据类别；合成模型仅开发环境。
- Predictor 接口接收候选+FeatureVector，输出概率/不确定/版本；加载于 DSP snapshot 或独立不可变 model snapshot，热路径批量本地推理、有界候选与 deadline，禁止同步特征远程调用；离线和 Go 同 artifact 逐样本比较，策略层不依赖 ML 框架。
- 影子先对所有合格候选采样，在真实曝光/成熟转化可观测时关联结果，避免只观察预测均值。记录 LogLoss、Brier、PR-AUC、校准 ECE、分层覆盖/漂移；缺特征、NaN、超时、checksum、租户不匹配退 fixed CPM 或基线。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 10.1 标签与特征契约；独立验证及记录证据。
2. [ ] 10.2 离线训练/校准；独立验证及记录证据。
3. [ ] 10.3 artifact registry 与 Go 推理；独立验证及记录证据。
4. [ ] 10.4 影子评价；独立验证及记录证据。

## 4. AC · 验收测试

- A 相同数据/seed/schema 可重现（容差与制品差异说明）；跨语言 1k 固定输入概率绝对差 ≤1e-6（或事先审批的模型精度预算），范围 [0,1]，异常拒绝。
- B 时间外校准集与测试集严格分离；初始晋级需 LogLoss/Brier 优于固定历史先验、ECE ≤0.03（样本量/置信区间足够并按关键分层报告），否则不晋级。合成只用于验证管线。
- C 影子启闭同请求同赢家/金额/账本，10k 候选压测对比；初始推理增量 P99 ≤2ms 且 SPEC-01 整体门禁通过，超预算自动缩小候选/回退。
- D 测试 schema 演进、模型过期、损坏、跨租户、撤回和冷启动；全部有 fallback 指标与模型版本。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

配置发布模型可快速切回已批准兼容制品或 fixed CPM；过期/撤回模型不可重新启用；旧版本 artifact 审计保留但不能访问已删除原始身份数据。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
