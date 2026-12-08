# I9-01 CI 基线修正方案

## 问题与实施

I8 的主线 CI 成功，但有 Node 20 迁移和默认根 go.sum 不存在的告警。新一轮先让 CI 的执行环境和依赖门禁可复现。

2026-12-01 核对官方稳定发布：[checkout v7.0.1](https://github.com/actions/checkout/releases/tag/v7.0.1)、[setup-go v7.1.0](https://github.com/actions/setup-go/releases/tag/v7.1.0)。工作流固定完整 commit SHA，并在注释中保留版本。两者采用 Node 24；沿用 GitHub 托管 ubuntu-latest，不配置跳过安全检查的选项。

五模块 verify 明确使用 GOWORK=off，让各模块及本地 identity replace 独立解析；缓存显式涵盖该模块 go.mod/go.sum、identity/go.mod 与 go.work，无 go.sum 的模块也可使用真实存在的 go.mod。integration/security 使用全仓库 manifest 范围。Go 版本继续来自 go.mod，不升级应用 Go 或依赖。

保留 gofmt、go vet、race 与真库集成；race 加 -count=1，矩阵 fail-fast=false，让失败不会取消其他模块证据。新增独立 vulnerability 作业，固定 govulncheck v1.10.0，复用 make vulnerability-check 的文本模式和失败退出码。工作流显式只授予 contents:read。

本项不扩充业务测试范围或引入第三方平台账号；现有格式/vet 检查继续执行。更广的 lint 策略是独立工作，不把它伪装成当前执行告警的修复。

## 验证与准出

1. 核对 Action 官方标签、完整 SHA、action.yml 的 Node 运行时和输入；记录来源。
2. 静态审阅 YAML、模块边界、缓存匹配文件和权限；本地验证五模块 GOWORK=off 校验和/测试适配、Python 工具回归。
3. 推送迭代分支，五模块 verify、integration 和 vulnerability 七个作业必须全部成功。
4. 读取各作业注释与 setup-go 日志，确认 Node 20 与根 go.sum 告警消失。首次新缓存未命中允许；只有日志证明才记为缓存命中，不把一次成功当作命中。
5. 检查关闭缓存或扫描失败时无 continue-on-error、无退出码吞并；形成结果记录后进入 I9-02。
