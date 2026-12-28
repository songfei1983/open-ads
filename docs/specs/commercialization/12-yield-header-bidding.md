# SPEC-12 · 动态底价、收益管理与 Prebid

状态：Draft（待实施）｜阶段 D｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-03](03-measurement-contracts.md)、[SPEC-04](04-ivt-viewability-brand-safety.md)、[SPEC-05](05-targeting-frequency.md)、[SPEC-07](07-finance-reconciliation.md)、[SPEC-09](09-experiments-lift.md)、[SPEC-13](13-openrtb-multi-imp-pods.md)｜用户差距维度：1,6｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

SSP auction.Engine 使用已发布 placement 静态 floor 与 first-price，已有 endpoint QPS 配额；未见动态底价或 Prebid adapter。

先 SSP 离线收益曲线/影子 floor，后受控交易灰度及 Prebid Server bidder adapter，再可选 Prebid.js bidder adapter。本期确定 Open Ads 为上游 header bidding 的外部 SSP/exchange bidder，不是 Prebid host、publisher ad server 或最终 seller；不接入运营方真实账户，亦不把已有直连 /openrtb2/auction 无条件当作 header bidding 接口。

## 2. FR · 需求与架构契约

- FloorPolicy(tenant,placement,media,currency,segment,version,min/max,valid_to,model_version)、FloorProvider；以 placement/format/粗上下文等许可维度统计全部机会、报价分布、no-bid、赢率及有效收入。离线评估 floor f 的 revenue/opportunity（考虑赢价、有效填充、超时和频率）；观察到的出价存在 censoring/策略反应，不能把历史重放当确定收益。
- 采用分桶统计/分位数及置信度，稀疏回退 placement 静态 floor；候选规则限幅/最短持有期，floor ≥ 合同底价、≤批准上限；拍卖前固定 version 和币种，所有 bidder 可重现，不能在看到本次报价后调整底价。净收入/毛价口径与 07 对齐。
- 固定角色链：Publisher 页面/Prebid.js → Prebid Server（PBS host 负责聚合 adapter 响应）→ Open Ads bidder adapter（host 部署）→ Open Ads SSP 专用 partner profile（由 SSP 提供，拟议 /openrtb2/auction 的 hb 能力档或专用 v2 route）→ DSP；PBS 把竞价结果/缓存引用交回 publisher ad server，由其裁决最终展示。初期 Web Banner 单 imp，13 已完成 impid/seat 等兼容契约。浏览器可选 adapter 经批准的桥接/签名服务，不暴露 SSP 密钥。
- 在向 DSP 询价之前冻结 placement/合同 floor、上游 bidfloor/bidfloorcur 与平台费率版本；定义报价是给 publisher 的净 CPM（按约定货币），不能与 DSP 毛 CPM 直接比较。转换过程用 07 整数与合同舍入，净 floor 取 max(合法上游净 floor, 本地/合同净 floor)，反推 DSP 最低毛价并再次检查返回净价；币种/费率不明或过期 no-bid。PBS timeout 从 tmax 扣 adapter/网络余量，合法 no-bid 与技术超时独立，不二次串行拍卖。
- 内部候选出价只能进入 tentative/held，不等于外部胜出；PBS cache/render 只提供受控素材引用和一次性绑定的机会 token，adapter 将实际 impid/seat/bid/currency/price 对应返回。上游最终胜出/渲染信号进入签名、幂等的 HbOutcome state machine，唯一 SSP 权威有效展示事件才触发 payable/DSP spend/outbox。内部落败可释放，外部 loss/拒绝/未展示时按已证终态或 token horizon+回执水位释放 credit/budget/frequency hold（07/05）；未知保留/隔离，不重复发放；内部 nominal win、PBS 收到 bid、缓存、ad server 选中本身均不计费。现有直连路径如提前 finalize/发 win 通知，先拆出 provisional 状态，不能直接复用副作用。错误 markup/缓存失败不交付 token，最终曝光仅按合同授权入口受理。真实 partner/onboarding/证书认证另批。
- 针对静态 vs 动态 floor 独立分桶和收益实验；买方 QPS、填充率、每机会净收入、等待、outbox 统计。

角色与计费时序（首期单 imp）：

```mermaid
sequenceDiagram
    participant P as Publisher 页面
    participant A as PBS / bidder adapter
    participant S as Open Ads SSP
    participant D as DSP funding/decision
    participant F as Publisher ad server
    P->>A: 机会 / tmax / 上游净 floor
    A->>S: 签名 partner request
    S->>D: 毛 floor + 机会
    D-->>S: 候选 / grant / hold
    S-->>A: tentative bid / 净 CPM / 受控 token
    A-->>P: 聚合结果与素材引用
    P->>F: 上游最终裁决
    alt 外部输标或未展示
        F-->>P: 未选中或无展示
        Note over S,D: 已证终态或水位后释放，未知保留
    else 外部选中且有效展示
        F-->>P: 选中素材
        P->>S: 带绑定 token 的展示事件
        S->>D: 权威 billable outbox
        D-->>S: 幂等确认结算
    end
```

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 12.1 可复现 floor 规则；独立验证及记录证据。
2. [ ] 12.2 离线收益分析；独立验证及记录证据。
3. [ ] 12.3 Prebid sandbox；独立验证及记录证据。
4. [ ] 12.4 收益实验；独立验证及记录证据。

## 4. AC · 验收测试

- A 静态 floor=4.20、候选 floor 上限=6：稀疏/异常/过期 fallback；新策略在同一拍卖始终同版本，低于 floor 拒绝且没有有效曝光计费。
- B 以一组可手算报价/空响应/不同币种验证 floor、赢价和净收益；所有分母以机会数、有效曝光和币种分别统计。随机/A-B 证据而非单纯填充率。
- C 使用独立 PBS/官方 adapter 测试页及模拟 ad server 实测：内部胜出但外部落败/未展示→零计费并安全释放；外部选中但未展示→不计费；真实一次展示/重复 win 和曝光→一次账；超时、缓存失败、无合法 markup、nobid、错 impid/币种、未知 loss→隔离且不重复 grant。金样 DSP gross=5.25、费率20%、publisher net=4.20；上游净 floor 4.21 则不可返回4.20。仅 mock 不叫第三方互操作；官方实际流程或伙伴 sandbox 通过方可标记。
- D 收益实验预注册，净收入/机会 CI 达事前门槛、填充护栏和买方超时通过才增加流量；全局财务/性能门禁通过。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

按 placement 关闭动态 floor，保留已批准静态 floor；旧拍卖仍使用当时签发的版本；不回写历史账目。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
