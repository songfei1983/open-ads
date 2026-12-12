# 27条Code scanning告警处置（2026-12-12）

基线main为`76b9d2f416c580208eb6a7d822228b511f08ca9f`，默认分支共27条开放告警。用户授权修复真问题，并在误报写明证据后关闭；不通过关闭规则、删历史分析、将真问题标成误报或放宽门禁清零。逐条机器记录见[处置清单](alert-triage-2026-12-12.json)。本页先记录候选代码与本地证据，GitHub关闭结果以实际回读及PR记录为准。

## 确认并修复：9条

| 告警 | 原因 | 修补及回归 |
| --- | --- | --- |
| #108、#109、#110：Console路径注入 | 静态资源使用用户路径拼接；真实测试通过web根内符号链接读到根外合成文件 | 每次请求使用`os.OpenRoot`和`Root.Open`打开受约束的文件，index watcher及其他资源均使用同一已打开句柄；`TestStaticFilesCannotEscapeWebRoot`验证编码路径/目录符号链接拒绝，正常页面和脚本保留 |
| #111：SSP整数转换 | 负数或超过uint32上界的环境配置被直接截断；`4294967297`会变成有效版本1，实际令牌线协议却仅容纳非零单字节版本 | `ParseUint(..., 8)`并拒绝零；`TestTokenKeyVersionBounds`覆盖1/255合法、0/负数/256/uint32溢出/过大/非法文本拒绝 |
| #69–#72：运行镜像默认root | 四个runtime目标没有USER | 独立非root UID，DSP素材目录最小写权限、SSP共享组只读；真实默认进程身份、管理API上传、新命名卷、跨服务权限拒绝及宿主UID覆盖均验证，详见[运行用户说明](runtime-user-2026-12-12.md) |
| #107：缺少fuzz | 既有单元测试没有真实Go fuzz入口及持续变异执行 | 三个fuzz目标覆盖身份隐私、AES-GCM真实声明roundtrip及错误key/audience/位篡改拒绝、外部token parser；CI独立矩阵每项10秒。固定Scorecard v5.7.0支持原生Go fuzz探测，不需要新增OSS-Fuzz集成 |

## 误报：17条，必须保留关闭依据

### #112–#124：JSON结构化日志（13条）

所有生产入口均将`observability.NewLogger`生成的`slog.NewJSONHandler(os.Stdout)`传至对应日志sink；无生产TextHandler、raw writer或自定义未转义handler。HTTP path、request_id、resource_id及error字符串均作为JSON值编码。CR/LF、引号、ESC和伪JSON不能生成额外记录或顶层字段。这不构成对日志隐私/敏感数据收集的额外批准，也不假定所有上游ID均已经规范化。

| 告警 | 日志来源及sink |
| --- | --- |
| #112 | DMP HTTP访问path |
| #113、#114 | DMP控制面resource_id及store error |
| #115、#116 | DMP控制面默认失败path及error |
| #117 | DMP快照创建/追加服务错误 |
| #118、#119 | DMP内部API失败path及快照服务错误 |
| #120 | DSP HTTP访问path |
| #121、#122、#123 | SSP SDK request_id、token mint失败及auction日志 |
| #124 | SSP HTTP route |

三个服务各有`TestProductionJSONLogsKeepUntrustedValuesInOneRecord`，使用真实生产logger工厂和真实HTTP中间件，另验证同一handler的error与上下文属性；恰好产生预期完整JSON记录，无原始CR/ESC及伪造字段，反序列化数据保持原值。SSP UUID校验会TrimSpace但调用方保留原输入，故关闭依据明确是JSON编码边界，不能声称仅靠UUID校验安全。三处工厂保留security说明；若以后更换为TextHandler或raw日志，必须重新评估这些关闭结论。

### #104、#105、#106：API JSON被误判为下载执行（3条）

`filled-path.sh`的三个curl分别读取SSP应付账本、SSP计费Outbox、DSP消耗账本。Python执行的是仓库中固定的单引号`-c`程序，API响应仅经`json.load(sys.stdin)`作为数据读取；没有执行、导入或eval响应内容，也没有需固定hash的软件包下载。原金额、条数和delivered断言保持。`test_filled_path_json.py`直接提取这三段真实程序，验证合法/缺失/重复/错误金额、其他auction过滤及包含Python创建文件表达式的JSON仍为惰性数据。

### #101：前端请求伪造（1条）

已核对完整SARIF：两条来源均为`location.hash`，经页面名称选择流入表单resource，再进入apiFetch。请求固定以同源`/api/ssp`开头，hash不能替换scheme或host，页面名称限制在本地常量pages表，代理上游在服务端配置，浏览器不持有管理Bearer且credentials为omit。额外将成员判断收紧为`Object.hasOwn`，避免constructor、__proto__等继承属性被当作页面。`security-boundaries.test.mjs`运行真实前端模块（仅禁用DOM启动），验证初始hash及hashchange、恶意URL、路径跳转、原型键均不改变请求origin或选择任意资源；此回归不以复制一份apiFetch实现替代真实代码。

## #103：缺少项目许可证，等待所有者选择

这是确实存在的项目授权缺失，不能作为误报关闭。已询问采用MIT、Apache-2.0或暂不添加；选择返回前，不擅自授予开源权利、不伪造许可证，也不把字体OFL当作项目许可。

## 验证与状态边界

本地证据位于仓库外`/tmp/openads-alert-remediation-20261212-r1`。三项fuzz合计597464次变异通过；无外网固定浏览器的30项UI行为及13项Node回归通过。路径和整数边界先复现失败再修正，日志和JSON消费者使用正反例证明边界。候选仍需固定提交的五模块race/vet、49项发布工具回归、源码/二进制漏洞检查、两架构四镜像及真实服务E2E/CI复验。

运行镜像使用非root默认用户；开发dev目标保留原bind mount/Air行为，不冒称开发容器已满足runtime准出。现有root-owned素材卷需要按运行用户说明做有边界迁移，本轮没有修改既有卷。真问题应由main修补后重扫自动标记fixed；误报使用GitHub原生dismissal comment保存逐条证据后标记false positive，不批量无理由关闭。没有将30分钟容量或完整恢复演练记为本轮已执行。

## 固定候选执行记录

源码提交`e80d3bf04613897fb58f66b4a53fce877670005c`已通过push/PR全部六套工作流：五模块race/vet及源码漏洞、真实库集成、三个独立fuzz、四语言CodeQL、四AMD64镜像、配置扫描和Scorecard。四ARM64真实runtime镜像均验证默认非root及严格漏洞扫描为0；三个真实浏览器流程通过，双边账务各新增1条、各4200微单位USD，Outbox delivered。完整固定浏览器UI行为30项及Node13项、发布工具49项回归通过。四个实际E2E发行二进制的govulncheck也通过。

CodeQL完整分支原17条Go降为13条日志误报，JavaScript仍1条已证明误报；4条路径/整数真问题已不再报告。Trivy配置MEDIUM/HIGH/CRITICAL由4变0；Scorecard的FuzzingID已不再报告。17条误报已使用GitHub原生dismissal comment写入逐条依据后关闭，并逐条GET回读确认状态、理由和comment一致。GitHub comment上限为280字符，完整证据保留在本页、逐条JSON及PR #45，关闭理由附引用。没有关闭规则、删分析记录或把修补中的真问题标成误报。

[结构化执行结果](alert-remediation-results-2026-12-12.json)保留源码与镜像身份、CI run ID和状态范围。该记录为合并前时点：真实9项仍需默认分支合并后重扫自动fixed，许可证#103仍等待所有者选择。最终合并与默认分支回读在PR描述留痕，不改写本轮原始证据。
