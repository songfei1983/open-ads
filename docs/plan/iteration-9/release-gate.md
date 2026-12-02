# 手动运行 I9-02 发布门禁

在本机 Docker 沙箱执行，保持回环 8080、8081、8082、8083、18081 空闲。需要 Git、Go 1.27.4、Python（支持 tarfile 的 data filter）、Docker Compose、OpenSSL、curl、bash、make、ps。首次执行可能下载官方 Go 模块和既有固定摘要基础镜像。只启动可丢弃的合成测试数据，不连接生产实例。

先提交要测试的代码，从仓库根目录手动运行：

```sh
python3 deployments/scripts/release-gate.py \
  --revision HEAD \
  --rollback-revision d054434 \
  --arch arm64 \
  --label rc-20261202-a \
  --output /tmp/openads-rc-20261202-a
```

示例回滚版本是已完成 I8 共享能力验收的检查点。实际发布时填写已批准且兼容当前 schema/托管租约协议的旧版本。架构须等于本机 Docker 原生 Linux 架构；AMD64 主机使用 amd64。两个 revision 会解析为不同的完整 commit 并写入报告；源码从提交导出，不读取未提交修改。

退出码为 0 表示 I9-02 的八个阶段全部完成：预检、源码质量、源码漏洞、重复构建和二进制漏洞、四镜像身份、升级/回退/离线恢复、12 项组件容量、共享 mTLS 与撤回增量恢复。组件各 300 QPS / 20 秒，按窗口内实际写入 6000 次判断，检查 P99 ≤100 ms 和场景业务断言。组件 fanout 使用同一个 DSP 的两个端点；共享阶段使用真实独立 DSP A/B，并检查实例替换。

I9-03 工具复审后，组件 SDK/fanout 的正式窗口前各增加 5 秒负载预热，预热写入/填充/no-fill 单列在私有报告；正式 6000 次及错误/超时/P99 检查保持独立。该结果描述预热后的容量，不声称冷启动立即达到零错误。

失败立即停止，report.json 的失败阶段含退出码。先检查对应 `<阶段名>.log`，修正后提交新版本，以新 label 和新输出目录重跑。已有目录、项目资源或并发门禁会被拒绝；不会覆盖旧证据、删除其他沙箱或复用旧数据卷。每个沙箱阶段结束后只回收本轮已确认全新项目的容器和网络，保留数据卷、镜像及私有文件，防止 Docker 地址池持续耗尽；回收验证失败也不能准出。不要使用全局 docker prune 清理。

## 留存

输出目录 0700、文件按 0600 创建，必须在仓库外。report.json 是允许选取公开归档的脱敏摘要：固定 revision/tree/target、阶段时间/状态/退出码、产物摘要、镜像 ID、容量计数/分位数及布尔检查。证书、环境、命令输出、完整子报告、备份和合成主体留在原始私有目录，不能整目录提交。报告里子任务 SHA-256 可用于检查私有证据是否变化，不构成远程签名证明。

默认短窗报告固定 `release_approved=false`，`pending_milestones` 列出 I9-03/I9-04；短窗不能代替持续窗口或证书轮换。五模块独立测试未注入数据库测试变量，真实数据存储与账务行为由后续实际沙箱阶段验证，不能据此宣称全部 Go 真库测试均执行。

## I9-03 持续共享窗口

先完成短窗真实冒烟，再用同一已提交候选、新 label 和目录运行正式门禁，追加 `--sustained`：

```sh
python3 deployments/scripts/release-gate.py \
  --revision <固定候选提交> --rollback-revision d054434 --arch arm64 \
  --label rc-soak-20261202-a --output /tmp/openads-rc-soak-20261202-a --sustained
```

该选项保持前七阶段，最后共享容量阶段改为 120 秒预热和 1800 秒正式窗口，540000 次主写入；持续记录四应用 Go runtime、八容器和发压器资源、预算、Outbox 与数据库状态。每约一分钟输出采样进度，私有 `shared/capacity-report.json` 持续更新，阶段日志仍为 `shared.log`。标准见 [持续共享方案](shared-soak-plan.md)。

只有实际完整通过后才将 scope 写成 `I9-02+I9-03`、待验收列表剩 `I9-04`；仍不批准生产发布。正式窗口结束后继续进行独立撤回恢复，再回收本轮容器/网络，保留数据卷和私有证据。此窗口不等于 DMP resolve 的持续 300 QPS 验收；既有 DMP 各逻辑 20 秒场景保留。
