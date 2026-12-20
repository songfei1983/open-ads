# 运行监控与压测对比

## 如何选择数据源

```mermaid
flowchart LR
    M["各服务 /metrics"] -->|打开页面时| L["本地看板 · 9095"]
    D["docker stats"] -.可选.-> L
    M -->|每 15 秒| P["Prometheus"]
    P --> G["Grafana"]
    P --> A["告警规则"]
    R["压测报告"] -->|离线对比| L
```

直接看当前服务用本地看板，追查过去的尖峰用持续抓取的时序数据。复核验收时回到固定候选的报告，确认预热、计量和排空窗口。先读[压测报告字段](../scripts/shared-capacity.md#如何读取输出目录中的-capacity-reportjson)。

## 本机入口

在仓库根目录执行以下命令，打开 [本地看板](http://127.0.0.1:9095/)。只需 Python 3.10+ 标准库。按 Ctrl+C 停止。

```sh
python3 -B deployments/observability/dashboard.py --docker
```

| 视图 | 数据来源 | 使用方式 |
|---|---|---|
| 压测对比 | 四轮历史实测和手动指定的共享沙箱报告 | 选择查看轮次和对照轮次，比较积压、通知失败与逐分钟 P99。连接池、资源和账本跟随查看轮次。悬停或聚焦图表后用左右键读数。 |
| 组件测试 | 12 项历史实测，或指定组件沙箱报告 | 对照各场景 P95、P99 和对应门槛。未写入的场景不会自动算作通过。 |
| 运行监控 | 在线模式访问本机服务，离线文件回放历史采样 | 在线对比 SSP、DSP、DMP 请求速率、5xx、平均耗时、Go 堆和连接等待。回放区分两个 DSP 副本。 |

`--docker` 可选。本机直接访问 127.0.0.1 的 8080、8081、8082 端口的 /metrics，并按需只读执行 docker stats，展示开发 Compose 的 open-ads-mariadb、open-ads-valkey、open-ads-clickhouse。共享压测使用独立内部网络，查看其双 DSP 和中间件请读取报告。不要为看板对外开放数据库、Docker socket 或压测服务端口。

每个在线页面每 10 秒拉取一次，最近 10 分钟保存在浏览器内存中。没有页面时不会持续采集。服务离线、指标缺失或计数器重置的区间显示为空。状态表示采集可达性，不替代业务就绪检查。请求指标包含探测和管理流量，不等于 SDK 入口 QPS。采集本身会产生少量负载。

## 跟踪压测与导出

```sh
python3 -B deployments/observability/dashboard.py \
  --report /path/to/first/capacity-report.json \
  --report /path/to/second/capacity-report.json \
  --components /path/to/components/report.json
```

将路径替换成实测文件。`--report` 可重复，按传入顺序编号。可在启动压测前指定即将创建的报告。文件未生成或尚不可读时显示待读取。正式窗口每轮采样后出现连接等待、资源、积压、通知增量。SDK 发量、逐分钟 P99 和对账等数据以发压器和排空阶段的最终输出为准。持续测试即使出现错误也会继续观测，完成窗口与通过验收分别判断。[压测口径](../scripts/shared-capacity.md)

```sh
python3 -B deployments/observability/dashboard.py --export /tmp/open-ads.html
```

导出支持相同的报告参数，生成不访问网络的单个 HTML 文件。默认数据来自[四轮调优与组件测试](../docs/local-middleware.md)。traces.json 仅存按报告 SHA-256 配对的采样和分钟序列。服务速率基于相邻采样的计数器差，亚秒级尖峰可能丢失。通知总数包含排空期，图上的正式窗口增量可能与总数不同。报告过滤掉诊断日志、请求体、访问凭据和完整环境，仍包含内部性能及金额指标，分享前检查数据范围。不要直接发布原始沙箱目录。

## 长期监控

已有 Prometheus 可挂载此目录下 prometheus.yml 与 alerts.yml 到 /etc/prometheus/ 对应位置，15 秒采样一次。默认目标为 Docker Desktop 的 host.docker.internal，需先从采集器确认目标可达。其他部署按实际受控网络修改 targets。mTLS 服务须使用有权限的采集身份，不能关闭鉴权。Grafana 选择该 Prometheus 为默认数据源后导入 grafana-dashboard.json。

18 个面板覆盖流量复核、可见性、采集、吞吐、5xx、HTTP P95/P99、通知失败、调用与决策超时、连接池占用和等待、堆内存及协程。HTTP 分位数来自服务端直方图，和客户端完整操作 P99 不同。SSP 和 DSP 的 `/metrics` 另有 Outbox 调用与结算分段指标。积压量和账务结果应通过压测报告与[只读账务](../../console/README.md#只读财务查询)核实。后台长期保存、告警通知渠道及数据库专用 exporter 需要另行部署。

| 告警 | 条件 | 首查 |
|---|---|---|
| OpenAdsServiceNotReady | 连续 2 分钟不可采集 | 进程、端口、采集身份 |
| OpenAdsHTTPErrorRateHigh | 5 分钟错误率超过 5%，持续 5 分钟 | 具体服务的 5xx 和 P99 |
| OpenAdsNoticeDeliveryFailed | 近 5 分钟出现通知失败 | 对应时刻的 DSP 错误、连接等待和账务 |
| OpenAdsDSPConnectionPressure | 连接池占用超过 90% 且近 2 分钟新增等待，持续 2 分钟 | 事务和锁等待、数据库 I/O、连接池配置 |
| OpenAdsImpressionRejectionsHigh | 每来源 5 分钟拒绝 ≥20 次且占比 >5%，持续 2 分钟 | 令牌、时间同步和接入参数 |
| OpenAdsClickReplayHigh | 5 分钟重复点击 ≥20 次且占比 >30%，持续 2 分钟 | 页面重复绑定、重试及重定向 |
| OpenAdsViewabilityMissingHigh | 5 分钟缺失 ≥50 次且缺失率 >25%，持续 2 分钟 | 页面退出、跨实例路由、浏览器支持 |
| OpenAdsViewabilityOverflow | 5 分钟有采样队列溢出 | 实例容量和采样请求量 |
| OpenAdsTrafficReviewPriority | 同实例双信号得分 100 持续 2 分钟 | 先核查采集质量，再对照两个来源的拒绝率及重复点击率 |

本地页面直接读取指标，不依赖 Prometheus 或 Grafana。告警规则须加载到 Prometheus 才会计算。回归命令为 `python3 -B -m unittest discover -s deployments/scripts -p 'test_observability*.py'`。

## 如何定位结算延迟

先对齐时间窗口、DSP 实例和 `outcome`，再找最先变慢的一段。虚线表示两种可选的数据库结算路径。

```mermaid
flowchart TD
    A["SSP 批量领取 · claim"] --> B["调用 DSP · callback"]
    B --> C["DSP 排队 · queue"]
    C --> D["获取连接 · connection"]
    D --> E{"预算结算路径"}
    E -.组合.-> F["双范围过程 · runtime_pair"]
    E -.逐项.-> G["租约锁定与账户更新"]
    F --> H["提交 · commit"]
    G --> H
    H --> I["SSP 成功确认 · ack"]
```

上图为首次正常计费的关键阶段，省略验签、重放检查、写分录和错误分支。`loss` 不经计费 Outbox。DSP 内部阶段已包含在 SSP 的 `callback` 用时中，不能重复相加。

| 看到的信号 | 接下来检查 |
|---|---|
| `claim` 变慢 | 领取 SQL、到期索引与锁等待。调用次数包括空批 |
| `callback` 变慢 | 区分网络、DSP 排队、连接和事务提交，分别看 `loss` 与 `billable` |
| `queue` 上升，`connection` 平稳 | 同租约排队、热点账户和结算并发上限 |
| `connection` 上升 | 连接池在用数、累计等待、长事务和数据库行锁，避免只加连接 |
| `ack` 变慢 | 检查 SSP 数据库写回。DSP 可能已提交，按事件核对后再处置 |
| 期末待发为零 | 继续核对峰值、最老待发、隔离数和双方分录，不能单凭排空判为通过 |

下面按实例、结果和阶段计算最近五分钟有调用的平均用时（毫秒）。没有样本的阶段没有可解释的均值。P99 需要直方图或客户端样本，不能从该均值推导。

```promql
1000 * rate(open_ads_dsp_settlement_duration_seconds_sum[5m])
  / (rate(open_ads_dsp_settlement_duration_seconds_count[5m]) > 0)
```

[DSP 阶段定义](../../dsp/internal/dsp/observability/settlement.go)中的 `open_ads_dsp_settlement_slow_total` 计数阈值为单阶段 25 ms。[SSP 发送器](../../ssp/internal/ssp/ledger/outbox.go)的阶段统计与实际请求日志应一起核对。

## SSP 流量复核

打开 [Grafana 流量复核面板](http://127.0.0.1:3000/d/open-ads-services/open-ads-services?viewPanel=13)。使用 job 为 open-ads-ssp 的采集配置，每分钟计算最近 5 分钟的增量。实例分数只帮助安排排查顺序，不关联个人、广告位或租户，也不会更改结算。

1. 先看评分数据状态。0 表示采集异常或所需序列不完整，1 表示样本不足，2 表示已计算。无状态时检查目标与规则加载。每条输入序列需当前存在且窗口内至少有 4 个采样点。曝光接受加拒绝或点击首次加重复至少一项达到 20 次才评分。
2. 拒绝计数除以接受加拒绝，按 SDK、Supply 分别判断。任一来源达到拒绝告警的计数与比例条件加 50 分，两来源同时命中也只加一次。点击重复计数除以首次加重复，达到重复点击告警条件加 50 分。单项均以 5 分钟窗口为准，持续时间仅用于告警。计数使用 Prometheus increase，可能因外推出现小数。
3. 零分仅表示未达到阈值。100 分意味着同一实例的两类异常同时出现，无法证明两者来自同一批流量。可见率只统计有观测结论的样本。缺失、缓存溢出、重复曝光和账本不可用均不参与加分。未接入自动处置。

在仓库根目录执行规则测试，使用本地已有的 Prometheus 镜像。

```sh
docker run --rm --network none -v "$PWD/deployments/observability:/rules:ro" --entrypoint /bin/promtool prom/prometheus:v3.5.0 test rules /rules/traffic-quality.test.yml /rules/risk.test.yml
```

## 本地复核与审计

在受信运维账号下，从仓库根目录运行。要求 Python 3.10+ 和支持文件锁的本地 Unix 文件系统。命令只访问本机 127.0.0.1:9090，不需要服务管理密钥。没有常驻进程或自动封禁。评分按实例聚合，禁止据此对个人、广告位或租户作处罚。

```sh
traffic_review() { python3 -B deployments/observability/traffic_review.py "$@"; }
traffic_review sync --minutes 60
traffic_review list
traffic_review verify
```

默认回查 30 分钟，可选 5、15、30、60 或 1440 分钟。按 Prometheus 的实际评估时刻回查每个实例，不插值。incomplete 表示采集缺失，insufficient 表示未形成有效评分，clear 表示零分，flagged 表示有信号的窗口，created 表示新增记录。没有任何序列时命令失败，不将断采当成低风险。连续命中的相邻五分钟窗口可能重叠，不宜按独立事故累加。

只为 50、100 分窗口建档，短时命中也会建档，不要求已触发两分钟告警。证据仅包括实例、UTC 起止时间、分值、原因及对应五分钟聚合计数。Prometheus increase 可能返回小数。重复同步以实例及窗口结束时刻去重，证据变化时停止并提示核对。不会覆盖已有结论。

从 list 选择 case_id，将其赋给 CASE_ID。先读历史，对照 Grafana 同一时段核查。以下动作按实际复核结果选择，不要批量执行。

| 命令 | 状态变化 | 适用场景 |
|---|---|---|
| `traffic_review history "$CASE_ID"` | 只读 | 查看原始触发原因与复核历史 |
| `traffic_review review "$CASE_ID" start follow_up` | open → reviewing | 开始核查 |
| `traffic_review review "$CASE_ID" dismiss client_retry` | reviewing → dismissed | 确认为正常重试 |
| `traffic_review review "$CASE_ID" escalate unexpected_traffic` | reviewing → escalated | 需要进一步调查，仅登记，不向外发送 |
| `traffic_review review "$CASE_ID" resolve corrected` | escalated → resolved | 已核实问题得到处理 |
| `traffic_review review "$CASE_ID" reopen follow_up` | dismissed 或 resolved → open | 新证据需要复核 |

原因只允许固定枚举，也支持 integration_error、insufficient_evidence、monitoring_error。操作人来自进程有效系统账号，不能由命令参数指定。共享系统账号无法区分实际操作者。无租户级权限控制，不可对外开放或用作多人审批系统。

默认文件为 tmp/traffic-review/events.jsonl，运行目录权限 0700，文件 0600。可在子命令前加 `--journal 路径` 指向专用持久目录。保留此目录，不随临时文件清理。每次读取重放并校验 SHA-256 链，写入持排他文件锁并同步落盘。历史完整性取决于独立保存的检查点。将 verify 返回的非空日志 head 保存在独立受控位置，之后执行 `traffic_review verify --checkpoint "$HEAD_HASH"` 核验历史前缀。没有外部检查点时，无法识别完整尾部删除或整链重写。该文件不具备数字签名或防管理员改写能力。此实现仅适用于小规模本地审计。

## P6.6 复核评分的独立评估

复核队列只有已经触发的窗口，不能用它估算误报率。以下命令从本地 Prometheus 按实例和时间顺序抽取最近一小时的有效评分，包括零分。每个实例保留首个可评分窗口，后续仅选取与上个已选窗口不重叠的五分钟窗口。不能将同一实例的连续窗口当作独立用户样本。

```sh
OUT="tmp/review-evaluation-$(date +%s)"
python3 -B deployments/observability/evaluate_review.py export "$OUT" --minutes 60
python3 -B deployments/observability/evaluate_review.py evaluate "$OUT"
```

在导出与评估之间，使用独立证据盲标 labels.csv 的 label 列。样本单位是一个实例的五分钟窗口，normal 表示确认正常，anomaly 表示独立确认异常，unknown 或留空表示证据不足。不向标注者提供 scores.json，不用模型分数、复核状态或重复计数自身作为真值。不要删除条目或修改窗口标识。导出目录必须是新目录，包含内部实例名，不提交原始文件。

按 ≥50、≥100 两档报告 TP、FP、TN、FN。误报率为 FP / (FP + TN)，精确率为 TP / (TP + FP)，召回率为 TP / (TP + FN)。分母为零返回 null。100 分档是单个评分时间点的判断，不含 2 分钟告警保持条件。样本不足、断采及未标注不计为正常。仅依据可评分、已标注窗口估算，报告时同步说明筛选和未知比例。
