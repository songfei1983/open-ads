# 安全扫描与结果上报

[文档首页](../README.md) · [CodeQL](../../.github/workflows/codeql.yml) · [Scorecard](../../.github/workflows/scorecard.yml) · [Trivy](../../.github/workflows/trivy.yml) · [SBOM](../../.github/workflows/sbom.yml)

## 如何读一次 PR 检查

```mermaid
flowchart TD
    A["确认最新提交与 PR 合并预览"] --> B{"运行完成？"}
    B -->|否| C["查看首个失败步骤与日志"]
    B -->|是| D{"报告齐全？"}
    D -->|缺少| E["核对触发条件、分支与 SARIF 上传"]
    D -->|齐全| F["对比主分支已有发现"]
    F --> G{"新增问题？"}
    G -->|是| H["修复后在新提交复验"]
    G -->|否| I["复核历史风险和中性提示"]
```

- **执行状态**　镜像构建失败时，扫描器可能根本没有运行。先修复构建，再确认该镜像有结果。
- **覆盖范围**　按触发事件分别核对 CodeQL 四种语言、Trivy 文件系统、配置和四个运行镜像。Scorecard 在 PR 与主分支可评估的元数据不同。遇到 neutral 先读缺失的配置名。
- **开放告警**　对照同一引用与提交查看新增、已修复和已处置记录。报告发现总数与开放告警数分开记录。Dependabot 和 Secret Scanning 也需单独确认是否已启用。

### 本仓库的例子

[PR #46](https://github.com/songfei1983/open-ads/pull/46) 中，四个运行镜像在安装依赖时中止。修订版按 Alpine 的运行架构固定 BusyBox 包，x86_64 使用 1.37.0-r35，aarch64 使用 1.37.0-r32，具体以 [Dockerfile](../../console/Dockerfile) 为准。另一次修正收紧了本地报表权限。详见[复核台账](../reviews/p6-p13.md#pr-46-首轮检查与修复)。后文保留 12 月 10～12 日的历史方案与当时版本。

## 扫描恢复背景

2026-12-10从main的a863100开始恢复CodeQL、Scorecard与Trivy，工作分支`codex/security-scanning`。本轮恢复扫描、修复验证中发现的集成夹具时序问题，并于12月11日修补扫描发现的运行镜像系统包漏洞；不自动关闭历史告警，不修改仓库安全开关、默认CodeQL设置或主线保护规则。

## 历史配置评估

对照旧提交4d0728dfba57e71ac579279449a0be1a6e9a1466的三个工作流：

| 工具 | 不再适用之处 | 当前配置 |
| --- | --- | --- |
| CodeQL | 默认仅Go；自动构建无法明确保证五模块覆盖；忽略整个deployments目录；顶层授予security-events写权限 | 固定Go、JavaScript/TypeScript、Python、Actions四种语言；Go1.27.5手工构建五模块；不排除部署/恢复脚本；上报权限限定分析job |
| Scorecard | 顶层read-all；即使不向OpenSSF发布仍授予OIDC写权限；可选发布增加不必要的行为 | 仓库内容只读，限定元数据读取和SARIF上报；不授予OIDC，不要求PAT，不向OpenSSF发布；使用官方支持的main/PR事件 |
| Trivy | 根目录无go.mod却执行go mod download；Go1.26落后；镜像引用已移除的cmd/api/Dockerfile；配置检查只有文本工件 | 直接读取各模块依赖清单；四个真实Dockerfile以根目录为context构建runtime目标；源码/配置/镜像分别上传SARIF |

保留已有govulncheck，它对五模块执行可达路径漏洞检查；Trivy补充依赖清单、镜像内Go二进制及系统包检查，两者判定范围不同。旧Scorecard不把启发式评分当作已确认漏洞；新配置也不要求单维护者通过无必要的流程追求满分。

Trivy依赖任务额外设置include-dev-deps，覆盖在CI中实际执行的Console/Playwright开发测试依赖；首次实测确认工具默认会省略这部分，因此显式纳入。

## 工作流与触发

| 工作流 | 自动触发 | 手动执行 |
| --- | --- | --- |
| `.github/workflows/codeql.yml` | main/codex分支push、目标main的PR、每周一 | workflow_dispatch |
| `.github/workflows/scorecard.yml` | main push、目标main的PR、分支保护变更、每周一 | workflow_dispatch |
| `.github/workflows/trivy.yml` | main push、目标main的PR、每周一 | workflow_dispatch |
| `.github/workflows/sbom.yml` | main push、目标main的PR、每周一 | workflow_dispatch |

Trivy的四镜像任务在PR、main push及手动/定期运行中均执行。开发分支push不再重复触发Trivy，避免PR显示跳过镜像任务却仍被同一提交的push失败阻塞。使用普通pull_request事件及一次性Runner，不使用pull_request_target或额外Secrets；镜像仅本地构建，不推送仓库或触发部署。镜像任务显式选择runtime，避免扫到默认dev阶段或历史API镜像。

CodeQL使用security-extended查询；Go在初始化分析后，使用GOWORK=off逐个构建identity、SSP、DSP、DMP、Console。清空式`go build -a`确保提取器观察实际编译；不在根目录假定存在go.mod。其他三类语言使用none构建模式。既有Go CI额外运行固定版本actionlint检查四份工作流。

Scorecard官方Action只支持默认分支的push和PR事件：PR采用本地checkout文件评估，main还可评估远程仓库元数据。权限不足或本地模式无法评价的项目不能视为通过；仓库完整状态以合并后的main报告核对。不使用pull_request_target执行PR代码，不使用个人管理令牌。

SBOM工作流从仓库根运行Syft，按go.work发现identity、SSP、DSP、DMP、Console五个Go模块，同时读取Console与Console UI的npm锁文件，生成CycloneDX JSON工件`open-ads-sbom.cdx.json`并在运行摘要中显示组件数。仅当事件不是pull_request且ref为refs/heads/main时，才通过内置GITHUB_TOKEN向GitHub dependency submission API提交依赖快照；PR和非main ref只上传工件。该提交需要contents写权限，因此只授予这个job，checkout不保存凭据。工作流不运行Trivy、不生成SARIF，漏洞扫描仍由trivy.yml负责，避免旧的trivy-fs-sbom代码扫描类别再次产生过时配置。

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
gh workflow run sbom.yml --ref main
```

这里选择advanced setup，保持CodeQL Default setup关闭，避免两种配置互相覆盖。当前仓库是public；四个工作流使用内置GITHUB_TOKEN，不新增Secrets，不使用发布Environment。`security-events: write`仅允许上传安全分析，不允许修改仓库内容；SBOM job需要`contents: write`提交依赖快照；checkout不保存凭据。

仓库级设置核对入口：[Actions默认只读权限与外部贡献者策略](https://github.com/songfei1983/open-ads/settings/actions)、[main分支规则](https://github.com/songfei1983/open-ads/settings/branches)、[Secrets](https://github.com/songfei1983/open-ads/settings/secrets/actions)、[发布Environment](https://github.com/songfei1983/open-ads/settings/environments)。按单维护者约定，可要求自动检查通过，不强加第二人的人工审批；本次没有替维护者改动这些设置。CodeQL与Trivy扫描job需允许security-events上报，Scorecard额外只读actions/checks/pull-requests；SBOM job为提交依赖快照需要contents写权限。其余job无需contents/packages/id-token写权限。

安全页曾有7条未关闭Scorecard历史告警，最后分析提交为4d0728d，最近报告为2026-10-05。等main新分析成功后，按analysis_key和category核对覆盖；不再运行的旧配置可按GitHub的过时配置流程处理。不能直接批量把历史告警标成误报或用删除告警证明修复。

## 验证记录

首个真实扫描提交3b6a5bbfe5bc72ca64767058f0d3caa0898deaeb：

| 检查 | 实测与证据 |
| --- | --- |
| 静态校验 | actionlint v1.7.12成功；官方版本和Action完整SHA已核对 |
| 原有Go CI | [五模块race/vet、真实库集成与漏洞扫描共7项成功](https://github.com/songfei1983/open-ads/actions/runs/48572265738) |
| CodeQL四语言 | [全部构建/分析/上报成功](https://github.com/songfei1983/open-ads/actions/runs/48572266138)，Go返回17条、JavaScript1条、Python/Actions0条 |
| Scorecard | [PR本地模式扫描和SARIF上传成功](https://github.com/songfei1983/open-ads/actions/runs/48572350467)，不把job成功写成所有安全实践通过 |
| Trivy依赖 | [CI扫描成功且HIGH/CRITICAL为0](https://github.com/songfei1983/open-ads/actions/runs/48572265837)，之后本地显式包含dev/test依赖复扫仍为0 |
| Trivy配置 | 本地与CI均发现4份Dockerfile缺少默认非root USER（DS-0002），报告成功；这是report-only结果，实际部署还需结合容器启动时的user设置评估 |
| Trivy四镜像 | 真实runtime构建全部成功，每镜像7条HIGH包/CVE命中，scan步骤按策略失败、四份SARIF上传全部成功。不是扫描器启动失败，也未更改退出码隐藏发现 |

上述为首次运行记录，后续修复与复验见下文及[草稿PR #43](https://github.com/songfei1983/open-ads/pull/43)。当前尚未合并main，默认分支旧告警未关闭。首次公开数据见[结果摘要](../security/scanning-results-2026-12-10.json)；原始日志/SARIF和校验工具保留在仓库外`/tmp/openads-security-20261210-r1`及`/tmp/openads-security-tools`。

### 新发现的处理边界

四个镜像使用同一固定Alpine运行基镜像，7条包级命中对应以下3个不同CVE（四镜像合计28条包级命中，不能说成28种漏洞）：

| CVE | 受影响包及已安装版本 | 扫描数据库给出的修复版本 |
| --- | --- | --- |
| CVE-2026-140044 | busybox、busybox-binsh、ssl_client：1.37.0-r31 | 1.37.0-r32 |
| CVE-2026-107494 | libcrypto3、libssl3：3.5.9-r0 | 3.5.10-r0 |
| CVE-2026-124709 | libcrypto3、libssl3：3.5.9-r0 | 3.5.9-r2（3.5.10同时覆盖两项修复） |

截至首次扫描，四个镜像的漏洞门禁未通过。12月11日按下述方式修补；保留首次失败记录，不用PR事件原先跳过镜像任务的成功状态代替复验。

18条CodeQL结果是待复核发现：Go包括路径处理3条、配置整数转换1条和日志注入13条；JavaScript为1条客户端请求伪造。需要沿真实调用链核对路径约束、结构化JSON日志转义、配置输入边界与代理白名单；尚未判定哪些可利用或属于规则误报，未批量dismiss或关闭规则。

同一轮PR上下文的CodeQL报告为0条，push分支的完整报告为18条；两者是不同分析上下文，PR为0不能用来宣称已有发现已修复。Scorecard的PR本地模式返回7条实践检查结果，完整仓库元数据仍需main运行确认。

### 2026-12-11 · 集成夹具时序回归

50f89b3的push七项Go CI通过，但[PR集成检查](https://github.com/songfei1983/open-ads/actions/runs/48573795446)在SSP供给鉴权步骤退出22。失败日志显示六项资源已提交发布，readyz却只加载到v2；原脚本看到任意旧快照ready就发起正向请求，此时本轮Supply凭据尚不在快照中，服务正确返回401。

新增确定性HTTP替身回归，先复现旧脚本在v2退出22，再修改`ssp/scripts/integration.sh`读取本次最后publish返回的config_version，在30秒边界内等待ready快照至少加载该版本。发布响应使用每次运行独立的临时目录，避免并发串用`/tmp/ssp-publish.json`。错误凭据必须401、正确凭据成功、错误Origin必须403的原断言均保留且各执行一次，没有重试业务鉴权请求或放宽断言；仅改变进入测试的前置条件。

针对性回归已由失败变为通过，并纳入现有发布工具unittest发现范围。该替身只验证夹具等待逻辑，真实服务验证仍由后续push/PR的Go integration执行；不能把替身通过记成真实供给链验收。最终执行状态以草稿PR检查为准，初次失败记录保留。

### 2026-12-11 · 运行镜像修补

核对Docker Hub时，Alpine 3.24分支最新3.24.4仍为原摘要，没有包含修复的新镜像可直接替换。同一稳定分支的官方APK仓库已经提供修复，故四个runtime阶段在原固定基镜像上显式安装五个精确版本：busybox、busybox-binsh、ssl_client为1.37.0-r32，libcrypto3、libssl3为3.5.10-r0。已核对aarch64与x86_64仓库及[Alpine安全数据库](https://secdb.alpinelinux.org/v3.24/main.json)，不混用edge仓库。

保留HIGH/CRITICAL、未修复漏洞也阻塞、退出码1及失败后SARIF上传策略。固定包版本使修补意图可审查，但APK仓库仍由上游维护；若精确版本退库，构建应失败并重新评审版本，不能宣称整个镜像供应链完全可复现。

复验提交`5508094473da8ea25a4205677b93506f90747c7f`，对应PR合成提交`9b3aa7d3dee55f4469ee4b123fbf12067103a50f`：

| 检查 | 实测结果 |
| --- | --- |
| PR四镜像AMD64 | [Trivy六个job全部成功](https://github.com/songfei1983/open-ads/actions/runs/48579570599)，四个真实runtime镜像均0条HIGH/CRITICAL，四份SARIF均上报成功；没有跳过镜像任务 |
| 本机四镜像ARM64 | 从该提交git archive构建，五个包版本均符合修补值；Trivy v0.77.0四次严格复扫均退出0，HIGH/CRITICAL均0 |
| 实际runtime浏览器E2E | 三个真实浏览器流程全部通过，无失败、flaky或跳过，留存9张截图；曝光链SSP/DSP双边账务各新增1条、各4200微单位USD，Outbox delivered |
| 原有检查 | [PR七项Go CI](https://github.com/songfei1983/open-ads/actions/runs/48579570452)、[CodeQL四语言](https://github.com/songfei1983/open-ads/actions/runs/48579570377)、[Scorecard扫描与上报](https://github.com/songfei1983/open-ads/actions/runs/48579570427)全部成功；actionlint与45项发布工具测试成功 |

本机使用Console E2E的新`--runtime-image-prefix`模式，先核对提交标签、四个Go二进制及Console静态资源hash与同提交发行物一致，再按不可变image ID启动修补后的四个runtime镜像。截图抽查了真实曝光、应付账本、Outbox、Campaign发布及Segment创建；自己的容器和网络已回收，专属数据卷保留。该验证覆盖实际镜像运行，不能扩展为默认非root USER、受众定向、mTLS共享部署或容量验收。

四镜像漏洞门禁现已通过，未忽略CVE或放宽退出条件。完整分支CodeQL仍为17条Go及1条JavaScript待复核，配置扫描仍有4条DS-0002，Scorecard的PR本地模式仍有7项实践发现；不能把扫描执行成功解释为所有安全问题已解决。main尚未合并，默认分支旧报告未更新。新结果、镜像ID及hash见[镜像修补复验摘要](../security/image-remediation-2026-12-11.json)，首次失败记录仍保留。

依据：[CodeQL构建方式](https://docs.github.com/en/code-security/reference/code-scanning/codeql/build-options-for-compiled-languages)、[Scorecard官方Action](https://github.com/ossf/scorecard-action)、[Trivy Action及SARIF行为](https://github.com/aquasecurity/trivy-action)、[Alpine APK使用说明](https://docs.alpinelinux.org/user-handbook/0.1a/Working/apk.html)、[PR事件SARIF上报权限](https://docs.github.com/en/code-security/reference/code-scanning/troubleshoot-analysis-errors/resource-not-accessible)。

### 2026-12-12 · Go 1.27.5工具链升级

PR #43合并后的main为`b0587dc7e4e35d3bd7311118b901932ed5fa203a`。[Go门禁](https://github.com/songfei1983/open-ads/actions/runs/48809189742)的五模块race和真实库集成成功，govulncheck却在identity模块发现GO-2026-7052、GO-2026-7051、GO-2026-7049、GO-2026-7038四项标准库可达漏洞，按策略失败并提前停止。不能推断后四模块也只受这四项影响。官方数据库均给出Go 1.27.5修复版本；[补丁发布说明](https://go.dev/doc/devel/release#go1.27.5)列有HTTP、JSON等安全修补。

本机Go已升级不代表CI和镜像会自动使用同一版本。本轮同步五个go.mod、go.work、七处Docker构建/dev阶段、CodeQL/手动发布CI、发行物构建和校验、诊断及Console验证脚本。官方`golang:1.27.5-alpine`多架构摘要固定为`sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1`，包含AMD64与ARM64。上轮Alpine系统包修补和严格扫描标准保留，不新增依赖或修改业务代码。

发布门禁继续要求精确工具链身份，候选及兼容回滚源码均用本轮工具链重新编译；新增对Go 1.27.4历史产物的拒绝回归。已有I8/I9结果、原始manifest和hash保留，不用替换版本字符串伪造新验收。复验覆盖五模块源码漏洞/校验和、race/vet、工具回归、Linux发行物重复构建与二进制扫描、四镜像构建/扫描及实际runtime浏览器E2E，结果见下表。30分钟容量和完整升级恢复门禁仍是发布前对固定候选手动执行的独立验收，本轮未重新执行，不因补丁升级自动准出。

#### 同轮集成夹具纠正

升级提交`c78ad3f`的PR检查全部成功，但[push集成](https://github.com/songfei1983/open-ads/actions/runs/48811797268)等待Manifest v2超时。追溯SQLStore.Publish发现，响应config_version是各资源从1递增到2的聚合版本；PublishPending的Manifest版本则按Outbox批次递增，两者不可比较。六项发布合成一批时合法Manifest可为v1；多批时旧ready v2又可能尚未含本轮全部资源。12月11日按版本大小比较的夹具修正及当时递增1至6的替身没有正确模拟此契约，不能继续当作可靠屏障。

新回归按真实接口给每项资源返回v2，分别模拟全部合批Manifest v1及旧ready v2/随后v3。旧脚本在单批场景确定性超过15秒测试边界，原失败日志保留。新脚本在原30次等待边界内确认pending和failed配置Outbox均为空，再记录成功配置刷新计数，要求同一SSP实例发生后续成功刷新且ready，才执行原401/正向成功/403鉴权断言。不得仅删版本比较退回任意ready，也不重试业务鉴权请求。仅修正集成夹具和回归，不改Go服务或发布协议。

#### 最终运行候选复验

固定提交`4fa277ae8bf91fd46a32efa44e95fd31eb50f68d`，PR合成提交`afc4d7a0575498b08b3275d5e4a5c685f0ffbbbe`。后续若仅提交本页及结果摘要，仍须核对最终head检查；不得用早期PR绿灯掩盖push失败。

| 检查 | 实测结果与证据 |
| --- | --- |
| 五模块源码与真实集成 | [push七项Go CI](https://github.com/songfei1983/open-ads/actions/runs/48813463005)、[PR七项Go CI](https://github.com/songfei1983/open-ads/actions/runs/48813478943)均全部成功；五模块含测试govulncheck与校验和、race/vet通过；SSP供给鉴权及真实数据库集成通过 |
| 本机回归 | 五模块原生vet/race通过；46项发布工具测试通过，含旧工具链拒绝、单批Manifest及旧ready快照；actionlint及bash语法检查成功 |
| Linux发行物 | 两个独立目录的ARM64归档SHA-256均为`897e367ed2f2643c741cad5faae066b2f7d9a65972c40c874c1c2200e80b5910`；四二进制实测go1.27.5，二进制漏洞扫描均通过 |
| 四运行镜像 | [PR Trivy六项成功](https://github.com/songfei1983/open-ads/actions/runs/48813479525)，四AMD64镜像各0条HIGH/CRITICAL且SARIF上传成功；本机四ARM64镜像同样通过，五个Alpine修补包实际版本均保留 |
| 实际runtime E2E | 三项真实浏览器流程全部通过，9张截图；无API替身；SSP/DSP账务各新增1条、各4200微单位USD，Outbox delivered；二进制及静态文件hash均匹配该提交发行物 |
| 安全分析执行 | [push四语言CodeQL](https://github.com/songfei1983/open-ads/actions/runs/48813463279)、[PR CodeQL](https://github.com/songfei1983/open-ads/actions/runs/48813479283)、[Scorecard](https://github.com/songfei1983/open-ads/actions/runs/48813479421)全部成功 |

实际Go 1.27.4历史归档已被当前门禁拒绝；兼容回滚源码`d054434`用Go 1.27.5重建后通过真实manifest校验，此项不等同于完整回滚/恢复演练。完整分支CodeQL仍为17条Go和1条JavaScript待复核；配置扫描4条DS-0002、Scorecard PR本地7项实践发现仍保留。未关闭历史告警或作生产发布批准。

源码/镜像/归档hash、分析ID、失败留证及范围见[Go升级结果摘要](../security/go-toolchain-upgrade-2026-12-12.json)。原始运行证据留在仓库外`/tmp/openads-go1275-20261212-r1`、`/tmp/openads-go1275-20261212-r2`和`/tmp/openads-go1275-e2e-20261212-r2`。本轮容器与网络已回收，专属数据卷保留；未清理其他任务的资源。仓库权限、Secrets、Environment及main保护规则沿用前述设置，没有新增管理权限或人工审批要求。
