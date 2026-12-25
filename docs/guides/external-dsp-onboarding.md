# 外部 DSP 接入手册（买方出价侧）

> 适用对象：接入 Open Ads SSP/ADX 竞价的外部 DSP 服务端工程师。
> 接口：DSP 提供 `POST <bid_url>`；ADX 向你发 OpenRTB 2.6 子集询价，并调用你的
> `nurl` / `lurl` / `burl`。你可用 endpoint 的 `signing_secret` 自助上传、登记创意并查看
> `review_state`；人工审核和审核记录仍由本方完成。
> 状态：**本地沙箱已联调；当前不能据此直接对外生产开放**。上线前必须读完文末“已知边界”和
> [外部接入就绪度复核](../reviews/external-onboarding-readiness-2026-12-25.md)。
> 本文以当前实现为准；[HTTP 接口设计文档](../design/API.md)中的旧字段名与示例只作历史参考。

## 1. 链路与分工

```mermaid
sequenceDiagram
    participant A as Open Ads SSP/ADX
    participant D as 外部 DSP（你的服务）
    participant B as 浏览器 / 客户端
    A->>D: POST <bid_url>（x-request-id=auction id，含 abs deadline 头）
    D-->>A: HTTP 200 同一 id 的 seatbid；或 200 {id,nbr:2}
    A->>A: 校验价格、白名单、素材、回调域名并选胜者
    A-->>B: 托管 iframe（display）或 VAST（video）
    A->>D: GET nurl（赢家，${AUCTION_PRICE}）
    A->>D: GET lurl（未赢/被拒，${AUCTION_PRICE} / ${AUCTION_LOSS}）
    A->>D: 首次有效曝光后 POST burl（JSON，无宏）
```

ADX 为**每个**请求、**每个** active DSP endpoint 并发询价。你不需要主动轮询或调用竞价入口；
你实现 bidder endpoint、创意字段和回调即可。出价写入由你自己的预算系统负责，ADX 只保存你返回的
opaque `reservation_ref`，并在 `burl` 中带回。

## 2. 接入工单与发布信息

本方接入工程师建立 `dsp-endpoint` 并发布后，把以下内容交给 DSP：

| 项目 | 当前实现 |
|---|---|
| 协议档位 | `openrtb2.6`，且仅支持这一档 |
| 询价 URL | `bid_url`，绝对 `http(s)` URL；生产应使用 HTTPS |
| 回调主机白名单 | `callback_hosts`，裸 hostname、小写、可多个；**不要带协议、路径或端口**。`nurl` / `lurl` / `burl` 的 host 必须命中，否则整条 bid 被拒 |
| 优先级 / 超时 | `priority`≥0（CPM 相同时数字小者优先）；`timeout_ms` 1–5000，缺省 50ms |
| 询价 QPS 配额 | `qps_limit`≥0（整数，缺省 0=不限）；每个 endpoint 独立，配置 Valkey 后跨 SSP 副本共享 |
| 伙伴接口 QPS / 来源 IP | `partner_qps_limit`≥0（缺省 0=不限）与 `partner_allowed_cidrs`（CIDR 或单 IP 数组，最多 64 条，空=不限）只约束 `/partner/v1/...` 创意自助接口；与询价 `qps_limit` 独立。超额 429 `partner_rate_limited` + `Retry-After: 1`；来源 IP 不在白名单 403 `source_ip_not_allowed` |
| 端点 id | 32 位小写十六进制 `dsp_endpoint_id`，用于白名单同步与排障 |
| 身份 / 席位 | SSP 不解析竞价响应里的 `seatbid[].seat`，也不据它做鉴权；不要依赖该字段做身份。可在 endpoint 上设置只写的 `signing_secret`，用于验证 ADX 发出的询价/回调签名，也用于给 `/partner/v1/dsp-endpoints/{id}/...` 创意自助请求签名。内置 DSP 的 `/openrtb2/bid` 另支持 `DSP_INBOUND_SEATS` 入站 seat 鉴权（见 [DSP 入站 Seat 鉴权](dsp-inbound-seat-auth.md)） |

### 2.1 创建、发布 DSP endpoint（本方操作）

```bash
export SSP_BASE=http://127.0.0.1:8080
export SSP_ADMIN_TOKEN='<本方管理令牌>'

curl -sS -X POST "$SSP_BASE/admin/v1/dsp-endpoints" \
  -H "Authorization: Bearer $SSP_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "name": "External DSP A",
    "bid_url": "https://dsp.example/openrtb2/bid",
    "openrtb_profile": "openrtb2.6",
    "callback_hosts": ["dsp.example", "notify.dsp.example"],
    "priority": 10,
    "timeout_ms": 50,
    "partner_qps_limit": 20,
    "partner_allowed_cidrs": ["203.0.113.10/32", "2001:db8:1234::/48"],
    "status": "active",
    "signing_secret": "replace-with-32-or-more-random-characters"
  }'

curl -sS -X POST "$SSP_BASE/admin/v1/dsp-endpoints/$DSP_ENDPOINT_ID/publish" \
  -H "Authorization: Bearer $SSP_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' -d '{"version":1}'
```

创建返回 `id` 与 `version`。更新用 `PUT` 并带旧 `version`，再发布新版本；没有 `DELETE` 接口。
`status` 可设为 `draft` / `active` / `paused`。active 至少需要一个 callback host。发布后要等配置
同步完成（`/readyz` 的版本前进、config outbox 清空）才生效。
发布时 `paused` 会保持暂停，`draft` / `active` 会发布为 `active`；暂停或恢复都先 `PUT` 状态，再调用
同一 endpoint 的 `/publish`。

`signing_secret` 可选、只写、32–256 字符：配置后该 endpoint 的询价 POST 与 nurl/lurl/burl 回调
优先用它签名（覆盖全局 `SSP_DSP_BID_SIGNING_SECRET` / `SSP_DSP_CALLBACK_SIGNING_SECRET`）；
不配置才回退全局 secret。GET 列表只返回 `signing_secret_configured:true|false`，不回显明文。
更新时留空或省略表示沿用旧值；`"clear_signing_secret": true` 清除（不能与 `signing_secret`
同时给出）。每个 endpoint 一个 secret 仍是 endpoint 级（不是 seat 级），请按伙伴分配独立 endpoint。

`partner_qps_limit` / `partner_allowed_cidrs` 同样在创建、更新与 DTO 校验中生效：QPS 为 ≥0 的
整数；CIDR 可写裸 IPv4/IPv6（自动补 `/32` / `/128`）或标准 CIDR，服务端会规范化并去重，最多
64 条，空数组表示不限制来源 IP。二者只保护 `/partner/v1/dsp-endpoints/{id}/...`，不影响
`/openrtb2/auction` 与询价的 `qps_limit`。源 IP 只取 TCP 对端 `RemoteAddr`，**不读**
`X-Forwarded-For`；如果 SSP 在反向代理后，代理必须保留/传递真实客户端地址，否则白名单会
看到代理地址。校验顺序是：endpoint 存在且已设置 secret → 来源 IP 白名单 → 伙伴 QPS 桶 →
v1 签名与 nonce；白名单拒绝可直接在未签名时发生（403），QPS 统计包括随后签名失败的请求。
伙伴 QPS 桶的 key 为 `partner-api:<endpoint_id>`，与 `ssp:rate:` 前缀共用已配置的 Valkey
共享 limiter；未配置 Valkey 时为进程内 token bucket。

### 2.2 创意素材上传、白名单登记与审核

#### 2.2.1 外部 DSP 自助上传与登记（合作伙伴接口）

endpoint 已发布且设置了 `signing_secret` 后，DSP 可用**该 endpoint 的 signing_secret** 调
`/partner/v1/dsp-endpoints/{dsp_endpoint_id}/...`。请求必须带与第 3 节相同的 v1 头：
`X-OpenAds-Timestamp`、`X-OpenAds-Nonce`、`X-OpenAds-Signature: v1=<hex>`；签名覆盖实际
HTTP 方法、`Host`、`path?query` 和**原始请求体字节**（GET 的空 body 也参与摘要）。时间窗由
`SSP_REQUEST_SIGNATURE_TTL_SECONDS` 控制（默认 300 秒），nonce 一次有效；配置 Valkey 时在
`ssp:nonce:partner:<endpoint_id>:<nonce>` 共享去重，重放返回 401 `signature_replayed`。
未配置 secret 返回 403 `signing_secret_not_configured`。传给伙伴的 secret 由本方线下交付；
**不要把这个 secret 与 Supply 的 HMAC credential 混用**。

1. **上传资产（raw body，不是 multipart）**：

```http
POST /partner/v1/dsp-endpoints/{dsp_endpoint_id}/creative-assets
Content-Type: image/png
X-OpenAds-Timestamp: <Unix 秒>
X-OpenAds-Nonce: <每次唯一的 16–128 字符 nonce>
X-OpenAds-Signature: v1=<hex>

<请求体就是 PNG/JPEG 文件的原始字节>
```

成功 201，响应与管理员上传相同：`{"asset_ref":"as:<tenant>:<sha256>","asset_sha256":"<sha256>",
"width_px":728,"height_px":90,"mime_type":"image/png","size_bytes":12345}`。仅接受 PNG/JPEG，
≤10 MiB、宽高各 1–4096；尺寸、SHA-256 与 `asset_ref` 均由 SSP 从实际字节推导。相同字节幂等。
WebP/MP4 仍不能经这个上传接口提交。

2. **登记/更新创意**：

```http
POST /partner/v1/dsp-endpoints/{dsp_endpoint_id}/creative-registry
Content-Type: application/json
X-OpenAds-Timestamp: ...
X-OpenAds-Nonce: ...
X-OpenAds-Signature: ...

{"creatives":[{...与下方字段表相同...}]}
```

返回 `accepted_count` 与 `rejected:[{creative_id,reason}]`。**新创意和任何内容变更都会把
`review_state` 置为 `pending`，不会立即参与竞价**；只有本方管理员审核为 `approved` 且你的
`status=active` 时才会被询价校验接受。此接口不能自行批准或拒绝创意。

3. **轮询审核状态**：

```http
GET /partner/v1/dsp-endpoints/{dsp_endpoint_id}/creative-registry
X-OpenAds-Timestamp: ...
X-OpenAds-Nonce: ...
X-OpenAds-Signature: ...
```

返回 `{"dsp_endpoint_id":"…","whitelist":[{…,"status":"active","review_state":"pending","version":N}]}`。
每条含 `creative_id`、`asset_ref`、`asset_sha256`、`width_px`、`height_px`、`mime_type`、
`landing_url_host`、`status`、`review_state`、`version`。`review_state` 为
`pending` / `approved` / `rejected`。路径里的 endpoint id 与签名 secret 绑定，只能读取/修改
本 endpoint 的创意。未知 endpoint 为 404；错误签名、过期或缺少签名为 401；请求体过大为 413
`request_too_large`；非法图片为 415 `unsupported_creative` 或 422 `invalid_request`。
本方审核员可通过 Console 的 **SSP → 创意审核** 页面查看待审队列并批准/拒绝；审核响应时限
是运营目标而非合同 SLA，见 [对外 SLA 与观测](external-sla-observability.md)。当前没有 DCO 能力。

#### 2.2.2 本方管理员/内部通道（人工运营）

如果 DSP 不使用自助接口，也可把素材与下列字段交本方审核，由本方工程师先上传素材、再调用
内部登记接口：

```http
POST /internal/v1/dsp-endpoints/{dsp_endpoint_id}/creative-registry:upsert
Authorization: Bearer <SSP_INTERNAL_TOKEN>
Content-Type: application/json
```

```json
{
  "creatives": [{
    "creative_id": "<32位小写十六进制>",
    "asset_ref": "as:<32位小写十六进制tenant>:<64位小写十六进制sha256>",
    "asset_sha256": "<64位小写十六进制>",
    "width_px": 728,
    "height_px": 90,
    "mime_type": "image/png",
    "landing_url_host": "advertiser.example",
    "landing_url": "https://advertiser.example/landing",
    "status": "active"
  }]
}
```

通道返回 `accepted_count` 与 `rejected:[{creative_id,reason}]`；成功后不必再手动 publish 创意，
但应等新快照生效。**新注册的创意初始为 `review_state=pending`，不会参与竞价**；已有的
`approved` 创意只有在上表字段与 `status` 均未变化时才保留批准，任一内容变化都会重置回
`pending`。管理员可 `GET /admin/v1/dsp-endpoints/{dsp_endpoint_id}/creative-whitelist` 查看当前
白名单（含 `review_state`）。准入字段约束：

| 字段 | 约束 |
|---|---|
| `creative_id` | 32 位小写十六进制；在 endpoint 下唯一 |
| `asset_ref` | 固定形状 `as:<32hex>:<64hex>`；素材摘要由 SSP 本地资产卷读取 |
| `asset_sha256` | 64 位小写十六进制 |
| `width_px` / `height_px` | 1–4096；**必须**与 placement 的实际宽高一致（见第 5 节） |
| `mime_type` | `image/png`、`image/jpeg`、`image/webp`、`video/mp4` 之一 |
| `landing_url` | 绝对 `http(s)` URL；`landing_url_host` 若填写必须等于它的 hostname |
| `status` | `active` 或 `paused`（缺省 active）；已暂停创意不可出价 |
| `review_state` | 只读：`pending` / `approved` / `rejected`；**只有 `status=active` 且 `review_state=approved` 才能出价** |

#### 创意审核（管理员接口）

管理员对已登记的创意做批准或拒绝，并留下不可变的审核记录：

```http
POST /admin/v1/dsp-endpoints/{dsp_endpoint_id}/creative-reviews/{creative_id}
Authorization: Bearer <SSP_ADMIN_TOKEN>
Content-Type: application/json
```

```json
{"decision":"approve","reviewer":"ops@example.test","note":"静态图已人工复核"}
```

`decision` 接受 `approve` / `reject`（也接受 `approved` / `rejected`）；`reviewer` 必填、1–128
字符，`note` 可选、≤512 字符。成功返回
`{"dsp_endpoint_id":"…","creative_id":"…","review_state":"approved","version":N}`。每次决策在同一
事务中更新白名单 `review_state`、写入 `dsp_endpoint_creative_review` 审计行、bump endpoint
版本并发布新快照；不会因为 `rejected` 而删除白名单记录（便于审计和重新提交）。

查看审核历史：

- `GET /admin/v1/dsp-endpoints/{dsp_endpoint_id}/creative-reviews`（可用 `?creative_id=` 过滤）
- `GET /admin/v1/dsp-endpoints/{dsp_endpoint_id}/creative-reviews/{creative_id}`

```json
{"dsp_endpoint_id":"…","reviews":[{"review_id":12,"creative_id":"…","decision":"approved","reviewer":"ops@example.test","note":"静态图已人工复核","reviewed_at":"2026-12-25T00:00:00Z"}]}
```

`review_state=pending|rejected` 的创意仍出现在白名单中但无法通过出价校验（会得到
`creative_not_whitelisted`）。迁移 000008 会回填存量行为 `approved` 以避免升级时断流。

**素材上传（SSP 管理员接口）**：可以先把静态图片上传到 SSP 资产卷，再把返回值填进上面的
白名单登记：

```bash
curl -sS -X POST "$SSP_BASE/admin/v1/creative-assets" \
  -H "Authorization: Bearer $SSP_ADMIN_TOKEN" \
  -F "file=@banner.png"
# 201: {"asset_ref":"as:<tenant>:<sha256>","asset_sha256":"<sha256>",
#       "width_px":728,"height_px":90,"mime_type":"image/png","size_bytes":12345}
```

`POST /admin/v1/creative-assets` 只接受 `multipart/form-data` 的 `file` 字段，仅支持
`image/png` / `image/jpeg`，文件 ≤ 10 MiB、宽高各 1–4096；宽高、SHA-256、`asset_ref` 都由
SSP 从实际字节推导，不信任调用方声明。写入是 content-addressed 且幂等（相同字节返回相同
`asset_ref`）。`tenant` 由管理令牌的租户决定，不能由请求指定。WebP 与 video/MP4 暂不能经该
接口上传（MP4 仍可按既有共享资产卷流程预置）；该接口不是外部 DSP 自助凭据，仍由本方管理员
代传。

**素材边界（重要）**：SSP 的 display `adm` 不由 DSP 的 HTML 决定，而由 ADX 托管渲染器从
共享资产卷读取 `asset_ref` 指向的静态图片（校验 sha256）并生成受管 iframe。若没有预置或
上面上传成功，即使白名单登记成功，渲染也可能失败。任意第三方 HTML / JS / MRAID tag 不支持。
视频仅接受 `video/mp4` 的 VAST 4.2，`adm` 必须是注册过的 VAST 文档且其 SHA-256 等于白名单
的 `asset_sha256`；平台不解析 VAST 语义，只校验摘要。

## 3. ADX 发给你的询价请求

```http
POST <你的 bid_url> HTTP/1.1
Content-Type: application/json
Accept: application/json
X-Request-ID: <auction id>
X-OpenAds-Bid-Deadline-Ms: <绝对 Unix 毫秒截止时间>
X-OpenAds-Timestamp: <Unix 秒>
X-OpenAds-Nonce: <每次新生成的随机 nonce>
X-OpenAds-Signature: v1=<hex>
```

```json
{
  "id": "01a2aa80cba2737fb0cfc6b0d6a68cd7",
  "at": 1,
  "tmax": 80,
  "cur": ["USD"],
  "imp": [{
    "id": "1",
    "tagid": "<placement id>",
    "bidfloor": "1.000000",
    "bidfloorcur": "USD",
    "banner": { "w": 728, "h": 90 }
  }],
  "site": {
    "domain": "news.example",
    "page": "https://news.example/a/123"
  }
}
```

视频 placement 的 `imp[0]` 改为：

```json
{
  "id": "1",
  "tagid": "<placement id>",
  "bidfloor": "1.000000",
  "bidfloorcur": "USD",
  "video": {
    "w": 640,
    "h": 360,
    "mimes": ["video/mp4"],
    "minduration": 1,
    "maxduration": 120,
    "protocols": [13]
  }
}
```

字段含义与保证：

- `id` 是本次 auction id（不是会重放的幂等键）。**响应必须原样带回**，否则整包丢弃。
  `X-Request-ID` 与它同值；不要依赖其他 header 关联请求。
- `imp` 只有 1 个，`imp[0].id` 为 `"1"`；`tagid` 是广告位，`bidfloor` 是 CPM 小数字符串
  （币种同 `bidfloorcur` / `cur[0]`）。当前 `cur` 固定只有 1 项。
- `at=1`：**一价**。胜者支付的 CPM 就是你的 `price`；不是二价，不要假设会降价。
- `tmax` 是本次处理的相对毫秒预算；本机默认上限约 80ms，生产配置可能不同。
  `X-OpenAds-Bid-Deadline-Ms` 是绝对 Unix epoch 毫秒，是实际 bidder 截止时间（还会被该 endpoint
  的 `timeout_ms` 截短）。读取 body、排队、连接和写响应都必须在这之前完成；迟到会被当作超时。
  不要用本地时钟做唯一判断；以足够快速返回来满足它。
- `site.domain` / `site.page` 可用作上下文定向；`site` 也可能不存在（例如配置未要求域名）。
- `user` / `device` / `regs` 是 Supply 请求的**原样透传 JSON**（不解析、不归一化、不做 consent
  准入）；`user` 还会合并 DMP 分段 `user.data[{"id":"openads-dmp","segment":[...]}]`。可能包含
  `gdpr`、`tcf`、`usp`、`coppa`、GAID/IDFA/OAID 等，发包方必须先在合同中确认可用字段与责任。
  `source`、`ext`、`bcat` 等未列出的字段仍不保证存在。
- 不保证请求里有哪些可选 OpenRTB 字段；只依赖上例列出的字段。不要依赖 `baggage`、`wseat`、
  `test` 标记或点击宏。

**询价签名（v1，生产必须开启）**：SSP 配了 `SSP_DSP_BID_SIGNING_SECRET`（至少 32 字符）后，
每次询价的 JSON POST 都带 `X-OpenAds-Timestamp`、`X-OpenAds-Nonce`、`X-OpenAds-Signature`。
独立配置值 `SSP_DSP_CALLBACK_SIGNING_SECRET` 用于 nurl/lurl/burl（见第 5 节）。签名算法：

```
canonical = v1 "\n" timestamp "\n" nonce "\n" METHOD "\n" lowercase(host) "\n" path?query "\n" hex(sha256(原始 body 字节))
X-OpenAds-Signature = "v1=" + hex(HMAC-SHA256(secret, canonical))
```

`host` 要包含端口（若有）；询价 body 是收到的原始 JSON 字节（不要解码后再序列化），nonce 长度
16–128、字符 `[A-Za-z0-9._-]`；时间戳窗口共用 `SSP_REQUEST_SIGNATURE_TTL_SECONDS`（默认 300 秒）。
你侧必须校验时间窗，并用 nonce 缓存拒绝窗口内的重复请求。**优先级**：endpoint 的
`signing_secret`（若设置）> 全局 `SSP_DSP_BID_SIGNING_SECRET` / `SSP_DSP_CALLBACK_SIGNING_SECRET`；
每个 rollout 前应核对 SSP 返回的 `signing_secret_configured` 并确认验签。这是 endpoint 级密钥，
用于 SSP 向 DSP 的出站签名与 DSP 对 `/partner/v1` 的签名，**不用于** DSP `/openrtb2/bid` 的
入站 seat 鉴权；后者由 DSP 侧 `DSP_INBOUND_SEATS` 单独配置（见
[DSP 入站 Seat 鉴权](dsp-inbound-seat-auth.md)）。
本地 Sandbox 默认未设置这两个 secret（旧行为不发签名头）；任何对外生产环境必须设置。

**调用身份 / 网络**：本仓库内置 DSP 的 `/openrtb2/bid` 在配置 `DSP_INBOUND_SEATS` 后，会校验
`X-OpenAds-Seat-ID`、该 seat 的 v1 HMAC 签名/nonce 重放，并可按 seat 限制 `allowed_cidrs`；有效响应
的 `seatbid[].seat` 回显认证 seat。留空时沙箱保留旧的无入站鉴权行为，`ENVIRONMENT=production`
留空会让配置加载失败。该入口是内置 DSP 的参考入口，不是外部 DSP 的对接面；你的 bid URL 应放在
受信网络中，并只允许本方出口访问。外部 DSP 主动调用的 `/partner/v1` 仍要求 endpoint 级 v1
签名 + nonce，并支持 `partner_allowed_cidrs` 与 `partner_qps_limit`（迁移 000011）。

**QPS / 熔断**：可在 DSP endpoint 上设置 `qps_limit`（整数 ≥0，缺省 0 为不限）。它限制本 SSP 对
该 endpoint 每秒发出的 bid 询价数；配额耗尽的 endpoint 在该请求中被跳过（rejections 记
`dsp_qps_limited`），不发送询价、不记 timeout/error、不触发熔断，不影响其它 endpoint。配置
Valkey 后该配额跨 SSP 副本共享，否则为单实例 token bucket；被跳过的次数记
`open_ads_ssp_dsp_qps_limited_total`，**不**计入 `open_ads_ssp_dsp_calls_total` 及超时率分母。
P0 已加入进程内 per-endpoint 熔断：连续 `SSP_DSP_CIRCUIT_BREAKER_FAILURES`（默认 5）次 timeout/error 后，在
`SSP_DSP_CIRCUIT_BREAKER_COOLDOWN_MS`（默认 1000ms）内跳过该 endpoint；冷却后放探针，成功才
恢复。未超额（或 `qps_limit=0`）的全部 active endpoint 仍会收到每个符合条件请求，容量应按全量业务规划，`priority` 只影响
同价排序。`open_ads_ssp_dsp_calls_total`、`..._dsp_timeouts_total`、`..._dsp_errors_total` 可用于观察。

## 4. 你的响应格式

正常返回 HTTP **200**、`Content-Type: application/json`，且响应体不超过 1 MiB：

```json
{
  "id": "<必须与请求 id 完全一致>",
  "cur": "USD",
  "seatbid": [{
    "bid": [{
      "id": "bid-01a2aa80cba47ffe8df0db91134769b2",
      "impid": "1",
      "price": "4.200000",
      "adid": "optional-candidate-ref",
      "cid": "optional-candidate-ref",
      "crid": "<白名单中的 creative_id>",
      "w": 728,
      "h": 90,
      "nurl": "https://dsp.example/win?price=${AUCTION_PRICE}",
      "lurl": "https://dsp.example/loss?price=${AUCTION_PRICE}&reason=${AUCTION_LOSS}",
      "burl": "https://dsp.example/billable",
      "ext": {
        "reservation_ref": "opaque-budget-hold-id",
        "notice_replay_safe": true,
        "openads": {
          "asset_ref": "as:<32位小写十六进制>:<64位小写十六进制>",
          "asset_sha256": "<64位小写十六进制>",
          "asset_width_px": 728,
          "asset_height_px": 90,
          "landing_url": "https://advertiser.example/landing"
        }
      }
    }]
  }]
}
```

无出价（包括主动放弃、预算不足或不愿比价）返回 **HTTP 200**：

```json
{"id":"<请求 id>","nbr":2}
```

不要用 HTTP 204、空 body、204/3xx 或非 2xx 表示无出价：ADX 要求 2xx 且能解析 JSON；否则该 endpoint
被记为 error，等同于没有候选。`nbr` 的具体值在当前 supply 入口也会被压成无填充 `nbr:2`。

### 4.1 必须遵守的校验

ADX 对每个 bid 逐项校验；任何一项不满足，该 bid 被拒（不会给你 HTTP 错误，只可能收到 `lurl`）：

1. 顶层 `id` 必须等于 auction id（不是 `bidid`）；不等则整个响应作废。
2. `impid` 必须是字符串 `"1"`；不是则 101。
3. `cur` 可省略（省略时取 placement 币种）；给了就必须等于 placement 币种，否则 101。
4. `price` 必须是非负十进制 CPM 字符串，不能有 `+` / `-` / 科学计数法；超过 6 位小数会按
   银行家舍入到 micros。低于 `bidfloor` 则 100。
5. `bid.id` 与 `ext.reservation_ref` 都必须非空。`reservation_ref` 是不透明串，ADX 会原样
   保存并在 `burl` 中带回；你的服务靠它释放/结算预占。
6. `crid` 必须是该 endpoint 当前 `active` 白名单中的 `creative_id`。`ext.openads` 必须存在且
   逐项匹配白名单：`asset_ref`、`asset_sha256`（忽略大小写）、`asset_width_px`、
   `asset_height_px`、`landing_url`（忽略大小写）。
7. `w` / `h`：若给且 >0，必须等于 placement 宽高；若省略为 0，则用你白名单中的创意宽高，
   且同样必须等于 placement。因此白名单创意必须按投放尺寸注册；当前没有响应式缩放。
8. 只要 `nurl`、`lurl`、`burl` 任一非空，这三个 URL 的 hostname 都必须在注册的
   `callback_hosts` 内；否则整条 bid 因 `creative_not_whitelisted` 被拒。短链/跳转域不算
   白名单，ADX 不跟随重定向。
9. display 必须用非视频 MIME 的白名单创意；ADX 不使用你返回的 display `adm`，只使用由
   白名单素材生成的受管 iframe。video 则必须带 `adm`（VAST XML），且
   `sha256(adm)` 必须等于白名单 `asset_sha256`、MIME 为 `video/mp4`；否则 101。
10. 到 call 截止时间不足渲染余量（当前为 2ms 量级）会被拒为 `deadline_expired` / 2。
11. 所有 bid 入候选后按 `price` 降序选择；同价按该 endpoint 的 `priority` 升序、再按
    `sha256(auctionID|endpointID)` 与 endpoint ID 决定。每个 endpoint 可返回多个候选，但
    只有最高有效者胜出。

`seatbid[].seat` 当前不被解析；JSON 里即便有也不会用于认证。`bid.ext.reservation_id` 等
内置 DSP 的私有字段不是对外契约，请以本手册为准。

## 5. 通知与回调：nurl / lurl / burl

三个回调都由 **ADX 调你**，不是由你调用 ADX。URL 必须直接返回 2xx；重定向一定失败。
配置了该 endpoint 的 `signing_secret` 或全局 `SSP_DSP_CALLBACK_SIGNING_SECRET` 后，三类回调都带与第 3 节相同的 v1 签名头
（`X-OpenAds-Timestamp` / `X-OpenAds-Nonce` / `X-OpenAds-Signature`），endpoint secret 优先：`nurl`/`lurl` 对
**宏替换后的 URL**、空 body 签名；`burl` 对实际 JSON body 签名。每次重试都会生成新的
timestamp 和 nonce。未配置时没有签名头（仅本地沙箱）。请用 HTTPS、随机 URL 和
`X-Notice-ID` 查重，并校验签名。

### 5.1 竞赢 / 竞输（`nurl` / `lurl`）

- 请求：`GET <你的 URL>`，只把两种宏做字面替换：
  - `${AUCTION_PRICE}` → 6 位小数 CPM 字符串（如 `4.200000`）；
  - `${AUCTION_LOSS}` → 整数 loss code。
  没有 `${AUCTION_ID}`、`${WINNING_PRICE}` 等其他宏，也不会替换你的 `adm` / VAST 或 `burl`。
- 头：`X-Notice-ID: <每次通知的稳定 id>`、`Accept: application/json`；配了回调 secret 时
  还带 `X-OpenAds-Timestamp`、`X-OpenAds-Nonce`、`X-OpenAds-Signature`（对宏替换后的 GET
  URI + 空 body 计算；重试重签、nonce 不复用）。
- 时序：竞价选胜者后，赢家有 `nurl` 就发赢家通知；合法输家有 `lurl` 发 102；校验失败
  且 `lurl` 的 host 在白名单内，也会发对应 loss code。给你做预算解冻用的主要是 loss 回调。
- 通知先写入 `ssp_notice_outbox` 再返回竞价结果，由后台 worker 投递；SSP 进程重启或短暂
  回调故障不会使其丢失。worker 以 1 分钟租约认领记录；若进程在回写状态前崩溃，租约到期后
  同一 `X-Notice-ID` 可能再次投递。请把通知当作**至少一次**并幂等去重。
- 成功 = 任意 2xx。一次通知等待 300ms（客户端总超时 500ms），不跟随重定向。
- 只有 `ext.notice_replay_safe == true` **且** `reservation_ref` 非空时，ADX 才把该通知视为
  可重试。可重试结果是 429、任意 5xx、网络错误或超时；最多尝试 8 次，首次失败后约 1s
  起指数退避（1s、2s、4s…，第 8 次尝试前最长 128s）。其他 4xx 不重试并直接进入 failed。
  若不能承受同一通知重放，请不要声明 replay safe（它仍会被尝试一次，失败后不再重试）。
- Loss code：`100` 低于底价、`101` 交易所过滤（格式/币种/创意/回调域名/无效响应等）、
  `102` 有更高出价、`2` 机会过期。
- 没有 nurl/lurl 时 ADX 不会回调你；不会因为你没有回调而取消竞价。

### 5.2 计费通知（`burl`）

首次有效曝光入账后，ADX **POST** 到你的 `burl`，`Content-Type: application/json`：

```json
{
  "event_id": "01a2aa80cc497820a13a8f0f87d5b7c3",
  "source_event_key": "…",
  "auction_id": "01a2aa80cba2737fb0cfc6b0d6a68cd7",
  "bid_id": "bid-01a2aa80cba47ffe8df0db91134769b2",
  "imp_id": "1",
  "reservation_ref": "opaque-budget-hold-id",
  "amount_micros": 4200,
  "currency": "USD",
  "occurred_at": "2026-12-25T00:01:37Z"
}
```

- `amount_micros` 是主币种的百万分之一（4200 = USD 0.0042）；`occurred_at` 是 UTC
  RFC3339Nano。**`burl` 不做宏替换**，价格/时间只在 JSON 里。
- 你的响应状态决定后续：2xx 为 delivered；**429、任意 5xx 或网络错误**会重试；默认最多
  8 次尝试，指数退避（约 1s 起，单次上限 300s），之后隔离（quarantined）；其他非 2xx 立即隔离。
  单次 POST 超时 2s，响应体 ≤4KiB 会被读后丢弃。重定向拒绝。
- 接收方必须按 `event_id`（或用 `auction_id+bid_id+imp_id`）幂等处理：2xx 在对方记录完成前
  可能发生崩溃重投，不保证严格 exactly-once。
- `burl` 的 host 同样必须在 `callback_hosts`；否则整个 bid 被拒。
- 只有首次有效曝光会触发 `burl`，重复曝光不会重复计费；点击、可见性观察不会触发计费回调。
- 配了该 endpoint 的 `signing_secret` 或全局 `SSP_DSP_CALLBACK_SIGNING_SECRET` 时，POST 带同款 v1 签名头，签名覆盖实际 JSON
  body、`POST`、host 与 path（endpoint secret 优先）。`reservation_ref` 另有 bearer 语义，仍不要当公开凭据写入日志。

## 6. 你的联调验收清单

- [ ] 本方发布的 DSP endpoint 为 active，`callback_hosts` 包含 `nurl`/`lurl`/`burl` 的全部 host；
      `bid_url` 从 SSP 容器可达。
- [ ] 主动无出价：200 `{"id":"...","nbr":2}`；错误 id、空体、非 2xx 都是失败。
- [ ] 正常出价：同 id、`impid:"1"`、正确 `cur`、`price≥floor`、合法 `crid` 与
      `ext.openads`，返回 200 并在本方渲染；display 是本方预置素材的 iframe，video 是 VAST。
- [ ] 负向：低 floor、错尺寸、未登记 `crid`、错误 callback host 各自走 loss code
      100 / 101；无出价不导致 supply 5xx。
- [ ] 用 DSP 侧保存的 endpoint `signing_secret`（或回退的全局 `SSP_DSP_BID_SIGNING_SECRET` / `SSP_DSP_CALLBACK_SIGNING_SECRET`）验签
      `X-OpenAds-*`（时间窗 + nonce 去重）；`nurl` 收到带已替换 `${AUCTION_PRICE}` 的 GET、
      `X-Notice-ID`；有输家时 `lurl` 收到 `${AUCTION_LOSS}`；2xx 后不再重复。
- [ ] `burl` JSON POST 的 v1 签名覆盖原始 body，签名验过后按 `event_id` 幂等处理。
- [ ] 真实曝光后 `burl` 收到一次 JSON；用 event_id 去重；模拟一次 500 → 看到重试；
      模拟 400 → 不重试并隔离。
- [ ] 响应稳定在截止时间前（本机 `tmax≈80ms` / 默认 `timeout_ms=50ms` 的预算内）；
      超时/无应答只会造成 no-fill，不会得到 ADX 的主动重试。
- [ ] 检查 SSP 指标：`open_ads_ssp_dsp_calls_total`、`..._dsp_errors_total`、
      `..._dsp_timeouts_total`、`..._auctions_filled_total`、`..._notices_failed_total`、
      `..._notice_outbox_pending`、`..._notice_outbox_oldest_pending_seconds`、
      `..._notice_outbox_failed`、`..._dsp_qps_limited_total`。若设置了 `qps_limit`，超额窗口内
      `..._dsp_qps_limited_total` 增长且该 endpoint 没有收到询价，不应计为超时/错误。
- [ ] 联调记录：auction id、endpoint id、creative id、loss/burl 时间、金额与币种核对。

## 7. 已知边界（上线前必须补齐）

- **SSP 不解析外部 DSP 的 `seatbid[].seat`，也没有外部 DSP 的控制台**；该字段不用于 SSP 侧身份
  验证。SSP 可对询价与
  nurl/lurl/burl 发 v1 签名：`dsp-endpoint.signing_secret` 为该 endpoint 覆盖（存入
  `ssp_db`，只写不回显，迁移 000007），留空回退全局 `SSP_DSP_BID_SIGNING_SECRET` /
  `SSP_DSP_CALLBACK_SIGNING_SECRET`。同一个 secret 也用于验证 DSP 对
  `/partner/v1/dsp-endpoints/{id}/...` 创意自助请求的 v1 签名；仍是 endpoint 级、不是 seat
  级。内置 DSP 的 `/openrtb2/bid` 已可配置独立的入站 seat HMAC/CIDR 校验（见
  [DSP 入站 Seat 鉴权](dsp-inbound-seat-auth.md)），nonce 去重只在单进程内。secret 明文存在
  `ssp_db`，没有轮换审计或 KMS。
- **已提供外部 DSP 创意自助接口**：用 endpoint `signing_secret` 签名后可
  `POST .../creative-assets`（raw PNG/JPEG ≤10 MiB）、`POST .../creative-registry`（登记/更新，
  自动转 `pending`）与 `GET .../creative-registry`（查看 `review_state`）。管理员仍负责
  `/admin/v1/dsp-endpoints/{id}/creative-reviews/...` 的人工审核与不可变审核记录，也可用 Console
  的 **SSP → 创意审核** 页面处理待审队列；审核时限见
  [对外 SLA 与观测](external-sla-observability.md)。**仍无外部 DSP 独立审核后台、可承诺的审核
  SLA、自动超时通知或双人复核**。没有 DCO、MRAID、第三方监测白名单（只有 callback host
  白名单）。partner API 已支持 endpoint 级 `partner_qps_limit` / `partner_allowed_cidrs`
  （迁移 000011，只作用于 `/partner/v1`）；仍没有逐请求审计日志、每 endpoint 独立 RSA/
  API key 或 seat 级身份。
- 已加进程内 per-endpoint 熔断（阈值/冷却见上）与 per-endpoint `qps_limit`（0=不限，配置
  Valkey 后跨实例共享；超限按 `dsp_qps_limited` 跳过），**仍无** 我方询价出口的源 IP
  白名单、削峰/采样和容量压测；沙箱测试不代表容量承诺。Supply/客户端 QPS 与签名 nonce 在配置 Valkey
  后可跨实例共享（详见 Supply 手册）。
- 没有 SLA 保证金、P95/P99 承诺、正式告警对接。可用内部指标观察，但外部协议尚未签约。
- `user`/`device`/`regs` 已原样透传（含 DMP 分段），但没有 consent 强制校验、GPP/TCF 解码、
  设备标识脱敏或审计。没有 `ads.txt`/`sellers.json`/`schain` 对齐或 IVT 过滤。
- 响应是 OpenRTB 2.6 的受限子集：一个 imp、`at=1`、`cur` 字符串、无 `seat`、无原生/音频、
  无多素材响应；display 只接受静态图片且 `adm` 被忽略，video 只接受 VAST 4.2 / mp4。
- 回调已有可选的 endpoint/全局 v1 签名；`nurl`/`lurl` 已由 `ssp_notice_outbox` 持久化并按
  replay-safe 规则重试（见 5.1）；`burl` 是结构化 JSON 且无宏。
- `dsp-endpoint` 的新建/修改/发布仍只能由本方管理接口操作（无 delete）；创意白名单可由
  上述伙伴接口登记，审核与删除权限仍属于本方。上线前需要把这些管理能力用最小权限的运营
  流程封装并对伙伴可见。

具体证据、本轮测试结果与建议的补齐顺序见
[外部接入就绪度复核](../reviews/external-onboarding-readiness-2026-12-25.md)。
