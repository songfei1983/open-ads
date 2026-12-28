# SPEC-16 · 生产级容量、HA、多地域与供应生态

状态：Draft（待实施）｜阶段 E｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-01](01-release-security.md)、[SPEC-02](02-tenant-rbac.md)、[SPEC-03](03-measurement-contracts.md)、[SPEC-04](04-ivt-viewability-brand-safety.md)、[SPEC-07](07-finance-reconciliation.md)、[SPEC-13](13-openrtb-multi-imp-pods.md)｜用户差距维度：6｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

已有 Docker Compose、OTLP/Prometheus/Jaeger、健康检查、容量脚本、外部 SLA 草案与迁移指南；历史 300 QPS ×10min 通过但新发布候选独立机 30min 待执行；没有生产规模证明。

纵向/单区域水平扩展→多 AZ→受控制的跨地域，按性能证据逐级推进；先不指定云厂商或引入 Kafka/K8s。真实基础设施/签约/付费单独审批。

## 2. FR · 需求与架构契约

**冻结容量口径（与 Roadmap 同文）**：R0：独立机 strict 300 QPS × 30 min，120 秒预热另计，540,000 正式主请求，按现有发布门禁（不新增 4h soak）。R1（1k）、R2（3k）、R3（10k）、R4（30k）、R5（100k）：每档同候选 30 min steady + 独立 ≥4h soak，均通过后才进入下一档。24h 为生产试点建议，本机连续压测 ≤10 min。R3 指定同区域 Web Banner profile 的内部 API SLO：SSP /openrtb2/auction P99 ≤50ms，DSP /openrtb2/bid P99 ≤20ms（服务端入口至响应完成，公网 RTT 另测）；实际完整月可用率 ≥99.9% 才能声称月度达标。旧外部 SLA 草案 auction engine P95/P99 150/250ms、R0 原阈值不变；新 SLO 不替代外部 SLA，不是签约承诺。

- SSP/DSP 热路径 stateless、不可变版本及有界连接/线程池、deadline propagation、限流与背压、分级熔断；DMP 缓存和门禁权威不跨非一致复制直接读；SQL ledger/outbox 与预算 lease 为权威。评估 DB 分区/分片、消息服务、对象存储替换以真实瓶颈决定，先使用现有 [迁移指南](../../guides/middleware-migration.md) 的契约、双运行及回退，不添加假想抽象。
- 部署拓扑区分 control/data/analytics；单区域多副本、故障域、单写权/leader fencing；多 AZ 强一致权威、跨 region 由 tenant/账户 home region 或明确的资金配额 escrow 规划。跨区 escrow 只能由 07 的唯一 DSP 权威按事务切分、带 region fence 的互斥 grant，不新增分配者；禁止两地域无协调同时消费同余额。读取模型/素材可复制，withdrawal/nonce/审计/资金按权威版本与停写计划；DR 通过恢复/追平验证后才承诺 RPO。
- SLI 以有效服务请求（有效 no-bid 不是 error；429/503 单独并计入服务端过载口径）可用率、deadline 内完成、auction engine 与 API 端到端、DSP decision 与 API 分开；按端点/格式/负载报告延迟，不把本机 full-operation 代替公网 bidder latency。指标低基数，租户报表通过受控聚合；定义错误预算、值班、runbook、证书/密钥轮换、对外 onboarding 与可观察报表。
- 容量档严格使用本节冻结口径；同 SHA 的质量/真实 E2E、恢复/证书轮换仍按原 R0 门禁，测量通过不等于 release_approved。R1–R5 steady 与 soak 各留完整报告；前置冷/热启动、1/2/4 副本阶梯、突发及固定混合 no-fill/multi-bidder/multi-imp/候选规模 profile（预先登记每段速度及分母）。长窗须审批独立环境；记录 offered/accepted request 与 imp/s、CPU/RAM/I/O/network、成本/百万请求、扩展效率；发压机不是瓶颈。
- 拟议进阶内部 SLO 依本节冻结口径，API 排队/handler 计入可测范围，不以 auction engine 内部计时替代；完整月通过后再评估 99.95%。短窗/soak 不证明月度达标；资金已确认事务 RPO=0 候选、故障恢复 RTO≤15min 候选，实测前只是目标。未达不降低门禁、不直接签 SLA。
- 灰度/canary、蓝绿、readiness drain、配置兼容、滚动恢复、压测隔离与容量成本评估；跨云演练先复用原栈、再单边界换件，禁止同时换 DB、cache、broker。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 16.1 负载/SLI/基线；独立验证及记录证据。
2. [ ] 16.2 单区域阶梯；独立验证及记录证据。
3. [ ] 16.3 多 AZ 恢复；独立验证及记录证据。
4. [ ] 16.4 按测得容量批准跨区；独立验证及记录证据。

## 4. AC · 验收测试

- A R0 按现行 strict 发布门禁 30min（不含预热）及同候选质量/E2E、恢复/证书轮换测量通过；release_approved 由独立正式批准，4h 不作为 R0 必测。R1–R5 每档分别 30min steady、≥4h soak 均通过才升级；同候选明确发压窗口、环境、topology、版本、fixture 与判据，未解释无填充/丢账/超支/越权=0（混合预期 no-fill 单列）。
- B 单副本退出、DB failover、网络分区、cache 丢回复、消息重复、旧写者复活、跨区切换，资金只一次、撤回不失效、恢复点与耗时符合批准预算，验证旧写者 fencing 与在途 drain。
- C 对受影响路径报告 P50/P95/P99/P99.9、timeout、qps、fill、queue backlog 与扩展效率；R3 目标必须在同一已描述负载下实测，并连续观测错误预算。R4/5 不能由 R0 外推。
- D 签外部 SLA 前进行双方互操作、容量、故障/恢复、审计、对账、值班、合同审批，实际部署才能标 production-ready；第三方认证和市场数据仍分开列。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

按 region/tenant 灰度，遇到账务、撤回、越权故障立即停止相关写入；切换后回退必须同步确认写入，不能恢复过时卷。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
