# 外部 SSP / DSP 接入就绪度复核

日期：2026-12-25（Asia/Tokyo）　代码：当前分支 `eb11f51` + 工作树已有改动　结论：**沙箱闭环通过；对外正式接入未就绪**

初版只做盘点、实测和文档，不改业务代码；同日“补 P0”的后续代码改动与剩余缺口见第 7 节（第 2–5 节的表是初版快照，已被第 7 节更新）。
对象是当前本机 Compose 环境（SSP `:8080`、DSP `:8081`），不覆盖公网、生产入口或第三方系统。
数值与实际链路证据均来自本轮实测；时间统一写成 UTC。

## 1. 结论

| 问题 | 结论 |
|---|---|
| 当前能否演示一条 Request → Bid → Win → Imp → Click → 应付 → DSP 消耗 的链路？ | **能**。`ssp/scripts/filled-path.sh` 本轮通过，账本、outbox、DSP 胜负通知与结算均有实测证据（第 3 节）。 |
| 能否把外部 SSP 的 HTTP 接入直接上线？ | **不能**。缺伙伴级签名/防重放、源 IP/生产 QPS、隐私字段透传、完整协议/广告形态/素材规范、监控与 SLA。先按 [外部 SSP 接入手册](../guides/external-supply-onboarding.md) 做受控沙箱联调。 |
| 能否把外部 DSP 的 HTTP 接入直接上线？ | **不能**。除上述安全与协议缺口外，还缺对外创意上传/审核通路；display 只能用 SSP 托管资产卷里的静态素材。先按 [外部 DSP 接入手册](../guides/external-dsp-onboarding.md) 做受控沙箱联调。 |
| 本轮交付 | 两份对接手册、这一份缺口复核、[文档首页](../README.md)入口；一个已实测的完整闭环及其复跑说明。 |

## 2. 仓库实际暴露了什么

### 2.1 已存在的入口

| 方向 | 入口 | 真实认证 / 校验 | 状态 |
|---|---|---|---|
| 外部 SSP → ADX 竞价 | `POST /openrtb2/auction` | `X-Supply-Key` 或 Bearer supply credential；按属性/placement/尺寸/币种/Origin 校验；per-endpoint 本机令牌桶 | 沙箱可用 |
| 外部 SSP → ADX 曝光 | `POST /internal/v1/supply/impressions` | 同一 supply credential + `event_token`；token 绑定 auction/bid/imp，默认 3600s | 沙箱可用 |
| 浏览器 | `GET /render/v1/{token}`、`/render/v1/assets/{token}`、`/click/v1/{token}` | 短期 AEAD token；display 由受管 iframe 渲染 | 沙箱可用 |
| 媒体 SDK 入口 | `POST /sdk/v1/ad-requests` + SDK token 的曝光 | Origin allowlist、placement 校验、可选 viewability | 已在其他测试覆盖，本轮只作为辅助 |
| DSP 竞价（当前内置实现参考） | `POST :8081/openrtb2/bid` | **没有按 DSP/seat 的鉴权**；仅全服务可选 mTLS；支持 deadline 头 | 只适合受信网络 |
| 管理 / 内部 | `/admin/v1/...`（SSP、DSP 各自 admin token）、`/internal/v1/...`（internal token） | Bearer；操作者使用，不能发给外部伙伴 | 有生命周期能力，无 delete |
| ADX → DSP 回调 | `nurl`（GET）、`lurl`（GET）、`burl`（POST） | callback host allowlist；无 HMAC/签名；只支持有限重试 | 沙箱可用 |

路由、认证和字段以本轮读到的 handler/validator 为准。`docs/design/API.md` 有预留、旧路径和旧字段名
（例如仍出现 `callback_host_allowlist`、`{id}:publish` 形式的旧示例），**不能直接当接入合同**。

### 2.2 当前实际协议是受限子集

- **一请求一 imp**；`imp[0].id` 在响应 `bid.impid` 中固定为 `"1"`，不回显调用方的 id。
- `seatbid[].seat` 不解析；填充/无填充响应没有 `seat` 字段。无填充固定 `{"id":"...","nbr":2}`，
  不细分 no-bid / 超时 / 校验拒绝。
- 只支持 `openrtb2.6`。请求只读取 `id`、一个 `imp`、`site.domain/page`、`tmax`、`cur`；
  `imp` 只读取 `tagid` 和 `banner` 或 `video` 的宽高。其他字段忽略，**不会转发 privacy/device**。
- 底价与币种来自已发布 placement；`at=1` 一价；价格是主币种 CPM 的十进制字符串。
- display 由 ADX 生成托管 iframe，DSP 的 display `adm` 不使用。图片仅 `image/png`、`image/jpeg`、
  `image/webp`；视频仅 `video/mp4` 的 VAST 4.2（`protocols:[13]`），时长 1–120 秒，且
  `adm` 的 SHA-256 要等于白名单中的 `asset_sha256`。无原生、音频、MRAID、deeplink、
  Universal Link、微信小程序跳转。
- 没有 response 内 click URL / click 宏；点击由 ADX 托管渲染器的 302 跟踪。给 supply 的
  S2S 回调只有曝光。`nurl`/`lurl` 只替换 `${AUCTION_PRICE}`、`${AUCTION_LOSS}`；`burl` 不替换宏。

## 3. 本轮跑通的单条闭环

### 3.1 命令与结果

```bash
SSP_ADMIN_TOKEN='<SSP 管理令牌>' DSP_ADMIN_TOKEN='<DSP 管理令牌>' \
SSP_DSP_BID_URL=http://dsp:8081/openrtb2/bid \
SSP_DSP_CALLBACK_HOST=dsp \
bash ssp/scripts/filled-path.sh
```

结果为 exit 0，最后输出 `filled-path integration smoke passed`（日志
`/tmp/filled-path-2026-12-25-ok.log`）。脚本在一次运行里创建独立域名、货币化链路、1×1 PNG
素材与 $4.20 CPM 的 campaign/line item，然后逐项断言：

1. `creative-registry/sync` accepted 4、rejected 空；
2. SDK 请求 filled，渲染壳返回、素材字节 SHA-256 匹配；
3. SDK 曝光第一次 `accepted`、第二次 `duplicate`；
4. SSP `publisher_payable_ledger` 恰好一条 billable 应付；`ssp_billable_outbox` delivered；
5. DSP `advertiser_spend_ledger` 恰好一条 billable 消耗；金额两侧一致；
6. 点击得到 302 到落地页并带 `oa_click` 参数；
7. supply 竞价响应有 `seatbid`；supply 曝光第一次 `accepted`、第二次 `duplicate`；
8. 错误 supply key 是 401。

**本轮第一次运行失败过，不是功能失败**：脚本默认把 DSP bid URL 写成宿主机的
`http://127.0.0.1:8081/openrtb2/bid`，但 SSP 在 Compose 容器网络内，`127.0.0.1` 指向 SSP 自己。
第一次日志 `/tmp/filled-path-2026-12-25.log` 停在 “SDK ingress returns a filled ad”。设置
`SSP_DSP_BID_URL=http://dsp:8081/openrtb2/bid`、`SSP_DSP_CALLBACK_HOST=dsp` 后重跑通过。这是外部
DSP 联调首先要核对的事：**ADX 容器必须能解析、能连到你在 endpoint 注册的 bid URL**。

### 3.2 账本与事件实证

以下来自本轮成功运行的 MariaDB 记录，示例的 auction、bid 与多个账本互相对得上：

| 项目 | 实际值 |
|---|---|
| SDK auction id | `01a2aa80cba2737fb0cfc6b0d6a68cd7` |
| winning bid id | `bid-01a2aa80cba47ffe8df0db91134769b2` |
| SSP `ssp_delivery_event` | event `01a2aa80cc497820a13a8f0f87d5b7c3`，`impression`，placement `01a2aa80c6fc76268863e2806ad7e718`，4200 micros，occurred 00:01:37.000000，received 00:01:37.353990 UTC |
| SSP `publisher_payable_ledger` | `01a2aa80cc4e7a06817d1e48373a3dac`，`billable`，4200 `USD`，occurred 00:01:37，recorded 00:01:37.358694 |
| SSP `ssp_billable_outbox` | 同一 event id，`delivered`，`attempt_count=1` |
| DSP `dsp_delivery_event` | auction 相同、event_type `win`、bid id 相同；occurred 00:01:37.192464，received 00:01:37.193255 |
| DSP `advertiser_spend_ledger` | `01a2aa80cf6a7a41beaef4aa82564bc5`，line item `01a2aa80c6847b70890bdc9cbc47ce83`，`billable` 4200 `USD`，recorded 00:01:38.152128 |
| 通知 | 本轮开始前 SSP `open_ads_ssp_notices_sent_total=0`、`failed=0`；跑完为 `sent_total=33`、`failed_total=0`（2xx 才计成功）。DSP settlement 表也有 `outcome=loss` 记录；supply 路径另产生一条最新 win（bid `bid-01a2aa80d0fe7604960268a780c7c31f`，received 00:01:38.559902） |

可自行复核：

```sql
SELECT auction_id, entry_type, amount_micros, currency, occurred_at, recorded_at
FROM ssp_db.publisher_payable_ledger
WHERE entry_id = 0x01a2aa80cc4e7a06817d1e48373a3dac;

SELECT LOWER(HEX(event_id)) AS event_id, status, attempt_count, amount_micros
FROM ssp_db.ssp_billable_outbox
WHERE auction_id = '01a2aa80cba2737fb0cfc6b0d6a68cd7';

SELECT event_type, bid_id, occurred_at, received_at
FROM dsp_db.dsp_delivery_event
WHERE event_type = 'win'
  AND auction_id = CAST('01a2aa80cba2737fb0cfc6b0d6a68cd7' AS BINARY);
```

**证据的边界**：脚本不直接断言 win/loss 通知；以上 win 证据来自账本交叉查询，通知投递证据是
本轮成功计数与失败计数。没有在可控条件下构造单条“必败出价”的完整 lurl 断言，也没有做压测、
网络故障、token 过期、公共入口 TLS 或多实例限流测试。

### 3.3 沙箱残留

`filled-path.sh` 每次会创建一套远程 domain 和凭据，本轮与之前的失败运行在本地库中留下了
多个 Filled Path 的 supply / DSP endpoint（当前列出：DSP endpoint 3 个、supply endpoint 3 个，
其中 2 个 supply 是本轮回归创建）。**当前没有 delete API**，不应把这些记录当成正式伙伴。
复跑使用脚本生成的独立域名和 supply key，不会被旧域名串扰；但持续复跑会积累快照条目，
正式联调前应确定清理、暂停或测试租户隔离流程。不要拿 demo/回归凭据当生产凭据。

## 4. 按你给出的五类资产逐项对照

“有”=本轮代码/运行能看到；“缺”=当前实现没有；“部分”=能跑但有重要限制。

| 资产类别 | 已有 | 缺口（不能对外承诺） |
|---|---|---|
| **1. 对外接入规范与协议** | 本轮两份手册；OpenRTB 2.6 单 imp 请求/响应；banner/video 尺寸、底价、币种；burl/nurl/lurl；错误码与重试边界；可复跑的 filled-path | 不是完整 OpenRTB 一致性实现（固定 impid、无 seat、无细分 nbr）；只有单一 2.6 JSON 档；无 3.0、私有 Protobuf、原生/音频、DCO；无 MRAID/deeplink/Universal Link/小程序；无统一公开错误码表与正式版本兼容矩阵；`API.md` 仍有旧示例 |
| **2. 身份、安全与合规** | per supply endpoint 的 credential（≥24 字符，存 SHA-256 查找）、Origin allowlist、callback host allowlist、可选全局 mTLS | 无 per DSP/seat 的 API key 或 mTLS；无 Timestamp+Nonce/签名规范与防重放；无源 IP allowlist；无跨实例 QPS 与生产级熔断；无 TCF/GDPR、CCPA/USP、COPPA、GPP 透传；无 GAID/IDFA/OAID 采集/脱敏定义；回调无 HMAC；响应 URL 依赖 Host/`X-Forwarded-Proto`，尚无受信入站边界的成文验证 |
| **3. 实体映射与准入** | `property.external_id`↔`site.domain`、`tagid`↔`placement`、`floor_cpm_micros`/`currency`/尺寸；DSP endpoint 的 `callback_hosts`；人工/内部调用的创意白名单 upsert；pause/draft/active 快照状态 | 无 App/Bundle 映射和 app-ads.txt；无 ads.txt/sellers.json/schain；无广告主/行业/域名/Bundle 黑名单或 SIVT/IVT；无 seat 资质映射；初版无审核流（后由管理员创意审核状态流补齐，见第 6 节）；无 DCO；无第三方监测域名白名单（仅 callback host）；外部 DSP 无自助资产上传（白名单 `asset_ref` 指向 SSP 本地资产卷） |
| **4. 联调环境、Demo 与测试数据** | 本地 Compose 隔离服务；`ssp/scripts/filled-path.sh` 自动返回/重复/鉴权/账本断言；SSP metrics 与请求 id；两份中文手册、验收 checklist | 没有可按伙伴发放、与 demo 分开的 sandbox 账号/凭据；外部 partner 的自助读接口/控制台；无外部 SDK/Adapter（只有 HTTP），无版本兼容矩阵；无正式故障用例套件（超时、输标、拒审、宏单测作为固定 demo）；无日志/抓包导出给伙伴；未做压力测试 |
| **5. 结算、对账与运维 SLA** | 按**首次有效曝光**结算；UTC `occurred_at`；SSP payable、DSP spend、outbox、audit/reversal、quarantine；`/metrics` 与 `/readyz` | 无对外 SLA、P95/P99 目标、可用率/填充率告警阈值；无可共享的对账导出/查询入口；无差异容忍阈值、补账/争议流程；无正式告警路由与值班承诺；单机限流且无 `Retry-After`；没有做线上容量与稳定性验证 |

## 5. 建议的补齐次序

### P0：任何外部生产流量之前

1. **认证、授权、网络边界**：外部 DSP 需要每伙伴/seat 的凭据（API key 或 mTLS、签名 + Timestamp
   + Nonce、源 IP allowlist）；supply 端也需签名/防重放与凭据轮换的审计。定义可信入口如何保留
   `Host` 与清洗 `X-Forwarded-Proto`，并实测公网 URL 生成。
2. **流量治理**：每 endpoint 的跨实例 QPS 配额、429 的 `Retry-After`、过载保护与熔断、容量
   压测；当前 `rate_limit_per_second=0` 是关闭限流，DSP 端没有 QPS 配置。
3. **隐私与合规**：明确 TCF/GDPR、CCPA/USP、COPPA 的接受、透传、拒绝与审计字段；设备标识
   的策略。没有这些前不能接医疗、金融、儿童等受限流量。
4. **外部 DSP 素材与审核闭环**：提供受审核的上传/托管 API 与状态流，或明确只接受预置静态
   图片；不然外部 DSP 无法自助提供合法 display 创意。补审核记录、黑名单/IVT 和品牌安全
   流程（可以是人工），并对外承诺支持矩阵。
5. **对外 SLA 与观测**：约定可用率、延迟分位数、超时/填充率、对账窗口、差异阈值、争议流程、
   联系人。本轮先可用 `/metrics`，但不应把内部指标当 SLA。

### P1：小流量受控试点前

6. 决定是否修正 OpenRTB 偏差（多 imp、`seat`、`impid` 回显、细化 `nbr`）；至少把支持档位与
   偏差写成固定的外部合同并加回归用例。
7. 提供正式 sandbox 账号/凭据、限流与 mock 故障（超时/拒审/输标/宏替换）用例，以及可导出
   的联调日志；外部 SSP/DSP 的控制台或在现有管理 API 上封装最小权限运营流程。
8. 更新 `docs/design/API.md` 等旧文档或明确标记旧契约；把本轮手册纳入版本评审。
9. 若接 App/开放网络：再补 app-bundle 映射、Ads.txt / App-ads.txt / sellers.json / schain、
   IVT 与黑名单同步；若接端侧：再提供 SDK/Adapter 与兼容矩阵。

## 6. 本轮涉及的文件

- `docs/guides/external-supply-onboarding.md`：外部 SSP 接入手册（请求、响应、曝光、错误码、验收、边界）。
- `docs/guides/external-dsp-onboarding.md`：外部 DSP 接入手册（bidder、白名单、nurl/lurl/burl、验收、边界）。
- `docs/reviews/external-onboarding-readiness-2026-12-25.md`：本复核。
- `docs/README.md`：加入“对外接入（当前为沙箱能力）”入口。

未修改任何运行时代码、数据库 schema、Compose 配置或既有分析改动。本文的“通过”只对应
2026-12-25 的本机工作树与上述命令，不对未来提交或其他环境作保证。

## 7. P0 补齐进展（同日后续，代码已改）

初版是只读复核；随后“补 P0”已对代码与两份手册做了以下修改（仍不是完整 P0）：

| 项目 | 已实现 | 仍需注意 |
|---|---|---|
| Supply HMAC 签名 / 防重放 | `X-OpenAds-Timestamp` + `X-OpenAds-Nonce` + `X-OpenAds-Signature: v1=<hex>`；用该 endpoint 的 supply credential（SHA-256 前）作为 HMAC-SHA256 secret；canonical 见手册 3.1.1。`/openrtb2/auction` 与 `/internal/v1/supply/impressions` 都校验；`SSP_REQUIRE_SUPPLY_SIGNATURE` 默认 `true`，Compose 沙箱显式 `false` 以保留旧脚本；`SSP_REQUEST_SIGNATURE_TTL_SECONDS` 默认 300。配置 Valkey 时 nonce 用 `SET ssp:nonce:<endpoint>:<nonce> NX PX` 在副本间共享；Valkey 故障回落本进程。 | 无凭据轮换审计。 |
| 源 IP allowlist | `SSP_SUPPLY_ALLOWED_CIDRS`（逗号分隔 CIDR，或单个 IP）在两条 supply 入口强制校验，失败 403 `source_ip_not_allowed`。只取 `RemoteAddr`，不信任 `X-Forwarded-For`。 | 全局一份清单，不是每 endpoint；可信入口必须保留客户端源地址，不能先匹配了代理 IP。 |
| 对外 URL 边界 | `SSP_PUBLIC_BASE_URL` 非空时 render/click/impression URL 固定用它，不再看请求的 `Host` / `X-Forwarded-Proto`。 | 未设置时仍回退旧行为；生产必须显式设置并清洗入口头。 |
| 过载 / 限流响应 | `SSP_MAX_INFLIGHT_AUCTIONS`（默认 512）保护 `/openrtb2/auction`，满载 503 `overloaded`；429 与 503 均有 `Retry-After: 1`；per-DSP 熔断（默认 5 次失败、1000ms 冷却），熔断时该 endpoint 记失败并跳过询价。Supply/Client token bucket 与签名 nonce 在配置 Valkey 后跨 SSP 副本共享（`ssp:rate:*` / `ssp:nonce:*`，Lua 原子填充）。 | 并发保护与熔断仍是单实例状态；Valkey 不可达时回落本进程限流/去重；不保证公平配额，不是容量承诺。 |
| 隐私字段透传 | supply 请求的 `user`、`device`、`regs` 原样透传为 DSP 请求同名字段（保留字段类型）；DMP 匿名分段仍合并到 `user.data`，并在该 endpoint 配了 AudienceKey 时仅向它单独发送、不发通用广播。 | 仅透传，不解析/强制校验 consent、不做 IP 截断或标识脱敏；不改 DMP 行为，也未接 GPP/TCF 同意策略、品牌安全或 IVT。 |
| DSP 出站询价/回调 v1 签名 | 可选全局 `SSP_DSP_BID_SIGNING_SECRET`（询价 POST）和 `SSP_DSP_CALLBACK_SIGNING_SECRET`（nurl/lurl/burl）；至少 32 字符。与 Supply 共用的 canonical：`v1\nts\nnonce\nMETHOD\nlower(host)\npath?query\nhex(sha256(body))`，`v1=` + hex HMAC-SHA256；询价头 `X-OpenAds-Timestamp/Nonce/Signature` 随请求发送；通知重试每次重签新 nonce。测试断言 bid/notice/burl 三类请求均可被 `requestauth.Verify` 验证。 | 全局共享 secret，不是 per-partner/seat；本地未配置时不发签名头（兼容旧沙箱）；外部 DSP 自己到 ADX 的回连没有入站 key/源 IP 白名单。 |
| DSP endpoint 独立出站签名 | 迁移 `000007_ssp_dsp_signing_secret` 给 `dsp_endpoint` 加可写 `signing_secret`（32–256 字符）；create/update 支持 `signing_secret`，只写并仅返回 `signing_secret_configured`，空值沿用旧值，`clear_signing_secret:true` 清除。设置后该 endpoint 的 bid 询价和 nurl/lurl/burl 回调都优先用该密钥做 v1 签名，留空回退全局 `SSP_DSP_*_SIGNING_SECRET`。新增 auction 测试证明 endpoint secret 覆盖全局（询价 + 通知）、DTO 测试覆盖长度/清空互斥；docs/guides、docs/README、迁移清单已更新。已对本机 MariaDB 应用 000007 并实测：创建带 secret 的 draft 返回 `signing_secret_configured:true`、清空后 `false`、列表与响应都不回显明文；测试记录已清理。`make migration-check`、全量 `go test -count=1 ./ssp/...` 与 `go vet ./ssp/...` 通过。 | 仍是 endpoint 级密钥，不是 per-seat 身份；`/openrtb2/bid` 的入站 Seat/API key 鉴权在第 11 轮补齐（见下表）。密钥明文存 `ssp_db`，没有轮换审计/加密与 KMS；全局回退仍共享。 |
| 创意素材上传（管理员） | 新增 `POST /admin/v1/creative-assets`（admin token）：`multipart/form-data` 的 `file` 字段，PNG/JPEG ≤10 MiB、宽高 1–4096。SSP 用 `image.DecodeConfig` 和实际字节推导宽高、SHA-256、`asset_ref`，原子写入 content-addressed 资产卷；同字节幂等。无租户参数，租户取管理令牌对应 tenant。返回字段可直接填入现有创意白名单 upsert。`deployments/docker-compose.yml` 将 `dsp_assets` 卷对 SSP 改为 `rw`（原为 `ro`）。补 `render.Upload` 与 admin 路由测试，并在本机容器以 1x1 PNG 实测 201、未鉴权 401、文件落卷且 SHA 与响应一致。 | 仍无外部 DSP 自助上传凭据与审核后台/UI；WebP/MP4 上传不支持（审核状态流/审核记录已由下一行补齐）。 |
| 创意人工审核状态流与审计 | 迁移 `000008_ssp_creative_review` 给 whitelist 加 `review_state`（存量回填 approved，新/变更创意 pending），新增 `dsp_endpoint_creative_review` 审计表。admin：`POST /admin/v1/dsp-endpoints/{id}/creative-reviews/{creative_id}`（approve/reject，reviewer 必填、note ≤512），`GET .../creative-reviews[/{creative_id}]` 查历史；决策在同事务更新状态、写审计、bump version 并发布快照。`ActiveCreative` 只在 `status=active` 且 `review_state=approved`（空值仅兼容旧快照）时放行；DTO、handler、snapshot 测试覆盖 pending/rejected 不可竞价、审核路由与 input 归一化。已对本机 MariaDB 应用 000008（11 条存量 whitelist 回填 approved）；live probe：create/publish → upsert 后 `review_state=pending` → approve 后 approved → 同内容 upsert 仍 approved → 改 width 后重置 pending → reject 后 rejected → history 两条（rejected, approved）；清理后端点 3、whitelist 11、review 0，重启 `/readyz` 正常；`make migration-check`、全量 `go test -count=1 ./ssp/...`、`go vet ./ssp/...` 与文档本地链接检查通过。 | 仍是管理员 token 下的手工运营接口，无外部 DSP 自助上传凭据/审核 UI；无审核超时 SLA、双人复核或补充材料流程。 |
| 对外 SLA 与观测（草案） | 新增 auction engine 端到端延迟直方图 `open_ads_ssp_auction_duration_seconds_{bucket,sum,count}`（10/25/50/75/100/150/200/250/500ms）；`alerts.yml` 增加 P95/P99、DSP 超时率、填充率、快照过期 5 条告警，`promtool check rules` 22 条规则通过；新增 `docs/guides/external-sla-observability.md`，约定建议目标（可用率 99.9%、P95≤150ms、P99≤250ms）、PromQL、UTC 对账、0.1% 差异阈值和争议流程；docs 首页已加链接。 | 仍是内部目标与告警文件，不是已签合同；无值班/通知路由、未压测；无对外对账导出；没有 per-tenant/endpoint SLA 隔离。 |
| 出站竞赢/竞输通知持久化 | 迁移 `000009_ssp_notice_outbox` 建 `ssp_notice_outbox`（tenant+notice_id 幂等、attempt_count、next_attempt_at、last_http_status、last_error_class）。`noticeoutbox.Sender` 按 1min 租约 claim (FOR UPDATE SKIP LOCKED)、并行投递、2xx 标 delivered；仅 `replay_safe` 且（429/任意 5xx/网络错误/超时）重试，最多 8 次、1s 起指数退避；其余 4xx 或未声明 replay safe 的一次失败进入 failed。`finalizeAuction` 先同步 Enqueue（500ms 去取消上下文预算），失败才回退旧的内存 goroutine。新增 `open_ads_ssp_notice_outbox_{pending,oldest_pending_seconds,failed}` 与 2 条 alert 规则（stalled >30s、5m 内 failed 增加）。`filled-path.sh` 会自动 approve 新同步的 `review_state=pending` 创意后跑全链路；live：应用 000009 后 filled-path 通过，4 条 notice 入队后 delivered（attempt_count=1, HTTP 200），`open_ads_ssp_notices_sent_total=95`、outbox pending/failed=0。同步更新 `deployments/demo/seed.py`、`deployments/scripts/component-sandbox.py`、`deployments/scripts/shared-sandbox.py`，在本地 fixture 的 sync 后自动 approve pending，避免新审核门禁破坏原有回归。promtool 24 条通过，69 个文档本地链接无断链。 | at-least-once（同 NoticeID 可能重投）；无管理重放/清理接口，无 outbox retention 策略；告警只是仓库规则；仍不是已签 SLA。 |
| DSP endpoint 出站询价 QPS 配额 | 迁移 `000010_ssp_dsp_qps_limit` 给 `dsp_endpoint` 加 `qps_limit`（整数 ≥0，缺省 0=不限）；create/update/DTO/snapshot/admin 投影全链路。`auction.Engine` 与 HTTP server 共用 token bucket limiter（配置 Valkey 后走 `ssp:rate:` Lua 共享桶），在 `callBidder` 的熔断器之前 gate：配额耗尽时该 endpoint 在该请求中被跳过（rejection `dsp_qps_limited`），不发询价、不计 timeout/error、不触发熔断。新增 `open_ads_ssp_dsp_qps_limited_total`，不改变 `dsp_calls_total` 的超时率分母。DTO/snapshot/auction 测试覆盖负值拒绝与超额跳过；全量 `go test -count=1 ./ssp/...`、`go vet ./ssp/...`、`make migration-check` 通过。已对本机 MariaDB 应用 000010 并验证 live `/admin/v1/dsp-endpoints` 返回 `qps_limit` 字段（5 个现有 endpoint 均为 0）。 | 出站源 IP 白名单、削峰/采样与容量压测仍缺；QPS 超限只影响该次询价，不排 fair queue，不保证配额承诺。 |
| 回归测试 | 新增 Supply 签名/防重放/PublicBaseURL、隐私透传、DSP 熔断、Valkey 共享限流/nonce、DSP 出站签名、创意上传、auction 延迟直方图测试；`GOCACHE=/tmp/openads-gocache go test -count=1 ./ssp/...` 与 `go vet ./ssp/...` 通过。 | 默认 Go build cache 路径在本机权限受限，需要上述 `GOCACHE`。 |

| 外部 DSP 创意自助 API（第9轮） | 新增签字保护的 `/partner/v1/dsp-endpoints/{endpoint_id}/creative-assets`（raw PNG/JPEG body，≤10 MiB）与 `/partner/v1/dsp-endpoints/{endpoint_id}/creative-registry`（POST upsert / GET 查审核状态；不再经过 admin token）。用该 endpoint 的 `signing_secret` 做 v1 HMAC（时间戳/nonce/body hash）和独立的 partner nonce scope（`ssp:nonce:partner:<endpoint_id>:<nonce>`）；新/变更创意仍为 `pending`，只有管理员 `creative-reviews` 接口能 approve/reject。测试覆盖 `signature_required`、成功 201、重放 401、错 secret、nonce scope 隔离与路由；全量 `go test -count=1 ./ssp/...`、`go vet ./ssp/...` 通过。live probe：创建带 secret 的 draft endpoint → publish → 无签名 401 → 签名上传 201 → 同请求重放 401 `signature_replayed` → 登记后 `pending` → 管理员 approve → 签名 GET 看到 `approved`；临时 endpoint 及关联 whitelist/review/published 投影已清理，随后重建 snapshot 该 endpoint 返回 404。 | 仍无审核后台 UI、审核超时 SLA 或双人复核；partner API 无独立 QPS/操作审计；`signing_secret` 仍是 endpoint 级而非 per-seat，且未做轮换审计。 |
| 外部 DSP 伙伴 API 源 IP 白名单 / QPS（第10轮） | 迁移 `000011_ssp_dsp_partner_guard` 给 `dsp_endpoint` 加 `partner_qps_limit`（≥0，缺省 0）与 `partner_allowed_cidrs`（规范化 CIDR 列表，最多 64 条）；create/update/DTO/snapshot/admin 投影全链路。`/partner/v1` 在验签前按 `RemoteAddr`（不读 XFF）检查白名单，拒绝 403 `source_ip_not_allowed`；每个 endpoint 独立 token bucket（Valkey 配置后跨副本共享，key `partner-api:<id>`），超额 429 `partner_rate_limited` + `Retry-After: 1`。新增 DTO/snapshot/partner handler 测试；全量 `go test -count=1 ./ssp/...`、`go vet ./ssp/...`、`make migration-check` 通过，已对本机 MariaDB 应用 000011 并验证 live admin 投影。live probe：创建临时 endpoint → 发布 → 在 203.0.113.0/24 白名单下签名 GET 得到 403 `source_ip_not_allowed` → 改为 0.0.0.0/0 并发布 → 签名 GET 200 → 紧接第二个签名 GET 429 + `Retry-After: 1`；临时 endpoint、config outbox 与 published 投影已清理并 republish 重建 snapshot，随后该 endpoint 返回 404。 | 白名单仍按 endpoint，不是 per-seat；没有独立 partner 审计日志与凭据轮换审计；`/openrtb2/bid` 入站 Seat 鉴权在第 11 轮补齐（见下表）。 |
| DSP `/openrtb2/bid` 入站 Seat 鉴权（第11轮） | 把 v1 请求签名实现迁到共享 `identity/requestauth`，SSP 与 DSP 共用。DSP 新增 `DSP_INBOUND_SEATS`（`seat_id`、32–256 字符独立 `api_key`、可选 `allowed_cidrs`；拒绝重复 seat/密钥和非法 CIDR）与 `DSP_INBOUND_SIGNATURE_TTL_SECONDS`（默认 300s，1..3600），`ENVIRONMENT=production` 未配置 seat 时 `config.Load` 直接失败。`/openrtb2/bid` 在决策前校验 `X-OpenAds-Seat-ID` → 注册 seat → 可选来源 CIDR（`RemoteAddr`，不读 XFF）→ v1 HMAC 签名/时间窗 → 按 seat 的进程内 nonce 防重放；失败返回 401/403 与 `seat_required`、`unknown_seat`、`source_ip_not_allowed`、`signature_required`、`signature_expired`、`invalid_signature`、`signature_replayed`；有效响应 `seatbid[].seat` 回显认证 seat。新增 config/http 测试覆盖上述路径；全量 SSP/DSP `go test -count=1 ./...` 与 `go vet ./...` 通过，文档见 [DSP 入站 Seat 鉴权](../guides/dsp-inbound-seat-auth.md)。另起带 `DSP_INBOUND_SEATS` 的临时 DSP 容器做 live probe：缺 seat、未知 seat、错签名、同 nonce 重放均 401，正确签名 200 且 `nbr:2`（无匹配 line item）。 | nonce 是单进程内存状态，重启丢失且多副本不共享；seat 凭据只来自环境变量，无管理 API、轮换审计、KMS 托管或每 seat QPS/指标；CIDR 与 seat 隔离只有 httptest 覆盖。 |
| 创意审核后台 UI 与审核时限（第12轮） | Console 的 SSP 新增「创意审核」页面：用既有 admin 凭据加载各 DSP endpoint 的白名单与 `GET .../creative-reviews`，按待审优先排序展示 `review_state`、素材 ref/尺寸/MIME、落地页域名、版本，并可打开审核对话框填写审核人（必填）与备注后批准/拒绝（`POST .../creative-reviews/{creative_id}`）。创建/更新创意后仍回到 `pending`，只有人工批准且 `status=active` 才能竞价；每次决策继续写不可变 `dsp_endpoint_creative_review` 记录。文档新增审核运营目标（工作时间 4h 内首次处理、拒绝须写原因、超时人工升级），明确它不是合同 SLA。`npx tsc --noEmit`、`npm test`（36 项）、`npm run build` 通过。 | 仍无外部 DSP 独立审核后台、双人复核、审核超时通知/工单或可承诺的审核 SLA；没有浏览器 E2E 自动化覆盖该页面。 |

**仍未完成的上线前事项**：没有已签的正式 SLA/告警通知路由与值班联系人，也没有 production 级容量压测；这些需要商务/运营确认，不能由仓库单方面承诺。第12轮补了 Console 创意审核后台 UI 与审核运营时限，并补充了文档。第9轮已补外部 DSP 签名自助创意上传、登记与审核状态查询并 live 验证；出站通知持久化重试与 outbox 告警、管理员创意上传与人工审核状态流、per-endpoint 出站 QPS 配额也已补齐；第10轮又给 `/partner/v1` 补了 endpoint 级源 IP 白名单与 QPS 门禁并 live 验证；第11轮给 DSP `/openrtb2/bid` 补了 per-seat HMAC 入站鉴权、可选来源 CIDR、nonce 防重放与 seat 回显。但手册“已知边界”仍保留这些缺口，不能当作外部生产承诺。
