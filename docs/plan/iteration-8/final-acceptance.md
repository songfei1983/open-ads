# Iteration 8 最终验收

2026-12-01，I8-01 至 I8-04 已完成本轮定义的本机 Sandbox 交付与技术验收。最终业务候选为 `d054434`；开发分支 `codex/iteration-8` 已于 2026-12-01 合并至 `main`，合并提交 `4823db4`。不将结果扩大为生产流量批准或跨物理机容灾结论。

| 任务 | 结论 | 可复核证据 |
| --- | --- | --- |
| I8-01 依赖安全 | 四项历史告警有依据处置，实际三项漏洞修正；最终五模块含测试源码及四个 Linux 二进制扫描无已知漏洞 | [依赖核查](dependency-audit-2026-11-30.md) |
| I8-02 持续运行 | `7b507ac` 的 300 QPS、30 分钟窗口：540000 次完整投放/曝光，零 no-fill/错误，双边数量金额一致，3.789 秒排空 | [持续验收](soak-acceptance.md) |
| I8-03 发布恢复 | 最终候选重复构建摘要一致，四镜像身份核对；升级、兼容旧程序回滚及源库离线新卷恢复通过 | [构建恢复](release-recovery-acceptance.md) |
| I8-04 共享部署 | mTLS、权限/数据域、真实 A/B/C 实例生命周期、300 QPS 双 DSP 门禁和独立撤回增量恢复通过 | [共享验收](shared-acceptance.md) |

最终共享窗口 20 秒 SDK 实发 6000、曝光全部 accepted，两台 DSP 各处理 6000 次出价，零组件错误/超时，完整操作 P95/P99 为 5.467/21.693 ms。该 20 秒窗口与 I8-02 的历史 30 分钟窗口分别记录，没有混用时长或候选版本。

根因修正与失败留证见 [共享调查](shared-investigation-2026-12-01.md)：后台回收锁定扫描与结算反序死锁；出价 JSON 未读到 chunked EOF 影响 TLS 复用；自定义 transport 的 HTTP/2 及 RESP 缓冲复用。安全复审还关闭 Console operator 代理借用、域凭据过度分发、持久回调 HTTP 降级和撤回日志 GC/关闭/旧 ID 边界。

最终回归包括五模块真库 `go test -race -count=1`、`go vet`、迁移检查，无失败或跳过；Python 发布/恢复/负载工具 12 个测试通过。独立只读复审未发现阻塞项。[最终业务提交 CI](https://github.com/songfei1983/open-ads/actions/runs/46598523345) 成功，复审方未代替执行方声明自己运行了测试。

后续手动发布从固定 Git revision 构建，先用 `check-release.py` 选择 local/shared 能力门禁，再按 I8-03/I8-04 文档执行升级与恢复及共享沙箱脚本；既有组件容量入口仍为 [I7 发布前手动压测](../iteration-7/release-load.md)。保留 300 QPS 标准、实际实发统计、账务对账及失败退出码。原始备份/日志/私钥留在私有目录，公开仓库仅保存脱敏统计与校验和。


2026-12-01 合并复核：`4823db4` 已推送 origin/main，保留全部迭代提交；[合并后六项 Go CI](https://github.com/songfei1983/open-ads/actions/runs/46657043790) 与 [依赖图更新](https://github.com/songfei1983/open-ads/actions/runs/46657061239) 均成功。合并前仅清理四处脚本空行尾随空格，12 个 Python 工具测试及范围 whitespace 检查通过，无新增业务行为。
