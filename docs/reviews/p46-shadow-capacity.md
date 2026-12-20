# P4.6 · 双 DSP 影子推理容量复验

## 测试范围

使用同一份 Linux/arm64 应用构建，固定 300 QPS，双 DSP 实际扇出，每次 SDK 请求触发两个竞价决策，成交后只生成一笔曝光结算。应用间启用 mTLS，各轮使用独立 MariaDB、Valkey、ClickHouse 数据卷。主机为 macOS arm64，Docker 配置 8 CPU、约 7.72 GiB 内存。完整操作耗时含 SDK 和曝光，打分耗时由 DSP 进程内计数器独立测量。

采用现有 local-dev 门槛和持续观测模式，短测预热 5 秒、正式 20 秒，长测预热 120 秒、正式 600 秒。正式窗口与预热分开记账。长测只开启影子模型，不用跨窗口差异推断因果。30 分钟正式发布验收独立执行。

## 复现

先按项目构建流程为同一提交生成 release.tar.gz、manifest.json 以及四个 openads-i8-* runtime 镜像。使用本地工作区根目录，RELEASE 指向发布包目录，TAG 为镜像标签，RUN 为每次新建的私有输出路径。下列命令只停止并释放对应测试项目的容器和网络，保留数据卷，避免占用演示端口。若脚本中途失败，先检查该轮日志和报告，再对同一项目执行清理。

```bash
set -euo pipefail
umask 077
RUN=$(mktemp -d "$PWD/tmp/shadow.XXXXXXXX")
PREFIX="shadow$(date +%s)"
run_shadow_case() {
  local name=$1
  shift
  local label="$PREFIX-$name"
  python3 -Bu deployments/scripts/shared-sandbox.py \
    --label "$label" --release "$RELEASE" --image-tag "$TAG" \
    --output "$RUN/$name" --acceptance-profile local-dev --alternate-ports "$@"
  docker compose -p "openads-i8-shared-$label" -f "$RUN/$name/compose.json" down --remove-orphans
}
run_shadow_case off
run_shadow_case on --shadow-fixture
run_shadow_case long --shadow-fixture --sustained 10
python3 -B deployments/scripts/shadow_comparison.py "$RUN/off" "$RUN/on" "$RUN/long" > "$RUN/summary.json"
```

- 备用端口仅绑定回环地址。SSP 28080，DSP 28081 和 38081，DMP 28082，Console 28083。未启用备用端口时原端口不变。
- 沙箱显式清空宿主模型配置。仅 local-dev 可选用只读挂载的合成模型。已知广告位探针复用压测前的正向竞价请求，分别检查两个实例上 pCTR、pCVR 和冷启动次数。正式流量使用沙箱生成的随机广告位。
- 汇总器核对应用提交、价格、模型摘要、每个实例的决策与打分增量、两端账本和排空状态。报告中的 known_probe 只表示该轮是否额外运行了压测前的已知广告位检查。原始私有目录含凭据、证书与日志，不纳入 Git。

## 2026-12-14 实测记录

应用提交 c56808c6dfd6e92ccf7fd5542c606fbdb4c9d7ba，发布包 SHA-256 为 f1bc1dd064a578eb6eb00435c32762c261a173f8b5bafcabc261a29f95b3e59a。各实例的二进制与发布清单核对一致。前 3 轮在该提交的临时导出目录设置备用端口和模型挂载，随后将这两项整理为仓库脚本选项，并补测已知广告位。首次开启模型时 Docker 地址池耗尽，未发压。释放已停止的基线沙箱网络后使用新项目重跑。未清空原演示库。

| 模式 | 正式时长 | 窗口内实发 / 曝光成功 | 完整操作 P95 / P99 | 双方各新增微美元 |
| --- | ---: | ---: | ---: | ---: |
| 关闭 | 20 s | 6,000 / 6,000 | 7.709 / 10.401 ms | 25,200,000 |
| 开启 | 20 s | 6,000 / 6,000 | 6.780 / 9.628 ms | 25,200,000 |
| 开启 | 600 s | 180,000 / 180,000 | 7.134 / 14.458 ms | 756,000,000 |

短测各实例均打分 6,000 次，均值约 1.63 µs。单组顺序对比受机器负载影响，无法判断启用模型会提高吞吐量。持续窗口 SDK P99 为 5.249 ms，Outbox 采样峰值 249 条，结束排空检查约 0.095 s，最终待发、隔离、预算不一致及下溢均为 0。

### 单次超时

日本时间 13:58:49，DSP A 在预算预占时读取 Valkey 响应超时，耗时 25.164584 ms。决策错误、决策超时和预算预占超时计数都增加 1，属于同一次失败。该请求未执行影子打分。两个实例各决策 180,000 次，A 打分 179,999 次、B 打分 180,000 次，分别平均 1.931 和 1.963 µs。无效广告位计数为 0。所有主请求最终都有接受的曝光。现有 local-dev 容许此类单实例超时，严格零组件错误要求未满足。没有调整超时限额。现有证据仅定位到读响应超时，无法区分进程调度、网络或 Valkey 执行延迟。

### 模型效果边界

正式窗口 359,999 次打分全部为新广告位，pCTR 均值 7.50425%，点击后 pCVR 均值 6.05859%，均为合成训练先验。不得用其推断实际点击率、转化率或商业收益。另行只读核对本地演示租户，13:45 JST 有 10 次曝光、2 次点击、0 笔订单，按 24 小时和 7 天窗均无成熟样本。已运行 samples.sql，未产出成熟分组。模拟流量独立保存，不进入训练。继续保持真实出价策略不变。

### 已知广告位补测

两个实例各自对第一个合成广告位成功打分，增量 pCTR 0.050043183、pCVR 0.098935815，误差在 1e-9 以内，冷启动与异常标签计数均未增长。随后同一沙箱完成 20 秒 6,000 次随机广告位回归，全部曝光成功，完整操作 P99 9.322 ms。已知广告位为功能探针，未进行持续热广告位负载测试。

[四轮脱敏结果](results/p46-shadow.json)保留各轮原始容量报告的 SHA-256。若复现第四轮，可执行 `run_shadow_case probe --shadow-fixture`，汇总时附加 `--probe "$RUN/probe"`。脚本相关测试 25 项、SDK 发压器竞态检查和 go vet 均通过。
