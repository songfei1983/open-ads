# 外部 DSP 接入手册（买方出价侧）

> 适用对象：接入 Open Ads SSP/ADX 竞价的外部 DSP 服务端工程师。
> 接口：DSP 提供 `POST <bid_url>`；ADX 向你发 OpenRTB 2.6 子集询价，并调用你的
> `nurl` / `lurl` / `burl`。创意白名单由本方接入工程师登记。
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
| 端点 id | 32 位小写十六进制 `dsp_endpoint_id`，用于白名单同步与排障 |
| 身份 / 席位 | 当前没有独立 seat API。`seatbid[].seat` 即使返回也不会被解析；不要靠它做身份验证 |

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
    "status": "active"
  }'

curl -sS -X POST "$SSP_BASE/admin/v1/dsp-endpoints/$DSP_ENDPOINT_ID/publish" \
  -H "Authorization: Bearer $SSP_ADMIN_TOKEN" \
  -H 'Content-Type: application/json' -d '{"version":1}'
```

创建返回 `id` 与 `version`。更新用 `PUT` 并带旧 `version`，再发布新版本；没有 `DELETE` 接口。
`status` 可设为 `draft` / `active` / `paused`。active 至少需要一个 callback host。发布后要等配置
同步完成（`/readyz` 的版本前进、config outbox 清空）才生效。

### 2.2 创意白名单登记（本方操作）

当前**没有自助创意审核后台或审批流**；这是沙箱里的白名单登记接口，不是给外部方直接持有的
公共 API。外部 DSP 把下列字段交本方审核后，由本方工程师调用：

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
但应等新快照生效。管理员可 `GET /admin/v1/dsp-endpoints/{dsp_endpoint_id}/creative-whitelist` 查看当前
白名单。准入字段约束：

| 字段 | 约束 |
|---|---|
| `creative_id` | 32 位小写十六进制；在 endpoint 下唯一 |
| `asset_ref` | 固定形状 `as:<32hex>:<64hex>`；素材摘要由 SSP 本地资产卷读取 |
| `asset_sha256` | 64 位小写十六进制 |
| `width_px` / `height_px` | 1–4096；**必须**与 placement 的实际宽高一致（见第 5 节） |
| `mime_type` | `image/png`、`image/jpeg`、`image/webp`、`video/mp4` 之一 |
| `landing_url` | 绝对 `http(s)` URL；`landing_url_host` 若填写必须等于它的 hostname |
| `status` | `active` 或 `paused`（缺省 active）；已暂停创意不可出价 |

**素材边界（重要）**：SSP 的 display `adm` 不由 DSP 的 HTML 决定，而由 ADX 托管渲染器从
共享资产卷读取 `asset_ref` 指向的静态图片（校验 sha256）并生成受管 iframe。资产卷是内部
共享卷，当前**没有外部 DSP 的上传 API**，因此全托管的 display 创意需要本方运维先把素材预置到
该卷（路径约定 `<root>/<tenant>/assets/<sha[0:2]>/<sha[2:4]>/<sha256>`）。若没有预置，即使
白名单登记成功，渲染也可能失败。任意第三方 HTML / JS / MRAID tag 不支持。视频仅接受
`video/mp4` 的 VAST 4.2，`adm` 必须是注册过的 VAST 文档且其 SHA-256 等于白名单的
`asset_sha256`；平台不解析 VAST 语义，只校验摘要。

## 3. ADX 发给你的询价请求

```http
POST <你的 bid_url> HTTP/1.1
Content-Type: application/json
Accept: application/json
X-Request-ID: <auction id>
X-OpenAds-Bid-Deadline-Ms: <绝对 Unix 毫秒截止时间>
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
- 仅在 DMP 有匿名分段时会出现 `user.data[{"id":"openads-dmp","segment":[{"id":"...","name":"..."}]}]`。
  除此之外**没有** `user` / `device` / `regs` / `source` 等身份、隐私或合规字段；不要假设会收到
  `gdpr`、`tcf`、`usp`、`coppa`、GAID / IDFA / OAID。`ext`、`bcat` 等标准扩展也不在契约内。
- 不保证请求里有哪些可选 OpenRTB 字段；只依赖上例列出的字段。不要依赖 `baggage`、`wseat`、
  `test` 标记或点击宏。

**调用身份 / 网络**：本地 HTTP 沙箱的 `/openrtb2/bid` 没有按 DSP 的 API key/Seat 鉴权（仅支持
全服务可选的 mTLS，不是每伙伴证书）；你的 bid URL 应放在受信网络中并只允许本方出口访问。
上线前必须有每伙伴的鉴权、源 IP 约束和重放策略，这目前仍是缺口。

**QPS**：当前 ad exchange 没有按 DSP endpoint 的 QPS 配额、削峰、采样或按 endpoint 的熔断器。
每个 active endpoint 会收到每个符合条件请求的询价，因此容量应按全部流量规划；`priority`
只用于同价排序，不会减少询价量。请在接单前书面确认可承载 QPS 与故障行为；本方需要在上线前
补 per-DSP 限流（不是现有配置项）。`open_ads_ssp_dsp_calls_total`、`..._dsp_timeouts_total`、
`..._dsp_errors_total` 可用于观察你的 endpoint。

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
目前没有任何 HMAC/签名头；用 HTTPS、随机 URL 和 `X-Notice-ID` 查重。

### 5.1 竞赢 / 竞输（`nurl` / `lurl`）

- 请求：`GET <你的 URL>`，只把两种宏做字面替换：
  - `${AUCTION_PRICE}` → 6 位小数 CPM 字符串（如 `4.200000`）；
  - `${AUCTION_LOSS}` → 整数 loss code。
  没有 `${AUCTION_ID}`、`${WINNING_PRICE}` 等其他宏，也不会替换你的 `adm` / VAST 或 `burl`。
- 头：`X-Notice-ID: <每次通知的稳定 id>`、`Accept: application/json`。
- 时序：竞价选胜者后，赢家有 `nurl` 就发赢家通知；合法输家有 `lurl` 发 102；校验失败
  且 `lurl` 的 host 在白名单内，也会发对应 loss code。给你做预算解冻用的主要是 loss 回调。
- 成功 = 任意 2xx。一次通知等待 300ms（客户端总超时 500ms），不跟随重定向。
- 只有 `ext.notice_replay_safe == true` **且** `reservation_ref` 非空时，ADX 才把该通知视为
  可重试；仅在 5xx（500/502/503/504）或超时后重试**一次**，延迟由 NoticeID 计算（约
  25–74ms）。429 及 4xx 不重试。若不能承受同一通知重放，请不要声明 replay safe。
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
- 没有签名。`reservation_ref` 是 bearer 语义的关联串；不要当公开凭据写入日志。

## 6. 你的联调验收清单

- [ ] 本方发布的 DSP endpoint 为 active，`callback_hosts` 包含 `nurl`/`lurl`/`burl` 的全部 host；
      `bid_url` 从 SSP 容器可达。
- [ ] 主动无出价：200 `{"id":"...","nbr":2}`；错误 id、空体、非 2xx 都是失败。
- [ ] 正常出价：同 id、`impid:"1"`、正确 `cur`、`price≥floor`、合法 `crid` 与
      `ext.openads`，返回 200 并在本方渲染；display 是本方预置素材的 iframe，video 是 VAST。
- [ ] 负向：低 floor、错尺寸、未登记 `crid`、错误 callback host 各自走 loss code
      100 / 101；无出价不导致 supply 5xx。
- [ ] `nurl` 收到带已替换 `${AUCTION_PRICE}` 的 GET、`X-Notice-ID`；有输家时 `lurl` 收到
      `${AUCTION_LOSS}`；2xx 后不再重复。
- [ ] 真实曝光后 `burl` 收到一次 JSON；用 event_id 去重；模拟一次 500 → 看到重试；
      模拟 400 → 不重试并隔离。
- [ ] 响应稳定在截止时间前（本机 `tmax≈80ms` / 默认 `timeout_ms=50ms` 的预算内）；
      超时/无应答只会造成 no-fill，不会得到 ADX 的主动重试。
- [ ] 检查 SSP 指标：`open_ads_ssp_dsp_calls_total`、`..._dsp_errors_total`、
      `..._dsp_timeouts_total`、`..._auctions_filled_total`、`..._notices_failed_total`。
- [ ] 联调记录：auction id、endpoint id、creative id、loss/burl 时间、金额与币种核对。

## 7. 已知边界（上线前必须补齐）

- **没有外部 DSP 的 Seat ID、API Key、请求签名或控制台**；现有 `seatbid[].seat` 不被解析。
  `/openrtb2/bid` 只有可选全局 mTLS，不是每伙伴鉴权。
- **没有对外创意上传/资产存储 API**。白名单的 `asset_ref` 属于本方共享资产卷；审核是人工
  登记，没有审批工作流、DCO、MRAID、第三方监测白名单（只有 callback host 白名单）。
- 没有 per-DSP QPS 配置、出口限流/熔断、源 IP 白名单、跨实例配额；沙箱测试不代表容量承诺。
- 没有 SLA 保证金、P95/P99 承诺、正式告警对接。可用内部指标观察，但外部协议尚未签约。
- 无 privacy 字段（GDPR/TCF、CCPA/USP、COPPA、GPP）、设备标识或 consent 透传；无 DMP 外的
  受众身份。没有 `ads.txt`/`sellers.json`/`schain` 对齐或 IVT 过滤。
- 响应是 OpenRTB 2.6 的受限子集：一个 imp、`at=1`、`cur` 字符串、无 `seat`、无原生/音频、
  无多素材响应；display 只接受静态图片且 `adm` 被忽略，video 只接受 VAST 4.2 / mp4。
- 回调没有签名；`nurl`/`lurl` 只有一次有限重试；`burl` 是结构化 JSON 且无宏。
- `dsp-endpoint` / 创意白名单只能由本方管理接口操作；无 delete。上线前需要把这些管理能力
  用最小权限的运营流程封装并对伙伴可见。

具体证据、本轮测试结果与建议的补齐顺序见
[外部接入就绪度复核](../reviews/external-onboarding-readiness-2026-12-25.md)。
