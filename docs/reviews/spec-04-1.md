# SPEC-04.1 · Web Banner 观察与证据

基线 main 88a1bbd54a01eaf3aa6d262f715f2df97916e6b6。开工时冻结原默认 43、真实 35、E2E 24。新增 SSP quality 同样逐包 ≥85%。新增本地业务验收固定 A–D 各一条，共 4 条，总分母 28。以下是验收条件，单元测试或假提供方不能计作 E2E。每条原始判据都必须有证据，外部条件单列。

|项|本地合成必测|尚需外部证据|
|---|---|---|
|A|隔离租户、来源与时段的固定标注回放，已知机器人、协议异常、合法重复、离线异常、未知分层；核对加权混淆矩阵、区间及样本不足时拒绝启用|代表性自然流量、授权独立双标及争议裁决、实际统计功效|
|B|真实浏览器普通 Web Banner 49/50%、999/1000ms、隐藏、中断、跨域、无 API、迟到与重放，按可测曝光算可见率，另报可测率，查账无重复|大尺寸未适配时不可测；自报不作第三方认证|
|C|签名 HTTP 单 imp，经可信清单与伪造链、未授权卖方、不可用/过期、不同广告主分类策略和人工申诉，核对跨租户拒绝和合法重放|真实站点授权清单、外部分类与验证供应商|
|D|同配置、同合成输入的基线与影子双跑，核对规则命中、疑似、实际拦截为零、误报、审核时长、关闭及回退，保留鉴权硬拒绝|按 SPEC-01 独立机 300 QPS × 30 min 双样本性能门禁、灰度和 R0 审批|

## A 的预注册口径

- 独立单位为同一发布主体控制的来源簇，跨域关联由既有授权清单确定，不使用用户身份。开发与验收来源簇不相交，冻结规则后取未来连续 28 个完整 UTC 日，禁止事后调阈值或挑日期。每簇日内按站点规模层与周次记录总体、抽样数和纳入概率。默认全量，抽样须事前固定非零概率，按逆概率加权。标签人员对预测盲审，双标分歧交独立裁决，缺标单列并阻止放行。
- 去重后的合格曝光为总体。正例预测只含拟 block，review/unknown 独立报告且保留在总体。分 GIVT、SIVT 和并集报告各层与总计样本数、自然基准率、TP/FP/TN/FN、precision、recall、FPR。分母为零报 unknown。按来源簇在层内整簇重采样 10000 次，固定种子 4001，报告双侧 95% 百分位区间。边界退化、空层、极少误差导致区间不可靠时禁止放行。另按基准率 0.1%、1%、5% 计算 PPV = recall×p / (recall×p + FPR×(1−p))，不把平衡样本结果当作线上 precision。
- 预注册每个拟启用层至少 100 个独立来源簇、5000 个预测阳性和 10000 个标注阴性。采集前按独立先导数据的簇大小、相关性、抽样权重及自然率模拟 10000 次，在真实 precision 99.7%、FPR 0.1% 备择下两个门槛联合通过概率须 ≥90%。无先导参数或未证明功效即 blocked，样本下限不代表已满足功效。每层及总体 precision 95% 下界 ≥99%、FPR 95% 上界 ≤0.5% 才可申请另行审批。不可由合成数据、内部规则或 MRC 参考直接授权。

## 边界

SSP 质量域拥有观察决定。入口只能消费已授权最小上下文和 03.2 的规范化 DTO。ledger/store.go 在重复键时回滚并查询原事件，ledger/click.go 同样处理重复，复用权威结果，不根据请求自报去重。render/viewability.js 的观察与曝光受理分离，不改动计费。无主体字段、原始同意串、设备指纹或身份用途。涉及身份的未来信号须重新通过 DMP 独立用途门禁。视频、移动、OM 属 15，多 imp 属 13，资金调整属 07。

## 04.1 首个可复验切片 · 2026-12-30 JST

契约 d6b47e95dbdaa76a2ecb84af2aa4798bac15be93。实测代码 f93ead458a202165034c5a8e7200cf4b1877dd20。开发执行由 SSP 质量域承担，评审由监督员复核，真实数据、供应商与灰度须由相应业务及安全负责人单独批准。没有新增数据库迁移、对外 API 或生产配置。回退时移除合成装配即可，默认进程没有接入观察者。

- Shadow.Evaluate 只处理受信事件结果。重复直接返回 replay，不计 GIVT/SIVT。已知机器人给出假设 block，协议或卖方异常给出 review。离线异常单独列出，每个事件每类至多计一次，允许两类同时命中，计算并集必须按事件去重。有效期取观察时间加五分钟与清单到期的较早者，边界不含到期点。版本、站点、事件、证据引用均来自内部调用者。没有自动拦截或新身份证据来源。
- NewSnapshot 仅接受同一租户、站点的离线规范化合成配置。固定有序路径与完整节点逐项匹配，首跳须在 ads.txt 授权对中，全部节点须在对应 sellers.json 平台卖方对中。仅观察完整单 imp 链，不修改 schain.Report 的 unknown 自报状态。缺清单、过期、跨范围、缺链均 unknown。快照只读，更新需由受信装配整体替换。未实现公网下载、原始文件解析、刷新调度、例外或真实多路径授权。VerificationProvider 仅验证合成提供方的请求绑定、状态、原因、证据与时间，未接 JS 采样器。
- 首次 TDD 因 Event 等缺失编译失败，首次 lint 报 Verify 与 Check 圈复杂度，拆分测量校验并把清单关联移到装配期。首次真库测试编译发现 int64 与 domain.Micros 不匹配，显式同单位转换后通过。失败记录 /tmp/oa04.pHdY16VX/red.log 与 $TMPDIR/quality.PS3337aT。临时复验目录 /tmp/oa04.pHdY16VX，含 sha、status、各项 .cmd/.log/.time 与 integration.sh。
- 独立克隆 make coverage COVERAGE_FLAGS=--check 核心 44/44，make coverage-integration COVERAGE_FLAGS=--check 核心 36/36，隔离 Compose 集成 race 628 顶层通过，零失败、零跳过。新增 quality 两轮均 69/70。该包自身是纯契约，集成命令中的单测不单独证明真库业务。go test -race -count=1 -cover -v ./internal/ssp/quality ./internal/ssp/render 分别 98.6%、85.3%。go vet -tags qualitylive 与 golangci-lint run --build-tags qualitylive 对 quality、ledger 通过。核心清单脚本单测 3/3。
- 从仓库根运行 sh ssp/scripts/synthetic/quality.sh，日志 $TMPDIR/quality.KGGSJuxx。仅 qualitylive 测试把观察者装到真实 Tracker 与 ledger.Store 之间，回环 POST /sdk/v1/impressions 和独立 MariaDB 13.1 空库应用 SSP 全部向上迁移。令牌无效 400、有效 202、重复 200。自报 duplicate 不影响首次记账。已知机器人是受控合成标志，首次影子 block，重放无风险命中。真实事件、应付、outbox 各 1 行，唯一应付 2500 micros。未发送资金通知。测试容器清理后原运行容器名单一致。
- 既有 24 E2E 本次未重跑，新增 0/4。站点例外与可信清单时效管理待补，随后按 04.2–04.4 验证 Web 采样、内容分类、工单和性能回退。真实自然率、标注样本及统计功效未知，自动拦截、第三方认证、灰度与 R0 仍 blocked。

## 04.1 第二切片 · 合成清单、例外与签名入口

2026-12-30 JST。缓存提交 3798d41d0b2b78ac713129bc06609dd2bbf193ca，实测 e8663a31decbcff2b1d7d5c4625d9866125665f9。相对 fb721e6 共 7 文件 +577/−1。没有生产装配、数据库迁移或新依赖。

- 每个 Site 在可信装配时固定 tenant、property、.test 域名、路径和 LocalSource。合成文件内容来自注入的不可变 Release，不读取出价请求指定的位置。ads.txt 每行至多 1024 字节、至多 256 个换行，仅匹配首跳 DIRECT。sellers.json 每个平台至多 256 条，严格固定合成字段顺序，首跳 PUBLISHER，后续 INTERMEDIARY，BOTH 兼容。每份最多 64 KiB，最多 16 个平台。缺失、歧义或不支持的格式返回 unknown。完整名单无匹配才标未授权。仅复用 03.2 schain.Report，保留自报 unknown。
- 由控制面显式调用 Refresh，250ms 上限，单站最多一个在途源读取，超时结果不能迟到发布。新快照在完整校验后原子替换，失败清空，版本高水位在同一实例内保留，恢复必须发布严格更高版本。读取不访问来源，过期点立即 unknown。未实现持久防回滚、自动定时任务、真实文件抓取或完整 IAB 文件兼容。不合作的源最多占用该站一条读取，直至其返回。
- 仅允许 ownership_review 例外，绑定站点、清单版本、票据和到期点，起点由清单 AsOf 限定。允许转人工复核，不能提升不可信链、覆盖已知机器人、延长有效期或替代鉴权。尚无复核工单及申诉流程。
- 仅 measurementlive 的 SyntheticObservedContext 在签名、供给、广告位、站点校验后向观察者传递 DTO 深拷贝。TestSignedSellerShadow 用真实回环 SSP→独立 DSP 测试助手，验证合法、伪造、过期、更新后卖方失权。主动改变观察副本不影响原发送体。例外生效时重用签名 401、错站点 403，均无观察或 DSP 请求。重新签名的合法重复请求保留原处理语义。该竞价测试为无出价路径，独立账本复测不冒充同一笔竞价的结算。
- 临时目录 /tmp/oa04b.PbbLF2MK。red.log 与 http-red.log 为类型和入口未实现的预期失败；首次 lint 指出测试布尔条件可简化，已修正。http.log 首次退出因测试上下文先取消导致 bidder 被杀，调整为测试返回前显式关闭后通过。最终从 ssp 目录以 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly 执行 go test -race -count=1 -v -cover ./internal/ssp/quality，final.log 13 个顶层通过、98.8%。go test -race -count=1 -tags measurementlive -v -run '^Test(SignedSellerShadow|SingleImpHTTP)$' ./internal/ssp/adapter/http 两项通过，原 10 子例全过。对应两包 go vet -tags measurementlive,medialive 和 golangci-lint run --build-tags measurementlive,medialive 均通过。
- 根目录 sh dmp/scripts/synthetic/consent.sh 23 项通过。media.log 单独 SSP HTTP 83.8%，合并真实媒体进程 547/631，consent 295/343，SSP inbox 77/85，DSP receiver 428/501。sh ssp/scripts/synthetic/quality.sh 真库复验 replay.log 400/202/200，事件、应付、outbox 仍为 1/1/1，2500 micros。未见跳过，日常容器名单前后一致，用户 go.work.sum 原哈希保持。
- 新增仍 0/4，C 缺品牌分类、适宜度差异及申诉。未重跑统一 44/36 和原 24 E2E。下一步 04.2 Web 采样。实际拦截、供应商、代表性自然流量和灰度仍关闭。
