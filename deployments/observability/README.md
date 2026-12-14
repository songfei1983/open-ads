# 运行监控与压测对比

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

18 个面板覆盖流量复核、可见性、采集、吞吐、5xx、HTTP P95/P99、通知失败、调用与决策超时、连接池占用和等待、堆内存及协程。HTTP 分位数来自服务端直方图，和客户端完整操作 P99 不同。Outbox 与账务目前仅在压测报告中提供。后台长期保存、告警通知渠道及数据库专用 exporter 需要另行部署。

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

## SSP 流量复核

打开 [Grafana 流量复核面板](http://127.0.0.1:3000/d/open-ads-services/open-ads-services?viewPanel=13)。使用 job 为 open-ads-ssp 的采集配置，每分钟计算最近 5 分钟的增量。实例分数只帮助安排排查顺序，不关联个人、广告位或租户，也不会更改结算。

1. 先看评分数据状态。0 表示采集异常或所需序列不完整，1 表示样本不足，2 表示已计算。无状态时检查目标与规则加载。每条输入序列需当前存在且窗口内至少有 4 个采样点。曝光接受加拒绝或点击首次加重复至少一项达到 20 次才评分。
2. 拒绝计数除以接受加拒绝，按 SDK、Supply 分别判断。任一来源达到拒绝告警的计数与比例条件加 50 分，两来源同时命中也只加一次。点击重复计数除以首次加重复，达到重复点击告警条件加 50 分。单项均以 5 分钟窗口为准，持续时间仅用于告警。计数使用 Prometheus increase，可能因外推出现小数。
3. 零分仅表示未达到阈值。100 分意味着同一实例的两类异常同时出现，无法证明两者来自同一批流量。可见率只统计有观测结论的样本。缺失、缓存溢出、重复曝光和账本不可用均不参与加分。未接入自动处置。

在仓库根目录执行规则测试，使用本地已有的 Prometheus 镜像。

```sh
docker run --rm --network none -v "$PWD/deployments/observability:/rules:ro" --entrypoint /bin/promtool prom/prometheus:v3.5.0 test rules /rules/traffic-quality.test.yml /rules/risk.test.yml
```
