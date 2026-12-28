# Open Ads 商业化能力演进 Roadmap

2026-12-28 JST · 状态：拟议规划，未开始实现 · 基线 `main@df89189`（PR #69 合并后）。

**目标：构建与主流 DSP/SSP/Ad Exchange 功能及工程质量可对照的开放广告平台。** 以受控 Web 程序化交易为第一个可运营纵切面，再覆盖智能优化、私有交易、原生/视频生态和规模化。功能可比不等于 Google 或其他主流平台的实际收益、库存规模、客户体量、认证/合规或 SLA 相当；所有这些需要独立事实证明。

[文档首页](../README.md) · [SPEC 总入口和统一 DoD](../specs/commercialization/README.md) · [当前外部接入手册](../guides/external-sla-observability.md) · [可移植性](../guides/middleware-migration.md) · [交叉评审修订记录](../reviews/commercialization-roadmap-spec-resolution-2026-12-28.md)

## 1. 以现有能力为起点

不是从头搭建。以下以当前代码及历史记录为依据，本次为静态盘点，没有重新运行服务、训练或压测。

| 用户提出的六维差距 | 已有可复用事实 | 必须补齐 / 不得误报 |
|---|---|---|
| D1 竞价/智能 | SSP first-price，静态 placement floor；DSP 固定 CPM、候选索引、受众筛选、预算租约/日内 pace；[PyTorch 基线、Go shadow、离线 CPA/ROAS](../reviews/p4-prediction.md) | 候选在线预测/校准、oCPM/tCPA/tROAS、动态 floor/Prebid、multi-imp/pod、PMP/PG |
| D2 质量/品牌 | [P6](../reviews/p6-p13.md)、Web [viewability.js](../../ssp/internal/ssp/render/viewability.js) 已有 50% × 1s 观察，与曝光计费分离；创意审核和摘要校验 | IVT 的有标签评估/拦截/申诉、供应链真实性、OM/第三方验证、品牌分类；当前没有 MRC/OM 认证 |
| D3 定向/身份 | [DSP Targeting](../../dsp/internal/dsp/control/dto.go) 域名/路径/尺寸、受众包含排除、pace；DMP 快照/门禁/撤回，有限 user/device/regs 透传 | 上下文设备/地理/天气/时段、频控、授权图谱、UID2/ID5/CRM、目的限制与删除传播 |
| D4 商业结算/RBAC | 已有 SSP payable、DSP spend、租约、Outbox、冲正、跨服务逐事件核对，SQL tenant 作用域；管理 token 和默认租户 | 正式组织/成员/RBAC、操作者审计、账期/多币种 FX/佣金/发票/风控及争议；合成账与真实资金/税务明确区分 |
| D5 归因/实验 | [计量进展](../reviews/measurement-web-tag-progress.md)、点击引用、购买/退款版本与基础归因；[P7](../reviews/p6-p13.md) 已离线分桶 | 版本化 Last-click/linear/time-decay、多触点/成熟窗、Apple 隐私 postback、在线互斥层、显著性及增量 |
| D6 高可用/生态 | [外部接入复核](../reviews/external-onboarding-readiness-2026-12-25.md) 后续已有 HMAC、DSP seat、IP/限流、回调持久化、素材 partner API 和人工审核；Docker/OTLP、发布门禁 | 跨副本安全、完整协议、可靠 HA/DR/容量、DCO/HTML5/MRAID/视频和合规辅助机审；原生 SDK 历史明确跳过，需独立立项 |

### 工程证据基线（历史受测候选，非当前生产承诺）

- [核心验收](../reviews/core-acceptance-2026-12-27.md)：57ff271 固定默认核心 40/40 包、真实集成门禁 34/34 包均 ≥85%，全仓 81.52%/83.37%；真实 E2E 16/16（13 项必测 + 3 额外），608 集成 race 项无跳过。
- [回归压测](../reviews/go-regression-review-2026-12-27.md)：d232637b 在本机 300 QPS ×10min 实发/接受 180,000，P99 完整操作 26.99ms，360,000 通知送达，账本一致；不是公网 SSP/DSP 各自 P99，也不是正式 30 分钟验收。
- df89189 合并了新质量基础与 CI 修正，现有 main 门禁仍沿用；独立机 300 QPS ×30min、生产认证、真实收益和多区 HA 均未验收。

## 2. 五阶段交付与放行条件（按能力依赖，而非虚构日期）

| 阶段 | 可以交付什么 | 退出门槛 | 不得提前宣称 |
|---|---|---|---|
| A P0：可信底座 | 01 发布/安全，02 租户 RBAC，03 事件/隐私及单 imp schain | 原核心/E2E 不退化，拒绝越权和重放，DMP 权威许可、供应链字段及事件可追溯；明确独立机发布阻碍 | 真实生产签约 |
| B P1：可运营的受控 Web | 04 流量与品牌、05 定向频控、06 授权身份、07 财务 | 合成双租户端到端：定向→竞价→有效曝光→可核对账单→争议→撤回；频控迟到异常守恒并冻结、DSP 单一资金分配三范围原子门禁，无未授权透支/重复账与越权，Web 质量影子单列 | 已接真实 UID2/ID5、MRC 或真实支付 |
| C P2：可信计量与优化实验 | 08 归因、09 实验、10 预测 | 成熟标签、版本化归因、A/A 分流与统计金样、模型离线/线上 shadow 一致；无真实样本则保持 shadow | 商业收益提升 |
| D P3：高级交易和优化 | 11 智能出价、13 多 imp/pod、12 收益 floor/Prebid（13 先于 12） | 实验护栏+独立预算、外部协议 fixture/联调、逐机会正确计费；真实收益需符合预注册统计验收 | 全量模型最优或 Prebid 认证 |
| E P4：规模与生态 | 14 PMP/PG、15 创意/移动、16 多 AZ/区域容量 | 合同/库存/金额一致，创意与生态真实测试，R0 strict 30min 与 R1–R3 各 30min + ≥4h soak 逐档通过，恢复与安全证据齐全；R4/5 独立规模目标 | 数万/十万 QPS、竞争对手等量商业表现、正式 SLA 未验证不宣称 |

阶段内可独立做不依赖的工作：03.2 必须先实现单 imp source.schain 和 DMP ConsentAuthority，再交给 04/05；06 复用 03 的许可，不是 04 前置。04/05 并行；07 财务只读设计可在 A 开始，但正式 07.4 需前置通过。13.1 的兼容性调研/金样可提前，正式交付 13 必须等表列依赖；12 的 Prebid adapter 等 13 验收，11 与 13 可独立。16 的 R0 证据从 01 复用，后期扩容另验。06 外部账号、08 Apple 外部资格、15 真机/OM 认证可独立 blocked，不阻塞不依赖真实伙伴的 Web 子项；08 的本地 postback 契约先行，Apple 真机联验在 15.4。真实外部部署、支付/数据及合同另批。

## 3. SPEC 依赖 / 交付清单

初始状态均 Draft。前置指需完成的本地契约及相关测试，外部生产合作另有准入门槛，不用等待无关商业合同才开始本地工作。

| SPEC | 阶段 | 维度 | 直接前置 | 状态 |
|---|---|---|---|---|
| [01 发布基线与跨副本安全](../specs/commercialization/01-release-security.md) | A | 4,6 | 无 | Draft |
| [02 多租户、组织与细粒度 RBAC](../specs/commercialization/02-tenant-rbac.md) | A | 4 | 01 | Draft |
| [03 隐私信号与可追溯事件基础](../specs/commercialization/03-measurement-contracts.md) | A | 2,3,5 | 01、02 | Draft |
| [04 流量质量、可见度与品牌安全](../specs/commercialization/04-ivt-viewability-brand-safety.md) | B | 2 | 03 | Draft |
| [05 上下文定向、Dayparting 与频控](../specs/commercialization/05-targeting-frequency.md) | B | 3 | 03 | Draft |
| [06 许可驱动的身份解析与 CRM 匹配](../specs/commercialization/06-identity-graph.md) | B | 3,5 | 03、05 | Draft |
| [07 账期、多币种、发票与风控](../specs/commercialization/07-finance-reconciliation.md) | B | 4 | 01、02、03、04 | Draft |
| [08 归因模型、订单修订与隐私归因](../specs/commercialization/08-attribution.md) | C | 5 | 03、06、07 | Draft |
| [09 在线实验、互斥层与增量评估](../specs/commercialization/09-experiments-lift.md) | C | 5,1 | 03、07、08 | Draft |
| [10 pCTR/pCVR 特征、训练与在线预测](../specs/commercialization/10-prediction-platform.md) | C | 1 | 03、04、08、09 | Draft |
| [11 在线智能排序、oCPM、tCPA、tROAS 与投放节奏](../specs/commercialization/11-smart-bidding-pacing.md) | D | 1 | 05、07、09、10 | Draft |
| [12 动态底价、收益管理与 Prebid](../specs/commercialization/12-yield-header-bidding.md) | D | 1,6 | 03、04、05、07、09、13 | Draft |
| [13 OpenRTB 多展示位、视频 Pod 与协议一致性](../specs/commercialization/13-openrtb-multi-imp-pods.md) | D | 1,6 | 01、03、05、07 | Draft |
| [14 PMP、Preferred Deal 与 Programmatic Guaranteed](../specs/commercialization/14-deals-pmp-pg.md) | E | 1,4 | 02、07、12、13 | Draft |
| [15 DCO、HTML5/MRAID、视频与自动审核](../specs/commercialization/15-creative-ecosystem.md) | E | 2,5,6 | 02、04、06、08、09、13 | Draft |
| [16 生产级容量、HA、多地域与供应生态](../specs/commercialization/16-production-scale-ha.md) | E | 6 | 01、02、03、04、07、13 | Draft |

依赖汇合路径（不按未估工时宣称 CPM 最长路径）：01 → 02 → 03；其后分为 04 → 07 与 05 → 06，两支在 08 汇合（08 须 03、06、07 同时完成对应本地契约），再 09 → 10 → 11。13 在 01/03/05/07 完成后可开始，12 等 03/04/05/07/09/13；14 等 12/13 与商业条件，15 等 02/04/06/08/09/13，16 等表列前置。每 SPEC 四个可验收增量，共 64 步，避免跨模块大 PR。

```mermaid
flowchart TD
  S01["01 发布与安全"] --> S02["02 RBAC"] --> S03["03 许可与事件 / schain"]
  S03 --> S04["04 Web IVT/质量"] --> S07["07 财务与 DSP 额度"]
  S03 --> S05["05 定向频控"] --> S06["06 授权图谱"]
  S07 --> S08["08 归因"]
  S06 --> S08
  S08 --> S09["09 实验"] --> S10["10 预测"] --> S11["11 智能出价"]
  S05 --> S13["13 多 imp/pod"]
  S07 --> S13
  S13 --> S12["12 收益与 Prebid"]
  S09 --> S12
  S12 --> S14["14 PMP/PG"]
  S13 --> S14
  S13 --> S15["15 创意/移动"]
  S08 --> S15
  S09 --> S15
  S13 --> S16["16 容量/HA"]
```

图为汇合关系简图，省略传递和若干直接契约边；开工门禁以表格及各 SPEC 的直接前置为准。

## 4. 与主流平台对标的能力成熟度

| 对标范围 | 对照产品与公开定义 | 本项目可验证达标标准 |
|---|---|---|
| DSP 投放/智能优化 | [Display & Video 360 自动出价](https://support.google.com/displayvideo/answer/2997422) | 11 目标策略和节奏可配置；09 对照实验、有经济护栏与降级 |
| SSP 收益/交易 | [Ad Manager Pricing Rules](https://support.google.com/admanager/answer/9298008)、[PMP](https://support.google.com/admanager/answer/16536966)、[交易模式](https://support.google.com/admanager/answer/9248464) | 12 底价模型、13 协议、14 私有与保量履约，经真实供需联调 |
| 流量质量 | MRC/IAB 流量和可见度标准、第三方验证 | 04 可测/不可测、IVT 误报评估、供应链、可审计争议；15 测试/认证 |
| 地址能力 | UID2/ID5、GPP、上下文定向 | 03/05/06 权限、频控和撤回实测，官方测试后再接真实伙伴 |
| 效果/实验 | [DV360 Conversion Lift](https://support.google.com/displayvideo/answer/16804790) | 08/09 正确归因与随机留出、成熟窗、CI、增量而非相关性 |
| 商业/运行 | 真实合同、审计、供应链互操作和生产 SLO | 02/07/16 验收，不凭本地基准与主流平台直接比较吞吐或 SLA |

不追求所有广告形态一开始完整覆盖；首个 Web Banner 商业纵切面优先。原生/视频/CTV、音频和 Native 的协议扩展需单列范围；CTV 更广泛的媒体生态、第三方认证、全球库存、商业运营工具和合规要求仍按需求和客户逐步扩展，不宣称本路线图关闭全部功能差距。

## 5. 生产容量与验收档

**冻结容量口径（与 SPEC-16 同文）**：R0：独立机 strict 300 QPS × 30 min，120 秒预热另计，540,000 正式主请求，按现有发布门禁（不新增 4h soak）。R1（1k）、R2（3k）、R3（10k）、R4（30k）、R5（100k）：每档同候选 30 min steady + 独立 ≥4h soak，均通过后才进入下一档。24h 为生产试点建议，本机连续压测 ≤10 min。R3 指定同区域 Web Banner profile 的内部 API SLO：SSP /openrtb2/auction P99 ≤50ms，DSP /openrtb2/bid P99 ≤20ms（服务端入口至响应完成，公网 RTT 另测）；实际完整月可用率 ≥99.9% 才能声称月度达标。旧外部 SLA 草案 auction engine P95/P99 150/250ms、R0 原阈值不变；新 SLO 不替代外部 SLA，不是签约承诺。

每档同候选、固定环境和 profile 记录请求/imp、fanout、候选、误码、P95/P99/P99.9、成本和队列，容量不可外推。跨区、视频、不同 tmax 各单列。详见 [SPEC-16](../specs/commercialization/16-production-scale-ha.md)。资金/隐私/权限/对账正确性始终高于性能、填充率和模型提升。

## 6. 官方规范索引（实施前固定具体发布版本与许可）

- 交易：[OpenRTB 2.6](https://github.com/InteractiveAdvertisingBureau/openrtb2.x/blob/main/2.6.md)、[sellers.json / SupplyChain](https://iabtechlab.com/sellers-json/)、[Prebid JS Floors](https://docs.prebid.org/dev-docs/modules/floors.html)、[Prebid Server Floors](https://docs.prebid.org/prebid-server/features/pbs-floors.html)。
- 质量：[MRC IVT Addendum](https://mediaratingcouncil.org/sites/default/files/Standards/IVT%20Addendum%20Update%20062520.pdf)、[MRC Viewable Ad Impression Guidelines](https://www.mediaratingcouncil.org/sites/default/files/Standards/081815%20Viewable%20Ad%20Impression%20Guideline_v2.0_Final.pdf)、[OM SDK](https://iabtechlab.com/standards/open-measurement-sdk/)、[IAB Content Taxonomy](https://iabtechlab.com/standards/content-taxonomy/)。
- 隐私：[GPP](https://iabtechlab.com/gpp/)、[UID2 DSP integration](https://unifiedid.com/docs/guides/dsp-guide)、[UID2 opt-out](https://unifiedid.com/docs/getting-started/gs-opt-out)、[ID5 SSP integration](https://wiki.id5.io/docs/ssp)。
- 移动生态：[MRAID](https://iabtechlab.com/standards/mobile-rich-media-ad-interface-definitions-mraid/)、[Apple AdAttributionKit](https://developer.apple.com/documentation/adattributionkit)、[SKAdNetwork](https://developer.apple.com/documentation/storekit/skadnetwork)；内容与设备许可必须遵循相应平台规则。

## 7. 先做什么以及需要谁批准

推荐从 **SPEC-01.1** 开始：基线复核、依赖告警核实、记录独立服务器验收阻碍；先做已授权范围内可逆工程验证。随后按 .2～.4 逐项提交；此前暂缓生产鉴权决策，继续保持，必要时提出专项 ADR 供负责人决定。并行准备 SPEC-02 的权限矩阵、03 的事件和隐私字典，不提前开展真实用户收集、智能报价或资金流。

待确认：市场与监管范围、账期/费率/税务、同意目的及保留期、外部合作/认证与成本、独立测试服务器、模型实验数据和晋级风险阈值。以上不妨碍本地文档/合成夹具和有界验证。实际阶段执行时按 [统一 DoD](../specs/commercialization/README.md) 留存证据，完成一个 spec 再更新状态；此文不改变原 release gate、安全策略或已运行本地服务。
