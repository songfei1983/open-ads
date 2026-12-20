# Open Ads 高层设计（HLD）

[服务与存储全图](README.md#5-组件视图) · [接口入口](API.md) · [实现细节](LLD.md)

本页用当前沙箱说明在线调用、异步通知和资金边界。标为“设计目标”的段落描述扩展方案。开发 Compose 使用本机 HTTP 和示例凭据，共享压测沙箱使用独立网络、双 DSP 和工作负载 mTLS。

## 1. 设计目标与范围

本章定义高层架构目标、系统边界和设计范围，聚焦于：

- 三个核心应用的职责边界：SSP、DSP、DMP
- 交互模型：OpenRTB、内部 REST、事件投递和审计链路
- 数据归属：各自数据库所有权、缓存边界和事实来源
- 非功能要求：性能、隐私、撤回、可观测性和扩展性

本设计面向实现阶段的工程落地，不包含具体代码结构细节；代码级组织、数据表设计和接口契约在 [LLD.md](LLD.md) 与 [API.md](API.md) 中定义。

### 1.1 统一术语

共享术语以 [README.md](README.md) §0.2 为准。本文件只在需要时定义架构专用名称，不另行复制或改写全局定义。

## 2. 系统上下文

SSP、DSP、DMP 各自管理服务身份和数据。生产供给认证、流量治理与信任策略另需部署评审。开发环境的管理 API 通过 [Console](../../console/README.md) 注入凭据，浏览器里的 SDK 直接请求 SSP。

SSP 和 DSP 可以共用 MariaDB 实例，分别使用 `ssp_db` 与 `dsp_db`。DSP 在请求内使用已发布的内存快照和 Valkey 预占预算。SSP 读取 DSP 发布的不可变素材，不能写入素材目录。DMP 的 ClickHouse 快照与撤回记录支撑 Valkey 在线门禁。详见[存储职责](README.md#5-组件视图)。

| 调用方 | 被调用方 | 契约 | 同步性 | 超时/失败行为 |
|---|---|---|---|---|
| Supply | SSP | OpenRTB 2.6 BidRequest/BidResponse | 同步 | 总预算受 `tmax` 和供给方约定约束；生产供给另校验 ads.txt/app-ads.txt 授权并生成/透传 schain |
| Test Portal / JS SDK | SSP | SSP Client API v1 (`/sdk/v1/ad-requests`) | 同步 | 精确 CORS allowlist 与 rate limit；返回安全渲染 DTO |
| SSP | DSP | OpenRTB 2.6 BidRequest/BidResponse | 同步、并发 fan-out | 单 DSP 超时视为 no-bid；其余 DSP 继续 |
| SSP | DMP | 内部 `Audience Resolve v1` | 同步，按条件调用 | SDK 无身份时可匿名继续，实际发起解析后遇错返回 no_fill |
| SSP | DSP | OpenRTB `nurl`/`lurl`/`burl` notice URL | 异步回调，按双方 profile | `nurl` 只记 win 且不释放 reservation；`lurl` 与 `burl` 是互斥结算终态；方法、宏和重试策略由接入 profile 确定 |
| Browser render iframe | SSP | `POST /sdk/v1/impressions`、`POST /sdk/v1/viewability` | 异步 | 解封并校验 AEAD event token、期限、auction/bid/imp 绑定及唯一 event key；impression endpoint token-only、无 cookie，接受 sandbox iframe 的 opaque `Origin: null` 但不开放通用 CORS；MVP impression 最多 billable 一次，click 永不触发财务 |
| SSP tracker | DSP | bidder 返回的 `burl`（双方约定 JSON POST profile） | 持久 outbox 异步重试 | 仅在 impression/payable 事务提交后发送；DSP 按 reservation/event ID 幂等结算，重试不重复扣预算 |
| DSP 控制面 | SSP | Creative Registry Sync v1 | 异步 HTTP | mTLS partner identity + tenant/endpoint 绑定；幂等版本更新，失败可重试 |
| SSP Supply adapter | SSP | Supply Impression callback | 异步 HTTP | 只接受已认证 Supply endpoint 的 Supply-audience AEAD token；与 SDK tracker 共用 event key、账务事务，但 token audience 独立 |

OpenRTB 的 no-bid 语义和 HTTP 表达按 2.6 契约实现；不得把内部 DMP API 包装成 OpenRTB endpoint。

实施顺序、隐私/缓存/账务边界和验收门槛统一见 [README.md](README.md) §7；HLD 负责展开跨服务拓扑、时序、故障语义和非功能要求，不重复维护门槛清单。

### 2.1 核心时序

[SSP 入口](../../ssp/internal/ssp/adapter/http/server.go)将媒体 SDK 请求转成竞价输入。Supply 也可以直接调用 `/openrtb2/auction`，其请求与响应使用 OpenRTB。以下时序以 SDK 为例，多个 DSP 由 [Engine](../../ssp/internal/ssp/auction/engine.go) 并发调用。

```mermaid
sequenceDiagram
    participant W as 媒体 SDK
    participant S as SSP
    participant D as DMP
    participant B as DSP 实例
    W->>S: 广告位、尺寸和页面上下文
    S->>S: 校验已发布配置、Origin 与限流
    opt 策略允许、有测试身份且已配置 DMP
        S->>D: 解析受众
        D-->>S: 可用标签或空结果
    end
    par 对各 DSP 并发询价
        S->>B: BidRequest 和剩余时间预算
        B->>B: 快照召回、匹配与额度预占
        B-->>S: 出价或 no-bid
    end
    S->>S: 校验、比价和生成短期凭据
    S-->>W: filled 或 no_fill
```

广告位为 `no_identity` 或缺少测试身份时可以跳过解析。已发起的解析失败会让该次 SDK 请求提前返回 `audience_unavailable`，不会走完图中的询价流程。单个 DSP 放弃出价不代表整场无填充。

#### 2.1.1 Test Portal 与 JS SDK 请求流

```mermaid
flowchart TD
    A["测试门户"] --> B{"选择模式"}
    B -->|模拟| C["本地样例，不产生投放账务"]
    B -->|连接 API| D["浏览器请求 SSP"]
    D -->|filled| E["隔离 iframe 加载素材"]
    D -->|no_fill| F["检查底价、尺寸、定向和预算"]
    D -->|请求失败| G["检查状态码、地址和 Origin"]
    E --> H["曝光回传与可选可见性观察"]
```

[Console](../../console/README.md) 的管理代理与 SDK 广告入口是两条不同的连接。可以用 [demo 03 和 04](../../README.md#用真实广告试跑) 验证正常无填充。

#### 2.1.2 User ID sync 时序（设计目标）

以下为扩展设计。当前 SDK 没有注册独立的 identity-sync 路由。

```mermaid
sequenceDiagram
  participant Page as Publisher page / SDK
  participant SSP as SSP identity service
  participant Link as SSP ssp_db + Valkey
  participant DMP as DMP
  participant DSP as DSP
  Page->>SSP: consent 后申请 publisher-scoped subject
  SSP-->>Page: opaque SSP subject ID + expiry
  Note over Page,SSP: 无 consent 时不创建/读取 ID；不使用 fingerprinting
  opt 有授权的 DMP audience purpose
    SSP->>DMP: namespace-scoped HMAC subject token
    DMP-->>SSP: segment IDs（不返回 DMP subject ID）
  end
  opt 有此 DSP 的有效 pairwise identity link
    SSP->>DSP: OpenRTB user.buyeruid + permitted eids
  end
```

SSP `user.id` 是 exchange-scoped；对每个 DSP 生成/保存独立 pairwise `buyeruid`。DMP 使用按 tenant/publisher namespace 派生的伪名 token，不保存或回传 DSP buyer ID。没有 mapping 时省略 `buyeruid`；是否发送 exchange ID/EID 由 consent、provider agreement 和 DSP profile 决定。不得为弥补第三方 cookie 限制而 fingerprint 用户。

## 3. 曝光与结算时序

**胜出、曝光和计费是三个时刻。** 胜出通知只说明拍卖结果。落败通知释放预占。下图跟踪成功展示的一方，胜负通知与曝光异步执行，不保证到达顺序。

**第一步，SSP 受理曝光。** 只有首次有效曝光会新增应付，三项写入在同一事务中提交。

```mermaid
sequenceDiagram
    participant I as iframe
    participant S as SSP
    participant A as ssp_db
    I->>S: 曝光及凭据
    S->>A: 曝光、应付与 Outbox
    A-->>S: 提交成功
    S-->>I: 202 accepted
    opt 有效期内重放
        I->>S: 相同来源事件
        S->>A: 检查唯一键
        A-->>S: 已存在
        S-->>I: 200 duplicate
    end
```

**第二步，DSP 结算。** 发送器在 SSP 事务提交后即可领取记录，无需等待浏览器收到响应。

```mermaid
sequenceDiagram
    participant A as ssp_db
    participant O as 发送器
    participant B as DSP
    participant D as dsp_db
    O->>A: 领取到期记录
    A-->>O: 事件与尝试次数
    O->>B: POST billable
    B->>D: 结算与消耗
    D-->>B: 提交成功
    B-->>O: 204
    O->>A: 确认本次投递
```

回调超时可能发生在 DSP 提交之后。发送器按原事件重试，DSP 依持久记录核验重放。两库分别提交，排空后按来源事件、租户、币种及金额核对。查看 [Outbox 状态机](LLD.md#计费-outbox-状态机)和[异常处理](../guides/delivery-troubleshooting.md)。

### 3.1 Sandbox billable event 顺序

首期 sandbox 的受控 render endpoint 返回 SSP 托管的静态图片 iframe HTML 壳和独立图片字节端点，短期 AEAD event token 加密并认证金额、币种、reservation reference 和已登记 DSP `burl` 目标，不依赖可丢失的 Valkey 竞价缓冲。图片加载后 iframe POST impression signal；SSP 解封并校验 token 的期限、tenant/placement/auction/bid/imp 绑定和一次性 event key，在同一 MariaDB 事务中插入唯一 billable delivery event、PublisherPayableLedger 分录及 DSP billable outbox 记录。事务提交后异步向 DSP `burl` 发送稳定 `event_id`；DSP 验证后在原子结算事务中记 AdvertiserSpendLedger 和预算。Supply 直连路径向 Supply 返回受控 `adm` iframe markup，由 SSP 直接通知 DSP 胜负；Supply 需通过认证 impression callback 交付账务信号，使用绑定 Supply audience 的独立 AEAD token，但复用相同 event key 与账务幂等事务，SSP 再向 DSP 发 `burl`。点击通过 SSP redirect 记录非账务事件后跳转 allowlisted landing URL。过期、重放或绑定不匹配的事件不得记账。该规则只供 sandbox 账本验收，不代表生产 IVT/可见性保证；生产付款必须另行批准验证、争议和对账规则。

### 3.2 DSP 预算风险生命周期

预算总额按币种、LineItem 和预算周期维护 `spent + leased_total <= limit`。`leased_total` 包含实例本地可用额度及已扣留的在途风险，不重复相加。后台把额度租给唯一进程 incarnation；实例发 bid 前以稳定 reservation ID 在本地原子扣留该 bid 的最大 billable 金额，并在 DSP 返回的 notice URL 中放入 AEAD reservation reference。reference 至少绑定 tenant、line item、所有适用预算 lease/scope、auction/bid/imp、最大金额、币种、expiry 和 key version，不含用户标识。RTB 热路径不写 MariaDB。

收到合法 `lurl` 或 `burl` 后，DSP 在 MariaDB 单事务内插入唯一 reservation settlement，并校验租约状态/宽限期、币种和上限；事务先查询 reservation 的既有终态，重复同结果即使迟到也返回幂等成功，reservation ID 对应不同结果则隔离冲突。只有未结算且超过 grace 的 reservation 才隔离。loss 从各适用账户和 lease 的 `leased/held` 中扣除最大预留额，将额度退回全局池；billable 扣除同一预留额并增加实际 spend，预留与实际金额的差额回到全局池。已释放金额不补回原实例租约，因此重复 loss 不能恢复本地出价额度。一个 reservation 覆盖的所有预算范围须在同一事务成功，否则整体回滚。租约到期停止新 bid，但未结算的 held 额度保留到宽限期；`settlement_grace_until` 至少覆盖 `max(expires_at, reservation.expires_at, render_token.expires_at + 最大展示延迟) + 接入 profile 最大通知延迟 + 最大重试窗口 + 时钟偏差余量`。reservation TTL 不得短于 render token TTL 加最大展示延迟。期满仍未收到终态 notice 的余额才回收。超出窗口的未结算 notice 进入 quarantine，不得使预算账户超限。

## 4. 服务与领域边界

### 4.1 SSP

- OpenRTB ingress/egress 适配器只负责协议验证、映射和响应序列化。
- Auction application service 协调 Placement 策略、DMP 解析、DSP 并发调用、响应校验、拍卖和 outbox。
- SSP domain 拥有供给库存和 auction policy；不持有 DSP campaign/creative/budget 或 DMP profile 对象。
- SSP 在 MariaDB 保存配置、供给关系、曝光应付与计费 Outbox。运行时读取已发布的快照。
- 配置控制面事务提交后，由后台刷新器消费配置变更并更新 Valkey/进程快照。auction handler 只读进程内快照或 Valkey，不在 RTB 路径回源 `ssp_db`。
- SSP 自己定义 `DeliveryLog` 与 `PublisherPayableLedger`；publisher 账务依据 publisher contract policy 和有效 billable event，在 `ssp_db` 原子记录。
- 第 2.1.2 节的跨站身份映射属于设计预留。当前沙箱通过测试凭据演示受众解析。

### 4.2 DSP

- OpenRTB bidder adapter 校验版本、request ID、impression 和预算 deadline。
- [DSP 决策器](../../dsp/internal/dsp/decision/fixture_decisioner.go)按排期、币种、域名、路径、尺寸和素材检查候选。带受众条件的单元只使用经过签名验证的标签，排除优先。
- DSP 使用独立的 `dsp_db` 存配置、预算账本、预算租约和 win settlement；Valkey/进程内保存版本化候选与投放快照。
- 热路径只读已预热的本地快照（可由 Valkey 分发/恢复），不在每个 bid request 上读取 MariaDB。后台刷新器消费配置版本变更；预算租约在后台预分配，热路径仅在租约内原子地把可用额度转成在途风险额。
- `targeting.pace_daily` 可开启[按 UTC 小时释放日预算](../reviews/p3-delivery.md#p33-按小时释放预算)。当前沙箱不提供用户级频控。
- DSP 自己定义 `DeliveryLog` 与 `AdvertiserSpendLedger`；只对验证通过且符合计费策略的 billable event 入账。`nurl` win notice 只更新竞价状态，不自动扣 advertiser budget。
- DSP 只接收其自己的 OpenRTB `buyeruid`/获准 `eids`，不读取 SSP identity link 或 DMP 身份映射；DSP 不因竞价要求反向索取全局 user ID。
- 不调用 SSP/DMP 数据库。OpenRTB Win Notice 记为非计费赢标事件；DSP 只在 billable notice 到达后按内部唯一事件 ID 幂等扣减 advertiser spend。

### 4.3 DMP

- DMP API adapter 实现受众解析、快照发布和批量事件接入；只暴露 provider/segment 公开标识，不暴露 ClickHouse 行结构。
- Audience application service 负责授权检查、快照选择和结果限制。
- ClickHouse 保存不可变的 segment definition、membership snapshot、snapshot publication 及分析事件。
- SSP 与 DMP 都以共享 identity gate 管理 subject admission。SSP auction lease 覆盖 DMP 解析及所有 DSP fan-out 的完成/取消；撤回阻止新 lease 并等待旧 auction drain。DMP 另以 Valkey 原子 admission/in-flight lease 管理解析；撤回阻止新查询、持久化 tombstone 并等待旧查询 drain。SSP 持久禁用 subject/link，迟到结果不得进入 DSP bid request；双方 gate 状态不确定时 fail closed，撤回保持 `pending`。
- DMP 不读取 SSP Valkey 或 DSP MariaDB；SSP/DSP 也不直接查 ClickHouse。

### 4.4 在线解析与撤回如何并发

```mermaid
sequenceDiagram
    participant S as SSP
    participant D as DMP
    participant G as Valkey 门禁
    participant H as ClickHouse
    S->>D: audiences:resolve
    D->>G: Admit 获取短期访问许可
    G-->>D: 允许
    D->>H: 读取已发布快照
    opt 同一身份在查询中被撤回
        D->>G: Deny 阻止新请求
        D->>H: 持久记录撤回
    end
    H-->>D: 候选标签
    D->>G: Finalize 返回前复核
    alt 许可仍然有效
        D-->>S: 返回解析结果
    else 已撤回或无法确认
        D-->>S: 不披露受众标签
    end
```

[内部处理器](../../dmp/internal/dmp/internalapi/handler.go)在读取前和返回前都检查门禁。撤回还要跟踪在途访问排空与后续数据清除。收到撤回请求的接受响应时，不能据此推断物理清除完成。

## 5. 数据与一致性

- **SSP / MariaDB + Valkey**：`ssp_db` 是 SSP 配置/供给数据事实源，InnoDB 事务提交后由后台刷新器更新版本化 Valkey 缓存和进程内快照。Valkey 丢失可重建；RTB 缓存 miss 不允许直接读 DB，实例需使用仍在有效期的本地快照，否则对受影响 placement no-bid/不就绪。
- **DSP / MariaDB + Valkey**：`dsp_db` 是 DSP 配置、预算和 advertiser spend 结算事实源；daily budget scope 按 UTC 自然日、`00:00 UTC` 切换。独立事务保证预算账本和 billable settlement 一致性。Campaign 发布以版本号刷新 Valkey/内存快照；预算租约由后台预分配，实例报告已加载版本，发布控制面等待或告警未跟上的实例。
- **SSP 财务事件**：同一 MariaDB 事务插入去重后的 billable delivery event、追加 PublisherPayableLedger 分录并更新可重建的余额/日报汇总。应付分录不可覆盖；授权冲正以同币种、相反方向且关联原分录的新分录表达，支持部分冲正但累计不得超过原分录金额。
- **DSP 财务事件**：同一 MariaDB 事务按 reservation ID 去重并核验终态，插入 delivery event、追加 AdvertiserSpendLedger 分录，并同步更新所有适用的 lease 与 BudgetAccount；重复 notice 幂等成功，冲正规则与 SSP ledger 一致。
- **日志语义**：delivery event 是追加式事件，至少一次投递，以稳定 event ID 去重；财务账本是可审计权威记录。运营报表可由日志/账本生成，汇总表可重建，不得反向覆盖账本。
- **跨系统对账**：SSP 与 DSP 通过 exchange/auction/bid/imp 标识和双方确认的计费事件做定期文件/API 对账；各服务只读写自己的库，不执行跨库 join。SSP publisher payable 与 DSP advertiser spend 金额允许按合同不同，差额应拆解为 fee/revenue share/tax/rounding 等显式项目。
- **身份映射**：身份 link 只由 SSP 持有且按 publisher/partner 隔离；DMP 收到 HMAC namespace token，DSP 收到自己的 buyeruid。不是三边复制同一个 user ID，也不创建跨库 user table。
- **数据库隔离**：`ssp_db` 与 `dsp_db` 分离账号、grant、连接池、schema migration 和备份恢复策略；同一 MariaDB 集群不等于共享领域数据库。任何服务禁止跨库读取另一个 bounded context 的表。
- **DMP / ClickHouse**：事件至少一次送达，报表和导出按 `event_id` 去重/唯一计数；不承诺恰好一次。受众快照全量装载、校验后再发布，查询固定 `snapshot_id`，避免读到半成品。
- 不做跨服务分布式事务。每个动作采用幂等键、重试和可观测的补偿/重放机制。

## 6. 容错、隐私与安全

- SSP 对 DSP 使用每目标独立连接池/并发限制；失败、熔断或超过 deadline 均视为 no-bid，不能拖住其他 DSP。
- [SSP 受众适配器](../../ssp/internal/ssp/dmp/adapter.go)限制解析时间和结果数量。跨请求复用标签前必须考虑撤回时效，不能假设 SSP 已有可复用的受众缓存。
- 若将来引入 Valkey telemetry Stream，需有最大容量、保留期、重试退避、允许丢失量和积压告警；只有已批准的非账务分析/诊断事件可按策略丢弃。MariaDB 事务 outbox 不得静默丢弃；容量不足时阻止/回滚对应的控制面变更并告警，RTB 热路径 telemetry 则按其独立 loss budget 处理，不延长响应 deadline。
- DSP 预算租约有额度、实例 owner、过期时间和回收规则；租约暂不可用时停止对相关 line item 出价，不得绕过预算限制。
- DSP 租约回收不得释放未结算的 bid 风险；loss/billing 必须按 reservation ID 在事务内结算。结算与宽限期回收必须锁定相同 lease/account 行；迟到或冲突 notice 隔离，不得重复增加全局可用额度。
- 账务通知先校验 auction/bid/imp 关联和币种/金额范围，再执行幂等落账；数据不匹配的 notice 隔离并告警，不计入 publisher payable 或 advertiser spend。
- 日志采集与财务入账使用不同队列/限流池，防止高流量诊断事件挤占账务写入容量；ledger 写失败必须重试/告警，不可静默丢弃。
- identity sync 必须有可审计的 consent purpose/version、partner allowlist、link TTL 与撤回/删除流程；原始 ID 使用 envelope encryption，仅用 keyed hash 做匹配索引。SSP 收到撤回先立即禁用本地 subject/link 并清缓存；DMP 先写共享 deny gate，再持久化撤回 tombstone，且两者确认后才返回完成。gate 不可用或状态不确定时，受众查询 fail closed；请求方在完成确认前不得重新发送该身份。
- DMP 的快照/API 响应只返回最小 segment 标识；本轮评审目标为 subject/身份映射与 membership snapshot 最长保留 3 个月、分析事件保留 12 个月、撤回/到期后 30 天内完成主存储物理删除且备份 90 天滚动到期。期限起算点和撤回 tombstone 规则见 [设计 README](README.md) §6；账务/诊断数据的技术保留策略仍需确认。本轮不评审适用法律。
- 内部 API 实施每租户限流；错误响应不回显原始身份或完整请求体。

## 7. 可观测性和部署

每个服务拥有独立配置、健康检查、版本、指标和发布回滚。标准库 `net/http` 配合轻量中间件函数实现 request ID、deadline、结构化日志和 metrics/tracing 接口，不要求采用 Web 框架。

最低指标：入口 QPS/错误率/延迟分位数；SSP 各 DSP 响应时延、no-bid、超时和清算差异；SSP/DSP delivery event 接收/积压/去重数；publisher payable 与 DSP spend 入账金额、冲正金额、ledger 写入失败/延迟、DSP budget ledger reconciliation 差异；SSP/DSP Valkey 命中率、缓存版本与陈旧度；DMP cache hit、ClickHouse lookup 延迟、快照版本/新鲜度；DSP 预算租约余量、`held_micros / leased_micros`、超 grace quarantine 数和 settlement 重复率；各实例已加载配置版本及相对 manifest 的滞后；Valkey 内存/淘汰率；分别按 `ssp_db`、`dsp_db` 观测 MariaDB 连接池、事务冲突和慢查询；ClickHouse insert/query 延迟及 parts/磁盘水位。

## 8. 容量参数与 SLA 输入项

> 以下保留原设计目标。实际验收使用[共享压测分档](../../deployments/scripts/shared-capacity.md)，本地 100 QPS，正式发布 300 QPS。SDK 单请求耗时和包含曝光等步骤的完整操作耗时分别报告。

本轮已确认 SSP 对外广告请求入口峰值目标为 3,000 QPS，DSP fan-out 与 DMP 查询按该入口负载派生；sandbox SSP 广告请求端到端延迟 P95/P99 均不超过 100 ms。其余数值型 SLA、合规与保留策略的验收门槛统一见 [设计 README](README.md) §6。生产流量还须额外确定 ads.txt/app-ads.txt、sellers.json 和 schain 的接入责任与校验策略。

按服务划分的完整 API 路由、请求/响应见 [API 设计](API.md)。
