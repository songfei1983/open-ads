# P4.1–P4.3 样本、离线基线与 Go 一致性验证

2026-12-14，日本时间。仅限本地单租户试验。当前竞价仍按固定 CPM 执行。

## 数据契约

[样本查询](../../dsp/offline/samples.sql) 只读关联 DSP 消耗、计费、SSP 曝光、点击和 DSP 订单。按租户筛选并按曝光来源去重。以 UTC 曝光时间切分，训练截止为 split，测试截止为 asof。未成熟样本整体排除。只输出任务、分组、广告位、总数和正例数，不导出用户、订单或点击标识。

- CTR 暂用曝光后 24 小时内的点击，左闭右开。点击早于曝光的异常记录排除。与不限制点击时间的运营报表口径有别。
- CVR 只取上述点击。点击后 7 天内有同广告主、同币种购买即为正例，多单、多版本只计一次。计购买行为，退款不改变该标签，不能直接估计净收入。
- 单一特征为 SSP 请求已提供的 imp.tagid。训练采用带 L2 的分组二项逻辑回归，固定截距取平滑全局先验，未知广告位回退到先验。对照组为带 10 个先验样本的分桶。
- 本地执行时 demo 租户 10 次曝光、2 次点击，split 取执行前 8 天，查询返回 0 个成熟分组。未生成真实模型。正式使用前还需处理迟到事件水位、异常点击审计和训练授权。不同租户不能混用同一份文件。

## 复现

在仓库根目录执行。Database 测试依赖本地 open-ads-mariadb，用内联 CTE 替代业务表，不写数据。

```sh
uv venv --python 3.12 tmp/p4-venv
uv pip install --python tmp/p4-venv/bin/python -r dsp/offline/requirements.txt
tmp/p4-venv/bin/python -B -m unittest discover -s dsp/offline -v
tmp/p4-venv/bin/python -B dsp/offline/baseline.py dsp/offline/synthetic.tsv tmp/p4-results --synthetic --tenant 00000000000000000000000000000001
go test -race ./dsp/...
```

本地真实分组核对命令如下。无成熟记录时客户端可能不输出列头，禁止将空结果当成零转化样本。

```sh
{
  echo "SET @tenant=UNHEX(LPAD('1',32,'0')), @asof=UTC_TIMESTAMP(6), @split=UTC_TIMESTAMP(6)-INTERVAL 8 DAY;"
  cat dsp/offline/samples.sql
} | docker exec -i open-ads-mariadb sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -B'
```

## 合成测试结果

| 任务 | 模型 | 测试数 | 正例 | LogLoss ↓ | AP ↑ | ECE ↓ |
|---|---|---:|---:|---:|---:|---:|
| CTR | 分桶 | 15000 | 1120 | 0.2631974 | 0.087655 | 0.000348 |
| CTR | 逻辑回归 | 15000 | 1120 | 0.2631971 | 0.087655 | 0.000351 |
| CVR | 分桶 | 1120 | 66 | 0.2215905 | 0.074043 | 0.001892 |
| CVR | 逻辑回归 | 1120 | 66 | 0.2215718 | 0.074043 | 0.001920 |

AP 是按召回增量加权的阶梯式 PR 面积，同分合并，无正例记 null。ECE 使用十个等宽区间。report.json 同时输出每个广告位、已知和冷启动结果。合成数据只验证管线，两种模型 AP 相同，逻辑回归的 ECE 略高，暂无收益提升证据。

5 项 Python 测试通过，含 MariaDB 时间边界、跨租户、迟到与重复订单。DSP 全模块 race 通过。[Go 读取器](../../dsp/internal/dsp/prediction/model.go) 用可信配置提供的 SHA-256 校验原始 JSON。原 schema 1 固定合成制品版本为 ec1992ab0780000d1b6b7f2199b3b0fff7ee58efad0967509aab2ef3eb218960。两个已知广告位和一个冷启动广告位的两类概率分别与 PyTorch float64 比较，绝对差均小于 1e-12。合成标记由训练参数指定，必须保留 --synthetic，摘要本身不证明数据来源。

## 下一步

将 Go 打分器接入 DSP 影子路径，按租户绑定受信模型版本，观测耗时、失败和冷启动率。当前只使用广告位，同一广告位内所有候选分数相同。需增加请求时可得的候选特征并验证真实数据后再评估排序、目标 CPA 和 ROAS。尚未执行在线影子压测或收益实验。

## P4.4 本地影子推理 · 2026-12-14

默认关闭。离线命令新增必填的 --tenant，取训练查询同一租户的 32 位小写十六进制 ID。聚合 TSV 不含租户字段，训练人员必须保证来源与参数匹配。schema 2 把租户写入摘要覆盖范围。旧版仅用于离线对照。模型路径和 SHA-256 从可信部署配置提供，启动时读取一次，文件上限 16 MiB。租户不匹配、摘要或文件错误时拒绝模型并继续固定 CPM 出价。

本地开发 Compose 可使用以下参数。重建 DSP 会重新领取预算租约，避免短时间反复重启。

```sh
DSP_SHADOW_MODEL=/src/internal/dsp/prediction/testdata/tenant.json \
DSP_SHADOW_SHA256=ad579c58801272cfb3264276b9681fdd0b96575484a94dfd7a92f1eaab777638 \
docker compose -f deployments/docker-compose.yml up -d --no-deps dsp
```

仅 ENVIRONMENT=development 允许合成模型。项目环境默认 development，非开发环境须显式设置 ENVIRONMENT。回滚时清空两个 DSP_SHADOW 参数并重建 DSP。验证 /metrics 中 open_ads_dsp_shadow_info 的 state 为 active、rejected 或 disabled。

仅在正向出价写入 HTTP 响应后，同步读取第一条 imp.tagid 并在内存中打分，不追加数据库操作或预算申请。写入响应不保证客户端已收到，处理器仍有少量额外耗时。任一模型使用先验即计为冷启动，缺失或无效广告位单独计数。以下为单实例 5 分钟均值，分母为零时无样本。

```promql
rate(open_ads_dsp_shadow_pctr_total[5m]) / rate(open_ads_dsp_shadow_scored_total[5m])
rate(open_ads_dsp_shadow_pcvr_total[5m]) / rate(open_ads_dsp_shadow_scored_total[5m])
rate(open_ads_dsp_shadow_cold_total[5m]) / rate(open_ads_dsp_shadow_scored_total[5m])
rate(open_ads_dsp_shadow_duration_seconds_total[5m]) / rate(open_ads_dsp_shadow_scored_total[5m])
```

预测均值以出价为分母。尚未关联实际曝光及成熟转化，不能直接与点击后 CVR 比较。指标不含广告位、请求或用户 ID。

### 复验

- Python 5/5、Compose 配置、DSP go vet 和 race 通过。TestShadowIsolation 对照开关、生产环境合成模型、跨租户、错误摘要和缺文件。相同请求的响应体逐字节一致，决策次数未增加。
- TestAudienceThroughBidRoute 使用本地预算分配器，四次出价产生四次打分。受众单元一次预占 2,000，普通单元三次共预占 3,000，日预算和累计预算分别剩余 98,000 和 97,000 微单位。
- Apple M4，固定决策器、httptest、三轮 300 ms 的 BenchmarkShadowBid，关闭中位值 6.882 µs/op，开启 8.046 µs/op，分配 123→124 次/op。包含请求构造与响应序列化，不包含网络、Valkey 或真实竞价。复现命令如下。

```sh
go test -run TestShadowIsolation -bench BenchmarkShadowBid -benchtime=300ms -count=3 ./dsp/internal/dsp/adapter/http
```

本轮未给运行中的 Compose 实例启用模型，未执行 300 QPS 持续门禁。后续需验证真实模型与候选特征、成熟标签校准和线上负载，再决定是否调整竞价。
