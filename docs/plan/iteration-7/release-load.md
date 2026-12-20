# 发布前手动压测

**适用范围**　这里的 300 QPS 是每个独立组件场景的目标。操作前先区分[共享持续窗口](../../../deployments/scripts/shared-capacity.md)与[统一发布门禁](../iteration-9/release-gate.md)。本地共享回归的 100 QPS 不改变组件门槛。

每次准备 Sandbox RC 时，在专用本机单机沙箱手动执行。本套件不会从 CI 或定时器自动触发。先运行单 bidder 最小集成场景，再分别测业务组件，最后验证两个活动 bidder 的 fan-out。常规窗口为每场景 20 秒、300 次业务操作/秒，计划 6,000 次。每个场景独立出 JSON，脚本退出码为 0 表示其中的自动检查通过。

## 准备环境

1. 启动专用开发 Compose 沙箱及本机 SSP、DSP、DMP。命令固定使用 127.0.0.1 的 8080、8081、8082。账务核对通过 `docker exec` 读取所选 MariaDB 容器，请确保该容器对应这三个应用使用的开发数据库。使用可丢弃卷和合成数据。
2. 将本机已配置的 `SSP_ADMIN_TOKEN`、`DSP_ADMIN_TOKEN`、`DMP_ADMIN_TOKEN`、`DMP_INTERNAL_TOKEN` 注入当前 shell。发布脚本沿用已有沙箱凭据。DMP 场景会发布专用测试快照，账务场景会产生真实的沙箱分录。
3. 从仓库根目录执行以下命令。预算示例预留了多场景的测试空间。若要比较两版结果，保持素材、域名、预算、缓存热身、依赖和宿主资源一致。

```sh
REPORT_DIR=$(mktemp -d)
DB_CONTAINER=open-ads-mariadb
FILLED_PATH_FIXTURE_FILE="$REPORT_DIR/fixture.json" \
FILLED_PATH_DAILY_BUDGET_MICROS=1000000000 \
FILLED_PATH_LIFETIME_BUDGET_MICROS=10000000000 \
bash ssp/scripts/filled-path.sh
```

`fixture.json` 只有测试 placement、Origin、line item 和曝光金额。各压测场景用实际 API 预生成短期签名材料，临时请求语料随命令结束清理。归档 JSON 不含响应原文、凭据或签名令牌。

## 运行顺序

```sh
for scenario in sdk bid bid-no-match resolve resolve-hit resolve-miss resolve-revoked \
                outbox impression replay settlement; do
  python3 ssp/scripts/release-load.py "$scenario" \
    --fixture "$REPORT_DIR/fixture.json" --mariadb-container "$DB_CONTAINER" \
    --report "$REPORT_DIR/$scenario.json" || printf '%s: investigate failure\n' "$scenario"
done
```

双 bidder 对照单独执行。在干净的单 bidder 沙箱复用同一发布脚本再创建一套合成配置，保留两个活动端点。两个端点可指向同一本地 DSP，报告须注明该资源拓扑。为避免预算状态受前面账务场景影响，正式对照建议使用另一个独立数据卷。

```sh
FILLED_PATH_FIXTURE_FILE="$REPORT_DIR/fanout-fixture.json" \
bash ssp/scripts/filled-path.sh
python3 ssp/scripts/release-load.py fanout \
  --fixture "$REPORT_DIR/fanout-fixture.json" --mariadb-container "$DB_CONTAINER" \
  --report "$REPORT_DIR/fanout.json"
```

| 场景 | 负载与业务断言 |
| --- | --- |
| `sdk`、`fanout` | SSP 入口各 300 请求/秒，验证活动端点数量和实际下游调用次数、P95/P99 ≤100 ms、无 bidder 错误或超时，并记录填充/no-fill。 |
| `bid`、`bid-no-match` | DSP 各 300 请求/秒。为两种逻辑分别验证有出价和明确 no-bid，报告决策次数、错误和耗时。 |
| `resolve`、`resolve-hit`、`resolve-miss`、`resolve-revoked` | DMP 混合或逐组 300 resolve/秒。命中必须返回预期分群，未命中和已撤回必须为空，分别记录 P95/P99。 |
| `impression`、`replay` | 对全新有效签名事件和已预存事件分别发 300 次/秒。前者必须 accepted，后者必须 duplicate，按测试拍卖 ID 核对 SSP 事件、应付及 outbox 数量和金额。 |
| `settlement` | 预先从 DSP 获取有效出价及预算预留，每秒发送 300 个独立结算通知。要求 204，并核对 DSP 支出数量和金额。 |
| `outbox` | 以 300 个有效曝光/秒生成持久通知。开测前确认待发队列为空。首个采样显示负载结束时的交付与积压，此后逐秒统计 delivered、隔离、发送次数和最老待发年龄。要求在 drain 窗口内清空并完成双边对账。 |

`--duration 1` 只用于工具冒烟，正式使用 20 秒。`--max-p99-ms` 用于录入已确认的组件 P99 上限。`--drain-timeout` 默认 60 秒，可录入已批准的清空窗口。组件阈值和允许的持续积压在测试前记入发布单。用 `--max-end-backlog` 录入已批准的窗口末待发上限。若 outbox 在负载后仍有持续积压，即使后来清空，也要结合采样中的实际投递速率判断该配置能否长期承受 300 条/秒。

同时记录测试窗口的容器 CPU、内存、磁盘和连接状态。JSON 已采集应用指标差值、HTTP 状态、业务结果、调度失败和延迟，本机资源数据附入同一发布记录。

当 SSP、DSP、DMP 在同一个本机 Linux 沙箱容器中运行时，可追加 `--load-container "$APP_CONTAINER"`。脚本为该容器的架构编译相同的发压器，在容器内通过回环访问三个应用，结束后删除复制的临时二进制及语料。报告记录容器名。这个选项用于对照宿主调度的影响，300 QPS、20 秒、窗口内成功 WroteRequest 回调 6,000 次的门槛继续生效。窗口内允许补发迟到的计划请求，窗口结束后不补发，时间定义与分桶见下文。

发压器使用该容器网络命名空间的 127.0.0.1 和固定的 8080/8081/8082。宿主准备语料、读取指标和核对数据库必须指向同一套服务。普通 Compose 的三个独立应用容器需要另行安排共享网络命名空间，不能直接以其中一个容器跑全套场景。

曝光类语料的每条 SDK 前置请求最多尝试三次以取得合法签名，准备阶段的请求数和 no-fill 数写入 setup。准备阶段不计入正式窗口。曝光重放会先等待该沙箱原始 Outbox 结清，再开始测量。

当前报告以 `written_in_window` 核对 6,000 次实发，时间来自客户端 `httptrace.WroteRequest` 成功回调；`written_after_window` 与 `not_written` 单列。`sent`/`attempted` 保留工作协程执行次数。`sent_per_100ms` 按该回调时间分桶，窗口起止及延迟分位数一起输出。Go transport 可能在回调后刷新内部缓冲，因此该字段是客户端 HTTP writer 的记录时点。需要核对服务端到达时间时，应额外采集接收端时间戳。

`load.missed_batch_schedule` 统计发压器醒来时已超过整个测量窗口而未提交的请求，`load.missed_worker_schedule` 统计已提交给工作协程但启动时超过窗口的请求，两者相加等于 `load.missed_schedule`。`load.concurrency_limited` 单独记录达到并发上限而未提交的请求。2026-11-29 起，窗口内的迟到请求继续发送，并记录 `late_dispatches`（晚至少 10 ms）、`dispatch_max_ms` 和 `sent_per_100ms`。这次更正取消了工具额外设置的 10 ms 丢弃条件，正式标准继续为 300 QPS、20 秒内实发 6,000 次。审核时结合分桶分布与发送延迟判断负载集中情况。DSP 的预算 availability 指标供直接查询路径诊断，出价已直接调用多范围原子 reserve。

## 批处理及维护场景

快照导入、撤回清除和财务冲正使用各自的业务单位。DMP resolve 准备阶段会输出小样本导入、校验、发布及撤回耗时。较大数据量可在独立沙箱使用 `python3 dmp/scripts/load_poc.py --rows 100000 --requests 600 --concurrency 20`，报告导入行数、耗时和删除结果。该命令的 resolve 用于对照，并不设置 300 QPS。

撤回和恢复使用 `dmp/scripts/gate-drills.sh`，冲正及审计用已配置真库 DSN 的 `go test -race -count=1 ./ssp/internal/ssp/ledger ./dsp/internal/dsp/lease`。如需验证后台作业干扰，可以在另一终端运行对应在线场景，记录两个窗口的开始与结束时间。DMP 快照发布会切换当前服务快照，应使用与在线流量兼容的快照内容或独立命名空间。

各场景、状态与延迟结果只适用于所记录的沙箱拓扑和合成数据。保留失败报告，不以延迟达标替代错误、去重、隐私和对账检查。
