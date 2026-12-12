# PG-01 基线实测记录

短窗与候选存储启动检查通过，持续窗口进行中。当前对照以 `50d4df5abe69f9d0e625760d71d987bd50b02a42` 为源码，使用 Go 1.27.5、ARM64 Docker、8 CPU、约 7.72 GiB 内存，以及 `local-dev` / `dmp-relaxed`。可复跑命令见[沙箱操作](postgresql-feasibility-sandbox.md)。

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

## 报告与证据

原始报告、镜像身份及专属候选日志在私有目录 `/tmp/openads-pg01-20261212.fh2pTS9c`。以下 SHA-256 对应本次证据。

| 文件 | SHA-256 |
| --- | --- |
| `short/report.json` | `b24c3593c141de6d83ae496f1322217e1237e8b6f8ece45e992f67e6de37f28c` |
| `short/components/report.json` | `90d80b58215f2eeb6a1b65320891f4bb5bac665776d778ecc7e88c1f95f967a4` |
| `short/shared/capacity-report.json` | `367ca114f0a845279b48844474e10c0c70758c8ed4fba8325e5a049b24b12b11` |
| `short/candidate-a/release.tar.gz` | `6b6989edbe25970bf47d89f5db0884dea8e52c8e711ed2927b40835d6f7224ac` |
| `candidate-smoke/results.json` | `802303a31fed71ec6e615b528f74f6c9b6dd1d083c99ac5cbd4f813b15cfbf5d` |
