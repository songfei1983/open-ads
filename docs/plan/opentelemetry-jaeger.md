# 广告链路追踪方案

## 目标与现状

通过 OpenTelemetry Go SDK 产生 Span，经 OTLP 发送至 Collector，再写入 Jaeger。按 Trace ID 查看 SSP、DSP、DMP 的调用树、耗时、结果和业务摘要。本文同时记录第一版实现和后续完善范围。

现有系统已有请求 ID、结构化日志、Prometheus 指标及 Grafana 看板。DMP 的 `observability/resolve_trace.go` 记录解析阶段耗时，当前的内部 UUID 日志关联不能直接作为 W3C Trace ID。保留现有日志和指标，逐步接入分布式追踪。

## 架构

```mermaid
flowchart LR
    C[媒体 SDK] --> S[SSP]
    S -->|按实际配置解析受众| M[DMP]
    S -->|OpenRTB 并发竞价| D[DSP]
    S --> O[Outbox]
    O -->|异步通知| D
    S -. OTLP .-> OTel[OTel Collector]
    D -. OTLP .-> OTel
    M -. OTLP .-> OTel
    OTel --> J[Jaeger 存储与查询]
    S --> P[现有指标采集]
    D --> P
    M --> P
```

Collector 负责接收、批处理与转发。开发环境可使用 Jaeger v2 内存存储，重启会丢失数据。生产环境选用持久化后端并按保留期规划容量。Jaeger 查询页面负责单次链路，现有指标看板继续承担吞吐和分位延迟统计。[Jaeger 架构](https://www.jaegertracing.io/docs/2.23/architecture/)

## 一次竞价与后续曝光

```mermaid
sequenceDiagram
    participant C as 媒体
    participant S as SSP
    participant M as DMP
    participant D as DSP
    participant Q as SSP Outbox
    C->>S: 广告请求
    S->>M: 受众解析（按配置）
    M-->>S: 解析结果
    par 并行出价
        S->>D: OpenRTB 请求
        D-->>S: 出价或无出价
    and 其他 DSP
        S->>S: 并发等待与汇总
    end
    S-->>C: 广告响应或无填充
    Note over C,S: 曝光可能在另一次请求中发生
    C->>S: 曝光回传
    S->>Q: 持久化待发送事件
    Q->>D: 异步通知
    D-->>Q: 结算结果
```

DMP 仅在当前请求确实需要受众解析时出现。并行 DSP 调用各有独立子 Span。竞价完成后 HTTP Span 结束。渲染、曝光和异步结算可能使用各自的 Trace，通过业务 ID 对照原请求。持久化 Span Link 尚未实现。

## 插桩清单

| 服务 | 建议 Span | 记录内容 |
| --- | --- | --- |
| SSP | HTTP 路由、请求解析、广告位匹配 | 路由模板、状态码、耗时、媒体类型、结果 |
| SSP | `audience.resolve`、DMP HTTP | 受众解析总耗时、结果类别、超时 |
| SSP | `auction.run`、每个 DSP HTTP、响应解析、候选排序 | DSP 配置编号、调用耗时、状态码、无出价或超时类别 |
| SSP | 渲染、曝光入账、Outbox 写入和投递 | 处理阶段、结果、重试次数、排队时间 |
| DSP | HTTP 路由、请求解析、决策、素材匹配、预算预占 | 决策结果、阶段耗时、预算操作耗时 |
| DSP | 通知处理、结算、数据库事务 | 结算结果、事务耗时、重试类别 |
| DMP | 受众解析、发布版本读取、成员查询、结果汇总 | 现有解析阶段对应的 Span、查询耗时、结果类别 |

SSP 主要接入点为 `adapter/http/server.go`、`auction/engine.go` 和 `auction/notices.go`。DSP 从 `adapter/http/server.go`、`decision/fixture_decisioner.go` 及预算和结算调用边界开始。DMP 优先映射已有 ResolvePhase。避免重复为同一阶段创建等价 Span。

## 中间件与存储耗时

| 组件 | 分段 |
| --- | --- |
| MariaDB | 获取连接、执行、读取及解码、事务提交或回滚 |
| Valkey | 获取连接或客户端等待、命令往返、结果解码 |
| ClickHouse | 查询提交、首行返回、读完及解码 |
| HTTP 下游 | 连接等待、连接建立、首字节、读取响应体 |
| Outbox | 入队、等待至首次投递、每次投递、最终完成 |

仅在客户端可观测时拆分连接等待和网络阶段；无法精确测量的阶段标记为未知。使用单调时钟计算耗时。数据库 Span 使用操作名及逻辑表名，不记录带参数 SQL。优先记录父子耗时和连接池已有指标，避免把并发子 Span 的时长相加当作端到端耗时。

## 请求与响应摘要

HTTP 明细记录方法、路由模板、状态码、字节数和可观测的网络耗时。业务明细记录竞价、校验、排序、受众解析、预算预占等阶段。启用 Payload 明细后，可在 Jaeger 的 Span Tags 中查看 JSON 格式的业务字段。

Payload 使用显式选择的字段，包含 SDK 广告位和尺寸、OpenRTB 请求与出价、竞价校验与排序结果、DSP 候选过滤计数及预算结果。DMP 记录解析参数和段数量。内容以 `payload.*` 标签保存，每项上限 4096 字节，超限标记为 omitted。未采集令牌、用户标识、完整 URL、素材 XML、SQL 参数和受众成员。金额在明细开启时可见。开发环境使用合成测试数据，生产按需开启。

DMP 的 `dmp.audience.resolve` 中，`payload.resolve.request` 包含请求 ID、提供方、命名空间、用途、数量上限和请求的快照 ID。`payload.resolve.response` 包含状态、实际快照 ID、分群 ID 列表和数量。列表最多展示 32 项。`dmp.snapshot.resolve` 的 `payload.snapshot.selection` 显示选中的快照，`clickhouse.membership` 的 `payload.membership.result` 显示查询数量。请求中的主体令牌不记录，结果以最终释放的分群为准。

测试投放成功后，打开 Trace，展开 `ssp.dsp.exchange` 查看 `payload.openrtb.request` 和 `payload.openrtb.response`。展开 `dsp.decision` 查看 `payload.decision.result` 中的 filters。无填充时检查 `ssp.bid.validate` 和 `ssp.auction` 的拒绝原因。

## 配置

服务端 Trace Resource 包含 `os.type`、`host.arch`、`host.name`、`service.instance.id`、`process.pid`、`process.runtime.name` 和 `process.runtime.version`。这些字段在服务启动时读取，可在 Jaeger 的 Process / Resource Tags 中查看。

本地追踪 Compose 设置 `deployment.environment.name=local` 和 `openads.infrastructure.type=docker-compose`。可通过 `DEPLOYMENT_ENVIRONMENT`、`INFRASTRUCTURE_TYPE` 覆盖。云区域、集群等部署信息可通过标准 `OTEL_RESOURCE_ATTRIBUTES` 显式传入。浏览器 SDK 根 Span 由 SSP 转交，不包含服务端 Go 运行时信息。

以下为当前实现支持的配置。

| 配置 | 默认 | 说明 |
| --- | --- | --- |
| `OTEL_ENABLED` | false | 总开关，关闭时使用空实现 |
| 服务名 | 固定 | open-ads-ssp、open-ads-dsp、open-ads-dmp |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | 空 | Collector 地址，启用时必须配置 |
| 导出协议 | gRPC | 当前实现使用 OTLP gRPC |
| `OTEL_TRACES_SAMPLER_ARG` | 0.01 | 根请求采样比例（浏览器根请求也由服务端决定） |
| `TRACE_HTTP_DETAIL` | false | HTTP 阶段明细 |
| `TRACE_STORAGE_DETAIL` | false | 存储调用阶段明细 |
| `TRACE_BUSINESS_DETAIL` | false | 业务阶段明细 |
| `TRACE_PAYLOAD_SUMMARY` | false | 有限字段的请求响应摘要 |
| `TRACE_PAYLOAD_DETAIL` | false | 业务 Payload JSON，独立于摘要开关 |

开发环境建议采样 100%，生产先从 1% 评估。根请求做采样决定，子请求继承。浏览器 SDK 的 `traceparent` 只用于传播，不作为服务端采样依据；SSP 按配置比例重新决定 `/sdk/v1/ad-requests` 的浏览器根请求，其他上游的 W3C 父采样决定仍然继承。若未来采用尾采样，需让采集链路收齐同一 Trace 并评估内存与等待成本。头采样丢弃的数据无法由尾采样恢复。[Go 采样说明](https://opentelemetry.io/docs/languages/go/sampling/)

## 传播与生命周期

使用 W3C Trace Context 的 `traceparent`、`tracestate`，在 HTTP 服务入口提取，在实际下游请求中注入。保留现有 request_id 供日志查询，使用带 context 的日志调用时自动附加 trace_id 和 span_id。Outbox 投递生成独立 Span，并在摘要开启时记录事件 ID 和尝试次数。跨重启的原始 Trace Link 尚未实现，可通过事件 ID 对照账本。服务退出时限时刷新批量导出器。导出失败不得阻塞竞价和结算。

共享辅助包位于 `identity/telemetry`，各服务 main 初始化独立 Provider。HTTP 层包裹现有路由和客户端，业务层显式传递 context。保持原有超时和取消语义。热路径关闭时不构造摘要；启用后使用批量导出与有界队列，队列满时由 OpenTelemetry SDK 丢弃追踪数据，不阻塞请求。

## 本地启用

在仓库根目录执行

```bash
docker compose -f deployments/docker-compose.yml \
  -f deployments/observability/compose.tracing.yml \
  --profile tracing up -d --build
```

上面两条 `-f` 都要带。如果之后只带 `deployments/docker-compose.yml` 执行 `docker compose up -d`，Compose 会重建应用容器并移除 `OTEL_*` / `TRACE_*` 环境变量：Jaeger 里旧 service 名还在，但最近窗口看不到新 Trace。用原来的两条 `-f` 命令重新 `up -d`（无需 `--build`）即可恢复。可用 `docker inspect open-ads-ssp | grep -E 'OTEL_ENABLED|OTEL_EXPORTER_OTLP_ENDPOINT'` 确认环境变量；应用日志里的 `trace_id` / `span_id` 出现也说明追踪已开启。Jaeger 本地使用内存存储，重启或断档期间的历史 Trace 无法补回。

打开 [Jaeger](http://127.0.0.1:16686)，选择 `open-ads-ssp`、`open-ads-dsp` 或 `open-ads-dmp` 并搜索。通过测试投放发起真实请求。需要受众解析的请求才会显示 DMP。

在 [测试投放](http://127.0.0.1:8083/ui/test) 选择「连接 API」并发送请求。测试台为每次请求生成 Trace ID，完成后上报 `sdk.requestAd`。在 Jaeger 选择 `open-ads-web-sdk`，或搜索 SSP 后打开对应 Trace，即可查看同一调用树中的 SDK、SSP 和实际调用的下游服务。真实 Web SDK 使用 `new OpenAdsSDK({ baseUrl, placementId, tracing: true })` 开启此功能。浏览器完成时间通过 SSP 的 beacon 接口转交采集器，页面关闭或网络异常时可能丢失该 Span。SSP 只为最近已接受且被采样的广告请求登记一次 beacon 资格，每个 Trace ID 和浏览器 Span ID 只能上报一次；未登记或重放的上报会被拒绝。

常规横幅和视频演示广告位使用 `no_identity`，因此不会调用 DMP。选择 demo 07 并保留演示 consent，才会出现 DMP Span。SDK、SSP、DSP 和 DMP 各自使用独立 Span，通过父子关系共享 Trace ID。浏览器跨域预检不加入该调用树。

演示种子中的 `demo 07 受众解析 · DMP` 使用合成受众。选择后测试台自动勾选演示 consent，发送请求即可查看四个服务。当前本地 Compose 的 DMP 等待上限为 200 ms。DMP 解析结果与 DSP 实际收到的分群数量可分别在 `payload.audience.result` 和 `payload.decision.request` 中查看。

新建空白开发实例时，按项目 Demo Seed 流程运行 `deployments/demo/seed.py`，脚本会发布广告位和合成快照。已有业务数据时脚本会停止，避免覆盖现有数据。

### 在 Jaeger 中排查一次请求

1. 打开 [测试投放](http://127.0.0.1:8083/ui/test)，选择「连接 API」和「demo 07 受众解析 · DMP」，发送广告请求。
2. 打开 [Jaeger](http://127.0.0.1:16686)，选择 `open-ads-web-sdk`，设置最近 1 小时并搜索，打开最新 Trace。
3. 展开 `dmp.audience.resolve` 查看输入和最终分群，展开 `ssp.dsp.exchange` 查看 OpenRTB 请求与响应，展开 `dsp.decision` 查看过滤原因。
4. 在 Process / Resource Tags 查看各服务的 OS、架构、Go 版本、实例和部署环境。旧 Trace 不会补充新增标签。
5. 需要排查渲染和账务时，搜索 `open-ads-ssp` 的 `ssp.render.shell`、`ssp.render.asset`、`ssp.impression.process` 或 `ssp.outbox.deliver`，使用业务 ID 对照。

Jaeger 的 Tags 记录的是选定字段的 JSON 摘要，完整原始请求和响应正文不会自动采集。DMP 返回分群后，还需核对 DSP 的 `segment_count`，当前本地示例仍可能为 0。

客户端出站请求失败时，`ssp.dsp.bid` span 的 Status message 会写明
`request failed: <底层错误>`，并带 `error.type`、`error.message` 属性和 `exception` 事件。
父 span `ssp.dsp.exchange` 的 `dsp.endpoint_id` 说明是哪一个 DSP 端点失败。旧版本只写
`request failed`，看不到具体原因；这类旧 Trace 仍需回查当次服务日志。

本地 Chrome 实测广告填充成功，DMP 返回 1 个分群，同一 Trace 包含 SDK、SSP、DMP、DSP。当前本地 DSP 决策收到 0 个分群，受众传递尚未通过此环境的端到端验收。

覆盖文件默认启用所有明细并使用 100% 采样。可在命令前设置 `OTEL_ENABLED=false` 或调整各明细开关及 `OTEL_TRACES_SAMPLER_ARG`。不加载覆盖文件时应用默认关闭追踪。Jaeger 本地使用内存存储，重启后数据丢失。

## 已实现与限制

已接入 HTTP 入口与下游传播、SSP 竞价、DSP 决策、DMP 解析、Valkey 命令、部分 MariaDB 和 ClickHouse 操作及 Outbox 投递。HTTP 明细包含可观测的 DNS、连接完成和首字节时间偏移。连接复用时部分事件不会出现。

请求摘要开关控制字节数、状态与有限业务字段。未采集原始请求响应正文。数据库 Span 目前覆盖调用总耗时，连接池等待和逐条 SQL 的拆分仍需扩展。异步跨重启 Span Link 和更多业务阶段留待后续。

## 验证

### 渲染、曝光与账务排障

启用 `TRACE_BUSINESS_DETAIL` 和 `TRACE_PAYLOAD_DETAIL` 后，在 Jaeger 的 `open-ads-ssp` 中查看以下 Tags。

| Span | 内容 |
| --- | --- |
| 广告请求入口 | `payload.render.prepare` 包含请求、竞价、素材 ID 和媒体类型 |
| `ssp.render.shell` | `payload.render.result` 包含渲染结果、尺寸和业务 ID |
| `ssp.render.asset` | `payload.asset.result` 包含素材读取状态、类型和大小 |
| `ssp.impression.process` | `payload.impression.result` 包含事件 ID、处理结果、重复标记和 HTTP 状态 |
| `mariadb.impression` | `payload.ledger.result` 包含入账结果及是否生成待投递事件 |
| `ssp.outbox.deliver` | `payload.outbox.result` 包含事件 ID、投递次数、HTTP 状态和处理结果 |

渲染、曝光和异步投递可能发生在不同 HTTP 请求或后台任务中，因此各自可能拥有独立 Trace ID。使用 Auction ID、Creative ID 和 Event ID 对照关联。素材接口成功表示服务端已发送素材，浏览器实际加载和可见性需要结合浏览器观测。

追踪标签不包含渲染 URL 的令牌。旧 Trace 不会随代码更新而补充字段。

本次已通过 identity、SSP、DSP、DMP 的 Go 测试及追踪包 race 测试。独立 Compose 环境中，真实成交脚本通过，Jaeger 查询同一竞价 Trace 可见 SSP、DSP 和 `ssp.auction`、`ssp.dsp.bid`、`dsp.decision`。Collector 到 Jaeger 的导出集成测试也已通过。

本地 Chrome 测试投放已验证真实 API 返回 200、浏览器上报返回 204，Jaeger 同一 Trace 包含 `open-ads-web-sdk`、`open-ads-ssp` 和 `open-ads-dsp`。默认演示广告位未触发 DMP。

首次启动全新数据卷时，若 SSP 早于 DSP 创建素材目录启动，可在 DSP 就绪后重启 SSP。

运行共享模块及各服务的 Go 测试

```bash
for module in identity ssp dsp dmp; do
  (cd "$module" && GOWORK=off go test ./...) || break
done
```

真实导出集成测试需要 Collector 的本机 gRPC 端口和 Jaeger 查询地址。设置 `OTEL_EXPORTER_OTLP_ENDPOINT` 和 `OTEL_TEST_JAEGER_URL` 后，在 `identity` 下执行 `go test -count=1 -run TestJaegerExport ./telemetry`。测试按本次 Trace ID 查询 Jaeger v3 API。

进一步验收应覆盖填充、无填充、DMP 解析、DSP 超时、视频、曝光及重试。对比关闭、1% 和 100% 采样下的 100 QPS 本地与 300 QPS 正式场景，记录吞吐、P95/P99、CPU、内存和丢弃 Span 数。完整性能验收尚待执行。

## 后续实施

- 补齐异步事件的持久化 Span Link。
- 扩展数据库连接等待、执行、读取和事务阶段测量。
- 完善业务阶段覆盖、开销基线及生产存储容量验收。

## 参考

- [OpenTelemetry Go 插桩](https://opentelemetry.io/docs/languages/go/instrumentation/)
- [Jaeger 架构](https://www.jaegertracing.io/docs/2.23/architecture/)
- [现有监控说明](../../deployments/observability/README.md)
