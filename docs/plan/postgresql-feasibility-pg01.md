# PG-01 基线实测记录

短窗与候选存储启动检查通过。最初两次及[本轮七次持续对照](postgresql-feasibility-shared-2026-12-13.json)均在正式窗口中止。PG-01 持续基线不通过，PG-02 至 PG-04 已独立做 SQL 预研，尚未进行应用切换。当前对照以 `50d4df5abe69f9d0e625760d71d987bd50b02a42` 为源码，使用 Go 1.27.5、ARM64 Docker、8 CPU、约 7.72 GiB 内存，以及 `local-dev` / `dmp-relaxed`。可复跑命令见[沙箱操作](postgresql-feasibility-sandbox.md)。

## A · 短窗

使用 `pg01-a-short-20261212` 沙箱标签。预检、源码检查、漏洞检查、归档复现、运行镜像、升级回退与离线恢复、组件压测和共享短窗八阶段均通过。组件场景各 **300 QPS × 20 秒**，每项实发 6,000 次。

| 场景 | P95 ms | P99 ms |
| --- | ---: | ---: |
| sdk | 2.566 | 3.020 |
| bid | 2.460 | 3.224 |
| bid-no-match | 1.333 | 1.991 |
| resolve | 3.456 | 4.301 |
| resolve-hit | 3.958 | 5.507 |
| resolve-miss | 3.862 | 4.513 |
| resolve-revoked | 1.745 | 2.483 |
| outbox | 3.733 | 5.254 |
| impression | 3.672 | 4.580 |
| replay | 3.491 | 5.374 |
| settlement | 3.986 | 4.826 |
| fanout | 1.981 | 2.442 |

真实独立 DSP A/B 的共享短窗实发 6,000 次，6,000 次曝光获受理，两个 DSP 各决策 6,000 次。SSP 应付和 DSP 消耗各增加 6,000 条、25,200,000 微单位，账务与容量检查全部通过。SDK P99 为 3.324 ms，完整操作 P99 为 8.129 ms，Outbox 采样峰值 99 条，约 0.086 秒排空。另验证角色拒绝、实例替换后的重放及源存储离线后的独立撤回恢复。

## B、C、D · 候选存储启动

| Profile | 实际启动的存储 | 结果 |
| --- | --- | --- |
| B | PostgreSQL 18.7、ClickHouse、Valkey | 健康，可执行查询，B 的标记数据可回读 |
| C | PostgreSQL 18.7、Valkey | 健康，可执行查询，未读到 B 的标记数据 |
| D | PostgreSQL 18.7 | 健康，可执行查询，未读到 B 的标记数据 |

各组资源归属不同 Compose 项目，验证内部网络、无端口发布和独立 PostgreSQL 挂载卷。已回收本次候选存储容器和网络，保留实验卷。应用接入和业务验证按 PG-02 至 PG-04 进行。

## A · 首次持续窗口未通过

`pg01-a-soak-20261212` 的前七阶段通过，36,000 次预热实发完成。正式阶段第 830 秒是最后一次完整采样，随后门禁因业务错误停止发压。停止前记录到 SSP 通知失败增量 320 次，DSP A/B 决策错误增量分别为 58、35 次。发压器停止时没有产生最终客户端统计，持续窗口与对账结果均记为未通过。

失败时两台 DSP 的 SQL 连接等待同步上升。故障现场可见 `budget_lease` 和 `budget_account` 行锁等待，服务日志记录通知超时与 win 事务取消。这些证据把排查范围缩小到预算行与结算路径的争用，仍待确定触发锁等待升高的原因。此前 Outbox 采样峰值 261 条，最后一份完整采样待发 252 条，均在既有积压门槛内。

## A · 共享持续复跑仍未通过

`pg01-a-soak-retry` 仅重跑共享持续阶段，复用已验证的短窗发行物及四个运行镜像。首次持续窗口与短窗使用同一归档、二进制哈希，以及相同的镜像配置和 RootFS 层。两次独立构建的镜像 ID 分别留在各自报告中。门槛、负载和拓扑继续沿用 A。

| 指标 | 首次持续窗口 | 持续复跑 |
| --- | ---: | ---: |
| 预热实发 | 36,000 | 36,000 |
| 最后完整采样时刻 | 830 秒 | 1,690 秒 |
| SSP 通知失败增量 | 320 | 1,346 |
| DSP A/B HTTP 错误增量 | 102 / 97 | 427 / 423 |
| Outbox 采样峰值 | 261 | 311 |
| Outbox 最老待发采样峰值 | 0 秒 | 0 秒 |

两次触发分别发生在日本时间 12 月 12 日 23:42:18 和 12 月 13 日 00:14:49。复跑同样提前中止，正式发压器未产出完整统计，最终账务和排空未达到验收阶段。容器和网络已回收，保留实验数据卷、日志及数据库现场。

对两次触发所在分钟的日志分类，DSP 写入 win 通知分别有 103/104 和 446/456 条错误发生在 `BeginTx`，其余为写入事件阶段的取消。同一时段两台 DSP 的连接池等待突增，两份 InnoDB 现场都出现 `budget_lease` 行锁。源码中的结算事务对租约及预算账户持行锁。当前可确认的是结算行争用与连接池排队伴随通知超时，触发争用骤升的事务和条件仍需定位。[DSP 结算和通知事务](../../dsp/internal/dsp/lease/sql_allocator.go)

下一轮诊断先分开测 SQL 连接获取、租约行锁等待和事务持锁时间。用同样的聚合请求速率，对照集中到单个预算与分散到多个预算两种夹具，保留对照报告；诊断结束后仍以原夹具及门槛复验完整持续窗口。PG-02 以可审核的 A 对照为起点。

已完成第一轮数据库层诊断。PostgreSQL 19 与 MariaDB 均能在热点持锁时重现连接池等待，详见 [20 窗口结算争用对照](postgresql-feasibility-settlement-contention.md)。

## PostgreSQL 19.0 · 版本对照冒烟

2026-12-13 在 ARM64 Docker 上使用官方 `19.0-bookworm` 固定镜像，分别启动 B、C、D。三组实际服务器版本号均为 `190000`，服务健康，使用专属 `postgres19_data` 卷。D 中重复键插入通过 `ON CONFLICT DO SELECT RETURNING` 取回原值，带 `IO` 和 `WAL` 的 `EXPLAIN ANALYZE` 可执行。三组均确认存在 `pg_stat_lock`，这只验证诊断入口可用。

首次 D 检查的 SQL 返回原值，终端输出同时带 `INSERT 0 1`，导致脚本的单值比较失败。修正 `psql` 输出选项后，以新项目完成三组测试。结果仅覆盖候选存储及 SQL 冒烟，A 的持续基线状态沿用上面的实测结果。[版本对照命令](postgresql-feasibility-sandbox.md#postgresql-190-版本对照)

## 报告与证据

原始报告、镜像身份及专属候选日志在私有目录 `/tmp/openads-pg01-20261212.fh2pTS9c`。以下 SHA-256 对应本次证据。

| 文件 | SHA-256 |
| --- | --- |
| `short/report.json` | `b24c3593c141de6d83ae496f1322217e1237e8b6f8ece45e992f67e6de37f28c` |
| `short/components/report.json` | `90d80b58215f2eeb6a1b65320891f4bb5bac665776d778ecc7e88c1f95f967a4` |
| `short/shared/capacity-report.json` | `367ca114f0a845279b48844474e10c0c70758c8ed4fba8325e5a049b24b12b11` |
| `short/candidate-a/release.tar.gz` | `6b6989edbe25970bf47d89f5db0884dea8e52c8e711ed2927b40835d6f7224ac` |
| `candidate-smoke/results.json` | `802303a31fed71ec6e615b528f74f6c9b6dd1d083c99ac5cbd4f813b15cfbf5d` |
| `sustained/report.json` | `e109cf014f4ce69875fc5f51439a626c9070590d786c61e47876626b7161cb91` |
| `sustained/shared/capacity-report.json` | `8086da7e515d9055fe86a8ab6b46ded1d2b53964c4a641ebf5dd55731a5e5116` |
| `sustained/shared/database-diagnostic.bin` | `eff751493e453d8df251de7faecf9bda5232ee0e92dfeaf0932e23841aab3694` |
| `shared-retry/report.json` | `041da0d0f30ca911b10d4a7bc9d72772b687dec920d7ad7b80c8f87d60a6511c` |
| `shared-retry/capacity-report.json` | `88d0c05e2c1611ea156154f2c5f7c6397b40f864917e4e0f810b4a543dadd34b` |
| `shared-retry/database-diagnostic.bin` | `08bc5b283546d50ce3c693e8337e426d223ddb736963a9988e7bdfdc53057b2f` |

19.0 冒烟原始结果位于私有目录 `/tmp/openads-pg19-20261213-619cq36t/results.json`，SHA-256 为 `03d2eca24e25cdff7b665d186c9b9070b9a00645eb003a6f2aef09a0bf7f8bc6`。

[PG-01C 连接池隔离对照](postgresql-feasibility-pool.md)

[PG-01D 热点预算调优](postgresql-feasibility-tuning.md)

[PG-01E 预分配与独立结算](postgresql-feasibility-allocated.md)

## 第三次 A 持续复验 · 2026-12-13

同一短窗发行物和镜像，项目 pg01-a-453jnmcu。36,000 请求预热通过，正式窗口最后完整采样 80 秒，约 89 秒时零错误门禁中止。SSP 通知失败 143，DSP A/B HTTP 错误 40/36，连接池等待从最后采样增加 232/312 次、累计等待 23.166/33.316 秒。现场有五条租约和一条账户锁等待，胜出通知存在 BeginTx 上下文取消。不能断言最初阻塞原因。无完整正式实发结果，仍不通过。

私有目录 /tmp/pg01e.453JnMCu/soak，capacity-report.json SHA-256 2ed18a503d26470294705cfb63a8f70b945c594a124d28974cfdb1c2d2e29cd4，database-diagnostic.bin SHA-256 64ba78ba3be7fe3d2243e1947c96b4d8d5c2aa34430a3120493c186ebb828a6e。

### A 的隔离池对照

仅在新构建的候选共享沙箱命令追加 `--isolate-win-pool`，向 DSP 注入 `DSP_ISOLATE_WIN_POOL=true`，正常部署默认关闭。连接总上限 16 不变，12 个用于原有控制面与预算处理，4 个仅用于胜出通知。合并两个池的连接统计以保留总量口径。该变体与旧版 A 分开记录，未改动结算事务或通知成功标准。DSP 全模块 race、vet 和 shared-sandbox 单测通过。

### 隔离池实测与条件更新

候选 709cbad 的归档 SHA-256 b0a4d296150972573b530a9288e1aef86a0f0bd8d0590dc2eeef3db3b3698b82。第一次建网因 Docker 地址池耗尽中止，仅回收本次已停止实验网络和容器，保留数据卷。重跑项目 pg01-isob-453jnmcu 预热实发 36,000 次，正式窗口最后完整采样 1,510 秒。零错误门禁因两次 SSP 通知失败及 DSP A 两次 HTTP 500 中止。日志定位到 loss 路径 299/300 ms，两实例决策错误未增加。私有 isob/capacity-report.json SHA-256 8668b316c0933cad42350228265b821411fb22ff00e94d76e3734e99c7f05a6e。实验未通过，无法推定全部通知问题由共享池造成。

下一候选在同样隔离配置下，正常结算使用带 leased_micros 余额限制的 UPDATE，合并账户读取与更新。无匹配行时重新锁定读取，保留缺失拒绝和下溢隔离，仍在原结算事务内写账本。未改变超时或验收档位。真实 MariaDB 10.6 + Valkey 7.2 空库迁移后，DSP 全模块 go test -count=1 -race -tags=integration ./... 和 go vet ./... 通过，无跳过。

### 条件更新复验与回退

4244782 候选归档 SHA-256 bc1d1d9b8c1bba627e2a1d0285e72b9575c51949b0a11284fd3630d62b2a6d4f。双池和条件更新并用，原验收档位。正式窗口最后完整采样 1,150 秒，触发时通知失败 144、两 DSP HTTP 错误 64/71，决策错误增量为零；日志中的 HTTP 500 为落选通知。私有 atomic/capacity-report.json SHA-256 21e90a4c05a2e0677d3d973b1799cd7627cce85fd6aff0a0770e80730443986e。未达标，撤回条件更新，保留 709cbad 的可选双池。不同中止时刻不能直接比较错误总量。

诊断中缓冲池 8,112 页，最后完整采样 MariaDB 累计磁盘读写约 22.3/85.4 GB，采集时有 59 次 flush list 写入待完成。这些值不能单独说明因果。下一对照复用 709cbad 应用归档和镜像，单独向共享脚本追加 --mariadb-buffer-mib 1024，读取实际运行参数核对；不调整持久性、连接数或错误门槛。

### 缓冲池单变量验证

复用 709cbad 归档，运行参数核验 1,073,741,824 字节。最后完整样本 440 秒，累计磁盘读取约 22.2 MB、写入 21.4 GB；SSP 通知失败 33，DSP A/B HTTP 错误 11/15。私有 buffer/capacity-report.json SHA-256 a58ee93ced9565c5439bf09c7f84e105ed9b198b113accfcf5d87fd61a9ccd31。故障快照 LSN 与上一个检查点相差 67,701,844 字节，不足以判定根因。以相同缓冲池追加 --mariadb-redo-mib 1024，核对实际 redo 容量和 innodb_flush_log_at_trx_commit=1。参考 [MariaDB redo log](https://mariadb.com/docs/server/server-usage/storage-engines/innodb/innodb-redo-log)。

### redo 对照和 Outbox 分发

709cbad 应用，实际缓冲池及 redo 各 1,073,741,824 字节，提交刷盘 1。最后完整采样 1,120 秒，SSP 通知失败 24，DSP A/B HTTP 错误 11/7。私有 redo/capacity-report.json SHA-256 43836b0cd68c5b662142b2b0e05e661eac8e16d661f42c0b562743ed4419d95e。结果未通过。下一轮在此配置追加 --smooth-outbox，显式启用 SSP_SMOOTH_BILLABLE_OUTBOX=true，仅将空闲或领取报错后的轮询从 1 秒改为 20 ms，以验证减少突发领取的效果。并发数、领取上限、通知期限和发布门槛不变。代价是空闲时每秒最多约 50 次轮询。默认不启用。SSP race、vet、共享脚本单测通过。

### 短轮询和落选事务对照

b9866a5 空闲轮询 20 ms，其他同 redo 组。正式最后采样 220 秒，采样待发峰值 238；通知失败 4 次，两 DSP HTTP 错误各 2 次。私有 smooth/capacity-report.json SHA-256 1d2f01dbdf7a69c5f8f2122b508859b83684dccddb170651d8f2c908b540c437。未通过。

下一候选仅优化已锁定且通过期限检查的正额度运行时落选。联合更新按租户、预算项、范围、周期关联，必须同时更新两行。零行时保留原先的余额下溢隔离和缺失检查；异常行数回滚。计费路径不变。新增真实数据库集成测试覆盖两个预算范围、部分和全部释放、同 ID 重放。DSP 集成竞态测试及 vet 通过。

### 联合更新复验与阶段复核

b5f33ed 正式最后完整采样 1,640 秒。SSP 通知失败 1,785 次，SSP HTTP 错误 463 次，两个 DSP HTTP 错误 420/411。故障期间胜出通知开始事务时被取消，SSP 配置发布也有 BeginTx 超时，出现清单未同步警告。最后完整采样 Outbox 为 1，停止后的部分核对仍有 175 条待发，两边分录差 168 条、金额差 705,600 微单位。该值是提前中止现场，不是完成排空后的对账结果。未获得正式发压器完整统计。撤回联合更新，保留部分释放、完全释放和重放的回归测试。

| 本轮项目 | 相对前述设置 | 最后完整秒 | SSP 通知失败 | 采样待发峰值 | 中止现场待发 |
|---|---|---:|---:|---:|---:|
| soak | 50d4df5 原始 A | 80 | 143 | 144 | 183 |
| isob | 709cbad 双池 | 1510 | 2 | 299 | 175 |
| atomic | 双池加条件更新，已回退 | 1150 | 144 | 261 | 551 |
| buffer | 709cbad 双池加 1 GiB 缓冲池 | 440 | 33 | 210 | 447 |
| redo | buffer 加 1 GiB redo | 1120 | 24 | 244 | 723 |
| smooth | redo 加 20 ms 轮询 | 220 | 4 | 238 | 0 |
| join | smooth 加落选联合更新，已回退 | 1640 | 1785 | 24 | 175 |

私有现场 /tmp/pg01e.453JnMCu 下对应同名目录。[脱敏汇总与证据哈希](postgresql-feasibility-shared-2026-12-13.json) 包括触发时刻和部分核对。各组先完成 36,000 次预热，正式 300 QPS 目标 540,000，均未取得完整实发证明。窗口不等长，勿按错误总数排名或拼接。所有临时服务已停止，保留现场卷。两项应用开关默认关闭，数据库参数只由隔离脚本显式设置。

回退后重新验证 DSP 带 MariaDB 和 Valkey 的 integration/race、SSP race、两模块 vet、17 项共享脚本测试，PG-02 SQL 演练报告逐字节复现。正式链路仍未通过。下次优先在独立主机同步采集数据库提交延迟、设备写入延迟、各连接池等待和调度停顿，区分全库阻塞、宿主停顿和热点事务。当前事后快照无法确定最早的阻塞者。
