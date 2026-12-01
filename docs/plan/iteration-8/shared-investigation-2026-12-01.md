# I8-04 共享容量调查

本页保留正式未通过记录，不用后续成功覆盖历史。范围为同一台 6 vCPU、3.825 GiB Linux/ARM64 Docker VM，独立服务容器、原生 mTLS、两真实 DSP，各 300 QPS，SSP 300 次完整 SDK/曝光操作每秒。原 bidder 50 ms、预算 reserve 25 ms 截止时间保持。[结构化证据](shared-investigation-results-2026-12-01.json)。

## 已确认的程序死锁

首次冷窗口 6000 实发、5971 accepted；补热身的双 bidder 窗口 5968 accepted，未通过。独立诊断曾全受理，但有组件错误，因此未签收。

从同一失败库捕获 `SHOW ENGINE INNODB STATUS`，2026-12-01 00:55:50 UTC 的事务 203115 与 203169 形成环：结算持 daily 租约主键锁，等待 lifetime；后台回收扫描持 lifetime 主键锁，等待 daily。两行是同一 owner 的尚未到期风险；等待都为 PRIMARY 记录锁。不是已证明的 account 外键死锁，也不能根据 CPU 平均值归为机器容量上限。

修复前先增加确定性真库测试：另一个事务锁住 live lease，`ReclaimExpiredLeases(now)` 应返回 0；旧实现实际等待 1 秒后 deadline exceeded。修复把锁定范围扫描改为无锁候选读取，关闭结果集后，每条候选独立 RC 事务以完整主键重读并复核 grace/status，再更新对应账户和租约。续期抢先或另一回收者已完成时跳过，保留原释放金额语义。不新增 DDL、不增加业务重试掩盖死锁。

修复后同一测试 0.02 秒通过，双回收者对两条 scope 租约的计数合计 2、剩余 leased 为 0；五模块真库 race/vet、迁移通过。完整共享窗口仍需对修复后的镜像复验；源码修正本身不能替代运行验收。

## 剩余长尾的定位边界

`62ac7d7` 首次共享复测依然出现 116 no-fill，6000 实发无传输错误；保留该失败。后续按相同条件对照 Go 执行线程与 GC 停顿，并在断言前先落盘所有组件指标，避免失败时丢诊断。实际结论随完整复测补录，不提前认定硬件或服务硬上限。


## 已确认的 TLS 连接流失

对照 GOMAXPROCS 从 6 降为 2 未通过：同一修复后数据上分别 5899、5797 accepted，P99 210.901/527.104 ms。拒绝把这次线程调整写成优化结果。GC 日志显示默认 SSP 20 秒内 585 次 GC、结算 DSP 1097 次，提示频繁分配；并非只看堆大小。

顺着出站读响应代码定位到 `json.Decoder.Decode` 完成一个文档后直接 Close，没有读到 chunked 消息结束和 trailer。确定性 TLS 测试在旧实现的 10 次顺序出价里打开 6 条连接；尾随第二个 JSON 文档、超过限制的尾部空白也被旧实现接受。现改为最多 1 MiB+1 的有界完整读取、校验上限并拒绝尾随文档，保证正常响应读到 EOF；DMP 客户端同类路径同步修正。修正后 10 次顺序出价只用 1 条 TLS 连接，原 auction/DMP 回归重复 10 次通过。正式容量效果仍待复验；未更改 GOMAXPROCS、TLS 安全参数或业务截止时间。


后续完整复测仍失败，因此继续取证，没有把连接单测成功等同容量通过。临时诊断程序仅在各容器回环启用 pprof，未进入仓库或发布包。20 秒观察到 SSP 新增 1821 个 TCP ActiveOpens、结算 DSP 新增 1523 个 PassiveOpens，存在大量连接重建；分配剖面还指向每次 Valkey 命令重新创建 4 KiB reader 的热点。采取两个有证据的改动：原生 mTLS transport 显式允许标准 HTTP/2 复用（自定义 TLS transport 默认不保证尝试），Valkey 池连接保留自己的 RESP reader。真实 HTTP/2 协商测试及连接取消/重用回归通过；容量效果继续以正式复验判定。不保留 GOMAXPROCS 调整或诊断 listener。


## 正式复验结论

`d054434` 的 s12 使用全新数据、原线程数与截止时间，20 秒 6000 SDK 实发、6000 完整曝光受理，双方账本各 +6000，两个 DSP 各 +6000 出价。SSP bidder、两 DSP 决策/预算/HTTP 错误及超时均为 0，完整操作 P95/P99 为 5.467/21.693 ms。源库离线撤回恢复和安全拒绝场景也全部通过，见 [共享验收](shared-acceptance.md)。不单独把组合优化的全部收益归因于某一开关；连接计数、协议协商和 RESP 取消/复用测试分别证明其行为，正式结果证明组合部署达标。

测试驱动还经历网络地址池、readiness 前置条件、严格证书字段和凭据白名单漏传等失败，均留在 `/tmp/openads-i8-shared-s*.log`，JSON 列出对应 attempt。公开报告不包含测试私钥、token、原始主体或完整数据库备份；编译变量重名的首次回归失败保留在 `/tmp/openads-i8-response-body-realdb.log`，修正后完整回归为 `...-final.log`，最终全模块复核为 `/tmp/openads-i8-final-realdb.log`。
