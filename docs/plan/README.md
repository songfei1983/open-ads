# 迭代与验收档案

实施中 · [Open Ads 深色控制台设计与 React 迁移方案](console-ui-ux.md)

提案 · [OpenTelemetry 与 Jaeger 广告链路追踪方案](opentelemetry-jaeger.md)

[文档首页](../README.md) · [实施计划](implementation-plan.md) · [P 系列后续开发](../reviews/p6-p13.md)

**未来规划（草案）**　[商业化能力 Roadmap](commercialization-roadmap.md) · [SPEC 总入口](../specs/commercialization/README.md)。不改历史验收记录。

**查当前操作**　先看[本地启动](../guides/local-development.md)、[共享压测](../../deployments/scripts/shared-capacity.md)、[发布门禁](iteration-9/release-gate.md)和 [Console E2E](../../console/README.md#发布前真实服务-e2e)。下面的旧命令、压测目标和「待确认」均以记录日期为准。

**查历史结论**　先找迭代基线和最终报告，再向前看调查、失败样本及回退记录。对应的 JSON、CSV 证据由各报告就近引用。跨版本比较前核对提交、实发量、窗口、硬件与错误预算。

| 迭代 | 主题与逐步记录 | 专项入口 |
|---|---|---|
| I0 | [契约和技术验证](iteration-0/baseline-decisions.md) | 见基线 |
| I1 | [工程底座](iteration-1/baseline-decisions.md) | 见基线 |
| I2 | [OpenRTB 请求流](iteration-2/baseline-decisions.md) | 见基线 |
| I3 | [DSP 控制面与出价](iteration-3/baseline-decisions.md) | 见基线 |
| I4 | [DMP 快照与隐私](iteration-4/baseline-decisions.md) | [概念验证](iteration-4/poc/README.md) |
| I5 | [SSP 控制面与渲染](iteration-5/baseline-decisions.md) | 见基线 |
| I6 | [曝光、账本与通知](iteration-6/baseline-decisions.md) | 见基线 |
| I7 | [预算、容量与候选验证](iteration-7/baseline-decisions.md) | [预算修正最终验收](iteration-7/budget-final-acceptance-2026-11-29.md) |
| I8 | [共享沙箱与恢复](iteration-8/baseline-decisions.md) | [最终验收](iteration-8/final-acceptance.md) |
| I9 | [发布门禁与证书轮换](iteration-9/baseline-decisions.md) | [同候选完整复验](iteration-9/docker-resized-acceptance-2026-12-08.md) |
| I10 | [控制台体验](iteration-10/baseline-decisions.md) | [界面与端到端验收](iteration-10/acceptance-2026-12-09.md) |

## I7 · 预算、容量与候选验证

### 压测与回归

- [I7-02 DSP 正向出价与曝光重放复验](iteration-7/bid-replay-retest-2026-11-25.md)
- [本机 SDK 容量验收](iteration-7/capacity-2026-11-24.md)
- [I7-01 本机 300 QPS 容量复验](iteration-7/capacity-acceptance-2026-11-25.md)
- [单 bidder 阶梯压测与连接诊断](iteration-7/capacity-diagnosis-2026-11-24.md)
- [DSP 正向出价优化与复验](iteration-7/dsp-bid-optimization-2026-11-26.md)
- [I7-02 正式组件压测结果](iteration-7/i7-02-formal-2026-11-25.md)
- [I7-02 实发缺量与结算长尾排查](iteration-7/load-root-cause-2026-11-26.md)
- [修正发压器窗口内漏发](iteration-7/load-window-correction-2026-11-29.md)
- [发布前手动压测](iteration-7/release-load.md)

### 预算与结算

- [DSP 预算修正与合并方案](iteration-7/budget-correction-plan-2026-11-28.md)
- [预算修正第 2 至 4 步](iteration-7/budget-runtime-lifecycle-2026-11-29.md)
- [预算修正第 1 步](iteration-7/budget-step-1-2026-11-29.md)
- [DSP 首次结算减少 InnoDB 写入](iteration-7/dsp-first-settlement-writes-2026-11-26.md)
- [DSP 结算热状态缓存](iteration-7/dsp-valkey-settlement-cache-2026-11-26.md)
- [SSP Outbox 吞吐优化与复验](iteration-7/outbox-optimization-2026-11-25.md)

### 评审与值班

- [Iteration 7 合并前复审](iteration-7/merge-review-2026-11-28.md)
- [Iteration 7 沙箱验收与值班手册](iteration-7/operations.md)
- [Iteration 7 第 3 至 5 步验收证据](iteration-7/release-evidence.md)
- [Iteration 7 单机沙箱安全、运维与产品验收](iteration-7/security-operations-product.md)


## I8 · 共享沙箱与恢复

### 构建与恢复

- [I8-01 依赖安全核查与修正](iteration-8/dependency-audit-2026-11-30.md)
- [I8-03 构建与恢复验收](iteration-8/release-recovery-acceptance.md)
- [I8-03 构建、升级与恢复设计](iteration-8/release-recovery-plan.md)

### 共享与持续测试

- [I8-04 共享沙箱验收](iteration-8/shared-acceptance.md)
- [I8-04 共享容量调查](iteration-8/shared-investigation-2026-12-01.md)
- [I8-04 独立共享沙箱准入设计](iteration-8/shared-sandbox-plan.md)
- [I8-02 持续运行验收](iteration-8/soak-acceptance.md)
- [I8-02 首轮持续窗口与调查](iteration-8/soak-investigation-2026-11-30.md)
- [I8-02 持续运行测试设计](iteration-8/soak-test-plan.md)


## I9 · 发布门禁与证书轮换

### 发布门禁

- [I9-04 证书轮换与恢复演练方案](iteration-9/certificate-rotation-plan.md)
- [I9-01 CI 基线验收](iteration-9/ci-baseline-acceptance.md)
- [I9-01 CI 基线修正方案](iteration-9/ci-baseline-plan.md)
- [I9-02 统一手动发布门禁验收](iteration-9/release-gate-acceptance.md)
- [I9-02 统一手动发布门禁方案](iteration-9/release-gate-plan.md)
- [手动运行 I9-02 发布门禁](iteration-9/release-gate.md)
- [I9-03 最终候选持续共享验证方案](iteration-9/shared-soak-plan.md)

### 本机与执行环境

- [受控本机同候选完整复验](iteration-9/controlled-local-revalidation-plan-2026-12-05.md)
- [本机受控复验与资源调整待确认](iteration-9/controlled-local-review-2026-12-05.md)
- [Docker资源调整后同候选复验](iteration-9/docker-resized-revalidation-plan-2026-12-07.md)
- [I9-03 本机开发验收档位（负责人已确认）](iteration-9/local-acceptance-plan.md)
- [I9-03 本机持续共享验证验收](iteration-9/local-acceptance.md)
- [I9 最终复验环境选择（负责人已确认）](iteration-9/native-runner-proposal.md)
- [I9 原生 ARM64 复验与诊断结论](iteration-9/native-runner-review-2026-12-04.md)
- [I9-03 后续运行环境方案（待选择）](iteration-9/shared-runner-proposal.md)

### DMP 与连接池

- [I9 DMP组件延迟放宽档位（负责人已确认）](iteration-9/dmp-relaxed-acceptance-plan-2026-12-04.md)
- [DMP放宽规格实施与首次复验](iteration-9/dmp-relaxed-review-2026-12-04.md)
- [300 QPS定速连接容量对照](iteration-9/resolve-paced-pool-plan-2026-12-05.md)
- [定速实验复核与完整验收候选](iteration-9/resolve-paced-pool-review-2026-12-05.md)
- [DMP逐阶段长尾诊断方案](iteration-9/resolve-phase-diagnostic-plan-2026-12-04.md)
- [DMP阶段诊断与查询改进](iteration-9/resolve-phase-review-2026-12-05.md)


## I10 · 控制台体验

### 能力范围

- [I10 控制台能力与数据来源](iteration-10/capability-matrix.md)
