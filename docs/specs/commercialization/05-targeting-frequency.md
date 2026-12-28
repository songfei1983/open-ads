# SPEC-05 · 上下文定向、Dayparting 与频控

状态：Draft（待实施）｜阶段 B｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-03](03-measurement-contracts.md)｜用户差距维度：3｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

DSP control/dto.go 的 Targeting 仅支持域名、路径、banner 尺寸、include/exclude segments、pace_daily；decision.Request 缺 geo/device 等归一信号。已有召回索引及按 UTC 小时的预算租约节奏。

先国家/地区、设备/OS、时段、语言，再天气/授权位置与多级频控；无合法身份时不实现伪造跨端频控。

## 2. FR · 需求与架构契约

- 管理端可版本化 TargetingPolicy：地理区域、设备类型、OS/版本、运营商、weather profile、IANA 时区时间窗；明确同维 OR、跨维 AND、排除优先、缺失 default deny 对受限规则。地理优先粗粒度，精确地理围栏须独立批准、权限及保留限制；天气异步按粗区域缓存，过期为 unknown。
- DSP HTTP 归一合法 OpenRTB device/geo 信号与来源/置信度；快照发布时编译谓词和倒排索引，热路径只读本地不可变快照，精确过滤后才排序与租约。候选生成保留全集对照，使用 Predicate/Strategy 与注入式 Geo/WeatherProvider，避免同步 API。
- FrequencyCap(scope advertiser/campaign/line item, window, max_count)：DSP 是唯一频控执行者，使用具备 03 purpose 的 tenant-scoped opaque subject；首期 calendar 日/周期，以 SSP 权威首次有效曝光 occurred_at（服务确认时间，不信任客户端回填）归实际窗口，IANA 时区/DST、窗口左闭右开。若后续 rolling，须单独验证任一滚动区间的上界，不以 calendar 冒充 rolling。
- 同一次 bid 以 tenant+scope+subject+opportunity(auction/imp/bid) 唯一 hold_id 和 generation/fence 占用全部适用层级。policy_version 随 hold 固定但计数按稳定 scope 聚合，不通过发布新版本重置 cap；下调上限低于现有占用时冻结新机会、已接受事实仍结算。若有效曝光可能跨窗口，预占从可发生时点到 event acceptance deadline 所触及的各窗口（有界上限，超界 no-bid）；原子检查每窗口 committed + active/uncertain holds < cap，成功才出价。commit 只在真实接受事件的实际窗口转换对应 hold、释放其他窗口；同 event_id/hold_id 等价重放 no-op，冲突隔离。预算与频控各有权威，第二步失败时补偿第一步且未知结果先查证，未双成功不出价。
- 状态 held→committed / released / expired_pending；win 后未见曝光仍保留 hold 至签名 event token 可接受截止（包含约定时钟偏差）与回执传播宽限。不能仅凭 Valkey TTL 释放；loss 需可信终态/无可接受 token，截止后需 SSP 权威逐机会无曝光终态或完整水位证明确无接受事件，才能 fenced release。超时未知进入 expired_pending，占用名额并暂停该 subject/scope 的相关新准入，直到对账。避免无限热键：保留有界热记录、将未决转耐久隔离/冻结，只有证明安全才能解冻；不因缓存重建或状态丢失重发额度。
- 迟到语义：截止前已被 SSP 权威接受但通知迟到的事件，仍按实际窗口一次 commit，在未发生异常超额且原上限不变的正常路径中按有效 hold 提交；截止后首次上报、token 已失效由 SSP 拒绝，不计入有效曝光。若异常情况下已 release 后发现一笔权威接受事实（错误终态/水位、外部延迟），必须按实际窗口计入 committed，绝不丢账或拒付；cap=3 时第4笔记为 4、overage=1，标异常并冻结该窗口相关准入，立即对账根因。不能声称该异常时序的实际曝光硬≤3。每次新准入后必须满足 committed+active_holds+uncertain_holds≤当时生效 cap（按全部涉及 scope/window 分别计算）；冻结、下调或异常超额不允许继续准入，不把准入不变量宣称为所有时序的实际展示上限，已发出机会仍按真实事实结算。
- Valkey 只作原子热执行，耐久 hold/终态/去重及重建 fence 必须覆盖 token、回执和争议重放期，未知/失联/撤回或 subject 缺失对需要频控的活动 no-bid；非频控活动可按 03 无身份上下文路径。
- 管理/UI 草稿预览、版本发布及 no-bid reason；拟议投放可达性报告仅展示足够聚合的数量。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 05.1 规则 schema 与纯函数；独立验证及记录证据。
2. [ ] 05.2 索引、粗粒度上下文；独立验证及记录证据。
3. [ ] 05.3 原子频控；独立验证及记录证据。
4. [ ] 05.4 发布与压测；独立验证及记录证据。

## 4. AC · 验收测试

- A 100/1k/10k 条规则，索引和全量扫描赢家逐项相同；随机生成和 DST 23/25 小时、半夜跨窗、时区无效、geo 缺失测试。
- B cap=3、20 个并发机会，无异常释放/策略下调时，每次准入后的 committed+active_holds+uncertain_holds≤3；仅在这一正常口径内断言。三 hold 中一个到期但结果未知时，第4个不得获准；SSP 证明无接受事件后方能 release 并接受新 hold。对照迟到的 token 有效期内已接受事件→一次 commit；截止后首次上报→拒绝；注入错误释放后有效迟到事实→committed=4、overage=1、冻结且账本不改不漏，重复仍为4。跨午夜预占两窗、实际窗提交、TTL 丢失、重启、旧 fence、跨租户、撤回、双副本故障与恢复均测试。
- C 旧策略 JSON 默认行为等价；没有授权的 Geo/Subject 不进入缓存或训练；压力对比无门禁回退，记录候选数、匹配延迟、cap 拒绝/unknown。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

按 targeting 版本和能力逐租户启用；关闭新策略时不得绕过已启用频控/隐私，相关活动暂停或还原明确旧配置。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
