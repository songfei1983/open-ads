# Iteration 7 合并前复审

2026-11-28。审查分支 `codex/iteration-7`，源码提交 `ff62110`，对照本地 `main` 的 `e8929ae`。覆盖分支差异、预算授予与预留、结算回执、首次结算、Outbox、DMP 撤回及保留任务、发压和验收记录。

当前预算验收未通过，合并条件尚未满足。两个预算缺陷在 main 已存在，本分支重构和吞吐优化沿用了相关行为。首次结算的 300 QPS 完整窗口已经通过，预算正确性需要独立关闭。

## P1 跨实例授予重复额度

`dsp/cmd/dsp/main.go:352` 从 ListBudgets 获取 AvailableMicros，直接以此构造 Valkey LeaseGrant。授予未调用 SQLBudgetStore.AllocateLease 扣留数据库额度，Valkey 租约键又包含实例 incarnation。两个实例或有未完成预留时的进程重启均可能重新取得同一份额度。

在隔离 MariaDB 与 Valkey 上，创建 daily 上限 100 的账户，再按监督器相同的 ListBudgets、InstallLease、ReserveForBid 调用顺序让两个不同 owner 各预留 80。两个预留均成功，合计 160，SQL leased_micros 为 0。断言“预留合计不能超过 100”的临时诊断测试失败，明确复现了风险。它与此前 12,004 条 leased_underflow 的授予链路一致，后者不能只按噪声清理。

修复应从权威预算账户原子授予有限额度，使用可追踪的租约身份，并定义安装失败、续期、进程重启及未决预留的恢复。验收应覆盖两个 DSP 同时授予和预留，断言 spent + leased 不超过预算上限，正常结算不产生 underflow。

## P1 日预算耗尽后可跳过该范围

`dsp/internal/dsp/decision/fixture_decisioner.go:214` 仅将 AvailableForBid 大于零的预算范围放入 demands。若日预算为零而总预算仍为正，返回的 demands 只包含 lifetime，原子预留就没有机会拒绝已耗尽的日预算。

用内存 BudgetAllocator 安装 daily 1、lifetime 10。首次请求按两个范围各扣 1。第二次调用 budgetDemands 后再 ReserveForBid，仍成功，结果只含 lifetime。断言“daily 耗尽须停止预留”的临时诊断测试失败。

修复应从投放配置确定所有适用预算范围。已耗尽和未配置须有明确不同的处理，所有适用范围在一次原子操作中检查并扣留。保留有证据支持的旧配置兼容路径。

## I7-02 当前版本的重放实发证据待补

最近源码版本已有首次结算 6,000 次的通过记录。曝光重放的最近窗口分别实发 5,999、5,991、5,989 次，收到的请求全部 duplicate，分录无新增。此前完整实发记录来自 d4f8bc7。11 月 28 日未重新执行 300 QPS 正式压测。

发压缺量已由固定响应的本机端点复现。先证明发压器能在同一拓扑、20 秒内完整发出 6,000 次，再对修复后的候选版本复验重放。保持原窗口和实发门槛。

## 验证结果及范围

- 五模块非缓存 race 及 vet 通过。
- DSP 使用新建的隔离 MariaDB、Valkey 执行真库测试，结算回执命中、冲突回退和无缓存持久重放通过。
- SSP、DMP、identity、Console 本轮执行常规测试。SSP MariaDB 和 DMP ClickHouse 的环境变量未注入，相关真库用例本轮跳过。历史真库证据仍见既有报告。
- 两个临时诊断用例以预算不变量为断言，均在当前代码下失败。诊断文件已清理，测试容器已停止。
- `git diff --check main...HEAD` 通过。本轮只归档审查证据，未改业务逻辑。结算回执默认关闭和数据库历史代号轮换要求继续适用。

另有继承自 main 的恢复风险。ValkeyReserver 在远端安装成功前更新本地 grants；安装失败或 Valkey 存储丢失后，后续可能只更新 expires_ms，无法恢复余额。源码定位为 valkey_reserver.go:55 和 valkey_allocator.go:248。本轮仅作代码核对，仍需以有效出价验证恢复。

2026-11-29 后续处理完成。双范围检查、持久额度授予及恢复已修正，两项预算缺陷和当前版本曝光重放的阻塞均关闭。详见 [最终复验与合并审查](budget-final-acceptance-2026-11-29.md)。
