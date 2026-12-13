# PG-02 · 双 DSP 的 PostgreSQL 19 接入与持续测试

2026-12-13 · [方案](postgresql-feasibility.md) · [A 组与回退](postgresql-feasibility-pg01.md) · [B 组脱敏结果](postgresql-feasibility-pg02.json)

B 仅迁移 SSP 和 DSP 的关系存储。两个应用角色分别访问独立数据库。Valkey 继续负责热状态，ClickHouse 继续服务 DMP。应用显式选择实验驱动，生产默认配置不变。脚本从工作树读取实验 DDL，复现实验需同时检出对应版本的代码和 DDL。

## 同机短窗

本地 ARM64，共享 HTTPS 沙箱，按实例路由，300 QPS × 20 秒。每组实发 6,000，双方各 6,000 笔、25,200,000 微单位。

| 组别 | SDK P99 ms | 完整操作 P99 ms | Outbox 采样峰值 | 排空秒 |
|---|---:|---:|---:|---:|
| A MariaDB | 3.324 | 8.129 | 99 | 0.086 |
| B b739a25 | 4.127 | 7.407 | 143 | 0.197 |
| B 7887d1c | 4.317 | 7.432 | 150 | 0.202 |

单次短窗差异不足以判断吞吐上限。持续测试先预热 120 秒，正式目标 540,000 次，保持 local-dev 门槛。中止行使用最后采样秒数，账本取停压快照减预热基线。通知与 HTTP 错误可来自同一请求，不能相加或跨时长计算改善率。

| 组别 | 最后采样秒 | SSP 通知失败 | DSP A/B HTTP 错误 | 双方各增笔数 | 各增微单位 | 快照待发 |
|---|---:|---:|---:|---:|---:|---:|
| B base | 240 | 1 | 1 / 0 | 75,228 | 315,957,600 | 0 |
| B optlong | 450 | 59 | 18 / 25 | 138,225 | 580,545,000 | 18 |
| B smooth | 280 | 3 | 2 / 1 | 87,213 | 366,294,600 | 0 |
| B wal | 250 | 1 | 1 / 0 | 78,223 | 328,536,600 | 0 |
| B cp30 | 250 | 1 | 0 / 1 | 78,218 | 328,515,600 | 0 |

## 诊断与修改

- 08:09:24 UTC，基线的一次 loss 在 299 ms 返回 500，SSP 报 deadline_exceeded。PostgreSQL 同时记录 budget_lease 的 SELECT FOR UPDATE 等待元组锁时被取消。
- 7887d1c 对持久 UUID 租约使用 UPDATE RETURNING old，再用数据修改 CTE 更新预算账户并写结算，单范围从五次往返降到两次。旧值检查、隔离、回滚及多范围事务仍保留。SSP 对来源键冲突返回重复，Outbox 用部分索引和 SKIP LOCKED 批量领取，返回领取前次数供过期确认校验。
- 08:22:45 UTC，优化后仍有 UPDATE budget_lease 等待事务 ShareLock 时取消。错误时段与 WAL 检查点重叠，缺少持锁者耗时分解，不能断定磁盘原因。双方金额相等只说明快照一致，不能抵消通知失败。

## 参数复验与决定

后三组复用 7887d1c 镜像，独立新库，均开启 --smooth-outbox，将空闲轮询缩到 20 ms。smooth 采样峰值 27，08:30:24 UTC 的检查点同步耗时 302 ms，三次通知失败集中在完成附近。base、optlong 也有相似时间关联。

- wal 追加 --pg-open-datasync。08:38:13 UTC 出现一次 299 ms 的 loss 500。
- cp30 从 smooth 单独追加 --pg-short-checkpoints，恢复 fdatasync，将检查点间隔设为 30 秒。08:45:35 UTC 出现一次 300 ms 的 loss 500，距上一检查点完成约 13 秒。采样待发峰值 6。
- 这两组启动时均核验 fsync、full_page_writes、synchronous_commit 为 on。两次错误都没有同时出现检查点完成记录，无法把所有超时归因于检查点。

A、B 均无本次环境下合格的持续窗口。保留 A，B 仅限实验。下一步为 loss 增加分段计时，将连接获取、租约更新、账户写入、提交与 Valkey 操作分别关联到相同请求，并采集阻塞事务和 WAL 等待事件。先定位 300 ms 消耗位置，保持超时与账务门槛。暂不推进 C/D 上线。

## 复验与边界

在仓库根目录执行 `python3 -B deployments/experiments/postgresql/application_tests.py`，使用一次性容器与随机回环端口。SSP ledger 与 DSP lease 共 40 个顶层测试通过，含并发发送、回收、冲正与隔离写入故障。pgstore、ssp、dsp 各自关闭工作区运行 vet 和 race 通过，共享脚本 17 个测试通过。

使用对应版本的 build-release.py 归档和四个 runtime 镜像，执行 shared-sandbox.py，指定 --release、--image-tag、唯一 --label 和新 --output，追加 --acceptance-profile local-dev --postgres。历史版本持续组使用 `--sustained`。当前版本日常对比使用 `--sustained`（10 分钟），复验本报告的 30 分钟窗口使用 `--sustained 30`。用 deployments/experiments/postgresql/summarize.py 传入各输出目录生成脱敏摘要。保留原始报告哈希，禁止提交含口令的 compose.json。

本轮独立 SQL 迁移夹具与实际服务空库启动均有记录。已有业务数据全量迁移、PostgreSQL 恢复与切回、完整组件矩阵仍待验收。共享沙箱的 DMP 恢复不能替代 PostgreSQL 恢复。
