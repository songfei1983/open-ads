# DSP 入站 Seat 鉴权（`POST /openrtb2/bid`）

本文面向**向本仓库内置 DSP 的 `POST /openrtb2/bid` 发询价的 SSP**，以及部署 DSP 的运维。它补充
[外部 DSP 接入手册](external-dsp-onboarding.md) 中“SSP 对 DSP 的回连”这一方向：外部 DSP 主动调用
`/partner/v1/...` 是另一套 endpoint 级 `signing_secret`，与这里的 seat 凭据无关。

## 启用

| 配置 | 说明 |
|---|---|
| `DSP_INBOUND_SEATS` | JSON 数组；留空时保持沙箱旧行为（不鉴权，响应 seat 为 `dsp-seat-acme`）。`ENVIRONMENT=production` 时留空会让 DSP 启动配置加载失败 |
| `DSP_INBOUND_SIGNATURE_TTL_SECONDS` | 签名时间窗与 nonce 保留秒数，默认 `300`，允许 `1..3600` |

`DSP_INBOUND_SEATS` 的每个元素：`seat_id`（1–64 字符，`[A-Za-z0-9._-]`，不能重复）、
`api_key`（32–256 个非空白可打印字符，不能与其它 seat 相同）、可选 `allowed_cidrs`
（CIDR 或单个 IP；单 IP 会规范化为 `/32` 或 `/128`，重复项合并）。示例：

```bash
export DSP_INBOUND_SEATS='[
  {"seat_id":"ssp-a","api_key":"<至少32字符的随机密钥>","allowed_cidrs":["203.0.113.0/24","198.51.100.7"]},
  {"seat_id":"ssp-b","api_key":"<另一个32字符以上的随机密钥>"}
]'
```

`api_key` 同时是 HMAC secret；生产中请用 secret manager 注入进程环境变量。DSP 只在内存中保存配置，
不会通过 `/openrtb2/bid` 或回调返回它。

## 请求契约

请求必须带四个头：

- `X-OpenAds-Seat-ID`：上面注册的 `seat_id`。
- `X-OpenAds-Timestamp`、`X-OpenAds-Nonce`、`X-OpenAds-Signature`：OpenAds v1 签名，算法见
  [外部 DSP 接入手册](external-dsp-onboarding.md) 的“询价签名（v1，生产必须开启）”一节。

canonical 串为
`v1\ntimestamp\nnonce\nMETHOD\nlowercase(host)\npath?query\nhex(sha256(原始 body 字节))`，
签名值形如 `v1=<hex HMAC-SHA256>`；nonce 长度 16–128，字符 `[A-Za-z0-9._-]`。签名校验使用该
`seat_id` 自己的 `api_key`，所以 seat 之间不能复用密钥。`X-OpenAds-Seat-ID` 不在 canonical 串里；
不同 seat 必须使用不同密钥，不要通过改写该头把请求换到另一个 seat。

**校验顺序与错误码**（错误体形如 `{"code":"...","message":"...","request_id":"..."}`）：

| HTTP | `code` | 触发条件 |
|---|---|---|
| 401 | `seat_required` | 配置了 seat 而请求无 `X-OpenAds-Seat-ID` |
| 401 | `unknown_seat` | Seat ID 未注册 |
| 403 | `source_ip_not_allowed` | 来源不在该 seat 的 `allowed_cidrs`（空列表=不限制） |
| 401 | `signature_required` | 有合法 seat，但三个签名头都没有 |
| 401 | `signature_expired` | 时间戳超出 `DSP_INBOUND_SIGNATURE_TTL_SECONDS` |
| 401 | `invalid_signature` | 签名错误、只给了一部分头、缺字段或 nonce 格式非法 |
| 401 | `signature_replayed` | nonce 在窗口内已经在该 seat 使用过 |

`allowed_cidrs` 只检查 TCP 对端地址（`RemoteAddr`），**不读 `X-Forwarded-For`**；若 DSP 放在代理后，
代理必须保留真实来源，否则不要使用该开关。

## 通过校验之后

- 竞价为有效出价时，响应的 `seatbid[].seat` 回显认证通过的 `seat_id`；无填充仍只有 `id` 和 `nbr`。
- nonce 去重按 seat 隔离、在同一 DSP 进程内进行，保留到签名窗口结束。**多副本间不共享**，进程重启后
  也会重置；多副本生产部署前需要上游固定实例或在网关层补共享去重。
- 没有合法 seat 的请求不会进入决策器，也不会产生预算预占。未配置 `DSP_INBOUND_SEATS` 的沙箱
  行为与旧版完全一致。
- 该能力只覆盖 `/openrtb2/bid`；`/admin/v1/` 仍用 `DSP_ADMIN_TOKEN`，SSP 的 `/partner/v1/...`
  仍用 endpoint `signing_secret`。seat 凭据没有管理 API、轮换审计、KMS 托管或每 seat QPS 指标。

## 相关测试

```bash
cd dsp
GOCACHE=/tmp/openads-gocache go test ./internal/dsp/config ./internal/dsp/adapter/http
GOCACHE=/tmp/openads-gocache go test ./...
```

测试覆盖：配置 JSON 校验（重复 seat/secret、非法 CIDR、TTL、生产环境强制 seat）、缺 seat、
未知 seat、缺签名、错误密钥、篡改 body、过期时间戳、同 nonce 重放、seat 隔离、来源 CIDR
允许/拒绝及 `seatbid[].seat` 回显。
