# 外部 SSP 接入手册（媒体供给侧）

> 适用对象：外部 SSP / 聚合平台 / 媒体方的服务端接入工程师。
> 接口：`POST /openrtb2/auction` + 曝光回调，OpenRTB 2.6 的受限子集（不是完整 OpenRTB 认证）。
> 状态：**本地沙箱已联调；当前不能据此直接对外生产开放**。上线前必须读完文末“已知边界”和
> [外部接入就绪度复核](../reviews/external-onboarding-readiness-2026-12-25.md)。
> 本文所有字段来自当前实现，不来自 `docs/design/API.md` 中的预留设计。

## 1. 链路与职责

```mermaid
sequenceDiagram
    participant S as 外部 SSP
    participant A as Open Ads SSP/ADX
    participant D as 已接入的 DSP
    participant C as 用户浏览器 / 客户端
    S->>A: POST /openrtb2/auction（一次请求一个 imp）
    A->>D: 并发发出 OpenRTB 2.6 询价
    D-->>A: bid（display iframe adm 或 VAST）
    A-->>S: 200 filled（adm、impression_url、event_token）
    S->>C: 把 adm 放入页面
    C->>A: 加载 /render/v1/{token}、素材与点击 /click/v1/{token}
    S->>A: POST impression_url（event_token）
    A->>D: 首次有效曝光后 POST burl；nurl/lurl 由 ADX 调用
```

外部 SSP 负责把流量交给 ADX、展示返回的 `adm`，并在广告真正展示时发送曝光回调。ADX 负责竞价、
创意校验、渲染与点击跟踪、曝光去重、账本与对账、向 DSP 发送通知。**ADX 不向 supply 发送
win notice / loss notice / click S2S 回调**：这些只面向 DSP。对 supply 只有曝光回调。

一次请求只支持一个广告位、一个 `imp`。

## 2. 接入前要准备与交换的信息

本方（Open Ads SSP/ADX）的接入工程师在运营后台/管理 API 中准备，**不把管理 Token 交给外部方**：

- `property.external_id`：建议直接填外部流量的根域名；配置后，请求的 `site.domain`（缺省用
  `site.page` 的 host）必须与它匹配。
- active `placement`：`id`（即流量方看到的 `tagid`）、`property_id`、`width` / `height`、
  `media_type`（`banner` 或 `video`）、`currency`、`floor_cpm_micros`、浏览器来源时使用的
  `allowed_origins`。
- `supply-endpoint`：`property_id`、`credential`（至少 24 个字符）、`allowed_origins`、
  `rate_limit_per_second`、`status`，发布后读取快照才生效。

对方要提供（填进本方接入工单，**不要在聊天里发送正式凭据**）：

| 外部信息 | 我方落点 | 示例 |
|---|---|---|
| 流量域名 | `property.external_id`、请求 `site.domain` | `news.example` |
| 广告位 / Tag ID | `placement.id`、请求 `imp[0].tagid` | `<32 位小写十六进制>` |
| 尺寸 | 请求宽高必须等于 placement 宽高 | `728×90` |
| 形态 | `placement.media_type` | `banner` 或 `video` |
| 币种 / 底价 | placement 的 `currency` / `floor_cpm_micros` | `USD` / `1.000000`（CPM） |
| 浏览器发起的 Origin | supply endpoint 的 `allowed_origins` | `https://news.example` |
| 目标 QPS / 故障联系人 | 工单与 `rate_limit_per_second` 的基线 | 沙箱为单机限流，见第 8 节 |

### 2.1 建立并发布 supply endpoint（本方操作）

下面的命令只在本机沙箱使用；生产凭据应由密钥管理发放，不能写进仓库或日志。

```bash
export SSP_BASE=http://127.0.0.1:8080
export SSP_ADMIN_TOKEN='<本方管理令牌>'
export SUPPLY_KEY='replace-with-at-least-24-char-secret'
export PROPERTY_ID='<32 位小写十六进制>'

curl -sS -X POST "$SSP_BASE/admin/v1/supply-endpoints" \
  -H "Authorization: Bearer $SSP_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{
    \"property_id\": \"$PROPERTY_ID\",
    \"name\": \"External SSP A\",
    \"protocol_version\": \"openrtb2.6\",
    \"credential\": \"$SUPPLY_KEY\",
    \"allowed_origins\": [\"https://news.example\"],
    \"rate_limit_per_second\": 20,
    \"status\": \"active\"
  }"
# 用返回的 id 和 version 发布，之后等待配置 outbox 同步完成、/readyz 中的版本前进
curl -sS -X POST "$SSP_BASE/admin/v1/supply-endpoints/$SUPPLY_ENDPOINT_ID/publish" \
  -H "Authorization: Bearer $SSP_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' -d '{"version":1}'
```

发布后确认本方配置同步成功（不要假设 201 就立即生效）。可对照
[本地开发指南的冒烟步骤](local-development.md#投放与集成冒烟)。更新端点时先 `GET` 当前版本，
`PUT` 时带上旧 `version`，再发布新版本；没有 `DELETE` 接口。

把以下三项交给外部 SSP：**调用 Base URL、该 supply endpoint 的凭据、已发布的
placement / tagid 映射表**。`X-Supply-Key` 是共享秘密；代码比较的是它的 SHA-256，
同一个 `supply-endpoint` 的 `credential` 是唯一身份，不是按 App / Seat 分别发 key。

## 3. 竞价请求

```http
POST /openrtb2/auction HTTP/1.1
Host: <ssp 接入域名>
Content-Type: application/json
X-Supply-Key: <该 supply endpoint 的 credential>
X-Request-ID: 0123456789abcdef0123456789abcdef
```

- 鉴权：`X-Supply-Key: <credential>`；也可用 `Authorization: Bearer <credential>`。管理 Token/内部
  Token 不能用来调这个入口。
- `X-Request-ID` 可选；32 位小写十六进制会原样回传，否则由服务生成。响应头也会回传
  `X-Request-ID`。找不到关联请求时用它排障。
- `Content-Type: application/json`，请求体上限 256 KiB，只接受一个 `imp`。
- 失败响应为 `{"code":"...","message":"...","request_id":"..."}`，业务成功响应永远是 HTTP 200。

### 3.1 请求字段

```json
{
  "id": "ssp-20261225-000001",
  "imp": [{
    "id": "1",
    "tagid": "<32位小写十六进制 placement id>",
    "banner": { "w": 728, "h": 90 }
  }],
  "site": {
    "domain": "news.example",
    "page": "https://news.example/a/123"
  },
  "tmax": 80,
  "cur": ["USD"]
}
```

| 字段 | 必填 | 约束与说明 |
|---|---|---|
| `id` | 是 | 非空、≤128 字符；用于关联日志与响应 `id`。**不是**幂等键。 |
| `imp` | 是 | 必须恰好 1 个。`imp.id` 非空；响应中的 `bid.impid` 固定为字符串 `"1"`，不会回显你传入的 `imp.id`（OpenRTB 兼容性偏差）。 |
| `imp[0].tagid` | 是 | 必须是已发布的 active `placement.id`。 |
| `imp[0].banner`（display） | 二选一 | `w`、`h` 必须分别等于 placement 的宽、高。 |
| `imp[0].video`（video） | 二选一 | `w`、`h` 必须分别等于 placement 的宽、高。`mimes`、`protocols`、`minduration`、`maxduration` 字段即使传了也不会改变平台策略；平台按 `video/mp4`、VAST 4.2 (`protocols:[13]`)、时长 1–120 秒向 DSP 询价。 |
| `site.domain` / `site.page` | 视配置 | `property.external_id` 非空时，域名必须匹配；优先 `site.domain`，无 domain 时取 page 的 hostname。建议始终传 `domain`。 |
| `tmax` | 否 | 本次 HTTP 的总预算（毫秒）。实际预算取 `tmax` 与 SSP 配置 `AUCTION_TIMEOUT_MS` 的较小值；当前本机默认 80ms。 |
| `cur` | 否 | 非空时必须是只含或包含该 placement 的币种（当前样例为 `USD`）。不改变底价币种。 |
| `user` / `device` / `regs` | 否 | **原样透传**到 DSP bid 请求的对应顶层 JSON 字段（`user.data` 会合并 SSP 的 DMP 分段）。SSP 不解析 TCF/GDPR、USP、COPPA、GPP 或设备标识，也不做准入/拒绝判定；合规判定由接入双方在合同层承担。 |

`bidfloor` 不会覆盖 placement 底价；`source`、`ext`、`bcat`、多 `imp` 等未列入上表的字段被忽略。
display 素材仅支持 `image/png`、`image/jpeg`、`image/webp`；视频仅支持 `video/mp4` 的 VAST 4.2。
没有原生、音频、MRAID、deeplink、Universal Link 或微信小程序跳转规范。

### 3.1.1 请求签名、防重放与网络边界（P0）

`/openrtb2/auction` 与 `/internal/v1/supply/impressions` 支持同一套 `v1` HMAC 签名。默认
`SSP_REQUIRE_SUPPLY_SIGNATURE=true`（本机旧版 Compose 沙箱显式设 false 以兼容脚本）。签名
密钥就是该 supply endpoint 的 `X-Supply-Key` / `Authorization: Bearer` 凭据，不新增第二份密钥。

请求必须带三个头：`X-OpenAds-Timestamp`（Unix 秒）、`X-OpenAds-Nonce`（16–128 位
`[A-Za-z0-9._-]`）、`X-OpenAds-Signature: v1=<hex>`。规范化串（字段之间用 `\n`）为：

```
v1
<timestamp>
<nonce>
<UPPER(METHOD)>
<lower(host，含端口)>
<原始 path?query>
<lower(hex(sha256(原始字节 body)))>
```

计算 `HMAC-SHA256(secret=supply credential, canonical)`，转小写 hex 并加 `v1=`。时间差超过
`SSP_REQUEST_SIGNATURE_TTL_SECONDS`（默认 300 秒）拒绝。每个 supply endpoint 的同一 nonce 在
TTL 内只能成功一次；重放返回 `401 signature_replayed`。配置 Valkey 后（SSP 启动时默认设置），
nonce 使用 `SET ssp:nonce:<endpoint-id>:<nonce> 1 NX PX <ttl-ms>` 写入，所有共享同一 Valkey 的
SSP 副本能够共用防重放窗口；Valkey 报错时记录 warning 并退回到本进程内存去重（降级期间不是
跨实例强保证）。
缺少签名或已开启签名时无签名头返回 `401 signature_required`；签名错误/过期分别为
`invalid_signature` / `signature_expired`。只要出现任意签名头，即使开关关闭也会验证，避免
部分签名请求回退成未认证旧流量。

- `SSP_PUBLIC_BASE_URL` 设为公网 `https://<host>` 后，渲染/曝光 URL 只用它生成，不再使用
  `Host` 或 `X-Forwarded-Proto`。未设置时仍兼容旧行为（存在 Host 头污染风险，生产必须设置）。
- `SSP_SUPPLY_ALLOWED_CIDRS`（逗号分隔 CIDR 列表）非空时，两条 supply 入站按 TCP
  `RemoteAddr` 的源 IP 允许/拒绝，不信任 `X-Forwarded-For`；拒绝为 `403 source_ip_not_allowed`。
  必须在可信入口处保留源地址（或只允许入口地址作为 CIDR）。
- 入站并发保护：`SSP_MAX_INFLIGHT_AUCTIONS`（默认 512）耗尽返回 `503 overloaded` +
  `Retry-After: 1`。DSP 出站按 endpoint 熔断：连续 `SSP_DSP_CIRCUIT_BREAKER_FAILURES`
  （默认 5）次 timeout/error 后 `SSP_DSP_CIRCUIT_BREAKER_COOLDOWN_MS`（默认 1000ms）内
  跳过该 endpoint；超时/错误会使 circuit 打开，冷却后只放探针，成功才恢复。

- Supply `rate_limit_per_second` 在配置 Valkey 由 Lua 原子 token bucket 执行（key
  `ssp:rate:supply:<endpoint-id>`，使用 Valkey 的 `TIME` 填充），因此同一 endpoint 的各个 SSP
  副本共享跨实例配额，0 仍表示关闭。客户端 SDK 配额同理。Valkey 不可达时退回本进程令牌桶
  （局部仍限流，但不再跨实例强保证）。Valkey 连接沿用 `VALKEY_ADDR`、`SSP_VALKEY_USER`、
  `SSP_VALKEY_PASSWORD`、`SSP_VALKEY_TLS`。

**仍未完成**：每 DSP 伙伴 API key/Seat 级鉴权、认证凭据轮换审计接口、出站通知 HMAC；429/503 的
`Retry-After: 1` 只是建议值，接入方仍须指数退避。

### 3.2 成功：有填充

```json
{
  "id": "ssp-20261225-000001",
  "cur": "USD",
  "bidid": "bid-01a2aa80cba47ffe8df0db91134769b2",
  "seatbid": [{
    "bid": [{
      "id": "01a2aa80cba47ffe8df0db91134769b2",
      "impid": "1",
      "price": "4.200000",
      "crid": "<creative id>",
      "cid": "<candidate id>",
      "w": 728,
      "h": 90,
      "adm": "<iframe src=\"...\" ...></iframe>",
      "ext": {
        "openads": {
          "impression_url": "https://<ssp 公网域名>/internal/v1/supply/impressions",
          "event_token": "<不透明曝光凭据>"
        }
      }
    }]
  }]
}
```

- `price` 是 CPM 主币种单位的小数字符串（如 `"4.200000"`），不是分、不是 micros。`cur` 是字符串，
  不是数组。请求方不能用请求中的 `bidfloor` 改价。
- `adm`：
  - display：ADX 返回一个受管 `iframe`（`src` 指向 `/render/v1/{renderToken}`，带 sandbox 属性）。
    **原样放进页面即可，不要重写或剥离 iframe**；否则点击、素材与曝光校验会失效。
  - video：`adm` 是 DSP 的 VAST XML。平台只接受已验证的 VAST 4.2。
- `w` / `h` 是 placement 尺寸；`crid` / `cid` 由 DSP 创意与候选决定，供排查用。
- `seatbid[].bid[]` 没有标准 OpenRTB 的 `seat` 字段；本实现没有对外 seat 身份。
- 填充响应里没有 `nurl`、`lurl`、`burl`；这些只用于 ADX ↔ DSP。
- `ext.openads.event_token` 与 `impression_url` 由 ADX 生成，`event_token` 内含计费金额与
  auction/bid 绑定的断言。**不要自己拼接或修改它们，也不要把它们当公开参数写入日志。**
  默认有效期 3600 秒。

### 3.3 无填充

HTTP 200：

```json
{"id":"ssp-20261225-000001","nbr":2}
```

所有“不填充”原因在 supply 响应里都被压成 `nbr:2`：DSP 无有效出价、全部超时、创意/域名/
尺寸校验失败、最终化失败等。HTTP 错误不是无填充。

### 3.4 错误码与重试

| HTTP | `code` | 触发 | 接入方处理 |
|---|---|---|---|
| 400 | `invalid_request` | JSON/ID/单 imp/尺寸/币种/tagid 不合法 | 修请求，不重试 |
| 401 | `unauthenticated`、`signature_required`、`invalid_signature`、`signature_expired`、`signature_replayed` | 凭据缺失/错误；缺签名、签名不匹配/过期或 nonce 重放 | 修签名或凭据；`signature_replayed` 请换新 nonce/请求，不自动重放 |
| 403 | `origin_not_allowed`、`supply_mismatch`、`source_ip_not_allowed` | Origin 未在白名单；域名/placement 不属于 endpoint；源 IP 不在 CIDR | 修映射/白名单，不重试 |
| 429 | `rate_limited` | 本实例的 per-endpoint 令牌桶已空 | `Retry-After: 1` 收到后仍需指数退避 |
| 503 | `config_unavailable`、`overloaded` | 尚无已发布配置/无 property；或入站并发额度耗尽 | 读 `Retry-After: 1`，低频指数退避 |
| 500 | `internal_error` | 例如无法生成 auction id | 退避后按**新请求**处理 |

`tmax` 不是重试预算。总超时很短（沙箱 80ms；单个 DSP 端点默认 50ms），连接池、DNS 和
读响应要在这之前完成。**不要对同一请求自动重放**：本入口没有 `id` 幂等去重，重试就是一个新的
拍卖；若客户端已经超时，不能假设上一次没有进入竞价。调用方应丢弃过期机会并换新 `id`。

## 4. 曝光回调（S2S）

只有广告实际展示后，调用填充响应中的 `ext.openads.impression_url`，把
`ext.openads.event_token` 原样放回：

```bash
curl -sS -X POST "$SSP_BASE/internal/v1/supply/impressions" \
  -H "X-Supply-Key: $SUPPLY_KEY" \
  -H 'Content-Type: application/json' \
  -d "{\"event_token\":\"$EVENT_TOKEN\",\"occurred_at\":\"2026-12-25T00:01:37Z\"}"
```

| HTTP | 响应体 | 含义 |
|---|---|---|
| 202 | `{"status":"accepted"}` | 首次有效曝光已入账 |
| 200 | `{"status":"duplicate"}` | 同一 auction/bid/impression 已经记过；不重复计费 |
| 400 | `{"status":"rejected"}` | token 无效/过期/绑定不符；请求/时区格式错；不得用别的 token 补记 |
| 401 | `{"code":"unauthenticated",...}` | 缺少或错误 supply 凭据 |
| 503 | `{"status":"rejected"}` 或 `config_unavailable` | 暂时不可用；可退避重试同一 token |

- 回调的鉴权同样是 `X-Supply-Key`（也支持 `Authorization: Bearer`）。它和竞价使用的是同一个
  supply-endpoint 凭据。
- `occurred_at` 用带时区的 RFC 3339（推荐 UTC）；解析失败会用服务端接收时间。首次有效回调若
  过期或存储失败，不能通过改 `event_token` 重发来绕过。
- 曝光只应发一次；断线可安全重试同一个 token，直到收到 `accepted` 或 `duplicate`。不要并发
  轰炸或提前上报；有效曝光前不要发。
- 只有**首次有效曝光**会产生一条应付（publisher payable）与一条 billable outbox。点击和（仅 SDK
  路径的）可见性观察不追加这个曝光账单；supply 路径没有 viewability 参数。
- 点击不需要对接方额外回传：`/click/v1/{clickToken}` 由 ADX 的托管渲染器处理，302 到落地页。
- 没有 win / loss notice 给 supply；也没有可自定义的曝光/点击宏替换规则。`event_token` 不是宏。

## 5. 排障与核对

先用 `X-Request-ID` 或 auction `id` 找服务日志，再看：

- `GET /readyz`：是否有快照；`GET /admin/v1/config-outbox` 是否仍有待同步条目（管理接口）。
- `GET /metrics`（当前无鉴权，不能直接暴露到公网）关注：
  `open_ads_ssp_auctions_total`、`..._auctions_filled_total`、`..._auctions_no_fill_total`、
  `..._dsp_calls_total`、`..._dsp_timeouts_total`、`..._dsp_errors_total`、
  `open_ads_ssp_impression_reports_total{source="supply",outcome=...}`、
  `open_ads_ssp_notices_sent_total` / `..._failed_total`。
- 首次曝光后核对 SSP 账本（UTC）：

```sql
-- 在本地沙箱；这里只查字段，不把凭据写入 SQL
SELECT auction_id, entry_type, amount_micros, currency, occurred_at, recorded_at
FROM ssp_db.publisher_payable_ledger
WHERE auction_id = '<请求 id>';
```

一笔曝光应对应一条 billable 应付；如果回调连续两次，只有第一次产生账。应付金额按当前
“曝光”口径结算，不是按请求、返回、赢标或点击计费；时区为 UTC。仓库没有已经承诺的外部
对账差异阈值、补账流程或 SLA；上线前应另行书面确认，不应从本文推断。

## 6. 验收清单（沙箱）

- [ ] 域名、`tagid`、尺寸、形态与底价映射在发布快照中；用未知 tagid / 错误尺寸 / 未知域名
      分别得到 400 / 400 / 403。
- [ ] 缺 key、错 key 都是 401；本机 `rate_limit_per_second` 内能发、超限见 429。
- [ ] 正常请求 200 filled，`cur`、`price`、`adm`、`impression_url`、`event_token` 齐全；
      iframe 能加载，`728×90`（或 video VAST）能渲染。
- [ ] 无 DSP 出价/故意超时的请求返回 200 `nbr:2`，不是 5xx。
- [ ] 真实展示后回调第一次 202 `accepted`，再发一次 200 `duplicate`；不改写 token。
- [ ] SSP 账本只有一条对应 auction 的 billable 应付；金额等于约定 CPM 换算，币种一致。
- [ ] 错误 Origin 在配置了白名单时 403；无 Origin 的 S2S 调用不受此限制。
- [ ] 检查 `open_ads_ssp_impression_reports_total{source="supply"}` 无 rejected 增长；
      `..._notices_failed_total` 无增长。

## 7. 已知边界（上线前必须补齐）

本手册只记录当前沙箱能验证的契约。以下能力**现在没有**，不能对伙伴承诺：

- 只有 OpenRTB 2.6 的受限单 imp 子集；无 OpenRTB 3.0、无完整 OpenRTB 一致性认证，也无其他
  JSON/Protobuf 私有封装。
- 已有 supply 凭据 HMAC 签名 + Timestamp + Nonce（`v1`）、`SSP_PUBLIC_BASE_URL` 固定公网
  URL、`SSP_SUPPLY_ALLOWED_CIDRS` 源 IP 白名单、全局入站并发保护、Valkey 共享的 Supply
  nonce/QPS（不可用时退回本进程状态）、DSP endpoint 熔断与 per-endpoint `qps_limit`
  （配置 Valkey 后共享）；**仍无** per-endpoint 独立签名
  密钥、凭据轮换审计。`rate_limit_per_second` 为 0 仍表示关闭限流。
- mTLS 是全局可选配置，不是每 supply endpoint 的证书；TLS/HTTPS 应在可信入口终结。生产必须
  设置 `SSP_PUBLIC_BASE_URL`；未设置时仍会读 Host/`X-Forwarded-Proto`。
- `user`/`device`/`regs` 原样透传，但尚未做 consent 强制校验、GPP/TCF 解码或设备标识脱敏；
  不接受受限流量之前需在商业与技术上单独评审。
- 无 `app` / `bundle` / app-ads.txt 对齐；无 ads.txt / sellers.json / schain/SupplyChain；
  无 SIVT/IVT、黑名单同步、广告主/行业/域名/Bundle 屏蔽列表。
- 无多素材/原生/DCO，无 MRAID/deeplink/Universal Link/微信小程序跳转；无独立创意审核流程
  （DSP 创意白名单是人工/内部登记）。
- 无适配外部 SSP 的 SDK、端侧 Adapter 或版本兼容矩阵；只提供本 HTTP 接入。
- 无外部 SLA、P95/P99 目标曲线、监控告警接通、对账差异阈值；本地只有内部指标与账本可查。
- SSP 的 supply 响应无 `seat`、无细分的无填充原因码；`impid` 固定 `"1"`。这些与通用
  OpenRTB 2.6 预期不完全一致，接入前须在联调中确认。

建议的生产化前置项、证据与优先级见
[外部接入就绪度复核](../reviews/external-onboarding-readiness-2026-12-25.md)。
