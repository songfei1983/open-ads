# Iteration 7 第 3 至 5 步验收证据

验证日期 2026-11-24，应用基线为 `f4e985a`。验证使用本机回环地址、专用测试容器及合成数据。正式共享沙箱、GitHub Actions 运行结果和产品签核各自需要环境或责任方提供证据。

本页为历史验证记录。2026-11-29 的最新状态为本机 Sandbox 验收完成，产品演示和测试结果已由唯一负责人确认并授权合并。后续预算迁移、十二场景容量及合并后复核以 [最终报告](budget-final-acceptance-2026-11-29.md) 为准，签核汇总见 [安全、运维与产品验收](security-operations-product.md)。下文的待办与失败描述保留当时状态。

## 第 3 步 · 撤回组合故障

用单 DMP 实例发布只含已撤回主体和对照主体的独立快照。DMP 集成脚本及门禁演练第 0–2b 段通过。演练使用隔离容器替换默认 Compose 容器目标。

| 操作 | 观察 |
| --- | --- |
| 停止 ClickHouse | 就绪探针 503，受众解析 503，原 deny 键仍存在。新撤回返回 503，可安全重试。 |
| 保持 ClickHouse 停机，同时清除 Valkey epoch 和已受理主体的 deny 键 | 两个键确实删除，探针仍为 503。已撤回和对照主体的受众请求均为 503，均未返回分群。 |
| 恢复 ClickHouse | 就绪探针回到 200，已撤回主体仍无分群，对照恢复一个分群。 |
| 用相同撤回 ID 重试故障期间的请求 | 返回 202，状态查询返回 200。 |

结合同分支真库用例已验证单机组合故障、重试和孤立墓碑物理清除。多副本与备份恢复属于共享环境验收。组合场景已加入 `dmp/scripts/gate-drills.sh`。

## 第 4 步 · 带数据 MariaDB schema 升级

从 `git archive f7e1cc2` 建立旧版 Compose 测试卷，仅启动 MariaDB，使用独立本机端口 16306。植入一条 4,200 USD micros 曝光和已送达 outbox，以及双方各一条 4,200 micros 原始分录与一条 -200 micros 冲正。使用固定合成标识。对旧列按主键排序导出并取 SHA-256。

按顺序应用当前提交的上行 SQL：

1. SSP `000003_ssp_ledger`、`000004_ssp_ledger_audit`。
2. DSP `000005_dsp_spend_ledger_constraints`、`000006_dsp_spend_audit`。

升级前后导出摘要均为 `c3bfeead9a2a64c76ac98941a58676e5c3b0c0d30cbcb54f40ad2d3100d2641f`。该摘要包含本轮运行时间，复测应比较同一次迁移前后而非使用固定摘要。两张审计表创建成功。升级后的 SSP ledger 与 DSP lease 真库 `go test -race -count=1` 通过。两个源码基线之间 DMP 无 schema 差异。旧应用回滚已在第 6 步独立验证，未执行破坏性 down。

GitHub Actions 实际运行与共享拓扑验收仍待对应环境。前者的本地对应验证包括五模块真库 race、`go vet`、迁移静态检查及脚本语法检查。

## 第 5 步 · 本地故障矩阵

在隔离 MariaDB、Valkey、ClickHouse 环境运行当前 SSP、DSP、DMP 本机进程，先执行 filled-path 冒烟，然后按顺序切断依赖。以下全部通过。

| 场景 | 观察 |
| --- | --- |
| DSP 进程停止 | SDK 请求 200/no-fill。此前产生的曝光首次 accepted、重放 duplicate。持久 outbox 记录发送失败并回到 pending。 |
| DSP 恢复 | 同一 outbox 终态 delivered，按拍卖 ID 在 DSP 仅找到一条 billable 支出分录。 |
| MariaDB 停止和恢复 | SSP 对已有曝光令牌返回 503。恢复后同一曝光首次 accepted，重放 duplicate。 |
| Valkey 停止和恢复 | SSP 超过陈旧窗口后就绪探针 503，DMP 同样 503。恢复后 SSP、DSP、DMP 三者就绪探针均为 200。 |
| ClickHouse 停止和同时丢失门禁键 | 第 3 步验证受众 fail-closed、原撤回恢复和新撤回重试。 |

本轮正式 300 QPS 容量复验已通过，见 [I7-01 复验报告](capacity-acceptance-2026-11-25.md)。产品和责任方验收仍待签核。共享拓扑上的多副本恢复与权限边界属于共享部署验收。

故障恢复后启用当前 300 QPS 本地默认参数复测 20 秒。6,000 次计划中发送 5,993 次，7 次错过调度，0 次并发受限。已发全部为 HTTP 200，无传输错误。P95/P99 为 12.36/37.34 ms。填充 1,560 次、no-fill 4,433 次。原数据卷包含多次演练所发布的配置和预算状态，该次结果只能说明恢复后本地入口延迟与传输，填充稳定性与正式容量仍需固定场景验证。
