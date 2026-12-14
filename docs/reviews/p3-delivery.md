# P3 投放决策变更记录

2026-12-14 · 受众、召回与预算 · 基线 5c91be6

## P3.1 受众

DSP 投放单元 targeting 新增 include_segments、exclude_segments，最多合计 100 个互异 ID，区分大小写。任意包含命中即可，排除优先。只配置排除也需要有效受众。匿名、撤回后无标签、解析失败、签名无效时受众投放单元不出价，普通上下文广告沿用原规则。SSP 原有更严格的拒绝策略不变。匹配只针对 DMP 实际返回的标签，受上游返回数量限制。

配置同租户 SSP、DSP 的 OPENADS_AUDIENCE_KEY（独立随机密钥，至少 32 字节）。仅为 SSP 的 DSP_URL 加 /openrtb2/bid 所指端点签名，签名绑定请求正文、租户和秒级时间，允许正负 5 秒时差。未配置时不信任任何请求标签。仅接受 openads-dmp 来源。短期签名不替代传输加密、权限控制或防重放。未改变原有 SSP 标签分发范围。现有匿名 demo 无需密钥。

通过 identity、SSP、DSP 的 Go 竞态测试，覆盖伪造、跨租户、过期、配置冲突、包含和排除优先级。未连接真实用户标识。

## P3.2 快照召回、排序与预算回退

Register / Activate 在激活前构建按 CPM 降序、同价 ID 升序的域名、尺寸和包含标签索引。请求选取最短的候选列表组合并合并通配项，仍逐条检查上下文、授权、排期、素材和币种。候选与原快照隔离。缺少版本时保持不出价。已发布快照不增加数据库读取。

DSP_BUDGET_FALLBACK 默认 false。开启时仅在明确 ErrInsufficientBudget 后考虑下一个合格单元，最多两次预留。首次结果不明、请求取消、剩余时间不足时不回退。改动不涉及 SSP 裁决或结算公式。

验证命令（dsp 目录内）

```sh
go test -race ./internal/dsp/decision ./internal/dsp/snapshot
go test -run '^$' -bench BenchmarkRecall -benchtime=150ms -benchmem ./internal/dsp/decision
```

100、1000、10000 个单元的 54 组域名、尺寸、标签组合候选顺序与独立扫描结果一致。预算测试覆盖默认关闭、额度不足、未知错误、仅一次回退和耗尽。Apple M4 首轮微基准中索引取首个匹配项耗时约 264、638、577 ns，全扫描并排序全部匹配项耗时约 2657、33103、415176 ns。两组输出工作量不同，不能据此推断端到端加速倍数。未覆盖所有候选均不合格时的尾延迟。
