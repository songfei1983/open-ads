# 本机 MariaDB、Valkey 与 ClickHouse 调优

2026-12-13 · [Compose](../docker-compose.yml) · [观测模式](../scripts/shared-capacity.md) · [对照数据](local-middleware-results.json)

适用范围是 8 vCPU、7.72 GiB Docker Desktop ARM64、SSD 的共享开发环境。服务数量、预算协议、请求超时、Valkey ACL、数据库结构和验收阈值保持原样。未给生产或独占数据库主机定容量。

## 先判断应该查哪一层

```mermaid
flowchart TB
    A{"观测到什么？"} -->|连接排队、提交变慢| M["MariaDB"]
    A -->|预算预占或撤回门禁失败| V["Valkey"]
    A -->|快照导入或解析变慢| H["ClickHouse"]
    M --> B["区分连接等待、行锁和提交"]
    V --> C["检查内存上限、拒写和握手"]
    H --> D["检查查询并发、合并和内存"]
```

同一时间多个无关服务一起变慢，先对照宿主机和 Docker VM 的资源与调度抖动。单个指标升高不能确定根因。参见[结算阶段分析](../observability/README.md#如何定位结算延迟)和 [M4 诊断](../../docs/reviews/m4-local-capacity.md)。

## 参数与取舍

| 组件 | 原配置 | 采用配置 | 目的与代价 |
|---|---|---|---|
| MariaDB 10.6 | 缓冲池 128 MiB、redo 96 MiB、邻页刷写 1、IO capacity 200 | 512 MiB、256 MiB、0、600 | 以更多内存换取较少的数据页重读，减少 SSD 邻页刷写。每次提交刷盘和双写保持开启。 |
| Valkey 7.2 | 无内存上限、10 Hz、同步释放 | maxmemory 1 GiB、50 Hz，过期及服务端替换大键可异步释放 | 增加后台调度频率，避免无限增长。保留 noeviction 和原有 RDB 规则。达到上限时需要分配内存的写入可能失败，应监控 used_memory、拒绝写入和过期延迟。 |
| ClickHouse 24.3 | 后台调度池 512、查询线程自动 8、服务端内存约 6.95 GiB | 调度池 32、默认查询线程 4、服务端内存 2 GiB | 为同机竞价和结算留资源。列标记、索引标记和解压缓存上限分别为 128、32、64 MiB。保留合并池默认值。大范围分析可能需要独立规格。 |

内存参数是服务内部的预算，不能视为进程 RSS 硬上限。缓存上限也不代表预分配。参数说明见 [MariaDB InnoDB](https://mariadb.com/docs/server/server-usage/storage-engines/innodb/innodb-system-variables)、[Valkey 7.2 配置](https://github.com/valkey-io/valkey/blob/7.2/valkey.conf) 和 [ClickHouse 服务端配置](https://clickhouse.com/docs/operations/server-configuration-parameters/settings)。

## 对照方法与结果

> 此处保留旧版 300 QPS × 10 分钟记录。现在直接使用 `local-dev --sustained 10` 会按 100 QPS 发出 60,000 次。要复现该历史负载量，另加 `--release-capacity`，并核对报告中的实际速率。

固定应用源码 33b649d 和同一套 Linux/ARM64 runtime 镜像，按顺序在新卷运行。共享沙箱使用工作树 Compose 和只读 XML，三个报告的 revision 均指向相同的应用构建。每轮用独立 label 和输出目录，按实例路由，`shared-sandbox.py --acceptance-profile local-dev --sustained 10`，预热 120 秒、正式 300 QPS × 600 秒。每轮实发 180,000 次。before 为原配置，tuned 为上述参数但 Valkey 20 Hz，hz50 和 repeat 为最终配置，两轮之间重建容器并使用新卷。

| 观测项 | before | tuned | hz50 |
|---|---:|---:|---:|
| 接受曝光 | 179,877 | 179,771 | 180,000 |
| SDK P99（ms） | 9.35 | 5.81 | 3.55 |
| 完整操作 P99（ms） | 24.91 | 19.07 | 10.31 |
| 正式窗口及排空期通知失败 | 124 | 176 | 0 |
| Outbox 采样峰值 | 1,106 | 251 | 209 |
| MariaDB 容器读 / 写（GB） | 6.669 / 35.04 | 0.083 / 17.50 | 0.081 / 16.58 |
| MariaDB 容器峰值（MiB） | 273.2 | 610.6 | 608.4 |
| Valkey 容器峰值（MiB） | 413.9 | 379.7 | 374.4 |
| ClickHouse 容器峰值（MiB） | 1,388.5 | 664.4 | 649.4 |
| 窗口验收 | 失败 | 失败 | 通过 |

容器读写为首末 Docker 采样差值，包含 Docker 统计舍入。三轮均排空，双方账本分别与当轮接受量匹配。20 Hz 组预热另有 5 次通知失败，正式窗口最后一分钟内同时出现过期扫描耗时 391 ms 和 InnoDB 最长行锁等待升到 925 ms。最终组未复现，双方各增 180,000 笔、756,000,000 微单位。基线和 20 Hz 组各跑一次，最终组跑两次，无法把改善归因于单个参数。没有执行 30 分钟正式发布门禁。

## 独立复验和组件回归

- repeat 同样接受 180,000 次，通知失败、账务差错和 Valkey 淘汰均为 0。SDK P99 3.78 ms，完整操作 P99 12.31 ms，Outbox 采样峰值 157、排空 0.093 秒。MariaDB 容器读写 0.082 / 17.62 GB，峰值 609.0 MiB。Valkey 和 ClickHouse 容器峰值分别为 374.0 和 684.1 MiB。两次最终组均通过共享沙箱恢复检查。
- 同一发布包通过 `component-sandbox.py --latency-profile dmp-relaxed` 的全部 12 项独立测试，每项 300 QPS × 20 秒、实发 6,000。DMP 解析、命中、未命中、撤回 P99 分别为 4.78、4.84、4.98、2.63 ms。该测试没有覆盖大规模 OLAP 并发。
- 运行时核实 MariaDB 刷盘为 1、双写开启，ClickHouse 业务用户 max_threads 为 4，Valkey 的两项 lazyfree 均开启、配置频率为 50 Hz、maxmemory 为 1,073,741,824 字节。对照 JSON 只保留指标和报告哈希。

## 应用与回退

修改 Compose 会在重建服务时生效。已有实例先确认备份、磁盘余量、Valkey 用量及持久化状态，安排停写后正常关闭。不要手动删除 redo 文件或数据卷。用 `docker compose -f deployments/docker-compose.yml config -q` 校验，再按原有启动流程重建三项服务。检查 MariaDB 全局变量、Valkey INFO 和 ClickHouse system.server_settings、system.settings。回退时恢复原 Compose 并重建服务，确认启动和账本后恢复写入。原有 Valkey 仍使用原持久化策略，需单独确认缓存与预算预留恢复。
