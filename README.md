<picture>
  <source media="(max-width: 600px)" srcset="docs/assets/readme-hero-mobile.svg">
  <img src="docs/assets/readme-hero.svg" alt="open-ads — From bid to balance. 连接 SSP、DSP 与 DMP 的广告投放 Sandbox。" width="1280">
</picture>

<h1 align="center">让每一次投放，<br>都有迹可循。</h1>

<p align="center">
  用 Go 构建的广告投放 Sandbox。<br>
  连接供给、竞价、受众与账务，验证从广告请求到曝光结算的完整链路。
</p>

<p align="center">
  <a href="https://github.com/songfei1983/open-ads/actions/workflows/go.yml"><img src="https://github.com/songfei1983/open-ads/actions/workflows/go.yml/badge.svg?branch=main" alt="主线 CI 状态"></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.27.5-f5a623?labelColor=35312b" alt="Go 1.27.5"></a>
  <a href="docs/design/README.md"><img src="https://img.shields.io/badge/OpenRTB-2.6-f5a623?labelColor=35312b" alt="OpenRTB 2.6"></a>
</p>

<p align="center">
  <a href="docs/README.md">图解与文档</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#系统能力">系统能力</a> ·
  <a href="#对外接入">对外接入</a> ·
  <a href="#当前验收">当前验收</a> ·
  <a href="#文档导航">文档导航</a>
</p>

## 快速开始

准备好 Docker 和 Docker Compose，克隆仓库并启动全部服务：

```sh
git clone https://github.com/songfei1983/open-ads.git
cd open-ads
OPENADS_SNAPSHOT_GID=$(id -g) docker compose -f deployments/docker-compose.yml up -d --build
```

打开 **[Sandbox 控制台 →](http://127.0.0.1:8083)**，进入 SSP、DSP 或 DMP 管理界面。

### 用真实广告试跑

首次使用空白开发库时，在仓库根目录运行 `make demo`。需要 Docker Compose、Python 3 和 curl。命令会启动本地服务，检查已有配置，上传两张图片，导入 [demo-seed.sql](deployments/demo/demo-seed.sql)，再通过服务 API 发布配置、同步素材、导入受众并验证计费。已有业务配置时会停止，不会清库。种子包含展示广告案例和已发布的视频位及 DSP VAST 素材。视频位通过真实 DSP 竞价返回 VAST，播放开始后记录曝光。

进入 **[连接 API →](http://127.0.0.1:8083/?mode=live)**，选择投放示例，点击「发送广告请求」。默认网站为 `https://publisher.test`，两种素材的出价均为 4.20 USD CPM。

| 广告位 | 尺寸 | 预期结果 |
| --- | --- | --- |
| demo 01 / 02 | 728×90 / 300×250 | 底价 1 USD，展示横幅或矩形素材 |
| demo 03 | 728×90 | 底价 9 USD，高于出价，返回 `no_fill` |
| demo 04 | 320×50 | 没有匹配该尺寸的投放单元，返回 `no_fill` |
| demo 05 | 728×90 | [广告位管理](http://127.0.0.1:8083/ssp.html#placements) 中的草稿，不出现在已发布列表 |

一次有效曝光计入 4,200 微美元。安装时会产生两笔曝光并重放，检查 [SSP 应付](http://127.0.0.1:8083/ledger.html?view=payable)、[通知送达](http://127.0.0.1:8083/ledger.html?view=outbox) 和 [DSP 消耗](http://127.0.0.1:8083/ledger.html?view=spend)。浏览器再次展示会产生新的演示账务。另有一条手工构造的已拒绝迟到通知，不参与结算。

[DMP 快照](http://127.0.0.1:8083/dmp.html#snapshots) 包含两名合成读者，其中一名已撤回。广告位采用匿名投放，不依赖受众匹配。演示名称以 `demo` 开头，二进制主键和事件引用保留协议格式。没有名称列的 DSP 资源由控制台按固定 ID 显示别名。SQL 只负责关系库配置，完整试跑请使用 `make demo`。

本机单独运行 Go 服务、查看端口和执行投放冒烟，见 [本地开发指南](docs/guides/local-development.md)。

> 本仓库面向隔离 Sandbox 与合成测试数据。Compose 中的示例凭据、演示账务与本机验收结果均限定于这一范围。

### 测试媒体接入与效果计量

在 [SSP 广告位](http://127.0.0.1:8083/ssp.html#placements) 选择「获取 Tag」，把嵌入代码放到允许的媒体站点。使用 demo 数据可运行 `cd console && node tests/demo-tag.mjs`，测试前需安装 Playwright 及 Chromium。脚本会产生合成曝光和点击，不会访问外部落地页。

在仓库根目录运行 `make demo-report` 查看本地活动的 CTR、eCPM、CPC 和转化指标。订单回传默认关闭，未成熟的 CVR 显示 NULL。已有开发库需按顺序应用 SSP 000005、000006 和 DSP 000008、000009 迁移。详见[接口、验收结果及限制](docs/reviews/measurement-web-tag-progress.md)。

### 查看投放效果

Compose 的 `batch` 服务在依赖的 MariaDB、ClickHouse、Valkey 健康后先刷新一次投放汇总，之后由 cron 每 5 分钟刷新；也可以随时运行 `make analytics` 手动刷新。打开 [投放效果看板](http://127.0.0.1:8083/performance.html)，页面按活动和币种展示每日曝光、点击、花费与归因结果。新投放后等待下一轮刷新，或运行命令后点击「重新读取快照」。`batch` 的轮次不会重叠（容器内文件锁加 Valkey 锁），刷新失败时保留上一份完整快照；用 `docker compose -f deployments/docker-compose.yml logs -f batch` 查看批次日志。

本地快照以 `0640` 原子替换；`batch` 按 `OPENADS_SNAPSHOT_GID`（默认 `10004`）设置快照的读取组，与 Console 的 `group_add` 对应。`make demo` 和 `make infra-up` 默认将当前用户的主组加入开发版 Console，并同时传给 `batch`。已有 Linux 环境若看不到快照，用上方启动命令更新容器，再核对两边使用同一数字组 ID。看板访问者仍可读取汇总数据，请勿对公网开放。

选择「demo · LTV 合成订单 · USD」可查看首购、复购和退款后的 90 天贡献。样例与投放账本分开。详见[本地同步与订单 CSV 格式](docs/reviews/measurement-web-tag-progress.md#p15-90-天贡献-ltv)。看板仅用于默认租户的本地沙箱。

### 调整投放规则

在 [DSP 投放单元](http://127.0.0.1:8083/dsp.html#line-items) 可配置受众包含、排除和按 UTC 小时释放日预算。普通匿名演示不需要改动。受众规则需要 SSP、DSP 共同启用签名，未收到可信标签时不会选择依赖受众的投放单元。遇到无填充可在 [预算与租约](http://127.0.0.1:8083/dsp.html#budgets) 检查实际消耗和到期额度。[配置、回退及验证说明](docs/reviews/p3-delivery.md)

## 系统能力

一条投放链路，三个独立服务。每个服务拥有自己的模型、数据与发布边界。

| 服务 | 负责什么 |
| --- | --- |
| **[SSP](ssp/)**<br>供给与竞价 | 接入广告请求，编排多 DSP 竞价，托管素材渲染，记录曝光与发布方应付 |
| **[DSP](dsp/)**<br>出价与预算 | 筛选广告候选，以预算租约控制出价风险，执行幂等结算并记录消耗 |
| **[DMP](dmp/)**<br>受众与隐私 | 管理受众快照与解析，提供身份撤回、拒绝门禁及恢复能力 |

**Console** 提供独立的 SSP / DSP / DMP 控制台与测试门户，支持本地界面热重载。浏览器通过服务端代理访问管理 API，管理令牌保留在 Console 进程中。

SSP 与 DSP 分别使用 MariaDB 的 `ssp_db`、`dsp_db` 保存业务事实；DMP 使用 ClickHouse。Valkey 承载热状态与跨实例协调，按应用划分 keyspace 和 ACL。服务交互与数据边界见 [系统架构](docs/design/HLD.md)。

### 从一次展示读懂系统

```mermaid
flowchart TD
    W["媒体页 / 测试门户"] -->|广告请求| S["SSP 拍卖"]
    S -.可选受众解析.-> M["DMP"]
    S -->|询价| B["DSP 预留预算"]
    B -->|出价或放弃| S
    S -->|返回渲染地址| I["浏览器 iframe"]
    I -->|有效曝光| P["SSP 记应付"]
    P -->|Outbox 通知| D["DSP 记消耗"]
```

看到 `filled` 只表示选出了广告。浏览器加载素材并上报有效曝光后，SSP 才记应付，DSP 收到计费通知后记消耗。两边入账有时间差。查看[投放与结算时序](docs/design/HLD.md#3-曝光与结算时序)或[根据现象排查](docs/guides/delivery-troubleshooting.md)。

## 对外接入

仓库提供面向外部 SSP / 聚合平台与外部 DSP 的 Sandbox 接入手册和验证边界：

| 方向 | 从这里开始 | 内容 |
| --- | --- | --- |
| 外部 SSP / 聚合平台 | [外部 SSP 接入手册](docs/guides/external-supply-onboarding.md) | 单 imp OpenRTB 2.6 请求与响应、曝光 S2S 回调、签名与防重放、账本核对 |
| 外部 DSP | [外部 DSP 接入手册](docs/guides/external-dsp-onboarding.md) | bidder 响应、创意白名单与审核、`nurl` / `lurl` / `burl`、per-endpoint 出站签名 |
| DSP 入站 Seat 鉴权 | [DSP 入站 Seat 鉴权](docs/guides/dsp-inbound-seat-auth.md) | `DSP_INBOUND_SEATS`、v1 HMAC 签名与防重放、源 IP 白名单、响应 seat 回显 |
| 对外 SLA 与观测（草案） | [建议目标、指标与告警、对账与争议流程](docs/guides/external-sla-observability.md) | 指标口径与 PromQL、UTC 对账、差异阈值；尚不是合同承诺 |
| 上线前复核 | [外部接入就绪度复核](docs/reviews/external-onboarding-readiness-2026-12-25.md) | 已具备的能力、实测闭环、剩余缺口与优先级 |

接入侧已支持 Supply 请求的 v1 签名与防重放、`SSP_PUBLIC_BASE_URL` 对外 URL 边界、限流/熔断与 `Retry-After`、`user` / `device` / `regs` 原样透传；DSP 侧支持 per-seat 入站鉴权、per-endpoint 出站签名、签名保护的 `/partner/v1` 创意自助上传与审核状态查询、Console 创意审核台，以及出站通知持久化与拍卖延迟观测。**当前仍是 Sandbox 能力**：尚未完成正式 SLA、容量压测和凭据轮换审计等事项，不能直接据此对外承诺生产接入。

## 当前验收

[共享压测操作指南](deployments/scripts/shared-capacity.md) · 本地回归 **100 QPS**，日常跑 10 分钟，验收跑 30 分钟。正式发布 **300 QPS × 30 分钟**，要求窗口内实发 540,000 次 SDK 主请求。

**当前证据** · [P6～P13 合并复核](docs/reviews/p6-p13.md)覆盖投放、计量、影子预测及结算优化。[M4 本地复验](docs/reviews/m4-local-capacity.md#notice-retest)中，修复版 `94e7701` 两轮分别通过 33/36 和 36/36 项，第二轮 180,000 次全部接受。该版本的 300 QPS 正式发布验收仍待执行。3,000 QPS 是早期设计目标。

### 历史验收

**Iteration 10 已完成并合并到 `main`。** 控制台已补齐操作反馈、真实广告位测试和只读账务查询；30项界面回归、12项逻辑测试及3项真实服务E2E通过。[查看I10验收与发布前复跑 →](docs/plan/iteration-10/acceptance-2026-12-09.md)

**Iteration 9 已完成并合并到 `main`。** 以下结果来自同一固定候选的一次完整验收：

| 验证项 | 已归档结果 |
| --- | --- |
| 组件压测 | 12 项场景，每项 **300 QPS × 20 秒**、6,000 次窗口内实写 |
| 共享持续压测 | **300 QPS × 30 分钟**，540,000 次主请求及曝光全部成功 |
| 请求延迟 | SDK P99 **3.574 ms**；完整操作 P99 **16.681 ms** |
| 账务与积压 | 双方账务各 540,000 条且金额一致；Outbox 最终待发 **0** |
| 安全与恢复 | 六阶段证书轮换、旧 CA 退役、过期证书拒绝及轮换后独立恢复通过 |

验收环境为本机 ARM64 Docker、8 CPU、约 7.72 GiB 内存，使用已批准的 `local-dev` / `dmp-relaxed` 档位；候选为 `851f6a9`。DMP 组件 P95/P99 上限为 200/500 ms，其余组件为 100/100 ms。上述结果不构成生产环境容量承诺。

[查看完整验收 →](docs/plan/iteration-9/docker-resized-acceptance-2026-12-08.md) · [原始指标摘要](docs/plan/iteration-9/docker-resized-results-2026-12-08.json) · [合并与 CI 记录](docs/plan/iteration-9/main-merge-2026-12-08.json)

## 文档导航

[全部文档与图解](docs/README.md) · [按迭代查找历史依据](docs/plan/README.md) · [运行监控与压测对比](deployments/observability/README.md)

| 你想做什么 | 从这里开始 |
| --- | --- |
| 启动服务、查看端口、跑通投放 | [本地开发指南](docs/guides/local-development.md) |
| 接入外部 SSP / DSP 或查看对外 SLA | [外部 SSP 接入手册](docs/guides/external-supply-onboarding.md) · [外部 DSP 接入手册](docs/guides/external-dsp-onboarding.md) · [DSP 入站 Seat 鉴权](docs/guides/dsp-inbound-seat-auth.md) · [对外 SLA 与观测](docs/guides/external-sla-observability.md) |
| 评估对外接入是否就绪 | [外部接入就绪度复核](docs/reviews/external-onboarding-readiness-2026-12-25.md) |
| 理解领域、架构与设计契约 | [设计总览](docs/design/README.md) · [HLD](docs/design/HLD.md) · [LLD](docs/design/LLD.md) · [API 设计](docs/design/API.md) |
| 执行完整发布前验证 | [统一手动发布门禁](docs/plan/iteration-9/release-gate.md) |
| 查看安全扫描配置与发现 | [CodeQL / Scorecard / Trivy](docs/guides/security-scanning.md) |
| 执行控制台真实服务验收 | [界面回归与E2E指南](console/README.md#发布前真实服务-e2e) · [I10验收](docs/plan/iteration-10/acceptance-2026-12-09.md) |
| 运行监控、压测对比与历史回放 | [可视化看板](deployments/observability/README.md) |
| 单独验证组件容量 | [组件压测手册](docs/plan/iteration-7/release-load.md) |
| 处理账务、Outbox 与升级恢复 | [运维手册](docs/plan/iteration-7/operations.md) · [预算生命周期](docs/plan/iteration-7/budget-runtime-lifecycle-2026-11-29.md) |
| 回看开发过程与验收决策 | [实施计划](docs/plan/implementation-plan.md) · [I9 逐步记录](docs/plan/iteration-9/baseline-decisions.md) |

## 参与开发

五个 Go 模块独立维护 `go.mod`。本机开发使用 **Go 1.27.5+**；发布构建、校验工具与依赖安全要求见 [开发指南](docs/guides/local-development.md#质量检查)。

```sh
make build                  # 构建 SSP / DSP / DMP
make test                   # 五模块测试，包含 race 检查
make vulnerability-check    # 模块校验及漏洞扫描，包含测试代码
```

改动应同步更新相关文档，保留验证结果，并通过相应的测试与发布门禁。发布前手动执行容量与恢复验证，保持每一步可追溯。

<details>
<summary>查看代码布局与历史迭代</summary>

```text
ssp/           供给平台、竞价编排、素材渲染与应付账务
dsp/           出价决策、预算租约、素材管理与消耗账务
dmp/           受众解析、快照、撤回与 ClickHouse 迁移
identity/      身份契约与工作负载 mTLS
console/       Sandbox 控制台与测试门户
deployments/   Compose、存储初始化与发布验证工具
docs/          设计、开发计划、运维手册与验收证据
```

| 迭代 | 验收记录 |
| --- | --- |
| I7 · 预算与账务闭环 | [最终验收](docs/plan/iteration-7/budget-final-acceptance-2026-11-29.md) · [逐步记录](docs/plan/iteration-7/baseline-decisions.md) |
| I8 · 稳定性与共享沙箱 | [最终验收](docs/plan/iteration-8/final-acceptance.md) |
| I9 · 发布门禁与运维 | [最终验收](docs/plan/iteration-9/docker-resized-acceptance-2026-12-08.md) · [主线合并](docs/plan/iteration-9/main-merge-2026-12-08.json) |
| I10 · 控制台产品化 | [逐步记录](docs/plan/iteration-10/baseline-decisions.md) · [最终验收](docs/plan/iteration-10/acceptance-2026-12-09.md) · [主线合并](docs/plan/iteration-10/main-merge-2026-12-09.json) |

</details>

## 许可证

Open Ads 采用 [MIT 许可证](LICENSE)。第三方组件和字体保留各自的许可声明。
