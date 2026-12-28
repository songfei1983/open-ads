# 商业化 SPEC 交叉评审修订记录 · 2026-12-28

基线：本地 feature/commercialization-roadmap，main@df89189。对应 [原评审](commercialization-roadmap-spec-review-2026-12-28.md)。本记录只确认规划文档契约修正，不是代码实现、测试通过或 Ready 批准。

| 评审项 | 修订决定与定位 | 后续验证 |
|---|---|---|
| 04 首期范围及 schain | [03.2](../specs/commercialization/03-measurement-contracts.md) 先定义单 imp source.schain；[04](../specs/commercialization/04-ivt-viewability-brand-safety.md) 只做 Web Banner 测量、ads.txt/sellers.json 校验；[13](../specs/commercialization/13-openrtb-multi-imp-pods.md) 复用字段；[15](../specs/commercialization/15-creative-ecosystem.md) 接视频/OM/App 和 app-ads.txt | 03 A、04 B/C 与 15 D 分别验收，不互为循环前置 |
| 07 授信/预付 | [07](../specs/commercialization/07-finance-reconciliation.md) DSP 单一资金分配者，SQL grant 三范围同事务，运行时原子 hold/settle/release；Finance 审批与子账，不分配额度 | 07 D 跨活动/多副本、付款/冲正、冻结、丢回复、失效 fence；未验收前不可称硬门禁 |
| 05 迟到 | [05](../specs/commercialization/05-targeting-frequency.md) 未确认到期保留 hold 并隔离，权威无事件证据才释放；异常释放后已接受第4笔仍计入，overage=1 并冻结，不丢账 | 05 B 正常、迟到、错误释放、失效 token、跨午夜测试；不宣称任意异常时序硬 cap |
| 15 / 08 | [15](../specs/commercialization/15-creative-ecosystem.md) 加 08 直接前置；[08](../specs/commercialization/08-attribution.md) 服务端 adapter 本地金样；15.4 真机 | Apple 联验缺条件 blocked，不拖住 Web |
| 03/06 ConsentDecision | [03](../specs/commercialization/03-measurement-contracts.md) DMP 唯一签发、短 TTL、recipient/purpose/revision、实时 fence；[06](../specs/commercialization/06-identity-graph.md) 扩展图谱而非新授权源 | 两副本旧缓存、撤回/在途/失联，按 03 A/06 B |
| 12 Prebid 角色 | [12](../specs/commercialization/12-yield-header-bidding.md) 外部 SSP/exchange bidder，PBS host 和 publisher ad server 负责上游裁决；明确暂定/最终展示、毛净 floor、token 与 hold 回收；加 05/07/13 直接前置 | 12 C 实际 PBS/测试页，内部赢外部败、选中未展示、一次曝光、币种/fee/未知状态 |
| 16 容量 | [01](../specs/commercialization/01-release-security.md) R0 strict 300×30min 原门禁；[16](../specs/commercialization/16-production-scale-ha.md) R1+ 每档 30min+≥4h，R3 内部 API 指标、旧 SLA 口径分离 | 16 A/C 同候选报告，独立机才执行长测 |
| Roadmap 依赖 | [Roadmap](../plan/commercialization-roadmap.md) 04→07 与 05→06 在 08 汇合，13 先于 12、15 加 08；表格为直接依赖权威 | DAG 拓扑和文件链接检查 |
| 04 基准率（原评审附项） | 04 A 自然分布/分层加权、预注册样本及置信上/下界，未达仅观察，自动拦截 blocked | 有代表性的独立标注集，不用平衡样本夸大 precision |
| 其他跨 SPEC 约束 | [统一标准](../specs/commercialization/README.md) 契约 owner/版本/存储/失败边界表；09/11/14 统一资金入口；11 数值金样明确量纲；01 测量不等于 release_approved | 实施前逐项冻结 AC，保留放行记录 |

所有 SPEC 仍为 Draft，保持 64 个未完成交付步骤、既有 coverage/E2E 门禁及生产鉴权未批准状态。以上语义为修订提案；实际 schema、实现、生产风险审批和独立服务器环境仍需按各 SPEC 验收，不得把文档审查当作通过测试。

## 远端 c365643 冻结前复核

已对照远端 HEAD 与本地提交，确认第一轮 03.2/04/13/15 分工、15→08 直接依赖、DMP ConsentAuthority、跨 SPEC 契约表、04→07 与 05→06 在 08 汇合均已落地；原评审未被覆写。再把 04 的视频/OM 范围只放在非目标，FR/AC 限 Web Banner；05 统一准入不变量与异常迟到过量语义；07.4 前冻结 SQL grant / runtime hold / 授权 / 结算 / 回收 / freeze 两阶段 fence 的状态机和 F1–F5 精确验收矩阵；Roadmap 与 16 使用同一字面容量口径。该复核仍不代表运行验收。

## PR 正文草稿（创建时使用）

**标题**：docs: define commercialization roadmap and phased acceptance specs

**范围**：仅 Markdown 规划与评审文档。五阶段、16 个 Draft SPEC、64 个独立实施步骤，包含依赖、架构契约、测试验收、回退及差距映射；冻结前明确 Web/移动和供应链边界、权威资金/额度、频控迟到、DMP 许可、Prebid 角色及容量口径。没有修改业务逻辑、schema、部署、CI、安全策略或运行服务。

**验证**：仅静态检查 Markdown 链接、SPEC/阶段/依赖 DAG、容量口径及 Git 空白检查。未重新运行 Go 单元/集成、浏览器/真实 E2E、压测、外部平台认证或模型训练。历史指标只是对应候选的引用，不是本次 SHA 的实测。

**状态**：所有 SPEC 仍 Draft；合并仅代表接受规划文档进入仓库，不是 Ready 批准、实现完成、发布批准、生产容量承诺或正式 SLA。后续各阶段按原质量门禁独立提交和验收。
