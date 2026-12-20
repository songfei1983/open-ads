# 效果计量与 Web 接入实施记录

2026-12-14 · 基线 [能力核查](ad-platform-capability-review-2026-12-14.md) · 分支 `codex/measurement-web-tag`

## 从一条曝光追到报表

```mermaid
flowchart TD
    A["SSP 有效曝光"] -->|来源键| B["DSP 计费消耗"]
    A -->|impression_key| C["SSP 点击"]
    C -->|click_ref| D["DSP 订单最新版本"]
    B --> E["按活动、币种和曝光日汇总"]
    D -->|核对时间窗与广告主| E
    E --> F["ClickHouse 本地日汇总"]
    G["独立的合成订单 CSV"] -.90 天贡献.-> F
    F --> H["生成快照，刷新效果看板"]
```

[聚合 SQL](../../deployments/demo/performance.sql) 和 [本地同步](../../deployments/demo/analytics.py) 都在投放请求之外运行。先看指标分母，再解释结果。以金额表示的比值先将微单位换为主币单位。

| 指标 | 本地计算方法 | 容易误读的地方 |
|---|---|---|
| CTR | 点击数 ÷ 计费曝光数 | 重复点击不会重复计入 |
| CVR | 有转化的成熟点击数 ÷ 成熟点击数 | 观察满 7 天才进入分母，同一点击多笔购买只算一次转化 |
| eCPM | 花费 × 1,000 ÷ 计费曝光数 | 单位为每千次曝光的实际花费 |
| CPC | 花费 ÷ 点击数 | 属于效果指标，当前系统仍按曝光扣费 |
| CPA | 花费 ÷ 归因购买数 | 同一点击可有多笔购买 |
| ROAS | 归因净收入 ÷ 花费 | 订单以最新版本扣减退款，不代表利润 |
| 90 天贡献 | 成熟客户的净收入减可变成本，再除以成熟客户数 | 独立的完整历史订单输入，不能用当天曝光推算 |

购买须在点击后 7 天内，含起点、不含终点。CVR 只看成熟点击，收入和购买数可包含观察期内已到达的订单。无分母时显示空值。快照使用 `0640` 权限，已有 Linux 容器的组设置见[本地开发](../guides/local-development.md)。

## P1.1 点击

SSP 发放带随机 128 位引用与展示位序号的加密点击令牌。GET 通过校验后按租户和曝光事件键写入 ssp_click，允许先点击后曝光。重复请求取第一次引用，回传到落地页的 oa_click 参数。HEAD 与旧令牌只跳转。存储预算 50 ms，失败时继续跳转并增加 open_ads_ssp_click_failures_total。统计只关联同租户有效曝光，点击本身不写任何财务表。此处统计有效令牌的去重 GET，尚未做机器人或预抓取识别。

已有开发库先应用 SSP 000005 正向迁移。新卷使用 Compose 自动初始化。回退先切旧程序，保留事实表，勿在有数据时执行 down。外部落地页若使用完整 URL 签名，接入前须验证增加参数的兼容性。

实测通过 `make migration-check`、SSP 模块 `go test -race ./...`（设置 SSP_MARIADB_TEST_DSN）。覆盖点击重放、同曝光不同引用、点击先到、非计费、写入失败及 HEAD。测试租户随机创建并清理。

## P2.1 媒体 Tag

在 SSP 广告位页为已发布的站点广告位选择「获取 Tag」，设置浏览器可访问的 SSP 来源，复制代码。媒体页的实际域名必须匹配 DSP 定向，来源须在 SSP 允许列表。默认匿名，未提供身份或同意凭据。媒体页面需允许从该来源加载脚本、发起请求并嵌入 iframe。若禁用内联样式，将占位尺寸移至站点样式表。线上使用 HTTPS，不应将开发机地址放入线上页面。

公共 ES 模块支持跨域加载，竞价接口继续按广告位检查来源。每个容器只发起一次请求，距视口 200 px 开始加载，移除节点时取消请求并销毁 iframe。SPA 更换广告位时替换整个容器。无填充保留预占空间，读取 data-openads-status 判断结果。rendered 不代表可见曝光。

本地已有 make demo 数据时运行 `cd console && node tests/demo-tag.mjs`。会产生两笔合成曝光，在临时 Chromium 中模拟 publisher.test 页面并仅为该来源授予本地网络访问权限，不跟随外部落地页。实测首屏与滚动各一次请求，两笔曝光成功，重复点击同一引用，移除节点后 iframe 释放。MariaDB 查询确认点击关联 SSP 曝光及 DSP billable 事件。页面性能预算需在固定环境另行对照测量。

## P1.2 广告主购买与退款回传

DSP 新增 `POST /advertiser/v1/conversions`。先应用 DSP 000008 正向迁移。Compose 中为 DSP 设置单个广告主的 `DSP_CONVERSION_ADVERTISER_ID`（32 位小写十六进制）和独立的 `DSP_CONVERSION_SECRET_HEX`（32 个随机字节编码为 64 位十六进制），重新创建 DSP 容器后生效。两者均留空时路由返回 404。密钥只交给广告主服务端，不能放进 Tag 或浏览器。停用时清除两项配置并重建 DSP，保留历史数据。

请求体为不超过 4096 字节的 JSON。示例字段值仅用于说明格式。

```json
{
  "order_key": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "version": 2,
  "click_ref": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
  "purchased_at": "2026-12-14T04:00:00Z",
  "currency": "USD",
  "gross_micros": 23000000,
  "refunded_micros": 2000000
}
```

- order_key 使用广告主服务端生成的稳定随机订单键或订单号的带密钥摘要，不发送原始订单号或客户身份。click_ref 取落地页 oa_click。购买时间使用 RFC3339，最多微秒精度。
- 每个版本发送完整快照。购买原价固定，后续退款增加版本号并回传累计已退款微单位。不同版本允许乱序，但退款累计值必须单调且不超过原价。全额退款时净收入为零，购买动作仍保留。
- X-OpenAds-Time 为 Unix 秒，允许前后 300 秒。X-OpenAds-Signature 为 HMAC-SHA256 结果的十六进制，使用解码后的密钥。签名内容依次为 POST、路径、租户 ID、广告主 ID、时间戳、原始请求体，各项以一个 LF 分隔，不额外追加换行。ID 均不带连字符且小写。
- 202 表示新版本已入库，200 表示重复，400 表示字段无效，401 表示签名或时间不符，409 表示冲突，413 表示请求体过大，503 表示暂时不可写。重试应保留订单键与版本并重新签名。接收成功仅说明收到事实，归因以报表为准。
- 已用 MariaDB 和 HTTP 测试处理器验证逆序、去重、冲突、超额退款、签名与时间窗。广告主配置为单租户单广告主，尚无在线密钥轮换和多广告主密钥管理。只在隔离开发环境试用。

## P1.3 本地效果报表

`make demo-report` 在本地 Compose 的 MariaDB 中执行 [只读 SQL](../../deployments/demo/performance.sql)。使用容器内管理员连接进行离线跨库查询，未扩大线上服务账号权限。只适用于小规模沙箱，避免在压测过程中运行。按租户、广告主、活动、币种展示全部已匹配计费曝光，金额列使用微单位，成本指标使用货币单位，CTR、CVR、ROAS 为比值。

以广告主提交的单个点击引用匹配曝光，要求同租户、同广告主、同币种，购买时间在点击后 7 天内，不含第 7 天端点。按订单取最高版本，先按曝光聚合再关联花费。未匹配订单保留在接收表，不计入报表。CVR 分母仅取满 7 天的点击，CPA 和 ROAS 含未成熟订单，后续可能变化。当前依赖广告主传递最后点击，未实现跨设备归因或服务端多触点裁决。

`python3 -B deployments/demo/test_performance.py` 使用连接级临时表，验证 10,000 次曝光、200 点击、10 笔订单、42 USD 花费、退款后 210 USD 收入。实测 CTR 2%、CVR 5%、eCPM 4.20、CPC 0.21、CPA 4.20、ROAS 5 倍。额外订单未重复计算花费。超窗、错币种、跨广告主和跨租户均被排除。实际 demo 库另测得 8 笔曝光和 1 次去重点击，没有真实订单。这两组结果不可混用。

## 发布前尚需验证

- P0 未复跑当前版本的 10 / 30 分钟压测，既有 I9 数字不能视为本分支性能。
- P1 尚缺按日分组、未归因原因、可视化报表、90 天贡献 LTV 和独立分析库的增量同步。合成样本不证明真实收益提升。
- P2 已验证基本接入与滚动懒加载，尚缺 30 次冷加载性能对照和移动设备覆盖。
- 本轮控制台逻辑测试 13 项、浏览器回归 32 项均通过。DSP 和 SSP 各自的 Go 竞态测试通过，CI 增加转化与报表测试，远端尚未执行。

## P1.4 本地效果看板与 ClickHouse 增量写入

2026-12-14 更新。上文“发布前尚需验证”中的可视化、按日汇总、90 天贡献 LTV 已有本地版本。上线前仍需验证独立任务调度、源端增量采集、授权、保留期限、未归因原因与并发容量。

1. 新建的空白 Compose 实例执行 `make demo` 时生成首份快照。已有 P1 数据的实例直接运行 `make analytics`，不要重置数据。依赖 Python 3、Docker Compose、Unix 文件锁和已迁移的本地数据库。
2. 在 [DSP](http://127.0.0.1:8083/dsp.html) 或账本点击 [投放效果](http://127.0.0.1:8083/performance.html)。选择活动和币种，查看曝光日趋势、CTR、点击后成熟 CVR、eCPM、CPC、CPA 和 ROAS。实际投放与合成 LTV 独立展示。零分母显示横线，快照读取失败隐藏旧数据。
3. 每次更新先执行 `make analytics`，再点击「重新读取快照」。页面按钮只读取最新文件，不触发数据库查询。更新失败时旧文件保留，注意页面 UTC 时间。没有后台轮询。

[同步程序](../../deployments/demo/analytics.py)使用 [报表 SQL](../../deployments/demo/performance.sql) 全量重算默认开发租户的投放汇总。日期按曝光发生日 UTC 计算，点击和订单回填原曝光日。跨天 CTR、CVR 和成本按总分子和总分母重算。已匹配账务口径和单点击归因限制同 P1.3。

ClickHouse 中 `ads_local.daily` 使用 ReplacingMergeTree。按数据类型、广告主、活动、币种、日期比对，变更写新版本，消失的行写删除标记。FINAL 查询过滤删除项，回读与目标核对一致才原子发布 JSON。源端仍扫描历史数据，适合小规模沙箱，未提供生产 CDC 或跨主机并发写入。共用开发 ClickHouse 实例，和 DMP 使用不同数据库。

仅限单租户本地展示。聚合文件 `console/web/local-performance.json` 可被控制台访问者读取，不带客户键、订单键或数据库凭据，不提交 Git、不进入 Docker 构建上下文。不要对公网开放该目录。回退可停止运行同步程序并移除本地生成的 JSON，账务表不受影响。

## P1.5 90 天贡献 LTV

选择「demo · LTV 合成订单 · USD」查看独立样本。10 名客户各首购 20 USD、复购 12 USD、累计退款 2 USD、两笔可变成本合计 10 USD，最终每人贡献 20 USD。样本不写入 DSP 回传、消耗或 SSP 应付表。

导入自有合成测试样本时，将完整历史 CSV 放在仓库和 Web 根目录之外，运行 `python3 -B deployments/demo/analytics.py --orders /绝对路径/orders.csv`。严格按下列列名与顺序提供 UTF-8 文件。

```csv
advertiser,campaign,currency,customer_key,order_key,purchased_at,gross_micros,refund_micros,cost_micros
```

- 广告主和活动 ID 为 32 位小写十六进制，币种为三个大写字母。客户键、订单键为 64 位小写十六进制合成标识。时间必须带时区。原价、累计退款和可变成本均为非负整数微单位，原价须大于零。提供订单最终状态，完全重复的行去重，同一广告主的同一订单键内容冲突则拒绝整批。
- 按广告主、币种和客户键分别找首次购买，以首购活动和首购日分组。将首购起 90 天内（不含第 90 天边界）的首购、跨活动复购净收入减成本，除以已成熟客户数。观察不足者只计人数。数据不全会把首次观测误作首次购买，因此必须提供全历史和同一时点的退款状态。
- 该输入独立于签名转化回传。客户级数据只在本地进程内计算，仅汇总写入 ClickHouse。提供 CSV 会替换本地导入汇总，后续不提供 CSV 时旧导入汇总留在 ClickHouse，但不显示在新快照。测试样例始终独立提供。

### 复验记录

- `python3 -B deployments/demo/test_performance.py` 通过万次曝光 MariaDB 临时表核算。
- `OPENADS_TEST_CLICKHOUSE=1 python3 -B deployments/demo/test_analytics.py` 通过 4 项，覆盖复购、退款、重复、冲突、币种、90 天边界、未成熟和 ClickHouse 变更重放。连续执行同步，第二次新增 0 行。
- Console Go 竞态测试通过，Node 逻辑测试 13 项、Playwright 回归 33 项通过。1280 px 和 390 px 宽度无横向溢出。实测从 DSP 进入样例，10 名成熟客户，LTV 20 USD。实际沙箱共 8 次曝光、1 次去重点击、花费 0.0336 USD，没有已归因购买。

## P2.2 桌面页面性能对照

运行 `cd console && node tests/tag-performance.mjs`。每次使用新的 Chromium 浏览上下文，在同一进程交替测试有无 Tag 两个页面，各 30 次。固定 1280×800 视口，应用真实模块和仓库广告素材，拦截网络并固定投放响应，避免新增账务。每个带 Tag 的样本检查图片解码及请求次数。浏览器为 Chromium 156.0.8078.4。

| P75 | 无 Tag | 带 Tag | 增量 | 建议预算 |
|---|---:|---:|---:|---:|
| LCP | 20 ms | 20 ms | 0 ms | 200 ms |
| CLS | 0 | 0 | 0 | 0.02 |
| 单次交互 Event Timing | 40 ms | 40 ms | 0 ms | 50 ms |

[原始样本与结果](results/tag-performance-2026-12-14.json)。指标为顶层页面的短时实验；无事件超过 16 ms 报告门槛时以 16 ms 计。此处单次交互不是整次访问的 INP，不覆盖 iframe 内部性能、移动设备、真实网络和广告竞价耗时。
