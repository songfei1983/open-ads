# 安全扫描与结果上报

2026-12-10从main的a863100开始恢复CodeQL、Scorecard与Trivy，工作分支`codex/security-scanning`。本次仅修改扫描配置与文档，不修改投放、结算或镜像运行代码；不自动关闭历史告警，不修改仓库安全开关、默认CodeQL设置或主线保护规则。

## 历史配置评估

对照旧提交4d0728dfba57e71ac579279449a0be1a6e9a1466的三个工作流：

| 工具 | 不再适用之处 | 当前配置 |
| --- | --- | --- |
| CodeQL | 默认仅Go；自动构建无法明确保证五模块覆盖；忽略整个deployments目录；顶层授予security-events写权限 | 固定Go、JavaScript/TypeScript、Python、Actions四种语言；Go1.27.4手工构建五模块；不排除部署/恢复脚本；上报权限限定分析job |
| Scorecard | 顶层read-all；即使不向OpenSSF发布仍授予OIDC写权限；可选发布增加不必要的行为 | 仓库内容只读，限定元数据读取和SARIF上报；不授予OIDC，不要求PAT，不向OpenSSF发布；使用官方支持的main/PR事件 |
| Trivy | 根目录无go.mod却执行go mod download；Go1.26落后；镜像引用已移除的cmd/api/Dockerfile；配置检查只有文本工件 | 直接读取各模块依赖清单；四个真实Dockerfile以根目录为context构建runtime目标；源码/配置/镜像分别上传SARIF |

保留已有govulncheck，它对五模块执行可达路径漏洞检查；Trivy补充依赖清单、镜像内Go二进制及系统包检查，两者判定范围不同。旧Scorecard不把启发式评分当作已确认漏洞；新配置也不要求单维护者通过无必要的流程追求满分。

## 工作流与触发

| 工作流 | 自动触发 | 手动执行 |
| --- | --- | --- |
| `.github/workflows/codeql.yml` | main/codex分支push、目标main的PR、每周一 | workflow_dispatch |
| `.github/workflows/scorecard.yml` | main push、目标main的PR、分支保护变更、每周一 | workflow_dispatch |
| `.github/workflows/trivy.yml` | main/codex分支push、目标main的PR、每周一 | workflow_dispatch |

Trivy的四镜像任务不在pull_request事件运行；main、开发分支push及手动/定期运行均扫描。这样PR不构建不可信镜像，开发分支仍可验证真实构建。镜像只在一次性Runner本地构建，不推送仓库或触发部署。镜像任务显式选择runtime，避免扫到默认dev阶段或历史API镜像。

CodeQL使用security-extended查询；Go在初始化分析后，使用GOWORK=off逐个构建identity、SSP、DSP、DMP、Console。清空式`go build -a`确保提取器观察实际编译；不在根目录假定存在go.mod。其他三类语言使用none构建模式。既有Go CI额外运行固定版本actionlint检查三份工作流。

Scorecard官方Action只支持默认分支的push和PR事件：PR采用本地checkout文件评估，main还可评估远程仓库元数据。权限不足或本地模式无法评价的项目不能视为通过；仓库完整状态以合并后的main报告核对。不使用pull_request_target执行PR代码，不使用个人管理令牌。

## 结果与门禁

* CodeQL必须成功完成构建、分析和上传，保留`/language:<语言>`类别；分析完成仍需查看发现的问题，job成功不等于无漏洞。
* Trivy依赖与镜像发现HIGH/CRITICAL即退出1，包括未有修复版本的漏洞；先前`ignore-unfixed`不再隐藏风险。失败后仍尝试上传真实SARIF；下载数据库、构建或扫描失败不能当作干净报告。
* Trivy配置扫描延续历史report-only策略，覆盖MEDIUM/HIGH/CRITICAL并上报；发现Dockerfile或Sandbox配置问题时建立后续修正，不以工作流绿灯宣称全部配置安全。本次不悄悄修改运行用户、健康检查或部署语义。
* Scorecard上报安全实践发现，不按总分阻塞构建，也不自动dismiss告警。

每个镜像使用独立`trivy-image-<服务>`类别，配置使用`trivy-configuration`；依赖沿用`trivy-filesystem`，Scorecard沿用历史`supply-chain/local`。不上传原始业务日志、发布验收私有工件或私密目录。扫描工具及Action固定稳定版本/完整SHA；Scorecard官方Action内部Docker镜像和工具漏洞数据库仍由上游提供，不宣称整个工具链完全不可变。

## 在GitHub启用与复核

合并到main后，新push与周计划才更新默认分支安全页；开发分支/PR报告不能替代main结果。手动运行可在Actions选择对应工作流及ref，或执行：

```sh
gh workflow run codeql.yml --ref main
gh workflow run scorecard.yml --ref main
gh workflow run trivy.yml --ref main
```

这里选择advanced setup，保持CodeQL Default setup关闭，避免两种配置互相覆盖。当前仓库是public；三个工作流使用内置GITHUB_TOKEN，不新增Secrets，不使用发布Environment。`security-events: write`仅允许上传安全分析，不允许修改仓库内容；checkout不保存凭据。

仓库级设置核对入口：[Actions默认只读权限与外部贡献者策略](https://github.com/songfei1983/open-ads/settings/actions)、[main分支规则](https://github.com/songfei1983/open-ads/settings/branches)、[Secrets](https://github.com/songfei1983/open-ads/settings/secrets/actions)、[发布Environment](https://github.com/songfei1983/open-ads/settings/environments)。按单维护者约定，可要求自动检查通过，不强加第二人的人工审批；本次没有替维护者改动这些设置。扫描job需允许security-events上报，Scorecard额外只读actions/checks/pull-requests，无需contents/packages/id-token写权限。

安全页曾有7条未关闭Scorecard历史告警，最后分析提交为4d0728d，最近报告为2026-10-05。等main新分析成功后，按analysis_key和category核对覆盖；不再运行的旧配置可按GitHub的过时配置流程处理。不能直接批量把历史告警标成误报或用删除告警证明修复。

## 验证记录

本地actionlint v1.7.12已检查三份工作流。待记录当前分支实际CodeQL四语言、Scorecard PR本地模式、Trivy依赖/配置与四个runtime镜像的执行和SARIF上传结果；扫描发现与工具运行状态分别记录。原始报告留在仓库外，公开文档只保留计数、版本和运行链接。

依据：[CodeQL构建方式](https://docs.github.com/en/code-security/reference/code-scanning/codeql/build-options-for-compiled-languages)、[Scorecard官方Action](https://github.com/ossf/scorecard-action)、[Trivy Action及SARIF行为](https://github.com/aquasecurity/trivy-action)。
