# 共享压测的持续观测模式

通过 `shared-sandbox.py --sustained` 发起 300 QPS、120 秒预热和 1,800 秒正式窗口。原有发布包、镜像与沙箱参数照旧。20 秒短窗使用同一采样器。strict 和 local-dev 均默认持续观测，无需额外开关。

HTTP 500、通知失败、竞价错误及超时会记录在报告中。第一次超过组件门槛时采集诊断，发压继续。预热业务检查也延后判定，预热与正式窗口独立计数。正式窗口结束后最多等待 60 秒排空 Outbox，获取最终账本和指标，逐项验收。任何未通过的验收项仍会返回非零退出码，不能作为发布通过证据。

预算错误、下溢、预热对账失败、无法建立干净基线、磁盘余量不足、容器内存达到 95%、关键监控失效或发压器故障仍可中止。不会在无法核实资金安全时继续发压。

## 如何读取输出目录中的 capacity-report.json

- `window_completed` 表示发压器已结束并返回预定窗口的结果。实际发量查 `load.written_in_window`，验收结论查 `passed` 和 `failed_checks`。
- `warmup_checks` 和 `warmup_component_deltas` 记录预热结果。预热流量不计入正式窗口。
- `samples[].component_error_deltas` 是相邻采样间的原始计数器增量。首个采样从正式基线开始。负值可能表示计数器重置。
- `triggered_component_errors` 保存首次采样触发诊断时超出门槛的计数。`component_error_totals` 保存正式基线到排空结束的原始净变化，包含最后一个采样点之后的变化。不同组件可能记录同一个错误，不能直接相加。
- `final` 为窗口结束后的完整快照。提前中止时尽量保存 `partial_final`。原始报告和诊断留在私有输出目录。

回归测试使用模拟时钟和发压器注入故障。执行 `python3 -B -m unittest discover -s deployments/scripts -p 'test_shared*.py'`。
