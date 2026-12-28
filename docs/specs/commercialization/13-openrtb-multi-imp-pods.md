# SPEC-13 · OpenRTB 多展示位、视频 Pod 与协议一致性

状态：Draft（待实施）｜阶段 D｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-01](01-release-security.md)、[SPEC-03](03-measurement-contracts.md)、[SPEC-05](05-targeting-frequency.md)、[SPEC-07](07-finance-reconciliation.md)｜用户差距维度：1,6｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

SSP adapter/http/server.go 限 len(Imp)==1，auction.Request/Outcome 单赢家；DSP decision.Request 有 ImpressionCount 但单 Response。已有 Banner、受限 VAST4.2，DSP seat 回显。

先修复/冻结单 imp profile 的 ID/seat/no-bid 契约，再独立 multi-imp，再 pod；内部租户限量启用并保持旧 SDK API 兼容。

## 2. FR · 需求与架构契约

- 以 OpenRTB 2.6 选定发布版规范形成 profile 与支持矩阵，外部 DTO 与内部 AuctionOpportunity/Impression/ValidatedBid/SupplyOutcome 分离。保留调用方 imp.id，不假定 1，响应按对应 bid.impid；明确 request/seat/deal/currency、nbr/no-bid 和扩展字段。复用 03.2 已交付的单 imp source.schain、device/regs 和字段最小化契约；13.1 修正单 imp ID/seat/no-bid 兼容与映射，13.2/13.3 扩展多 imp/pod，不重定义字段或放宽隐私。先形成 golden fixtures 与外部接口文档。
- Multi-imp：请求级 max body、max imp（建议初始 8）、总 deadline tmax、跨 imp 公平并发及 fanout 上限；每 imp 独立 placement/policy/floor/winner/reservation/notice/event key，同一 request snapshot。DSP 返回每个 imp 的合法候选，失效 imp 的处理与整体错误 profile 明确。跨 imp 共享预算及 07 单一 funding grant 原子保护，05 同一频控契约逐机会占用；一次 request 部分填充，单 imp 失败不丢已成功项，未使用预占释放。
- Pod 单独设计 slot/duration/podid/sequence、动态或结构化 pod、duration 总上限、mincpmpersec、广告主/品类排他、创意重复禁止及 placement 合同；有界组合优化（可解释确定性 tie-break），无可行组合 no-fill/部分填充按合同；每 slot 独立计费/回调，绝非简单多 imp 拼接。供给/渲染方控制真正播放，VAST 交互与安全由 15。
- 通知唯一键增加真实 imp/pod_slot 等语义，迁移先读旧 key，避免把旧 token 当新 token；全链路 trace 关联 request/imp/bid（日志脱敏）。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 13.1 单 imp 兼容 profile；独立验证及记录证据。
2. [ ] 13.2 multi-imp 独立预算/回调；独立验证及记录证据。
3. [ ] 13.3 pod 优化；独立验证及记录证据。
4. [ ] 13.4 协议/容量联验；独立验证及记录证据。

## 4. AC · 验收测试

- A 旧单 imp 与 baseline 完全兼容；自定义 imp.id、多个 seat、错误/重复 ID、超限/未知协议、币种与 floor、未知隐私字段等 fixtures；API 文档与实际 handler 测试匹配。
- B 三 imp 一高价填充、一无匹配、一超时，响应只含匹配赢家且 impid 正确；并发预算只允许部分中标，金额/hold/通知精确；重复每 imp 曝光不会串账。
- C 30 秒 pod fixture，候选 15/20/10/15 秒及冲突品牌，验证最优合法组合、时长/排他/顺序约束、确定 tie-break、取消和迟到回调；无合法组合不得超长播放。
- D 每请求和每 imp QPS 分报；1/4/8 imp 及 pod 的 P95/P99、CPU、内存、fanout 受限，现有门禁不回退，新档显式制定；真实 E2E 覆盖部分填充及视频 pod（若未接真实播放器标 sandbox）。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

按 endpoint profile/placement 能力开关；旧请求继续单 imp 路由，旧 token 仍按原版本处理，已发布新多 imp 请求不能错误拆单重试。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
