# SPEC-09 · 在线实验、互斥层与增量评估

状态：Draft（待实施）｜阶段 C｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-03](03-measurement-contracts.md)、[SPEC-07](07-finance-reconciliation.md)、[SPEC-08](08-attribution.md)｜用户差距维度：5,1｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

dsp/internal/dsp/simulation/experiment.go 已离线稳定分桶、权重与独立预算；在线分配、配置持久化、统计检验未完成。

在线 A/A → A/B → 有限广告增量实验；先合成/内部沙箱，不把模拟收入当业务收益。

## 2. FR · 需求与架构契约

- ExperimentConfig(tenant,id,layer,unit_type,allocation,variants,start/end,metric,guardrails,seed,version,state)；状态 draft→approved→running→paused/completed，版本冻结。纯函数确定分桶 HMAC(tenant/layer/unit/seed)，组内变体不随发布抖动；exclusive layer 同一对象最多一实验，overlap layer 仅允许经注册的独立实验/互斥交互策略。无许可 subject 时用请求/集群随机化且不宣称用户级实验。
- assignment 与 actual exposure 分开记，ITT 以分配为主，避免只比较赢家；控制/实验使用 07 同一 DSP funding account 下的隔离预算账户或硬份额，不能互抢额度、独立授信或重复扣费；分组在排序前，保留权威安全与预算。
- 启动前注册主要指标、最小可检测差异、样本量/power、显著性 alpha、固定窗口/成熟延迟、SRM 检验及多重比较控制。按随机化单位聚类计算 CI；连续查看仅用预定义 sequential 方法，不能看到赢就停。A/A 校验偏差；SSP 收益和 DSP ROAS 都要报告 guardrail。
- Lift/geo split：经隐私审批的随机留出（不投放或合规对照）、地区成组匹配、前期平衡检验、避免地域泄漏，ITT 增量转化、iCPA、iROAS 与误差；低样本不得发布提升结论。Console 提供实验草稿、预估样本、暂停与报告；运营批准后开流。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 09.1 配置及稳定分桶；独立验证及记录证据。
2. [ ] 09.2 运行时隔离和分流；独立验证及记录证据。
3. [ ] 09.3 A/A 与统计报告；独立验证及记录证据。
4. [ ] 09.4 增量留出；独立验证及记录证据。

## 4. AC · 验收测试

- A 100k 合成单位重复分配一致、租户隔离、配置版本稳定；权重与统计误差符合预设检验；同互斥层无重叠，缺授权 unit 不被强行追踪。
- B A/A fixture 无系统性偏差；注入样本比例异常（SRM）、重复/迟到转化、缺失 exposure、污染组、余额耗尽，系统正确报告/暂停；固定统计金样比较置信区间、p 值和增量。
- C 正式实验至少需要预先定义的成熟周期和有效样本量，主要指标 CI 达到事前门槛，同时预算/安全/账务零违规、无劣化超过 guardrail；否则保持控制。
- D 真实 E2E 分桶→出价→曝光→转化→报表→暂停；所有组账本可核对，模型不绕过预算。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

全局/租户/实验 kill switch，暂停新分流，已分配/曝光继续归因；不重新解释已开始实验的桶或窗口。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
