# SPEC-08 · 归因模型、订单修订与隐私归因

状态：Draft（待实施）｜阶段 C｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-03](03-measurement-contracts.md)、[SPEC-06](06-identity-graph.md)、[SPEC-07](07-finance-reconciliation.md)｜用户差距维度：5｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

现有点击归因引用、DSP conversion 处理购买/退款版本、24h 点击及 7 天购买窗的历史口径、归因报表；不应把已有最后点击路径描述为零实现。

以当前单点击归因为兼容基线，版本化多触点分配；先 Web，iOS 接收与签名用例可先实现模拟接口，真机接入与 15 联验。

## 2. FR · 需求与架构契约

- AttributionEngine 接受 eligible touchpoint/ConversionRevision、Policy(version,window,model,timezone)；按 tenant/advertiser/currency/purpose 和发生时刻选择成熟、有效且可归属的点击/曝光；只使用授权的确定性身份关联，没有身份就单引用或 aggregate。Last-click、linear、time-decay（固定半衰期）纯函数；曝光归因与点击归因分层，明确窗口及优先级，不跨租户。
- attribution_credit(tenant,order_hash,revision,model_version,touchpoint_id,weight,net_value_micros) 分配权重和=1 或全未归因，整数最大余数确定性分摊；退款按订单版本重算净收入，训练 click label 仅使用成熟窗口，报表保留迟到/未成熟/未归因及 model_version；不重写 SSP/DSP 账本。
- 使用已有转化入口兼容校验，拟议 /advertiser/v2/conversions 扩展目标动作与多触点，幂等键含广告主、订单、事件版本；增加离线重算 job、checkpoint、阈值与只读归因解释输出。
- Apple AdAttributionKit 与 SKAdNetwork 各自 adapter（08 拥有服务端验签、去重、聚合；15.4 拥有端侧 SDK/真机联验，08 的本地金样不依赖 15）：官方签名验证、重放去重、postback window/粗细 conversion value、延迟与匿名层级；单独聚合报表，不能反推个人/与设备图谱拼接。真实 App network ID/测试设备须独立申请；绝不模拟为真实转化。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 08.1 模型金样与版本；独立验证及记录证据。
2. [ ] 08.2 可重复重算；独立验证及记录证据。
3. [ ] 08.3 Web 报表兼容；独立验证及记录证据。
4. [ ] 08.4 Apple postback 测试与后续真机；独立验证及记录证据。

## 4. AC · 验收测试

- A 固定 3 次合格触点、净收入 100.00：last-click 全给最后，linear 分配金额合计精确为 100.00，time-decay 权重按半衰期归一；覆盖同时间确定性、窗边界、未来触点、重复、退款、乱序、全无触点。
- B 成熟样本与未成熟严格区分，订单重放 no-op、同版本冲突隔离；退款净收入 80 后所有模型合计 80，跨租户/币种拒绝。账本 42 USD 不受归因变更。
- C 官方测试 postback fixtures 验签、duplicate、篡改、未知版本、coarse/null、延迟和双协议去重边界；没有真机证据只称 adapter sandbox。
- D 对照原默认报表与版本重算，差异解释，公布未归因率及成熟窗口；不得从 MTA 权重推出因果增量。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

新模型只影子输出并版本切换；保留原策略、水位和全部修订，回退展示不回退订单事实。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
