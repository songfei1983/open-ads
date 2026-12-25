# 外部 SSP / DSP 接入就绪度复核

日期：2026-12-25（Asia/Tokyo）　代码：当前分支 `eb11f51` + 工作树已有改动　结论：**沙箱闭环通过；对外正式接入未就绪**

本次只做盘点、实测和文档，不改业务代码。对象是当前本机 Compose 环境（SSP `:8080`、DSP `:8081`），
不覆盖公网、生产入口或第三方系统。数值与实际链路证据均来自当前实现和本轮实测；时间统一写成 UTC。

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
| **3. 实体映射与准入** | `property.external_id`↔`site.domain`、`tagid`↔`placement`、`floor_cpm_micros`/`currency`/尺寸；DSP endpoint 的 `callback_hosts`；人工/内部调用的创意白名单 upsert；pause/draft/active 快照状态 | 无 App/Bundle 映射和 app-ads.txt；无 ads.txt/sellers.json/schain；无广告主/行业/域名/Bundle 黑名单或 SIVT/IVT；无 seat 资质映射；没有真正的创意审核工作流（只有校验+白名单登记）；无 DCO；无第三方监测域名白名单（仅 callback host）；外部 DSP 无自助资产上传（白名单 `asset_ref` 指向 SSP 本地资产卷） |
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
