# 从广告请求到对账，按现象排查

[文档首页](../README.md) · [本地启动](local-development.md) · [接口契约](../design/API.md) · [监控](../../deployments/observability/README.md)

先用 [Portal 的连接 API 模式](http://127.0.0.1:8083/?mode=live) 选一条已发布广告位，记下测试时间、请求 ID、HTTP 状态和返回的 `status`。模拟模式不产生真实沙箱账务。以下检查按开发 Compose 默认端口编写，仅使用合成数据。

## 第一步，区分连接失败和无填充

```mermaid
flowchart TD
    A["发送一次广告请求"] --> B{"能读到 HTTP 响应吗？"}
    B -->|否| C["检查 SSP 端口和浏览器预检"]
    B -->|是| D{"HTTP 200？"}
    D -->|否| E["按错误码定位配置或限流"]
    D -->|是| F{"读取 status"}
    F -->|no_fill| G["检查策略与候选"]
    F -->|filled| H["查看渲染和曝光"]
```

先在仓库根目录确认容器和就绪状态。

```sh
docker compose -f deployments/docker-compose.yml ps
for port in 8080 8081 8082 8083; do
  printf '%s ' "$port"
  curl -fsS --max-time 3 "http://127.0.0.1:$port/readyz" || echo "未就绪"
  echo
done
```

浏览器中分别看 `OPTIONS` 和 `POST /sdk/v1/ad-requests`。命令行健康检查通过只能说明端口可达。SSP 优先校验浏览器的 `Origin`，请求体 `page.origin` 不能覆盖它。`localhost` 和 `127.0.0.1` 是不同的主机，协议与端口也要匹配。不要通过关闭来源校验解决连接失败。

| 观察到的响应 | 先检查什么 |
|---|---|
| 400 `invalid_request` | ID、宽高和请求结构。提交尺寸必须等于广告位尺寸 |
| 403 `origin_not_allowed` | [SSP 广告位](http://127.0.0.1:8083/ssp.html#placements) 的来源白名单与实际浏览器来源 |
| 404 `placement_not_found` | 当前生效版本中是否有该广告位。草稿、未发布或已停用的广告位不可用 |
| 429 `rate_limited` | 同一广告位流量、自动刷新或重复绑定 |
| 503 `config_unavailable` | SSP 有没有已加载的配置快照。刚发布时先检查同步进度 |
| 200 `no_fill` | 读 `diagnostics.outcome`，进入下一步。不要反复重发 |

[状态码来源](../../ssp/internal/ssp/adapter/http/server.go) · [Portal 自动选择规则](../../console/web/app.js)

## 第二步，找出为什么没有广告

1. **建立对照。** 空白开发库可先执行 `make demo`。01 和 02 应填充。03 的底价为 9 USD CPM，超过 4.20 的出价。04 的广告位尺寸合法，但没有 320×50 的匹配投放单元。05 为草稿。已有业务数据时保留原库，核查已发布配置。
2. **看拍卖前的结果。** `audience_unavailable` 表示本次请求已发起受众解析但失败。检查 DMP 就绪和授权。匿名演示跳过受众解析。`token_error` 应检查 SSP 凭据生成和素材配置，不打印令牌。
3. **检查候选。** 确认 DSP 端点、投放单元、活动、排期、页面域名、尺寸、币种和素材均匹配，素材注册信息已同步到 SSP。配置了包含或排除规则时需要可信标签。一个 DSP 的 `nbr` 只能说明该端点没有出价。
4. **检查可分配额度。** 查看 [预算与租约](http://127.0.0.1:8083/dsp.html#budgets) 的已消耗、已授予、待回收和最早回收时间。开发进程反复重启会留下仍在宽限期内的租约。等待正常回收，切勿手工改余额或清空 Valkey。参见[真实案例](../reviews/p3-delivery.md#p34-开发环境无填充调查)。

## 第三步，已填充但看不到账务

```mermaid
flowchart TD
    A["filled"] --> B{"素材加载且曝光已确认？"}
    B -->|否| C["检查 iframe、素材响应和凭据有效期"]
    B -->|是| D["按同一来源事件核对应付"]
    D --> E{"计费 Outbox 状态"}
    E -->|pending / sending| F["看最老待发、尝试次数和回调错误"]
    E -->|quarantined / rejected| G["保留记录，按运维手册核查"]
    E -->|delivered| H["核对 DSP 消耗、币种和金额"]
```

| 顺序 | 在哪里查 | 判断方式 |
|---|---|---|
| 1 | 开发者工具的 `impressions` | 首次 202，重复 200 不应新增账务。`viewability` 与点击不触发扣费 |
| 2 | [SSP 应付](http://127.0.0.1:8083/ledger.html?view=payable) | 演示 4.20 USD CPM × 1 次曝光 ÷ 1,000 = 0.0042 USD，即 4,200 微美元 |
| 3 | [计费 Outbox](http://127.0.0.1:8083/ledger.html?view=outbox) | 对照 [领取状态机](../design/LLD.md#计费-outbox-状态机)，确认重试或隔离原因 |
| 4 | [DSP 消耗](http://127.0.0.1:8083/ledger.html?view=spend) | 排空后按相同来源事件和币种核对。UI 筛选仅覆盖当前返回的数据 |
| 5 | [效果看板](http://127.0.0.1:8083/performance.html) | `batch` 每 5 分钟刷新快照；也可运行 `make analytics` 后重新读取。以快照生成时间为准 |

如果客户端超时而账本已有记录，先按同一事件核实重放结果，避免重复补账。两侧金额相等也要核对请求接受数、隔离数和未处理通知。只有具备相应权限的操作人员才能按[值班手册](../plan/iteration-7/operations.md)处理隔离和冲正。排查材料不要包含原始令牌、签名 URL、订单或用户标识。
