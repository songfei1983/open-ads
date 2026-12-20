# Open Ads 系统概要设计

[文档首页](../README.md) · [本地演示](../guides/local-development.md) · [验收台账](../reviews/p6-p13.md)

**阅读范围**　SSP、DSP、DMP 与 Console 已在沙箱实现。本文第 1～4 节与第 6～7 节保留最初的设计约束和目标。生产供给授权、跨站身份同步及设计峰值仍需独立验证。第 5 节展示当前代码的服务与存储边界。

## 设计与实现对照

核对基线为 [a242fc4](https://github.com/songfei1983/open-ads/tree/a242fc4)。下表按功能能否参与一次真实沙箱请求区分范围。**已实现**说明有对应代码或可执行工具，容量和发布结论另见[验收台账](../reviews/p6-p13.md)。

| 能力 | 当前实现 | 使用边界 |
|---|---|---|
| 媒体接入 | [Web Tag 与 SDK](LLD.md#媒体页加载与可见性)支持按需加载、动态广告位、曝光和点击 | 只投图片横幅。iOS、Android 与广告聚合不在本轮范围 |
| 询价与出价 | [索引召回](../reviews/p3-delivery.md)、可信受众、预算预占、可选回退及按小时释放 | 线上实际报价仍由投放单元的 CPM 决定 |
| 胜负及结算 | [通知分流](HLD.md#两类通知如何恢复)、[结算并发与重放](LLD.md#结算并发与重放) | 胜负通知可能丢失。只有计费通知进入持久化 Outbox |
| 订单与退款 | [广告主签名回传](API.md#33-购买与退款)，完整版本可乱序抵达 | 需配置回传凭据。订单入库不保证能归因 |
| 效果分析 | [点击归因、成熟 CVR 与 ROAS](LLD.md#指标如何计算)，可选 90 天贡献分析 | 本地批量生成，Console 展示最近一次成功快照 |
| 预测与策略 | [CTR/CVR 影子推理和实验](HLD.md#预测与实验的运行边界) | 影子评分只记指标。目标 CPA、ROAS 和分组预算只在离线回放中使用 |
| 管理与财务 | [Console 代理、两侧审计和冲正](API.md#控制台与财务接口) | 沙箱有独立服务凭据，完整组织权限和审批流仍属设计目标 |
| 数据与运维 | [DMP 快照、撤回与维护](API.md#4-dmp-api)、[监控及流量复核](../../deployments/observability/README.md)、[证书轮换与恢复](../plan/iteration-9/release-gate.md) | 运行脚本与监控证据不能代替生产签核 |

### 只读检查覆盖到哪里

[平台检查脚本](../../deployments/demo/platform_checks.py)按指定租户执行 [P8～P13 查询](../../deployments/demo/checks/)。P8 看预算占用，P9 查素材注册一致性，P10 查标签定义状态，P11 核对点击和成熟转化，P12 检查租户关联，P13 按事件和币种对账。P10 读取 ClickHouse，其他检查使用 MariaDB 只读事务。脚本输出 JSON，不自动更新预算、封禁流量、审批素材或修复账目。

流量复核和实验分组另见 [P6～P7 验收记录](../reviews/p6-p13.md)。重复曝光可能来自客户端重试或双端上报，需要结合来源与时间窗口复核。

## 0. 文档职责与阅读顺序

| 想弄清的问题 | 阅读入口 | 核对实现 |
|---|---|---|
| 谁决定是否出价，谁记账 | [服务交互与时序](HLD.md) | [SSP 拍卖](../../ssp/internal/ssp/auction/) |
| 为什么余额够却没有出价 | [候选、预占与结算](LLD.md) | [DSP 决策](../../dsp/internal/dsp/decision/) |
| 应调用哪个地址，如何处理重放 | [接口契约及接入入口](API.md) | [DMP OpenAPI](../../dmp/docs/openapi.yaml) |
| 如何验证结果 | [排查指南](../guides/delivery-troubleshooting.md) | [演示检查](../../deployments/demo/seed.py) |

### 0.1 设计与验收

[实施计划](../plan/implementation-plan.md)描述迭代分工。[共享压测手册](../../deployments/scripts/shared-capacity.md)规定当前本地和发布门槛。[历史归档](../plan/README.md)记录各候选当时的结果。

### 0.2 提交版术语表

为保证 README、HLD、LLD 与 API 在口径上保持一致，本设计采用统一术语，并以本表为主语义表：

| 术语 | 定义 | 适用文档 |
|---|---|---|
| SSP | 供给侧拍卖与广告投放入口，负责接入流量、OpenRTB 竞价编排和 publisher payable 逻辑 | README / HLD / LLD / API |
| DSP | 广告主侧出价与投放决策服务，负责 campaign/line item/creative/targeting/budget 相关决策 | README / HLD / LLD / API |
| DMP | 受众管理与成员快照服务，负责身份/受众解析、撤回门禁和快照发布 | README / HLD / LLD |
| Valkey | 热配置缓存、有界事件缓冲及有持久权威记录支撑的安全协调状态（identity deny gate、admission lease）；不是财务或广告投放事实源 | README / HLD / LLD |
| fact source | 业务事实的权威持久化来源，SSP/DSP 为 MariaDB，DMP 为 ClickHouse | README / HLD / LLD |
| reservation | 单次出价从租约额度中扣留的最大计费风险；与 account/lease 状态分开管理，不等同于租约本身 | HLD / LLD |
| billable event | 影响收入、支出或对账结算的有效计费事件；必须进入账务账本和幂等结算流程 | HLD / LLD |
| bearer token | AEAD 加密并认证的短期凭据；claims 不可由客户端读取，按用途、audience 和期限限制，且不得记入日志 | README / HLD / LLD / API |
| deny gate | 用于阻止无授权、无同意或已撤回主体进入受众解析/启用的安全门禁 | HLD / LLD |
| outbox | 与源事务绑定的可靠事件投递通道，保证必须可靠传播的业务事实不丢失 | HLD / LLD |
| no-bid | 由于超时、预算、策略或隐私条件而拒绝参与竞价；不等同于失败并发或系统错误 | README / HLD / API |

本设计中，只有在 README 中给出“总览定义”的概念才作为统一语义，HLD 与 LLD 对同一术语的解释必须与 README 保持一致；如需扩展术语，仅在相关章节中进行限定说明，不得改变总览中已定义的语义。

## 1. 目标与约束

设计三个可独立构建、发布、扩缩容的 Go 应用：

- **SSP**：接入流量、执行竞价编排、对外返回 OpenRTB 响应。业务事实存储在 MariaDB 独立数据库 `ssp_db`，Valkey 承载热配置。
- **DSP**：接收 OpenRTB BidRequest、做广告候选筛选和出价。业务事实存储在 MariaDB 独立数据库 `dsp_db`，Valkey 还承担运行时额度预占。
- **DMP**：管理受众数据和快照，提供受众解析及事件写入 API。业务数据存储使用 ClickHouse。

三个应用各自拥有领域模型、数据库所有权、迁移/发布流程和运行时配置。SSP 与 DSP 可部署在同一 MariaDB 集群，但必须使用不同数据库、账号、迁移流程和最小权限授权；不能跨库查询或共享表。DMP 独立使用 ClickHouse。Valkey keyspace 按应用和 ACL 隔离：SSP/DSP 用于可重建缓存/短期缓冲；SSP/DMP identity deny gate 与短期 admission lease 是有持久撤回记录支撑的安全协调状态，必须可恢复，不能承载财务或广告投放事实。服务间不得共享领域存储；Creative Asset Store 是明确例外的无领域模型对象存储基础设施，DSP 以写权限上传不可变素材，SSP 以只读权限渲染，双方只交换受版本控制的 asset_ref/元数据和 HTTP 契约。禁止共享领域实体、存储模型、Go `common` 业务包或跨库查询。

开发语言为 Go；HTTP 使用标准库 `net/http`，业务层不依赖 Web 框架。数据库驱动和 OpenRTB wire DTO 属于基础设施依赖，不构成领域共享。

[Console](../../console/README.md) 提供测试门户和管理代理。原生 JavaScript SDK 通过 SSP 的浏览器接口请求广告。Console 不拥有投放或结算数据。

## 2. 标准与边界

- SSP 与 DSP 的竞价请求/响应遵守 **OpenRTB 2.6**。SSP 是 exchange，DSP 是 bidder；在每个应用内独立实现 wire DTO 到本地领域对象的映射。
- SSP 到 DMP 的受众解析是内部 REST API，不属于 OpenRTB。DMP 返回 provider/segment 标识后，SSP 将其映射到 OpenRTB 2.6 的 `user.data[].segment[]`，再发送给 DSP。
- 私有字段只放在明确约定的 `ext` 中；不得修改标准字段含义，也不得要求 DSP 理解 DMP 的内部模型。
- 每个应用维护自己的 OpenRTB 2.6 契约测试和支持能力清单。首期仅支持 image banner；其他媒体格式及扩展范围在后续需求评审后确定。
- 沙箱使用单一图片横幅、单币种广告位和 OpenRTB `at=1` 第一价格 CPM。DSP 同时约束日预算与总预算，日预算按 UTC 零点切换。视频、原生广告、Deal、用户级频控及生产结算不在此范围。
- 上下文定向按域名、页面路径前缀和横幅尺寸筛选。指定维度间取交集，同一维度列表内取并集。P3 增加了[受众筛选](../reviews/p3-delivery.md#p31-受众)，匿名演示仍可只按上下文投放。
- Sandbox 的有效、签名 impression tracker event 是演示账本的 billable trigger；同一 bid 最多计一次，click 只记录测量事件。此规则不构成生产反作弊或付款依据；启用生产结算前必须批准 IVT/可见性规则、publisher 合同和账务对账策略。
- MVP publisher payable 暂按有效 DSP billable 金额的 100% 记账，不计税费或 SSP fee；收入分成、付款/打款和多币种换汇不在首期范围。SDK/管理控制面只用于 sandbox。
- DMP audience 可选，MVP 默认不传用户身份；只有有授权且 deny gate 可用时才解析受众。DMP 撤回完成语义由 ClickHouse 持久 tombstone 与 DMP 专用 Valkey deny gate 共同保证。
- 生产供给接入还须定义 `ads.txt`/`app-ads.txt` 授权校验、`sellers.json` seller 映射和 OpenRTB `source.schain` 的生成/透传策略。仅 sandbox 流量可暂缓。
- Test Portal/JavaScript SDK 到 SSP 使用 `/sdk/v1` client API；该 API 只返回浏览器渲染所需的安全字段，禁止让浏览器直接访问 DSP、DMP 或 MariaDB。
- OpenRTB `user.id`、`buyeruid`、`eids` 按各自标准语义使用；不创建在三个应用间共享的全局 user ID。

## 3. 领域职责

| 应用 | 自己负责的业务事实 | 不负责 |
|---|---|---|
| SSP | Publisher、Property、Placement、SupplyEndpoint、AuctionPolicy、Auction、点击、计费 Outbox、DeliveryLog、PublisherPayableLedger | DSP 广告主/预算事实、DMP 用户画像事实 |
| DSP | Advertiser、Campaign、LineItem、Creative、Targeting、Budget、BidDecision、DeliveryLog、AdvertiserSpendLedger、订单版本 | SSP 库存和拍卖事实、DMP 原始用户画像 |
| DMP | DataProvider、IdentityNamespace、ConsentEvent、SegmentDefinition、MembershipSnapshot、AudienceResolution | SSP/DSP 的账号、广告投放、竞价和预算事实 |

跨服务标识符在接收方是外部引用值，不是共享实体或数据库外键。每个 bounded context 自己校验外部引用并处理其不存在/过期情况。

## 4. 关键设计决定

1. **实时边界**　SDK 路径先按广告位策略判断是否需要解析受众，再并发询价各 DSP。直连 Supply 路径不经过 SDK 的受众解析。参见 [SSP 处理器](../../ssp/internal/ssp/adapter/http/server.go)。
2. **DMP 分支**　广告位为 `no_identity`、缺少测试身份或未启用适配器时跳过解析。已发起的解析若出错，SSP 返回 `no_fill`，原因为 `audience_unavailable`，不再询价。解析成功且标签为空时仍可走上下文竞价。
3. **SSP/DSP 热路径**：MariaDB 是各自业务事实源；配置变更经版本化刷新到 Valkey 和进程内只读快照。RTB 请求只读缓存/内存，不回源 MariaDB；缓存未预热或超过新鲜度上限时，实例不就绪或对受影响业务 no-bid。
4. **DSP 预算**：第一期仅支持 LineItem 的 daily/lifetime 预算，不设独立 Campaign 总预算。竞价决策不在每个 bid request 上读取 MariaDB；预算以后台预分配的有界额度租约供实例使用。启用运行时租约时，DSP 在出价前通过 Valkey 原子预占额度，DSP 在 notice URL 中携带 AEAD 加密认证的 reservation reference。loss 与 billable notice 都通过 MariaDB 事务按 reservation ID 幂等结算：loss 释放全局预留，billable 将预留转为实际 spend 并释放差额；已释放额度只进入全局可用池，不补回旧实例租约。实例失联时，未结算额度继续占用预算到结算宽限期结束；迟到 notice 隔离对账。
5. **DMP 查询模型**：ClickHouse 保存追加式事件和不可变受众快照。先完整写入并校验快照，再追加发布标记；解析只读已发布版本，不依赖跨表事务或 `FINAL`。
6. **缓存职责**　Valkey 支撑 DSP 预算预占和 DMP 在线检查。SSP 应付与计费 Outbox 同事务写入 MariaDB，DSP 在独立事务中结算消耗。各服务的热状态与持久数据见第 5 节。
7. **事件与财务分层**　曝光计费使用 MariaDB 事务与持久化 Outbox。运行指标、可见性和流量复核属于观测数据。Valkey Stream 分发诊断事件仍是预留方案。
8. **计费语义**：OpenRTB `nurl` 是赢标通知，不代表已展示或可计费；DSP spend 以经验证的 `burl`/双方约定 billable event 入账。Publisher payable 由 SSP 的 publisher 合同计费策略计算。
9. **投放审计**：实时接口只保留必要的去敏事件字段。敏感标识使用受控的伪名化 token；原始 IP、完整 user ID、consent string 和完整 BidRequest 不写普通日志。
10. **测试入口**：门户使用独立的测试租户/fixture；测试环境与生产环境隔离。
11. **身份隔离（扩展目标）**　SSP 是 exchange identity mapping 的拥有者；为每个 publisher/partner 建 pairwise alias。DMP 只用 tenant/namespace-scoped HMAC token 查受众，DSP 只接收自身 `buyeruid` 和明确授权的 `eids`；无同意/无映射时不传身份，不做 fingerprinting。
12. **投放控制范围**　预算租约限制可用额度，`targeting.pace_daily` 决定日预算何时释放。两者均不限制单个用户看到广告的次数。

### 4.1 首期 MVP 范围

首期以可完整演示的 sandbox 闭环为验收目标：管理员配置 Supply/Placement 和 DSP advertiser/campaign/line item/creative；Supply 或 SDK 发起请求；SSP 并发调用 DSP；DSP 按已发布 targeting 与预算快照出价；SSP 返回受控图片 render URL；有效 impression 经 SSP tracker 去重后写 SSP payable ledger，并通过持久 outbox 通知 DSP 写 spend ledger。Click 只产生非账务测量事件。Test Portal 能查看 no-fill、request ID、阶段耗时和脱敏诊断。

首期不接受真实 publisher payout 或 advertiser invoice；投放到生产流量前，必须完成本文件验收门槛中的业务、容量、隐私和供给授权确认，并补齐生产反作弊/结算策略。DMP 可单独验证快照解析与撤回屏障，不是无身份 contextual auction 的前置依赖。

## 5. 组件视图

### 请求入口

```mermaid
flowchart TB
    A["运营人员"] --> C["Console 服务端代理"]
    C -->|配置与查询| S["SSP"]
    C -->|配置与查询| B["DSP"]
    C -->|管理与撤回| D["DMP"]
    W["媒体页 / Portal"] -->|SDK| S
    O["Supply"] -->|OpenRTB| S
    S -.受众解析.-> D
    S -->|竞价与通知| B
```

浏览器的管理请求通过 Console。真实广告请求直接访问 SSP。竞价响应中由 DSP 提供通知地址，随后由 SSP 向 DSP 发送胜出、落败或计费通知。具体时序见 [HLD](HLD.md)。

### 数据归属

```mermaid
flowchart TB
    S["SSP"] -->|配置、应付、Outbox| A[(MariaDB · ssp_db)]
    B["DSP"] -->|预算、消耗、转化| E[(MariaDB · dsp_db)]
    D["DMP"] -->|快照、撤回记录| H[(ClickHouse · dmp)]
    S -.热配置.-> V[(Valkey)]
    B -.额度预占.-> V
    D -.在线拒绝门禁.-> V
    B -->|写入| F["不可变素材"]
    S -->|只读| F
```

同一 MariaDB 实例内仍按账号和库名隔离。Valkey 以服务身份和键前缀划分权限，多个 DSP 副本可共用服务空间。开发环境的 [离线效果分析](../../deployments/demo/analytics.py)用单独的本地脚本汇总数据，写入 ClickHouse 的 `ads_local`，不向投放服务授予跨库权限。PostgreSQL 的[可行性研究](https://github.com/songfei1983/open-ads/blob/fca95fcd4ac6d1cd87373b7c052a3f4ecfa09246/docs/plan/postgresql-feasibility-comparison.md)保留在独立分支。

## 6. 设计验收门槛

> 下文的 3,000 QPS 为设计目标。本地共享验收 100 QPS × 30 分钟，正式发布 300 QPS × 30 分钟。两者都要求单独核对账务和通知。

以下是初版设计目标，当前验收按[共享压测规格](../../deployments/scripts/shared-capacity.md)执行。仅做 sandbox 闭环，不接生产流量或真实结算；目标市场为日本；SSP 对外广告请求入口峰值目标为 3,000 QPS，DSP fan-out 与 DMP 查询按该入口负载派生；sandbox SSP 广告请求端到端延迟 P95、P99 均不超过 100 ms；subject/身份映射与 DMP membership snapshot 最长保留 3 个月，DMP 分析事件保留 12 个月，期限从数据创建/入库时间起算且不无限续期；到期或撤回时立即关闭在线 deny-gate admission，ClickHouse 主存储在触发后 30 天内完成物理删除，备份按 90 天滚动到期。撤回 tombstone 保留至关联快照物理删除完成，之后最多再保留 90 天用于审计。

以上是本轮确认的产品/工程目标，不代表法律合规评审结论（本轮不评审该事项）。开发前仍须确认请求体大小、具体部署地域与网络拓扑、未列明数据（包括 SSP/DSP delivery event 与账本）的技术保留规则、撤回完成 SLA、OpenRTB profile、超支容忍度及预算舍入/结算策略、reservation 最大有效窗口、publisher payable 与 advertiser billable 的业务依据、生产供给授权/透明度范围、缓存最大陈旧时间、DMP 数据新鲜度，以及非账务事件允许丢失目标。MariaDB 首期最低版本为 10.6，以满足 `SELECT ... FOR UPDATE SKIP LOCKED` 的实现约束。所有 `*_micros` 金额字段固定表示百万分之一主币单位；预算和账本按币种分别记账，最终结算到 ISO-4217 最小单位时按已约定规则舍入。随后用目标规模压测验证 SSP 总延迟分配、Valkey 缓存命中/内存、MariaDB 控制面/账务写入与后台预算租约、ClickHouse 受众查询 P95/P99；另验证重复/冲突 notice、迟到 billable notice 与租约回收竞争、跨节点撤回屏障、事件积压/丢失目标、缓存冷启动和 MariaDB 故障期间的行为。

当前 DMP 用 ClickHouse 存储快照和撤回事实，Valkey 协调在线准入与撤回。SSP 端跨请求受众缓存不属于当前流程，见 [DMP 并发时序](HLD.md#44-在线解析与撤回如何并发)。

## 7. 实施前一致性要求

为保证系统能够从设计走到真实开发，以下要求必须在实现前形成统一理解，并在后续实现和测试中持续遵守：

### 7.1 预算与结算一致性

- 预算账户/租约与单次 reservation 是不同粒度：账户额度由全局可租、已租额度及已花费额度约束；租约到期停止新出价，未结算额度保留至 grace 结束。
- 单次 reservation 在出价前通过 Valkey 从实例租约可用额中原子扣留最大计费风险。收到 `nurl` 只记录非计费 win，不改变 reservation 或 held 额度。
- 同一 reservation 的 `lurl` loss 与 `burl` billable 是互斥终态：loss 释放全部预留额；billable 将实际金额转为 spend 并释放差额。grace 后未结算 reservation 才可回收；迟到或冲突结果隔离对账。
- 预算租约初版参数（当前实现见 [运行时授额](../../dsp/internal/dsp/lease/runtime_grants.go)）为每实例/LineItem/预算范围初始最多租取该范围可租余额的 10%，单次租额上限为预算限额的 5%；租约 TTL 为 30 秒，剩余可用额度低于租额的 25% 或租约剩余 TTL 低于 10 秒时异步续租。续租只能从全局可租余额分配；失联租额在 held 风险结算/宽限后回收。运营压测可调小但不得扩大配置定义的上限。
- 租约按 `daily` 与 `lifetime` scope 分别建立 `budget_account`；daily 账户在 UTC 日期首次租额申请时以唯一键惰性创建。lifetime 的 `period_start` 是 LineItem 生效起点 UTC 日期（LineItem 可继承 Campaign 起止时间，也可定义更窄的起止时间）。下调限额若低于已花费金额则拒绝；若 `spent + leased` 高于新限额，提交后暂停新租额/出价，已持有 reservation 仍按原状态结算，直至余额回到限额内。
- `X-Notice-ID` 用于关联胜负通知的两次尝试。`reservation_id` 标识 DSP 预算预占，`source_event_key` 关联两侧曝光账务，`event_id` 标识具体事件。各标识的作用域不同。
- 账务冲正必须以新分录记录，不允许直接更新历史金额。
- 授权的部分冲正必须关联原分录；同一原分录累计冲正绝对值不得超过原金额，币种相同且方向相反，并在锁定原分录的事务中校验。

### 7.2 数据与隐私边界

- 只有通过签名验证的 `openads-dmp` 标签可参与 DSP 受众匹配。原始用户标识不进入定向配置。
- `targeting.include_segments` 和 `targeting.exclude_segments` 分别指定包含和排除条件。缺少可信标签时，跳过配置受众条件的投放单元。若 SSP 已因解析异常终止请求，DSP 不会收到该次询价。
- consent、deny gate、identity revocation 与 subject lease 必须 fail-closed，不能在状态不确定时继续投放。

### 7.3 缓存与事件边界

- Valkey 协调配置分发、预算预占、可选结算回执缓存和 DMP 在线门禁。配置、持久结算及撤回记录分别有数据库依据。预算与撤回状态不确定时停止对应操作，恢复期间不能假定所有热状态都可安全清空。
- 缓存丢失必须可恢复，不能造成业务事实丢失。
- 账务事实必须写入事务账本或事务 outbox；非账务事件可使用有界缓冲并允许在积压时丢弃或裁剪。

### 7.4 实施顺序

设计与开发应按风险优先级推进：
1. 基础 RTB 协议与请求流
2. 预算状态机与结算闭环
3. DMP 透传与隐私门禁
4. 账务 outbox 与事件投递
5. Portal/SDK 与 sandbox 渲染链路
6. 生产增强项（延期实现）

### 7.5 验收要求

实现前必须完成测试设计，至少覆盖以下场景：
- budget lease workflow
- duplicate notice handling
- loss vs billable precedence
- DMP deny gate fail-closed
- cache miss behavior
- outbox replay behavior
- 多 scope 预算扣留的全有或全无及失败回滚
- 被 floor/币种/creative/deadline 校验丢弃的已收到 bid 的 loss notice 与 reservation 回收；未收到响应的 reservation grace 回收
- 多实例配置发布/manifest 轮询、版本加载报告和 readiness 陈旧摘除
- key rotation 时撤回覆盖所有有效/历史 key version，并以全版本 deny 确认后才标记 completed
- 清空 Valkey 后仅凭 AEAD event token 从 impression 可靠恢复财务上下文并入账
- 篡改、跨用途、错误 audience、过期和未知 key version 的 AEAD token 必须 fail closed；轮换旧 key 前验证其 token 与关联 reservation 全部过期
- 部分/全额冲正、重复冲正、并发冲正、超原金额和币种不匹配均按 ledger 规则处理
- `site.page` 完整 URL 保留及 `site.ext.openads.normalized_page_path` 的编码斜杠、尾点、IDN、端口规范化向量
- version conflict handling

本节要求与 [HLD](HLD.md) 与 [LLD](LLD.md) 的实现门槛保持一致，确保设计、实现和验证用同一套边界和语义。

详细内容见 [HLD](HLD.md)、[LLD](LLD.md) 与 [API 设计](API.md)。
