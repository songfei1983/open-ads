# I9-01 CI 基线验收

验收对象为工作流候选 `8ea3d510b600459a41d36d06f5de984c28271ca4`，基于 I9 方案提交 `8f2ec5c`。本项仅修改 CI，不修改业务代码、Go 版本或应用依赖。

## 开发与复审

`ea4616b` 固定 checkout v7.0.1 / setup-go v7.1.0 的完整官方提交，使用 Node 24；缓存按模块 manifest 显式配置，包含没有 go.sum 的 identity/console；五模块独立使用 GOWORK=off、矩阵不互相取消、非缓存 race。新增漏洞作业固定 govulncheck v1.10.0，复用既有 Makefile 文本扫描及失败退出码。工作流权限为 contents:read。

复审发现启用集成缓存后，SSP 账务测试原命令可能复用历史测试结果；`8ea3d51` 为它补上 `-race -count=1`。DMP、DSP 真库测试已使用这些参数。前一候选的远端运行被主动取消，不作为通过证据；以包含修正的最终运行验收。

## 本地验证

- actionlint v1.7.12 检查最终工作流通过；git diff --check 通过。
- identity、ssp、dsp、dmp、console 分别执行 GOWORK=off 的 go mod verify、go vet ./...、go test -race -count=1 ./...，全部通过。本地预检未配置真库 DSN，不能替代远端真库证据。
- 发布工具 Python 回归 3 项通过。
- make vulnerability-check 五模块校验和及含测试源码的可达漏洞扫描全部通过，均报告无漏洞。
- 将扫描器注入为 /usr/bin/false，make 返回 2，并在 identity 停止；确认扫描失败不会被后续模块或 CI 吞掉。工作流无 continue-on-error。

## 远端验收

2026-12-01，[Go CI 46660174177](https://github.com/songfei1983/open-ads/actions/runs/46660174177) 在上述完整 revision 上七项全部成功：五个模块 verify、integration、vulnerability。

真库集成使用 MariaDB、Valkey、ClickHouse，迁移与隔离检查、DMP 集成、DSP 结算、SSP 账务/outbox/reversal、控制面及 filled-path 均成功；集成日志没有测试跳过行。漏洞作业覆盖全部五模块。七个作业的 check-run annotations 均为 0；完整运行日志未再出现 Node 20 迁移、根依赖文件缺失或恢复缓存失败的历史告警。

integration、vulnerability、SSP、DSP、identity、console 六项作业确认主键缓存命中。DMP 新缓存键未命中，写入时报告同键保留冲突；这是缓存保存情况，不能记为命中，也没有影响其完整 fmt/vet/race 成功。脱敏的原始缓存行、作业 ID、逐步骤结果和检查边界归档在 [机器可读结果](ci-baseline-results-2026-12-01.json)。

I9-01 达到本项方案的准出条件，可以进入 I9-02。最终复审核对了 SHA/版本注释、只读权限、各模块实际 manifest、非缓存真库测试、漏洞失败退出码和证据 revision，未发现本项阻塞问题。

## 边界与下一步

本项建立每次推送的 CI 基础。最终产物身份、镜像、恢复、容量及证书演练由后续 I9-02 至 I9-04 的发布前手动门禁覆盖；I9-01 不等同整个 I9 已完成。
