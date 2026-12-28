# SPEC-06 · 许可驱动的身份解析与 CRM 匹配

状态：Draft（待实施）｜阶段 B｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-03](03-measurement-contracts.md)、[SPEC-05](05-targeting-frequency.md)｜用户差距维度：3,5｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

DMP 快照、伪名解析/撤回、门禁和 retain worker 已有；不是跨端身份图谱。

确定性、第一方、目的受限的图谱先行，UID2/ID5 适配器用官方测试身份；概率连接仅另行评估，不用于未经授权的跨端追踪。

## 2. FR · 需求与架构契约

- DMP 新增 IdentityResolver/ProviderAdapter，复用 [SPEC-03](03-measurement-contracts.md) 已交付的 ConsentAuthority/ConsentGate，不另建签发端、授权缓存真相或撤回版本体系；每次图谱解析/合并/出站消费 03 受限决定和门禁。边记录 tenant、namespace、subject_ref、link_source、purpose、consent_ref、valid_from/to、confidence、provenance、policy_version；同租户且同目的的显式 deterministic link，可撤销。禁止全局邮箱哈希当主键；CRM 规范化/密钥化映射在受控导入边界，明文数据不落分析库，外部供应商按其协议处理哈希/加密。
- UID2 使用官方 DSP/发布方流程、token 解密验证、key refresh 与 opt-out webhook；ID5 伙伴 onboarding/官方加密标识与 consent 校验。EID source allowlist，过期/撤回/missing 只上下文；需要真供应商账号或合同另行批准。禁止绕开 ATT、GPP 或设备信号拒绝。
- 图谱维护异步 merge/split/expire/tombstone 及证据、全部衍生 audience 与频控/归因传播；撤回优先于缓存，未知结果拒绝身份相关操作。跨端归因只接经过授权的确定性边，概率模型如需试验须做单独 DPIA/伦理评审、离线聚合评估和明确审批；默认禁用。
- DMP 同一权威 gate 是实时许可执行点，ClickHouse historical edge 不当强一致授权源；06 边增加 link_revision，独立于 consent_revision 但共用 03 的 deny_epoch/fence。撤回或 split 先阻止新解析及旧边 finalize，再推进持久化版本、失效衍生快照和发布删除事件；新边不能复活旧许可。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 06.1 许可边与撤回协议；独立验证及记录证据。
2. [ ] 06.2 合成 CRM 确定性匹配；独立验证及记录证据。
3. [ ] 06.3 UID2/ID5 官方测试 adapter；独立验证及记录证据。
4. [ ] 06.4 授权及删除联验；独立验证及记录证据。

## 4. AC · 验收测试

- A 合成样例 A、B 两设备经用户授权同一 CRM 账户→确认为同一 subject，tenant T2 即使同 hash 不关联；撤回任一目的→阻止后续查询并标记衍生数据，保留不含身份的必要财务事实。
- B 错 key/过期/未同意/供应商 outage/opt-out 丢回复、并发 merge/split 响应正确，与 03 的签发/撤回契约跨 SSP/DSP 联验，旧 consent_revision 或 link_revision 在 fence 后被拒，边变化不扩大 purpose；不存在明文 PII 或可逆 token 日志。
- C 测试报告按 provider 覆盖率、错误/unknown、撤回延迟与 link precision；未通过官方 sandbox 和合同验收不得称 UID2/ID5 生产接入，不用合成 match rate 宣称商业效果。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

逐 namespace 开关，关闭 provider 后新身份解析停止，撤回、删除应继续可用；不能恢复已撤销 link。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
