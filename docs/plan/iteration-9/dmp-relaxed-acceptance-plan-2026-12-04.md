# I9 DMP组件延迟放宽档位（负责人已确认）

2026-12-04，负责人要求“放宽规格”，并确认采用推荐范围：仅放宽DMP独立组件的延迟，继续执行300 QPS和原正式持续窗口。本轮使用显式`--component-latency-profile dmp-relaxed`；CLI默认`standard`仍执行原100ms限制。历史原生四次失败不重评、不覆盖，放宽后的候选必须重新完整执行。

## 正式标准

| 项目 | 本轮确认值 |
| --- | --- |
| DMP组件 | resolve / resolve-hit / resolve-miss / resolve-revoked，P95≤200ms、P99≤500ms |
| 其余8组件 | SDK、bid、no-match、Outbox、曝光、重放、结算、fanout，P95/P99≤100ms |
| 各组件负载 | 300 QPS、20秒、6000次窗口内实写；业务断言、错误和对账检查均须通过 |
| 共享持续负载 | 独立120秒预热、300 QPS×1800秒、540000次主请求实写；SDK与完整操作P95/P99≤100ms |
| 共享拍卖容差 | 沿用已确认local-dev：总成功率≥99.9%、每分钟≥99%；只容许规定的拍卖no-fill/已分类超时 |
| 曝光与账务 | 发出的曝光全部明确accepted；双方原始分录数量与实际accepted一致，金额为accepted×4200 micros；预算、underflow、隔离零差错 |
| 错误与安全 | HTTP500、notice失败、未知错误继续阻断；mTLS/角色/租户拒绝、实例替换、六阶段轮换及独立恢复仍须通过 |
| Outbox与资源 | 峰值积压≤600、最老≤5秒、60秒内排空；采样覆盖、空间、OOM/重启/内存边界保持 |

本次是DMP组件压测准入条件调整，不延长线上SDK/竞价deadline，也不让投放链路等待500ms。业务代码、连接池、SQL、缓存和重试策略保持。

## 程序化入口及留证

```bash
python3 deployments/scripts/release-gate.py \
  --revision <固定完整提交> \
  --rollback-revision d054434e4d3b1160505c335302ed1fa32611c0ed \
  --arch arm64 --label <全新标签> --output /tmp/<全新私有目录> \
  --sustained --acceptance-profile local-dev \
  --component-latency-profile dmp-relaxed --rotate-certificates
```

统一报告与组件报告显式标记`component_latency_profile=dmp-relaxed`，逐场景保留实际P95/P99及两项上限。子发压报告同时验证P95和P99，父级重新核对数值、完整12场景、revision、实发数量及全部业务断言；档位不一致、阈值冒用、非有限值或越界均阻断。SDK等其余组件不能继承DMP放宽条件。

完成scope为`I9-02-dmp-relaxed+I9-03-local-dev+I9-04`，仅在同次完整门禁通过后清空待验收。报告仍为`strict_capacity_accepted=false`、`standard_component_latency_accepted=false`、`release_approved=false`；不声称原100ms组件标准通过，不自动合并发布。

GitHub原生ARM64手动入口已显式增加该参数，普通推送仍跳过；CI通过后用`[run-release-acceptance]`标记启动固定候选。工件继续只上传认证密文和安全inventory，私钥留本机，失败保存原始证据。

## 验证顺序

先完成工具边界/档位/隐私/失败退出回归和工作流静态检查，提交后等待七项CI通过；随后固定新候选执行完整八阶段、12组件、30分钟、轮换及恢复。旧失败的数值落入新范围仅说明新标准覆盖该延迟等级，不等于新候选已经通过或I9已经完成。

## 首次实际复验结果

固定`8c9ed37`已实际执行，新200/500ms阈值生效；resolve-hit的6000次实写及响应全部正确、P99 344.768725ms通过，但P95 332.758019ms超过200ms而失败。共享30分钟和轮换尚未执行，I9仍未完成。见[本次结果](dmp-relaxed-review-2026-12-04.md)；标准继续保持已确认值，不自动追随峰值。
