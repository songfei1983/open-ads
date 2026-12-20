# Open Ads 接口契约设计（API）

[文档首页](../README.md) · [SSP 路由](../../ssp/internal/ssp/adapter/http/server.go) · [DSP 路由](../../dsp/internal/dsp/adapter/http/server.go) · [DMP OpenAPI 3.1](../../dmp/docs/openapi.yaml)

本文把沙箱已注册入口与初版契约分开。身份同步、生产接入与部分鉴权约定属于设计目标。接入时先看下表，再查各服务的 DTO、处理器和测试。

需要查账或核对两侧差异时，从[账务运营入口](../guides/local-development.md#账务运营入口)开始。

## 从调用方选择入口

```mermaid
flowchart LR
    A{"谁在调用？"}
    A -->|媒体页| S["SSP · SDK"]
    A -->|供给方| O["SSP · OpenRTB"]
    A -->|服务间竞价| B["DSP · bid 与通知"]
    A -->|广告主服务端| C["DSP · 转化回传"]
    A -->|受信服务| D["DMP · 内部接口"]
    A -->|运营人员| P["Console · 管理代理"]
```

| 入口 | 成功后检查 | 常见误判 |
|---|---|---|
| `POST /sdk/v1/ad-requests` | HTTP 200 后检查 `status` | `no_fill` 也返回 200 |
| `POST /openrtb2/auction` / `POST /openrtb2/bid` | 读 `seatbid` 或 `nbr` | 某 DSP 无出价时其他 DSP 仍可胜出 |
| `POST /sdk/v1/impressions` | 首次 202，重复 200 | 新曝光在 SSP 接受后仍要等待 DSP 计费回调 |
| `POST /advertiser/v1/conversions` | 新版本 202，同内容重放 200 | 关闭时 404，接收订单不等于成功归因 |
| `POST /internal/v1/audiences:resolve` | 检查 `segments` | 空列表也可能是身份撤回 |
| Console 的 `/api/ssp/`、`/api/dsp/`、`/api/dmp/` | 服务端代理注入对应凭据 | 浏览器只发送业务数据，不应保存管理令牌 |

## 0. 文档定位与术语

本文定义 SSP、DSP、DMP 的 HTTP/OpenRTB 接口契约，包括调用方、请求/响应、版本、错误语义、安全要求和兼容规则。系统目标与服务职责见 [README.md](README.md)，跨服务架构与交互见 [HLD.md](HLD.md)，领域模型、持久化和状态机实现约束见 [LLD.md](LLD.md)。本文件只定义接口边界，不重新定义领域事实或改变 OpenRTB 标准语义。

领域术语以 [README.md](README.md) §0.2 为准；本表只定义接口层术语，不重复定义 reservation、billable event 等领域概念：

| 术语 | 接口语义 |
|---|---|
| API version | 自有 JSON API 以路径版本标识；不兼容变更升主版本，OpenRTB 版本按 OpenRTB 契约协商和校验 |
| no-bid 表达 | 领域语义见 README §0.2；OpenRTB endpoint 按协议表达，SDK Client API 映射为 `no_fill`，不代表传输错误 |
| 幂等标识 | 胜负通知以 `X-Notice-ID` 关联重试，DSP 预占用 `reservation_id`，双方账务用 `source_event_key` 关联。订单按订单键和版本去重，各接口分别定义重放规则 |
| callback profile | 双方约定的 notice HTTP 方法、宏展开、payload、超时、重试和成功响应；不能假设 OpenRTB 为 notice 定义通用 JSON body |
| error envelope | 自有 JSON API 的 `{code, message, request_id}` 错误结构；OpenRTB endpoint 遵循 OpenRTB no-bid 与 HTTP 语义，不套用该结构 |

若本文件的接口级说明与 README/HLD/LLD 的领域或状态语义发生冲突，应按设计变更流程先统一文档，再实现接口；不得通过接口实现单方面改变共享语义。

## 1. 通用约定

### 1.1 基础约定

下表保留统一接口设计目标。实际分页、幂等、错误体与认证按处理器区分。开发 Compose 使用 HTTP，管理接口不应对公网开放。

以下为通用设计约束。具体实现按端点校验，不能假设每个写接口都支持 `Idempotency-Key`。曝光用来源事件去重，转化用订单键与版本去重。

| 项目 | 约定 |
|---|---|
| 网络 | HTTPS；管理 API 不暴露公网 |
| JSON API 版本 | 路径版本，例如 `/sdk/v1`、`/internal/v1`、`/admin/v1`；不兼容变更升主版本 |
| 请求关联 | 接收/返回 `X-Request-ID`；没有时由服务生成；允许 `traceparent` 贯穿调用链 |
| 时间 | RFC 3339 UTC；事件同时保留 `occurred_at` 和服务端 `received_at` |
| 金额 | OpenRTB wire `price` 是十进制 CPM；领域/数据库 `*_micros` 使用整数主币微单位（1 主币 = 1,000,000 micros），并单独记录 ISO-4217 currency；不得用 binary float 累计 |
| 幂等 | 按操作类型使用稳定标识：`notice_id` 用于 notice 去重、`reservation_id` 与 `source_event_key` 用于账务结算校验、`Idempotency-Key` 用于自有 API 操作；重试复用对应标识，不得互换 |
| 错误 | 自有 JSON API 使用 `{code, message, request_id}`；不回显堆栈、敏感标识或内部 SQL。OpenRTB 接口按 OpenRTB no-bid/HTTP 语义返回，不包通用错误信封 |
| 分页 | 由各接口定义。账务列表支持 `limit`，不要假定每个响应都有 `next_cursor` |
| 并发更新 | 管理资源请求/响应 body 中包含 `version` 字段（64-bit 整数，自增）；更新请求体必须携带当前最新 `version`，版本冲突返回 `409`。MVP 阶段不使用 HTTP `ETag` / `If-Match` header（属于 API gateway 生产级特性，生产接入后启用） |

常见状态：`202` 异步操作已接受但尚未完成；`400` 请求无效；`404` 管理资源不存在；`409` 版本冲突或非法状态迁移；`413` 超过请求体上限；`422` 业务规则不满足；`429` 限流；`503` 依赖不可用。实时 bidder 超时按 no-bid 处理，不等待管理面错误细节。

自有 JSON API 的错误 `code` 使用稳定的机器可读目录，不随 message 本地化而改变：

| HTTP | `code` | 用途/处置 |
|---|---|---|
| 400 | `invalid_request` | JSON、必填字段、标识符或 header 格式错误 |
| 401 | `unauthenticated` | 缺少或无效的服务/用户凭据 |
| 403 | `forbidden` | 身份有效但没有资源/tenant/action 权限 |
| 404 | `not_found` | 资源不存在或不属于调用方可见范围 |
| 409 | `version_conflict` | 乐观锁版本不匹配 |
| 409 | `idempotency_key_reused` | 同一幂等键被不同请求体重用 |
| 409 | `invalid_state_transition` | 当前状态不允许该操作 |
| 422 | `business_rule_violation` | 业务校验失败；可返回安全的 field errors |
| 429 | `rate_limited` | 按 `Retry-After` 重试 |
| 503 | `dependency_unavailable` | 依赖不可用或安全状态未就绪 |

### 1.2 认证、授权与审计

> 本节包含生产目标。当前部署的传输认证取决于启用的服务配置，跨站身份同步仍是预留设计。下文的沙箱凭据仅用于服务端，勿放入浏览器代码。

| 调用面 | 身份与认证 | 授权边界 |
|---|---|---|
| Supply → SSP OpenRTB | 当前沙箱检查 `X-Supply-Key`，未提供时读取 Bearer 凭据 | 使用已发布快照查找供给端点，广告位必须属于该端点绑定的媒体属性 |
| SSP → DSP、SSP → DMP | mTLS workload identity，服务端按已登记 service/partner + tenant allowlist 授权；DMP API 不接受匿名内部流量 | 每个请求限定调用服务、tenant、namespace/purpose、目标 DSP endpoint；不接受客户端自报 partner/tenant 覆盖认证映射 |
| DMP membership tokenization adapter（设计目标） | 专用 mTLS service identity；原始 provider pseudonym 只发送到 SSP identity service，DMP 只接已 tokenized membership | 必须具备合同授权、namespace 映射和最小化导入权限；无法映射 SSP subject 的记录拒绝，HMAC key 不交付给 provider、adapter 或 DMP |
| DSP → SSP creative registry sync | SSP 内部 API 使用独立的服务端凭据 | 同步到指定 DSP 端点的素材注册表，浏览器不持有内部凭据 |
| SSP → DSP `nurl`/`lurl`/`burl` | DSP callback 使用已注册 HTTPS host；callback 按 profile 使用 HMAC 请求签名或 mTLS 认证；reservation reference 使用 AEAD 并绑定 DSP、tenant、事件和期限 | 只允许 profile 中登记目标，禁止跟随未验证 redirect；DSP 校验调用方身份、reservation、终态、金额/币种和事件键 |
| 管理 API | 沙箱使用服务端配置的 Bearer 凭据，Console 在代理时注入 | 按服务、接口和租户校验。OIDC、MFA 及完整用户角色授权属生产目标 |
| 浏览器 SDK/renderer | 公共 SDK 请求通过 HTTPS、Origin allowlist、placement 配额和短期 AEAD token 限制，不把 CORS 当作身份认证；SDK 不持有管理凭据 | impression token 只授权绑定的一次 tracker event。opaque iframe 的 `Origin: null` 只允许在 token-authenticated impression endpoint 且只接受 safelisted `text/plain` 请求时使用；不回 `Access-Control-Allow-Origin: *`，不接收 cookie/ambient credentials |
| 终端用户自助撤回（设计目标） | 原 subject 持有 SSP 签发的短期 subject capability；publisher 由已认证 publisher/supply 管理凭据调用并提供绑定 subject 的授权证明。不可仅凭 `subject_id` 或 `reason` 撤回/查询 | revoke 只允许撤销 caller 可证明控制的 subject；查询仅限原 capability 或授权 publisher。SSP 再用自身 mTLS 身份调用 DMP，DMP 按 tenant/namespace 校验 |

凭据采用独立环境/轮换周期，密钥由部署密钥管理设施注入；不得在 URL、普通日志、错误响应或 browser bundle 中暴露。所有内部 HTTP 明确设置请求大小、超时、每租户限流和审计关联 ID。

`Idempotency-Key` 用于会创建/触发不可逆操作的自有 JSON API（管理资源 POST、creative upload、publish、snapshot import/publish、批量事件写入、identity revoke）；OpenRTB auction、notice 与 impression 使用各自的标准/领域稳定 ID，不改用此 header。键作用域为 `(authenticated tenant, method, normalized route, key)`，同 key + 同规范化 body hash 在至少 7 天保留期内重放原 HTTP status/body；同 key + 不同 body 返回 `409 idempotency_key_reused`。超过保留期不得承诺去重，异步任务仍由资源/事件 ID 幂等。

### 1.2.1 不透明 token 的保密与认证

`render_token`、`click_token`、`event_token` 与 `reservation_ref` 均为 bearer credential，使用 AEAD 加密并认证；不得采用可由客户端解码读取 claims 的明文签名 token。首期格式固定为 AES-256-GCM、96-bit CSPRNG nonce，二进制 envelope 以无 padding 的 base64url 编码，且包含格式/schema version、key version、nonce、ciphertext 和认证标签。AAD 至少绑定产品域、token 类型、schema version 与接收服务 audience，防止 token 跨用途或跨服务重放。Claims 仅含接收端所需的资源/事件绑定、expiry、一次性标识；event token 可额外包含财务恢复所需金额、币种、reservation reference 和已登记 `burl` 目标；不得包含用户标识、原始 consent 或其他非必要身份数据。

服务端须先认证解封，再校验 audience、tenant/auction/bid/imp/placement 绑定、有效期和一次性/幂等状态。无效 tag、未知 key version 或绑定不匹配一律 fail closed。所有 token 及解封后的敏感 claims 均须从 access log、trace、错误、指标标签和普通应用日志中剔除；路径中的 render/click token 需在代理和应用日志中脱敏。密钥按 token 用途分离并可轮换；旧 key 至少保留至其最后签发 token 的最长 TTL、关联 reservation settlement grace 与 notice retry window 均结束。AEAD 不替代 TLS、调用方身份认证、授权、一次性约束或账务幂等。

### 控制台与财务接口

[Console](../../console/main.go)托管页面并代理管理请求。`GET /revision` 用于检测页面版本。三项广告服务各自提供 `GET /metrics`。开发模式下直接向 SSP 请求广告，不通过管理代理。

| 浏览器前缀 | 上游允许范围 | 凭据选择 |
|---|---|---|
| `/api/ssp` | `/admin/v1/` | 应付和计费 Outbox 列表的 GET 可使用 `SSP_FINANCE_TOKEN` |
| `/api/dsp` | `/admin/v1/` | 消耗与消耗审计列表的 GET 可使用 `DSP_FINANCE_TOKEN` |
| `/api/dmp` | `/admin/v1/` 及内部 snapshots、identity、retention、publications 前缀 | 使用配置的 DMP 凭据，不转发在线受众解析 |

例如浏览器请求 `GET /api/ssp/admin/v1/publisher-payable`，代理去掉 `/api/ssp` 后转发。SSP 和 DSP 只对上表中的**精确 GET 路径**优先使用已配置的财务凭据，其他代理请求使用管理凭据。只读账务页面不会发起冲正。服务端账务处理器接受配置的凭据集合，代理的选键逻辑不能代替服务端按操作授权。

| 用途 | [SSP 应付](../../ssp/internal/ssp/ledger/admin.go) | [DSP 消耗](../../dsp/internal/dsp/lease/admin.go) |
|---|---|---|
| 查询 | `GET /admin/v1/publisher-payable` | `GET /admin/v1/spend-ledger` |
| 审计 | `GET /admin/v1/publisher-payable/audit` | `GET /admin/v1/spend-ledger/audit` |
| 导出 | `GET /admin/v1/publisher-payable/export` | 当前账务处理器没有对称导出路由 |
| 追加冲正 | `POST /admin/v1/publisher-payable/{entry_id}:reversal` | `POST /admin/v1/spend-ledger/{entry_id}/reversal` |

冲正请求体使用 `amount_micros` 和 `reason`，两侧各自处理。**平台广告费冲正、广告主订单退款、隔离记录关闭是三种独立操作。** [SSP 启动装配](../../ssp/cmd/ssp/main.go)与 [DSP 启动装配](../../dsp/cmd/dsp/main.go)决定管理处理器是否可用。

## 2. SSP API

SSP 对外提供 OpenRTB exchange endpoint、浏览器 Client API 和受保护管理 API；对 DSP/DMP 的调用由 SSP 发起。RTB handler 读预热内存/Valkey 缓存，不直接读 `ssp_db`。

### 2.1 Supply OpenRTB endpoint

| Method / path | 调用方 | 请求/响应 | 语义 |
|---|---|---|---|
| `POST /openrtb2/auction` | 已认证 Supply endpoint | OpenRTB 2.6 `BidRequest` → `BidResponse` 或无填充 | 只接受一个 `imp`，`tagid` 指向已发布广告位，`banner.w` 与 `banner.h` 必须匹配 |

直连 Supply 收到 HTTP 200 后先看响应体。无填充时返回 `nbr: 2`。成交时，`seatbid[].bid[].adm` 包含 SSP 托管的 iframe，**同一 bid** 的 `ext.openads` 提供 `impression_url` 和 `event_token`，供服务端回报曝光。Supply 与浏览器的凭据用途不同，但同一曝光共用事件键，重复上报只记一次应付。SSP 直接向 DSP 发送胜负通知。

### 2.2 Browser Client API

> 初版提出的 `/sdk/v1/identity*`、`/sdk/v1/events`、身份链接、`/internal/v1/runtime/config-status` 和 DMP `events:batch` 尚无对应的当前路由。不要把设计样例作为可执行请求。

| Method / path | 调用方 | 请求/响应 | 语义 |
|---|---|---|---|
| `GET /sdk/v1/openads-tag.js` | 媒体页 | ES 模块 | 识别含 `data-openads-placement` 的广告位，按可见区域加载 |
| `GET /sdk/v1/openads-sdk.js` | Tag 或自建页面 | JS SDK | 发起请求、挂载 iframe、销毁实例 |
| `POST /sdk/v1/viewability` | 托管 iframe | `event_token`、布尔 `visible` | 首次匹配 202，未匹配 200，均不触发计费 |
| `POST /sdk/v1/ad-requests` | Portal/JS SDK | placement、slot、去敏 page context、consent fixture → SDK AdResponse/no-fill | SSP 内部创建 auction 并映射到 OpenRTB；`Cache-Control: no-store` |
| `POST /sdk/v1/impressions` | SSP 托管的 sandbox render iframe | event ID、token、发生时间 → accepted/duplicate/rejected | token-only、无 cookie/credentials；接受 sandbox iframe 的 `Origin: null` 但不启用通用 CORS；校验 auction/bid/imp/placement 绑定、expiry 和一次性约束；仅 sandbox profile 可触发 payable ledger，不构成生产 IVT 证明 |
| `GET /click/v1/{click_token}` | 浏览器 | 有效凭据返回 302 | 点击记录成功时追加 `oa_click`。探测或记录失败仍可跳转，见[点击归因](LLD.md#36-点击订单与归因) |
| `GET /render/v1/{render_token}` | Browser iframe | opaque token → SSP 托管 HTML 壳 | nonce CSP 仅开放 SSP 自有脚本、图片与 impression 连接；no-store/no-referrer；iframe 使用 `sandbox="allow-scripts allow-popups allow-popups-to-escape-sandbox"`，不授予 `allow-same-origin` |
| `GET /render/v1/assets/{render_token}` | HTML 壳中的 image element | opaque token → PNG/JPEG/WebP 字节 | 独立图片字节端点；严格 MIME/hash 校验，`default-src 'none'` CSP；no-store/no-referrer |

`ad-requests` 示例。将占位 ID 换成已发布的广告位，浏览器来源要在其白名单内。

```json
{
  "request_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89015",
  "placement_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89012",
  "slot": { "id": "leaderboard", "width": 728, "height": 90 },
  "page": { "origin": "https://publisher.test", "path": "/demo" },
  "consent": { "source": "test-fixture", "value": null }
}
```

filled response：

```json
{
  "request_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89015",
  "status": "filled",
  "ad": {
    "creative_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89013",
    "format": "image",
    "render_url": "https://render.test.example/render/v1/short-lived-token",
    "click_url": "https://ssp.test.example/click/v1/opaque-token",
    "event_token": "short-lived-opaque-token",
    "expires_at": "2026-10-01T12:00:30Z"
  }
}
```

**预留设计** · 以下身份 opt-in 样例保留用于讨论，当前 SSP 未提供该浏览器接口。

```json
{
  "placement_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89012",
  "publisher_subject": {
    "namespace": "publisher-account-v1",
    "value": "publisher-controlled-pseudonymous-value"
  },
  "consent": { "purpose": "personalized_ads", "receipt_id": "cmp-receipt-ref" }
}
```

响应只返回 SSP 生成的 opaque `subject_id`、受限 scope 的短期 `subject_capability`、`expires_at`，不回显 publisher ID。capability 只存哈希并通过 TLS 返回，不放进 URL/普通日志；没有 publisher subject 时，可由 SSP 生成随机 subject ID 并在 consent 允许时由 SDK 保存于 publisher first-party storage。

no-fill 使用 `200` + `{"request_id":"...","status":"no_fill"}`。错误响应包含 `code`、`request_id` 和对客户端安全的简短 `message`。无广告不是 transport error。测试 diagnostics 默认不返回 bidder、用户或完整 OpenRTB 详情。

首期 renderer 只输出 SSP 托管的静态 PNG/JPEG/WebP image creative，不执行 DSP HTML/JavaScript。Impression 请求携带 AEAD event token、事件信息与可选的 `measure_viewability`；SSP 从经认证解封的 token 恢复金额、currency、DSP、reservation 和 `burl` 目标，不依赖 Valkey 或 best-effort 竞价记录。Sandbox profile 中第一个有效 impression 在同一 `ssp_db` 事务写入唯一 billable delivery event、publisher payable ledger 和 DSP billable outbox；之后由 outbox 按 DSP `burl` 的 sandbox JSON POST profile 重试。Publisher payable 暂为该有效 DSP billable amount 的 100%，不代表生产 payout。可见性观察和点击不触发财务分录。

### 2.3 Portal 与 SSP 管理 API

| Method / path | 调用方 | 主要请求/响应 | 语义（补充） |
|---|---|---|---|
| `GET /admin/v1/publishers` / `POST /admin/v1/publishers` | SSP 管理台 / 管理脚本 | Publisher 配置 DTO；响应包含 ID/version | — |
| `GET /admin/v1/properties` / `POST /admin/v1/properties` | 同上 | Property 配置与 Publisher 外部 ID | — |
| `GET /admin/v1/placements` / `POST /admin/v1/placements` | 同上 | `auction_policy_id`、格式、floor、币种、隐私/计费策略版本 | placement 关联已发布的 AuctionPolicy |
| `GET /admin/v1/auction-policies` / `POST /admin/v1/auction-policies` / `PUT /admin/v1/auction-policies/{id}` | 同上 | `at`、`tie_breaker`、`floor_enforcement`、`currency_policy`；响应包含 ID/version | 策略发布后由 placement 引用；MVP 仅支持 `at=1`、已定义的 tie-break 与 exact-match 币种策略 |
| `POST /admin/v1/auction-policies/{id}:publish`、`POST /admin/v1/placements/{id}:publish` | SSP 管理台 | 版本、变更原因 → 发布状态/config version | 默认 draft；publish 校验关联资源、floor/currency/auction policy 后产生不可变快照；未 publish 的变更不进入热路径 |
| `GET /admin/v1/supply-endpoints` / `PUT /admin/v1/supply-endpoints/{id}` | 同上 | Supply 协议 profile、ads.txt/app-ads.txt seller/account 映射、schain 策略和状态 | — |
| `GET /admin/v1/dsp-endpoints` / `POST /admin/v1/dsp-endpoints` / `PUT /admin/v1/dsp-endpoints/{id}` | 同上 | `dsp_endpoint_id`、bid URL、OpenRTB profile、`callback_host_allowlist`、`priority`、`timeout_ms`、status、version | `callback_host_allowlist` 用于 SSRF 防护；`priority` 越小排序越优先，仅作为同价 tie-break |
| `GET /admin/v1/dsp-endpoints/{id}/creative-whitelist` | 同上 | `whitelist: [{creative_id, asset_ref, asset_sha256, width_px, height_px, mime_type, landing_url_host, status, version}]` | 只读查询；白名单唯一写入路径为 DSP → SSP 内部同步 API；`asset_sha256` 为 64 位小写 hex |
| `GET /admin/v1/config-outbox` | SSP 管理台 | `status`、`limit` | 查询配置发布队列，曝光计费走 billable-outbox |
| `POST /admin/v1/config-outbox/{event_id}:retry` | 同上 | event_id → `{status: accepted}` | 对 failed_attempts >= 5 的 outbox 手动重放，重置失败计数 |
| `POST /internal/v1/dsp-endpoints/{dsp_endpoint_id}/creative-registry:upsert` | DSP → SSP | 同步素材引用、摘要、尺寸、格式及落地信息 | SSP [内部处理器](../../ssp/internal/ssp/control/handler.go)校验凭据并按端点更新注册信息 |
| `GET /admin/v1/runtime/instances` | SSP 运维/管理台 | 实例、已加载版本、最后心跳、ready 状态 | 观察配置扇出；返回按 tenant/resource group 聚合的版本/陈旧度，不返回机密 |
| `GET /admin/v1/billable-outbox` | SSP 账务 | `status`、`limit` | 按 pending、sending、delivered、quarantined 或 rejected 筛选 |
| `POST /admin/v1/billable-outbox/{event_id}:resolve` | SSP 账务 | 布尔 `accept` 和非空 `reason` | 仅处置 quarantined 记录。接受标为 delivered，拒绝标为 rejected，不自动冲正 |
| `GET /healthz` / `GET /readyz` | 运维探针 / 负载均衡 | 存活、配置快照就绪版本；不返回密钥或业务数据 | readyz 失败时摘除该实例的 RTB 流量（SSP bid handler、browser SDK handler、internal identity）；管理 API 与 refresh worker 即使 readyz 失败仍继续处理配置发布。 |

SSP 管理变更写 `ssp_db` 与配置 outbox，由异步刷新器（见 LLD §2.4.1）更新 Valkey/进程快照；管理 API 不直接改缓存作为唯一写入。

### 2.4 SSP 发起的下游 API

当前 SDK 链路只按条件调用 DMP 解析。下表中的撤回与状态查询由 DMP 提供，运维人员可经 Console 操作，未接入 SSP 用户自助身份流程。

| Method / path | 接收方 | 协议 | 主要内容 |
|---|---|---|---|
| `POST {dsp.bid_url}` | DSP | OpenRTB 2.6 | 标准 BidRequest → BidResponse/no-bid；deadline 不超过 SSP 剩余 auction budget |
| `POST /internal/v1/audiences:resolve` | DMP | JSON | tenant_id、namespace、subject_token 和可选 purposes → provider/segment IDs |
| `POST /internal/v1/identity:revoke` | DMP | JSON | 所有有效 subject-token key versions + consent/purpose → tombstone、全版本 gate 和 drain status |
| `GET /internal/v1/identity-revocations/{revocation_id}` | DMP | JSON | 查询该撤回的在线 deny、各 key version 覆盖、drain 和物理删除状态 |

DSP 返回的 `nurl`/`lurl`/`burl` 只允许命中该 DSP 注册并验证过的 callback host/egress policy（由 §2.3 DSP endpoint 的 `callback_host_allowlist` 字段配置），防止 SSP 被利用为 SSRF proxy。

#### 2.4.1 Supply 回调

当前服务使用独立的 Supply 曝光回调入口。Supply 与 SDK 的曝光凭据不可互换。

| Method / path | 调用方 | 请求/响应 | 语义 |
|---|---|---|---|
| `POST /internal/v1/supply/impressions` | 已认证 Supply endpoint | JSON 中的 `event_token` 使用 Supply 专用凭据 | 同时校验供给端点凭据与曝光 token。与 SDK 共用曝光事件键、入账及 Outbox 事务 |

### 2.5 User ID sync 规则（预留设计）

- SDK 可以在明确 consent 后申请/携带 publisher-scoped opaque subject；没有合法标识时不创建、读取或发送 identity。
- 如使用 cookie/redirect sync，必须是已登记 partner 的单次、短期、有状态流程，并回调到 `identity-links:complete`；禁止开放任意 redirect URL。浏览器第三方 cookie 不可用时不降级为 fingerprinting。
- `identity-sync` response 只给固定 partner URL 加不透明的一次性 state；state 绑定 subject、partner、consent scope、expiry 且只能消费一次（校验逻辑在 SSP identity-links:complete handler 内）。禁止在 URL query 或 referer 中携带原始 ID。
- SSP 在自己的 `ssp_db` 保存 publisher subject 与每个 DSP buyer ID 的 pairwise link；只向对应 DSP 发送其 link。OpenRTB `user.id` 保持 exchange-scoped，`buyeruid` 是该 DSP 的 buyer-specific mapping；经 provider 合约和 consent 允许的 EID 放入 `user.eids`。
- SSP 给 DMP 发送按 tenant、publisher namespace、key version 计算的伪名 HMAC token；DMP 不需要知道 DSP buyer ID，也不回传 DMP 内部 subject ID。DMP 只返回 segment IDs。
- revoke/expiry 后不再使用 link；缓存立即失效。请求和日志不记录原始 ID、完整 consent string 或 sync token。
- 第三方 cookie/redirect sync 仅作为已签约 partner 的兼容选项；默认优先 publisher first-party ID 或标准 EID。浏览器无法完成 sync 时省略 `buyeruid`，不做概率匹配或设备指纹。

## 3. DSP API

DSP 的 bidder endpoint 与 advertiser/campaign 管理 API 分开部署或分开授权。Bid 热路径只读进程/Valkey 快照；不访问 MariaDB。

### 3.1 OpenRTB bidder 与 notice callback

DSP 在返回预占引用、配置令牌编解码器且结算存储支持胜出记录时，才在 bid 的 `ext` 中声明 `notice_replay_safe`。该标志用于 [SSP 胜负通知补发](LLD.md#胜负通知的实际规则)，不改变曝光计费的重试规则。

本仓库 DSP 接收 `GET/POST /rtb/v1/win/{bid_id}`、`GET/POST /rtb/v1/loss/{bid_id}` 与 `POST /rtb/v1/billable/{bid_id}`。调用时使用实际响应中的完整通知地址和约定内容。仅凭 `bid_id` 无法重建合法结算请求。

| Method / path | 调用方 | 请求/响应 | 语义 |
|---|---|---|---|
| `POST /openrtb2/bid` | SSP/exchange | OpenRTB 2.6 BidRequest → BidResponse 或 no-bid | 按 request deadline 和已加载快照决策；不得在 cache miss 时回源 MariaDB |
| 按 bidder 返回的 `nurl` 调用（win notice） | SSP/exchange | GET 或 POST；按 OpenRTB 宏替换（`${AUCTION_PRICE}` 等） | 仅记录非计费 win，不扣 advertiser spend，也不改变/释放 held reservation；reservation 仅由互斥的 `lurl` loss 或 `burl` billable 终态结算 |
| 按 bidder 返回的 `lurl` 调用（loss notice） | SSP/exchange | GET 或 POST；loss code macro `${AUCTION_LOSS}` 已替换 | 记录 loss 状态；在同一事务中释放 reservation 的 held 额度 → 退回全局预算池（leased_total 下降、available 上升）；仅在确认不再 billable 后释放 |
| 按 bidder 返回的 `burl` 调用（billable notice） | SSP/exchange | MVP：HTTPS POST JSON（body 见下方示例）；reservation_ref 与 source_event_key 在 body 中传递 | 校验 event/auction/bid/imp、reservation、币种/金额上限后，在事务中写 advertiser spend ledger 并更新所有适用预算范围的 spent_micros（reservation held 转为 spent_micros，不重复加回全局池）；重复 event 幂等成功 |
| `GET /healthz` / `GET /readyz` | 运维探针 | 无业务 body | 报告服务存活、配置版本/预算租约可用状态 |

通知 URL 由 DSP 在 BidResponse 对应 bid 的 `nurl`、`lurl`、`burl` 提供。OpenRTB 不定义通用 JSON notice payload；双方 MVP profile 的方法、宏、超时、重试、成功响应及 reservation/source event ID 按 LLD §2.2 与 §3.1.2 的幂等规则执行。billing price 宏的替换和结算金额按上述 profile 确定，不以 win price 自动替代 billable price。SSP 仅调用已登记 bidder 的合法 HTTPS host（由 §2.3 DSP endpoint 的 callback_host_allowlist 约束），并校验重定向/解析后的目标，避免 SSRF。

MVP `burl` JSON body：

```json
{
  "event_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89016",
  "source_event_key": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "auction_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89017",
  "bid_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89018",
  "imp_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89019",
  "reservation_ref": "opaque-aead-reservation-reference",
  "amount_micros": 2500,
  "currency": "USD",
  "occurred_at": "2026-10-07T12:00:00Z"
}
```

SSP 只在 payable transaction/outbox commit 后投递；重试复用 `event_id` 和相同 body。DSP 校验金额不超过 reservation 上限且 currency 一致。首期金额按 first-price CPM 单次展示金额计算，并按已定义的 half-even 规则舍入。

DSP 成功处理计费通知后返回 `204`。SSP 发送器收到 2xx 后确认投递。网络错误、429 和 5xx 触发指数退避，超过尝试上限或收到其他非 2xx 响应时转入隔离。若 DSP 已提交但 SSP 未收到响应，发送器会重发相同事件。详见[计费 Outbox 状态机](LLD.md#计费-outbox-状态机)。

#### DSP 素材读取

`GET /render/v1/{creative_id}` 按已加载的活动素材和内容摘要读取图片字节。ID 必须是 32 位小写十六进制。素材不存在或未激活返回 404，未配置素材存储时可返回 503。SSP 的同名路径接收渲染凭据并返回 iframe HTML，两者不可互换。

### 3.2 DSP 管理/控制 API

[DSP 管理处理器](../../dsp/internal/dsp/control/handler.go)使用 `/{id}/publish`。SSP 管理接口使用 `/{id}:publish`。二者的路径不能互换。

管理 API 使用 version 做乐观锁；变更事务写入 `dsp_db` 和 config outbox，再由后台发布至 Valkey/节点快照。

| Method / path | 用途 | 主要数据 |
|---|---|---|
| `GET/POST /admin/v1/advertisers`、`PUT /admin/v1/advertisers/{id}` | 广告主管理 | 状态、允许币种 |
| `GET/POST /admin/v1/campaigns`、`PUT /admin/v1/campaigns/{id}` | Campaign 管理 | 状态、时间窗、目标 |
| `GET/POST /admin/v1/line-items`、`PUT /admin/v1/line-items/{id}` | 投放与预算配置 | targeting、bid、daily/lifetime budget、币种 |
| `GET/POST /admin/v1/creatives`、`PUT /admin/v1/creatives/{id}` | 素材与审核 | format、asset reference/hash、server-derived width/height、review state |
| `POST /admin/v1/creative-assets` | 上传图片 | multipart 中只允许一个 `file`，可选 `expected_sha256`。校验后返回素材引用、摘要和尺寸 |
| `POST /admin/v1/campaigns/{id}/publish` | 发布 campaign 聚合及其引用版本 | 校验状态/时间窗/引用，返回 `config_version`、发布状态 |
| `POST /admin/v1/line-items/{id}/publish` | 发布 line item、targeting、budget 与 creative 关联 | 校验预算/币种/targeting/creative 后生成不可变快照版本 |
| `POST /admin/v1/creatives/{id}/publish` | 发布 creative 版本 | 校验 asset hash/MIME/尺寸/landing URL 后生成不可变版本 |
| `GET /admin/v1/budgets` | 查看预算账本汇总 | spent/reserved/available、currency、ledger version |
| `GET /admin/v1/status` | 查看 DSP 状态 | 当前服务状态 |
| `POST /admin/v1/ssp/creative-registry/sync` | 同步素材注册信息 | 目标为指定 SSP 端点 |
| `GET /admin/v1/quarantine` | DSP 控制面 | 查询 DSP 侧隔离记录，与 SSP 待发送列表分别核查 |
| `POST /admin/v1/quarantine/{id}/resolve` | DSP 控制面 | 可选 `reason`，返回 `quarantine_id` 和 `resolved` 状态。重复关闭幂等成功，不产生迟到补账 |

管理 API 不允许客户端直接调整 `spent` 汇总字段。财务调整必须生成带原因的新 ledger entry，并记录关联的审计事件。

首期 `line-items` 写入 DTO 至少包含 `campaign_id`、状态、`bid_cpm_micros`、currency、daily/lifetime budget、可选起止时间、`targeting` 和关联 creative IDs。line item 可继承 campaign 起止时间，或定义更窄窗口；campaign 自身也有必填起点/可选终点。daily budget 按 UTC 自然日聚合，`period_start` 为 UTC 日期，`00:00 UTC` 开始新 scope；lifetime `period_start` 固定为有效 LineItem 起点的 UTC 日期。daily 账户在新 UTC 日期首次租额申请时由 allocator 以唯一键惰性创建。首期租约参数、续租阈值及超限预算下调行为见 README §7.1。上下文定向支持 `site_domains`、`page_path_prefixes`、`banner_sizes`；同数组内 OR，指定维度间 AND。domain 为规范化 host 精确匹配，DSP 从完整 `site.page` URL 解析 path，path prefix 按路径段边界匹配，size 精确匹配；省略维度表示不限。字段与类型见 [Targeting DTO](../../dsp/internal/dsp/control/dto.go)。首期 creative 只接受受控 asset store 的静态 PNG/JPEG/WebP 与 HTTPS landing URL，不接受任意 HTML/JS。

Asset store 是无领域模型的共享对象存储基础设施：DSP 控制面只写、SSP renderer 只读。对象不可覆盖，`asset_ref` 是不透明 key；上传时校验实际文件签名与解码尺寸。创建 creative 时服务端从 asset metadata 复制宽高与 hash 到 creative 记录，不接受调用者自报尺寸；publish 时复核 asset hash、MIME 和尺寸。OpenRTB sandbox profile 在 `seatbid[].bid[].ext.openads` 中携带 `asset_ref`、`asset_sha256`、`asset_width_px`、`asset_height_px` 和 `landing_url`；SSP 校验其与注册 creative 的 metadata 一致后绑定到短时 render token，不执行 `adm` 中的任意 HTML/JavaScript。Renderer 通过服务端只读凭据取图，不将对象存储凭据暴露给浏览器。

```json
{
  "campaign_id": "018f7a3b2c9d7e1fa3b4c5d6e7f89014",
  "status": "active",
  "bid_cpm_micros": 2500000,
  "currency": "USD",
  "daily_budget_micros": 1000000000,
  "lifetime_budget_micros": 10000000000,
  "targeting": {
    "site_domains": ["publisher.test"],
    "page_path_prefixes": ["/sports"],
    "banner_sizes": [{"w": 300, "h": 250}],
    "include_segments": ["sports"],
    "exclude_segments": ["opt-out"],
    "pace_daily": true
  },
  "creative_ids": ["018f7a3b2c9d7e1fa3b4c5d6e7f89013"]
}
```

上例展示启用受众定向的投放单元。`targeting.segments` 不是有效字段。`include_segments` 任一命中即可，`exclude_segments` 命中时优先排除。即使只配置排除项，也必须有可信受众。SSP 与 DSP 需配置匹配的 `OPENADS_AUDIENCE_KEY`。匿名演示应去掉两个受众字段，保留上下文条件。

`pace_daily` 默认为 `false`。设为 `true` 后按 UTC 小时逐步释放日预算。配置发布后生效。参见[受众、召回与预算](../reviews/p3-delivery.md)。

### 3.3 购买与退款

广告主服务端向 `POST /advertiser/v1/conversions` 提交签名的完整订单版本。开发环境需先应用 DSP 000008 并配置广告主和独立密钥。浏览器只把点击引用带给落地页。请求头、签名顺序与示例见[转化回传](../reviews/measurement-web-tag-progress.md#p12-广告主购买与退款回传)。

```mermaid
sequenceDiagram
    participant W as 浏览器
    participant S as SSP
    participant A as 广告主服务端
    participant D as DSP
    W->>S: 点击已签发的地址
    S-->>W: 跳转到落地页并带 oa_click
    W->>A: 访问落地页
    A->>D: 购买版本与 click_ref
    D-->>A: 202 新版本或 200 重复
    opt 后续发生退款
        A->>D: 更高版本，累计退款金额
        D-->>A: 202 接收或 409 冲突
    end
```

[回传处理器](../../dsp/internal/dsp/conversion/handler.go)绑定服务端的租户与 `DSP_CONVERSION_ADVERTISER_ID`，使用 `DSP_CONVERSION_SECRET_HEX` 配置的 32 字节密钥。未装配处理器返回 404。密钥只保留在服务端。

| 输入或结果 | 实际约束 |
|---|---|
| 请求头 | `X-OpenAds-Time` 为 Unix 秒，允许前后 300 秒。`X-OpenAds-Signature` 覆盖约定前缀和原始请求体。签名或时间校验失败返回 401 |
| 负载 | 上限 4,096 字节，超限 413。拒绝未知字段及尾随 JSON。`order_key` 是 64 位小写十六进制，`click_ref` 为 32 位小写十六进制 |
| 完整版本 | `version` 为正整数，`currency` 为三位大写字母。`gross_micros` 大于零，`refunded_micros` 在零与原价之间。`purchased_at` 精度不超过微秒，UTC 年份不早于 2000，最多领先服务器 5 分钟 |
| 返回 | 非法输入 400，订单版本冲突 409，存储失败 503。首次写入该版本 202，完全相同的重放 200。调用方按状态码判定，不依赖 JSON 错误体 |

订单冲突应核对订单键、版本、原价和累计退款，不能随意换键重投。点击与转化都不重复扣取曝光费用。

## 4. DMP API

DMP 在线撤回使用独立 Valkey ACL/keyspace 的共享 deny gate，ClickHouse 保存权威 tombstone。受众解析通过原子 admission 登记 in-flight lease，返回前复核 deny 并释放 lease；gate 不可用或 epoch 未恢复时返回 `503 policy_state_unavailable`，不得返回受众。SSP 也使用跨实例 subject admission lease，覆盖受众解析和 DSP fan-out。撤回原子阻止两侧新 admission，持久化撤回状态并等待 SSP auction 与 DMP lookup 全部 drain 后才返回 `completed`；迟到结果必须丢弃，pending 期间不得发送该身份或使用其受众结果。

### 4.1 内部实时/批量接口

下表省略公共前缀 `/internal/v1`，访问前需配置数据面身份。请求结构见 [OpenAPI](../../dmp/docs/openapi.yaml)。

| 方法与相对路径 | 用途 | 检查点 |
|---|---|---|
| `POST /audiences:resolve` | 在线解析 | 传入 `tenant_id`、`namespace`、`subject_token`。只读已发布快照，拒绝的身份不返回标签 |
| `POST /identity:revoke` | 登记撤回 | `namespace` 与 `subject_tokens` 必填，每项带 `key_version`、`token` |
| `GET /identity-revocations`、`GET /identity-revocations/{revocation_id}` | 列表与详情 | 区分在线拒绝、在途排空和物理删除 |
| `GET/POST /snapshots`、`GET /snapshots/{snapshot_id}` | 查询或创建任务 | 新建任务不改变在线指针 |
| `POST /snapshots/{snapshot_id}/rows` | 追加成员 | `rows` 每批最多 1,000 行，核对成功和重复数 |
| `POST /snapshots/{snapshot_id}/verify` | 验证 | 检查行数和校验和 |
| `POST /snapshots/{snapshot_id}/publish`、`GET /publications` | 发布及核对 | 发布前重新验证内容，再查当前发布记录 |
| `POST /snapshots/{snapshot_id}/delete` | 删除指定快照 | 先核对发布引用及保留约束 |
| `GET /retention:policy`、`POST /retention:run` | 查策略与执行保留作业 | 区分策略查询和实际作业 |

解析可选带 `request_id` 和 `consent_context`。后者不能代替授权、租户和撤回检查。也可指定 `provider_id`、`snapshot_id`、`purposes` 与 `max_segments`（默认 10，上限 100）。输入仅使用受信端生成的伪名令牌，不提交原始邮箱、电话号码或设备标识。

### 4.2 DMP 管理 API

管理 API 使用 bearer token，且 token 在服务端绑定单一 tenant；请求体不接受 `tenant_id`，出现未声明字段即拒绝。

| Method / path | 用途 | 主要数据 |
|---|---|---|
| `GET/POST /admin/v1/namespaces`、`PUT /admin/v1/namespaces/{id}` | Identity namespace 定义版本 | namespace ID、显示名、hashing algorithm（仅 `hmac-sha256`）、subject key version、保留月数（≤ 3）、状态 |
| `GET/POST /admin/v1/providers`、`PUT /admin/v1/providers/{id}` | 数据提供方定义版本 | provider ID、显示名、所属 namespace、许可版本、状态 |
| `GET/POST /admin/v1/segments`、`PUT /admin/v1/segments/{id}` | Segment 定义版本 | segment ID/name、provider、描述、状态、valid_from |
| `GET /admin/v1/audit` | 控制面审计查询 | `resource_type`、`resource_id`、`limit`（≤ 200）→ actor、action、版本、request_id、outcome |
| `GET /admin/v1/audit/unfinished` | 查未闭合审计 | 仅有 intent 的操作需结合实际资源版本复核 |
| `GET/POST /admin/v1/maintenance/duplicate-versions` | 同版本重复行维护 | GET 只统计，POST 默认预演。实际执行参数见 [OpenAPI](../../dmp/docs/openapi.yaml) |
| `GET /internal/v1/snapshots` | 快照管理/审计 | snapshot ID、状态、行数、校验和、发布时间 |
| `GET /healthz` / `GET /readyz` | 运维探针 | API 存活、ClickHouse 可用和当前发布快照版本 |

DMP 管理变更写入不可变版本；不把 ClickHouse 当作任意行级事务数据库。每个 `PUT` 必须提交当前 `version`，不匹配返回 `409 version_conflict`，重复创建返回 `409 resource_conflict`；字段或引用无效返回 `422 invalid_definition`，`provider.namespace` 与 `segment.provider_id` 变更返回 `422 immutable_field`；未配置 token/store 或存储不可用返回 `503 control_plane_unavailable`。未知路径返回 `404 not_found`，不支持的方法返回 `405 method_not_allowed`（附 `Allow`），两者都使用标准 JSON 错误信封。并发写同一 `version` 时只有一个请求成功，其余返回 `409`；落败版本行保留为审计事实但不影响当前定义。删除/撤回要求通过新版本、失效标记及受控清理流程执行。

控制面变更使用 intent 与 outcome 记录审计。缺少 outcome 时结果未定，应先查资源版本再决定是否重试。审计记录只包含配置的操作者标识、资源标识、版本和 request ID，不记录 bearer token、subject token 或原始身份。

### 4.3 契约工件

DMP 已提供 [OpenAPI 3.1](../../dmp/docs/openapi.yaml) 和[路由契约测试](../../dmp/internal/dmp/adapter/http/openapi_contract_test.go)。[Fixtures](../../fixtures/README.md) 保留历史协议样例，部分字段仍属于提案。SSP、DSP 接入以服务路由、DTO 与对应测试为准。

## 5. 安全与兼容规则

- CORS 精确列举 sandbox Portal origin；SDK API 做 payload 上限、placement allowlist、rate limit 和 abuse protection。
- render HTML 壳和图片字节使用不同 endpoint：壳只允许 nonce script、SSP 图片及 tracker 连接，图片 endpoint 的 CSP 为 `default-src 'none'`；两者一致使用 `Cache-Control: no-store`。iframe 仅 `sandbox="allow-scripts"`，不授予 `allow-same-origin`，壳 CSP 的 `frame-ancestors` 只能由该 placement 的授权 publisher origins 生成。Origin `null` 只在 token-only impression callback 接受，不向该 opaque origin 开放通用 CORS。
- render URL 为短期签名地址，host allowlist；iframe sandbox/CSP 阻止跨域创意访问 SSP cookie/storage。诊断信息默认脱敏。
- 生产 supply 的授权和透明度需同时维护 ads.txt/app-ads.txt 授权关系、sellers.json seller 映射与 OpenRTB `source.schain`；其校验来源、刷新周期、无效/缺失时策略和责任方由供给接入 profile 明确。仅 sandbox 可使用固定测试 fixture。
- 浏览器 impression/click 上报仅作测量/调试输入，不直接产生财务分录。计费由 SSP/DSP 受信服务端策略和账本事务确认。
- OpenRTB 2.6 API 契约由 SSP 与 DSP 双边 profile 确定支持字段和宏；自有 SDK/Admin API 变更通过路径主版本和契约测试管理。
