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

## 04.2a · Web Banner 浏览器与持久观察

2026-12-30 JST，采样契约 36587a23fdf3efeb5ddc6e095d043f90b20dd486，独立克隆实测 a42ce0d335abe9707735fe25fa21d57f89375659。只在 qualitylive 隔离站点使用第二个观察回调。原 renderShell 仍只传事件，生产布尔接口、记账与鉴权不变。没有生产迁移或供应商调用。

- 浏览器执行原 render/viewability.js，观察依赖首次 HTTP 202，提交限状态、原因与现有合成事件令牌。脚本通过标准输入获得临时令牌，不写入表、URL 或测试日志。qualitylive 只对固定合成租户、站点、Web Banner 和政策 1 建立观察。源键由已验签的事件声明计算，要求对应 tenant/property 的真实 impression 已提交。measurement_id 来自分域源键摘要，关联实际 event_ref。服务端 UTC 记录接收时间，期限为源接收后 30 秒，属于本地合成契约。浏览器自报不认证真实性，不允许指定金额或修改原始账本。
- TestWebObservation 通过 Playwright 驱动无头 Chrome 和两个回环源。实际 300×250 图片用 147px、150px 裁剪宽度，原生 IntersectionObserver 与墙钟分别在 5012ms 返回 not_viewable、1016ms 返回 viewable。真实跨源 iframe、禁用 API 和 970×600 单列 unmeasurable。仅支持 300×250 与 728×90 的普通横幅，此轮实际几何正例为 300×250。
- 受控分组在 Chrome 内使用 Playwright 时钟、注入的 observer 样本与 document.hidden/visibilitychange。999ms 跌至 49% 不成立，连续 1000ms 成立。600ms 后中断重新到 1600ms 才成立。全程隐藏不可测，600ms 后隐藏 1200ms、恢复后另满 1000ms 才成立。切换无头标签或最小化窗口时本机仍报告 visible，未证实原生后台页生命周期；不将注入事件计作原生隐藏页证据。
- 每个样本先 measurable 后终态，或直接不可测。真实 MariaDB 唯一键与条件写入防止终态覆盖。逐例重复终态 202、冲突 409、重复曝光 200。无效令牌 400、跨租户 403、未记账 422、服务端时钟前移一分钟的迟到提交 422。10 个唯一测量均核对政策、UTC 时间窗与源关联。可见率 4/6，测量率 6/10，零分母单测为 unknown。实际事件、应付、outbox、测量各 10 行，应付合计 25000 micros。合成单策略队列内查询，不声称多策略生产报表。
- 原始证据 /tmp/oa04web.3zTxOCin，red.log 和 go-red.log 记录回调与类型未实现。首次真库联测 $TMPDIR/quality.jNSqd8sf 在清理阶段遇 FK 1451，已将测量行清理限定为本测试随机租户并先于源清理执行。runner 新增清理报错、缺项、跳过和适配器覆盖门禁。lint 首轮预分配提示已修正。
- 最终在独立克隆 npm --prefix console ci --offline --ignore-scripts 后执行 npm --prefix console test，17/17。go -C ssp test -race -count=1 -cover ./internal/ssp/quality ./internal/ssp/render 分别 98.9%、85.3%。上述包及 ledger 的 qualitylive vet 和 lint 零问题。sh ssp/scripts/synthetic/quality.sh 通过，final.log、$TMPDIR/quality.t3nIRTSR 及 .unit/.out 保留。qualitylive 质量包单测 86.6%，仅 ledger 集成覆盖整个质量包 32.5%，其中新增 web_live.go 真库 24/26；同标签按语句合并 205/209。日常运行容器和用户 go.work.sum 哈希未变。
- 冻结 B 暂不计，新增仍 0/4。待补原生隐藏和恢复证据，品牌分类及复核按后续步骤推进。未重跑原 24 E2E 或全量核心门禁，不含真实流量、外部验证、视频、移动、OM、自动拦截及生产灰度。

### 04.2b 原生后台标签恢复，冻结 B 本地合成通过（累计 1/4）

- 实测 a2dce175bdf2e49bc3cd12462e2f9d13b773603b。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，从根目录 sh ssp/scripts/synthetic/quality.sh。先加第 11 个账本样本，旧 runner 断言 11 !== 10（$TMPDIR/quality.243jnEEM）。接入后两次通过，提交后日志 $TMPDIR/quality.p5KTNTln。
- 需已有 mcr.microsoft.com/playwright:v1.66.1-noble 镜像。禁止拉取、断网、独立 Xvfb 和有界生命周期，Chromium 新标签打开再关闭，未使用 CDP、时钟替换或伪造 visibilitychange。performance.now 实际单调时间 ms 依次为 measurable 61.4、hidden 682.3、visible 2006.3、viewable 3012.8。两次变更均 isTrusted=true。可见 620.9ms 后隐藏 1324ms，恢复后另计 1006.5ms。原生几何 49% 在 5004ms 不可见，50% 在 1008ms 可见。999/1000ms 精确边界、全程隐藏及比例中断仍使用受控样本。跨域、缺 API、大尺寸分别不可测。
- 第 11 项使用容器回环 HTTP，标准流仅桥接固定路径到真实隔离 Tracker 和观察入口。首次曝光、可测、可见、终态重放均 202，重复曝光 200。包含原迟到、冲突与跨租户负控。MariaDB 13.1 的曝光、应付、outbox、唯一终态各 11，合成应付 27500 micros。可见率 5/7，可测率 7/11。TestQualityReplay 和 TestWebObservation 均通过，未遗留运行容器。
- npm --prefix console test 17/17。ssp 下 go test -race -cover -count=1 ./internal/ssp/{quality,render} 98.9% 和 85.3%，qualitylive race 单测 86.6%，web_live.go 真库 24/26，合并 205/209。quality、render、ledger 带 qualitylive 的 go vet 及 golangci-lint run 均通过。未重跑全量门禁。仅合成自报观察，无第三方认证、生产拦截或真实资金。品牌分类与申诉仍待。

### 04.2c 合成品牌适宜度影子

- 代码 1dd107e3c5a4e3bbb32d4600bc7b6b4eb8e50b28。BrandSlot 将受信离线发布与只读观察分开。按租户、站点、精确 .test 域名、内容版本绑定，每个广告主策略版本独立装配。仅支持 IAB Content Taxonomy 3.0 的 1 Automotive。风险为本地低、中、高，非 IAB 分类推断。有效期最长 24h。缺失、过期、错范围、未支持均 unknown，同范围更高无效版本清空旧结果，实例内拒绝回退。白名单外或高风险超过上限为 block 候选，中风险超过上限 review，其余匹配 allow。均不控制投放。
- 先跑 TestBrandScope 因缺类型失败。lint 首次复杂度超限，拆分验证后修正 QF1001。ssp 下 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，go test -race -count=1 -cover ./internal/ssp/quality 99.0%，含异步更新与过期、错租户、错版本等负控。go test -race -count=1 -tags measurementlive -v -run '^TestSigned(Brand|Seller)Shadow$' ./internal/ssp/adapter/http 2/2。两包 go vet -tags measurementlive,medialive 和 golangci-lint run --build-tags measurementlive,medialive 通过。
- 实际签名 SSP 入口经授权后仅由测试观察者读取控制面配置，同一内容两广告主 review/allow，异租户查询 unknown，到期均 unknown。重放 401、错域 403 无观察。独立 DSP 助手核对原请求语义，未向 DSP 下发品牌信息。无后台调度、持久化、真实分类提供者、人工申诉或生产拦截。未复跑全量，冻结 C 不计，累计 1/4。

### 04.3a 合成工单领域契约

- 3b9e6deafaec7c8b860b619e6680a7c803fa4516。待审版本 1，判定、申诉、关闭顺序追加到私有定长记录。绑定租户、站点、媒体与广告主组织、工单和证据引用、规则及策略版本。每步保留提交证据引用、结果、操作者、成员、epoch、UTC 和幂等键。判定及关闭的 Allow/Block 仅是复核结论，不写底账、不触发拦截或解除安全拒绝。
- 可信侧注入 TicketAuthority，每次包括重放需额外的工单动作许可。SPEC02 Principal 与 Eligible 仅检查角色前提，不扩大原 IAM 授权。媒体限本组织，初审、申诉、终审三位 actor 互异。测试中为同一独立终审人并发提交两个不同键，仅一个成功。精确重放返回原版本，冲突、错版本、换租户、错组织、错误角色、服务账户及失去许可均拒绝。
- 首跑 TestReviewTicket 缺领域类型，首次 lint 提示测试过长，已拆分。ssp/internal/ssp/quality 下 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，go test -race -count=1 -coverprofile="$TMPDIR/ticket04.out" . 通过 99.2%，go tool cover -func 显示 ticket.go 五个函数语句覆盖均 100%。go vet .、golangci-lint run . 通过。
- 仅单进程内存，使用合成授权回调；尚无真实工单权限绑定和所有权查询、数据库防改审计或证据内容完整性证明。后续需实时撤权栅栏、条件版本更新与审计回执同事务，验证故障回滚、重启、签名供应链和经许可的 DSP 最小结果。未重跑全量，冻结 C 不计，累计 1/4。

### 04.3b 隔离工单存储约束

- abaabc6702d8ef5c87f1b60d45fc50d0f7eeab16。sh -n ssp/scripts/synthetic/ticket.sh 与 sh ssp/scripts/synthetic/ticket.sh 通过。仅使用本地 MariaDB 13.1 一次性断网容器，无端口、外部 DSN 或共享卷。未接生产迁移。
- 以租户和工单为主键，版本 1 至 4 编码四阶段。动作行兼作追加审计和回执，绑定动作证据、操作者、成员、epoch、数据库 UTC。成功插入触发同事务条件推进，拒绝无对应动作的直接推进。9 项负控按错误码验证，跳步 1644、非法结果 4025、重复版本/请求键/操作者 1062、改删审计及改主记录证据/直接推进 1644。显式回滚后 a2,b1 共 1 行动作；同 ID 跨租户复用请求键和操作者后 a4,b2 共 4 行。
- 仅验证普通 SQL DML 约束，不防数据库管理权限，不是权限来源。后续参考 control/publisher_supply.go 的 SPEC02 Fence 与 *sql.Tx、Principal 回调模式，另核工单专属许可和资源归属，事务内比对完整重放内容并接 IAM 审计；不可复用 inventory.read 代替授权。未测真实 IAM、并发和未知提交恢复。本轮仅 SQL 与 shell，未重跑 Go 或全量，冻结仍 1/4。

### 04.3c 合成工单专属动作

- 20749e30cc1adc2bf81813dffda6b3a4c0f7feb7。判定、媒体申诉、关闭分别要求 quality.ticket.decide、quality.ticket.appeal、quality.ticket.close。库存读权限不能替代申诉许可，拒绝跨租户、错目标与服务账户。ssp/internal/ssp/quality 下 go test -race -count=1 -run 'Ticket' -v . 通过 3/3，go vet . 和 golangci-lint run . 通过。仅合成授权回调，未扩默认权限或接入真实 IAM。
- 待接 identity/rbac/campaign.go 的 withGrant、authorize 和 fence.go 的 Fence.WithWrite("supply")。需先定义专属授权，不能借用 Inventory。参考 ssp/internal/ssp/control/publisher_supply.go 的事务回调和 inventory.go 的 property → publisher 归属查询，核对广告主、当前授权和已释放 epoch，在同一 supply 事务内更新工单并追加审计。
- 恢复后以隔离真库验证并发撤权、旧会话拒绝、审计失败整笔回滚。提交丢回复后重启，重新授权，按租户、工单、请求键查 synthetic_ticket_action，比对完整命令、证据、操作者、成员和 epoch，精确重放仅返回原版本。以上未实测，冻结仍 1/4。

### 04.3d 专属 IAM 与 supply 事务（仅 qualitylive）

- IAM e4bc330ca8bc5da36787b5461473e929b5536090。隔离 IAM 表 synthetic_ticket_grant 按 tenant、role_binding、ticket、action、epoch 明确授予。CampaignAccess.Ticket 复用受信会话、authorize、Fence.WithWrite("supply")，不改通用 Eligible/withGrant，单有 reviewer、publisher_operator 或库存权限不能写工单。TestTicketIAM 覆盖三动作、未授权、错组织/工单/租户、过期、服务账户、撤销专属许可与角色。独立推进 epoch 2→3，恢复前后旧会话均拒绝，新会话必须有新纪元许可。撤回用隔离 SQL 夹具顺序验证，尚无工单授权管理 API 或并发撤回实证。
- SSP 54373ec55c06d03b4333bb35e4dffa8be7b1e87c。TestTicketSupply 从 quality.ApplyTicket 调用，三座独立 MariaDB 13.1。事务内锁工单及已发布且有效的 property/publisher，按可信组织比对工单广告主或媒体。仅消费预置工单的广告主绑定，未查跨库活动归属。动作兼作追加审计回执，以租户、票号、请求键查原动作及主体，返回原版本。判定、申诉、关闭共三行，异租户同 ID 保持版本 1。测试同命令重放、关闭后旧回执、改证据、错广告主、站点失效、撤权后重放。故障触发器在 ticket_step 之后抛错，实查版本 1、动作零行。没有新资金执行或生产路由。
- 以下均 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa04iam.tqC93E3Y。两次先红见 red.log、store-red.log。identity/rbac 下 sh fence-live.sh ticket "$d/ticket.out"（run.log，1/1，单次整包 10.3%，ticket_live.go 31/33）；sh live.sh（live.log，31 项，728/806）。不同标签按相同文件和语句块取并集 760/839，仅为补充口径。go vet -tags 'qualitylive rbaclive fencecheck' . 与 golangci-lint run --build-tags qualitylive,rbaclive,fencecheck . 通过。
- ssp 下 sh scripts/synthetic/ticket-iam.sh "$d"（store-final.log）。首轮 store.log 业务通过但 21/25 未达标，补回滚和负控后真库 1/1，ticket_live.go 23/25。相同标签 quality 单测 81.7%、定向真库整包 9.3%，按块合并 269/301。上述两模块测试脚本均含 race。go vet -tags 'qualitylive inventorylive' ./internal/ssp/{control,quality} 与 golangci-lint run --build-tags qualitylive,inventorylive ./internal/ssp/{control,quality} 通过，已修测试过长和 errorlint。
- 未验证真实 HTTP 工单链、独立提交回查接口、丢提交回复重启、并发撤权、完整回执冲突矩阵或 DSP 许可消费。未跑全量，不计 C，累计 1/4。

### 04.3e 工单并发与丢回复恢复

- 并发检查点 9c1a20115299ecd8fd42b252b6e723eee56014a1。最终代码 18d357e22e843788214557d2f0406bbe01acd983。ssp 下 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa04e.tmHO2yBG/final，sh scripts/synthetic/ticket-iam.sh "$d"。日志 run.log、ticket.log 及 unit.out、store.out 在该目录。上级 red.log 为 LookupTicketReceipt 未实现的预期编译失败，first.log 仅跑旧入口，不计新增。
- 三个隔离 MariaDB 13.1，inventorylive + qualitylive，race 6/6 顶层无跳过，ReceiptMatrix 的五个子例不另计。真实行锁加 PROCESSLIST 确认语句到达，轮询超时仅判失败。Concurrent 同版本不同键仅一个成功。WriteFirst 已准入事务持有共享锁，IAM 夹具同语句撤许可并推进 epoch，实际 Fence.Recover 排空后旧会话拒绝，新 epoch 重新授予也不能读取旧回执。RevokeFirst 栅栏先更新，旧写零动作，新会话须重新授权才可写。Supply 复测审计失败全回滚。
- LookupTicketReceipt 与写入口共用授权和资源锁，缺失或冲突不插入。按租户、票号、请求键定位，核对主体、成员、epoch、证据、结果和阶段版本（固定状态机中动作与版本一一对应）。另测同 actor 换成员、换 actor 及新 epoch 均先确认通过实时 IAM 再拒绝冲突。LostResponse 以测试控制管道确认提交后强杀写进程，未向业务调用者交付回执；新进程重连并重新授权，两次只查与精确重放成功，禁止插入触发器在场。撤许可后再起进程，查询和写入均拒绝。始终版本 2、动作 1 条。仅覆盖业务回复丢失，不含数据库 COMMIT 协议断线或 HTTP 传输。
- 同标签 quality 单测 81.2%、真库定向 9.9%，按语句块并集 271/303（89.4%），ticket_live.go 真库 25/27（92.6%）。go vet -tags 'inventorylive qualitylive' ./internal/ssp/{quality,control} 和 golangci-lint run --build-tags inventorylive,qualitylive ./internal/ssp/{quality,control} 通过。未跑全量。工单 HTTP、DSP 独立许可下的最小结果消费待接，冻结 C 未计，累计 1/4。

### 04.3f 合成 TLS 工单与 COMMIT 丢确认

- HTTP fa117ae33d18208d3d4ee3efdc4212e80b9d39c6，最终实测 2f08fe6068da7d05dfb4c5a79549d13ae11746c4。仅 qualitylive 的 TicketHandler，在独立回环 TLS 测试装配 POST /admin/v2/quality/tickets/{id}/actions 和 /receipt。查询以 POST 提交原命令，服务端只查不补写。单一 Bearer、Idempotency-Key 和有界四字段 JSON，重复字段及自报主体、租户、owner 等拒绝，伪造身份头无效。成功仅返回版本，失败无正文，no-store。未挂生产路由。
- TestTicketHTTP 实际判定→媒体申诉→独立终审，重放返回原版本。错角色、过期、冲突、撤权拒绝。HTTPRecovery 包括错票号、另一租户同 ID 查不到原回执、HTTP 回复写出前中断后精确回查。TestTicketCommit 在专用供给连接上分别截断未送达的 COMMIT、读到 MariaDB OK 后丢弃驱动确认。两种均返回 503 与 Ticket-Recovery=lookup-only，独立正常连接查前者 404、零动作，后者版本 2、一次动作，重放不增加。预期驱动 closed connection / unexpected EOF 仅来自此故障注入。各 HTTP 夹具预先经 ledger.Store.RecordImpression 真实记账，前后核对事件和应付 ID、记录时间、USD 2500 micros、pending outbox 及三表各一行。无外发通知。
- ssp 下 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa04f.C3OqZg9E/final，sh scripts/synthetic/ticket-iam.sh "$d"。run.log、ticket.log、unit.out、store.out。隔离三库 race 9/9 顶层零跳过。相同标签 quality 单测 69.3%、真库定向 22.3%，按块联合 320/355（90.1%），ticket_http.go 49/52，ticket_live.go 25/27。go vet -tags 'inventorylive qualitylive' ./internal/ssp/{quality,control} 和 golangci-lint run --build-tags inventorylive,qualitylive ./internal/ssp/{quality,control} 通过。上级 red.log 记录入口未实现，rollback-failure.log 为旧断言误计其他租户 3 行，已同时要求目标零动作和全表总数不变。
- C 剩余边界。SPEC03 匿名合同只准最小媒体字段。identity/consent.go 的 validIdentityScope 未包含品牌用途，consent/disclosure.go 的 ProvisionDisclosure 与 media.go 的 disclose 限定 audience_lookup 后的受众披露，不能据此附送品牌结果。当前不发送。后续需独立定义合成品牌用途及授权契约，沿用 DMP 唯一权限、mTLS、实时 admission/finalize、持久交付和撤回排空。RequestBinding 与 NormalizedDigest 应由受信配置绑定单 imp、租户、指定 DSP、广告主、内容和策略版本及最小结果，错范围、超时、旧 epoch、撤销或无许可拒发，不透传主体、原始内容、证据或工单。尚无该出口实测，未重跑全量，冻结仍 1/4。

### 04.3g 合成品牌披露 v1 冻结契约（实现前）

- 仅 consentlive 与 qualitylive 同时启用。独立用途 brand_disclosure，provider synthetic、region test、recipient dsp-brand-a。既不使用匿名媒体合同，也不复用 audience_lookup、audience_disclosure、measurement 或其回执。DMP 唯一签发和实时核权。无个人主体，SubjectRef 仅为一次合成机会（tenant / auction / 单 imp / advertiser）的分域摘要，供同一持久拒绝栅栏使用。机会不得换版本绕过撤销。
- 预先受信装配，拒绝自报。RequestBinding 绑定用途、租户、唯一接收者、auction、单 imp、advertiser、property、内容版本、分类修订、适宜度策略版本。NormalizedDigest 另域绑定 RequestBinding 和精确正文。策略版本、许可 revision、deny epoch、key ID 和有效期另由 ConsentDecision v1 / Ed25519 覆盖。快照与许可取更早到期，最长 60 秒。未知、错配、未许可、撤销或超期均不发送。
- 唯一正文为 {"v":1,"outcome":"review"} 或同格式 allow/block，全部仅影子使用。传输仅固定回环 TLS1.3 双向验证、一次性不透明交付票据和该正文。不发用户、原始域名与内容、分类标签、证据、工单、actor、签名许可。接收端独立限定票据并去重。实时 Admit、Finalize、持久 sending 单次认领，未知只查回执，撤销等待排空。未验证前不计 C。

### 04.3g 实测证据（冻结 C 尚未计入）

- 契约 ddd4ac0，双标签校验 f21f210b11df90927b529647cbba445be55eb496，独立 DMP 授权 167cd305afb5cc9959ffe669eda5c41b480284c6，实测接收代码 32f7b80d1c3c9ba5f3a3692294441c75fe3eb21c。仅合成固定快照，未接真实分类提供者或生产。绑定增加分类截止 UTC 微秒，独立机会占用现有 synthetic_consent 主记录，不能被覆盖或通过改内容版本复活。许可取快照、受信许可和 60 秒三者最早截止。DMP 原签发、两连接实时验签核权、SQL 与 Valkey 撤回栅栏、2 秒 handoff 和单次认领。DSP 独立进程只接收受信装配的票据，mTLS 后严格匹配三种最小正文，独立 MariaDB 按票据唯一记录影子结果。
- GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，根目录 sh dmp/scripts/synthetic/consent.sh --brand。/tmp/oa04g.hirbMvkH/run.log 和 $TMPDIR/consent.Lugn6sBa 的 brand.log、before.log、after.log 及覆盖文件。7 项品牌 + 19 项原始 + 4 项重启，30/30 race 无跳过。正常与丢确认各写一条 review，独立 DSP 品牌表共两条。错目的/范围、版本、摘要、未授权、撤回、过期（受控 DMP 时钟）、错客户证书均未增加品牌记录。丢确认只查回执，缺失保持 pending，撤回不误判排空。synthetic_transport_error 为不受信客户端负控。原有 SSP 6 条、DSP 受众 2 条未混计。按语句块联合 DMP 339/388、SSP inbox 77/85、SSP media 547/631、DSP HTTP 452/528。新增 brand.go 32/34、brand_inbox.go 24/27。首次 DSP 新文件 22/27 失败见 coverage-failure.log，补真实 mTLS 失败和缺失回执。red.log、brand-red.log、dsp-red.log、send-red.log 为开发期负例或缺类型编译失败。lint 的复杂度和 switch 提示已修复。
- go -C identity test -race -count=1 -cover -tags "$tags" . 在空标签、qualitylive、consentlive、两者组合均 96.8%，仅组合支持该目的。DMP consent、DSP adapter/http 默认 go test -race -count=1 -cover 分别 100%、85.2%。上述三个包 go vet -tags qualitylive,consentlive 和 golangci-lint run --build-tags qualitylive,consentlive 通过。
- 此步为受信装配结果到 DSP 接收库，尚未从实际签名 SSP 媒体入口取同笔 BrandSlot 快照、串联供应链/申诉和 DSP 消费，也未将品牌跨进程重启复验计入原 4 项重启。未重跑全量，冻结仍 1/4。

### 04.3h 同笔签名媒体与独立品牌披露（本地合成，C 未计）

- 实测代码 7c5f8ab5d1f38f2dc47dda283a9e8802627e2741。签名 SSP 单 imp 通过站点、placement 和发布清单检查，在 Banner 编码成功后读取独立发布的 BrandSlot。独立真实 DSP bidder 校验最小请求和签名，回报 X-Request-ID 与拍卖 ID 对照。只在竞价返回后走影子披露。可信测试管道传递同笔拍卖 ID，DMP 侧独立固定 tenant、imp 1、property、advertiser、内容/分类/供应清单/策略版本、截止 UTC 微秒和结果。SSP 经回环 mTLS 提交摘要，DMP 另行显式授予 brand_disclosure，复用 Issue、Admit、Finalize、单次发送和回执。合成受信装配与测试管道不提供生产授权。
- 缺签名、重放、错站点、缺链、伪造卖方均无可交付帧。媒体自报 allow 和私有字段不能覆盖分类。相同内容对 A 为 review、B 为 allow。无许可、B 未获授权、错误分类版本、重复、撤回均 403 空正文，A 获授权后仅一次 204。独立 DSP 品牌表三条 review（原两条加本次一条），受众 SSP 6、DSP 2 不变。SSP/DSP 访问日志均有记录且未检出私有标记、摘要或 review。独立进程为 SSP、竞价 DSP 及品牌接收 DSP，DMP 使用同一测试进程的两套连接。
- GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，sh dmp/scripts/synthetic/consent.sh --brand，/tmp/oa04h.M4JSCi77/run.log 与 $TMPDIR/consent.72SoKACd。隔离三 MariaDB 和 Valkey，race 8 品牌 + 19 原有 + 4 重启共 31/31，无 skip，子进程不另计。按语句块联合 DMP 339/388、SSP inbox 77/85、SSP media 553/637（measurement.go 29/29）、DSP HTTP 452/528，brand.go 32/34、brand_inbox.go 24/27。media 单测与子进程均启用 measurementlive,consentlive,qualitylive，子进程另启用 medialive 测试入口。
- 同目录 red.log 为 BrandFrame 未定义的初始失败，frame.log 为 TestFrameBinding 通过。lint-red.log 为函数长度、复杂度及 Wait 错误处理，另修正响应关闭与上下文传递。lint.log、bidder.log 记录 go test -race -count=1 -cover（identity 双标签 96.9%，DSP measurementtest/cmd/bidder 用 measurementlive 86.1%）。go vet -tags 和 golangci-lint run --build-tags 对上述两包、双标签 DMP consent 与 DSP adapter/http、四标签 SSP adapter/http 通过。
- 未把同拍卖接入 TLS 工单、申诉及原账本对账，重启四项未覆盖该品牌票据。未重跑全量，冻结仍 1/4。无生产入口或外部品牌提供者。

### 04.3i 品牌票据跨进程回查

- 代码 7f1a7a7ca35ff0b682642ca630c87b0e3010f9fd。TestBrandUncertain 使用独立合成机会和真实 GrantBrand、Issue、Admit、Finalize。独立 DSP 落库后丢失 POST 确认，发送返回 pending，BeginDeny 后不能重用 admission，尚未排空。三 MariaDB 与 Valkey 重启，TestBrandRecovery 以新进程、新密钥和新 mTLS 证书重建同一票据作用域。仅测试截止时间由 runner 传递。恢复时仍拒绝签发且未排空，错 binding 无网络请求，两次真实回查仅 GET，随后排空，原范围重新授权与签发均失败。品牌表前后均为 4 条 review，新增用例占 1 条。
- GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，sh dmp/scripts/synthetic/consent.sh --brand，/tmp/oa04i.pQkxQ61l/run.log、$TMPDIR/consent.6ySaMRvt。race 9+19+1+4 共 33/33 无 skip。联合语句 DMP 340/388、SSP inbox 77/85、SSP media 553/637、DSP HTTP 452/528，brand.go 33/34、brand_inbox.go 24/27。DMP consent 与 DSP adapter/http 的 go vet -tags qualitylive,consentlive 和 golangci-lint run --build-tags qualitylive,consentlive 均通过，见 check.log。
- 验证受控丢确认及进程更替，未注入强杀。04.3h 签名媒体链另行回归，本次重启票据独立于该媒体拍卖。未串联同拍卖 TLS 工单与源账本，冻结仍 1/4。未改生产行为。

### 04.3j 从已记账曝光开立合成复核工单

- 代码 f1cd0b12a6e27ebd87781bdf08546c8b83c98313。仅 qualitylive + consentlive。BindReviewSource 的受信装配固定 04.3h BrandFrame、DSP 和 bid。内部调用比对摘要与截止时间，按 tenant、event、auction、imp、property、publisher、DSP、bid 关联真实 ssp_delivery_event、publisher_payable_ledger 和 ssp_billable_outbox，核对币种及金额，通过单条 INSERT SELECT 开单。ticket_id 直接引用 event_id。独立 16 字节来源引用绑定帧摘要、事件、应付分录和源键，不从 HTTP 读取。动作 evidence 仍是单独的复核材料引用。
- TestTicketSource 先经 ledger.RecordImpression 真实事务写入一笔合成 USD 2500 micros，再验证错租户、站点、imp、拍卖、事件、DSP、bid、卖方版本、缺广告主、过期和重复开单均拒绝。TLS 注入 source_evidence 返回 400。角色隔离的合成会话分别判定、媒体申诉、独立终审并回查，三条动作，来源引用、事件和分录 ID、记录时间、金额与待发 outbox 检查不变。
- ssp 下 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa04j.1WjDJFyu，sh scripts/synthetic/ticket-iam.sh "$d"。run.log、ticket.log、unit.out、store.out。隔离三库 race 10/10 无跳过，inventorylive,qualitylive,consentlive 同标签 quality 联合 334/369，ticket_source.go 14/14、ticket_live.go 25/27、ticket_http.go 49/52。go vet -tags inventorylive,qualitylive,consentlive 和 golangci-lint run --build-tags inventorylive,qualitylive,consentlive 对 ./internal/ssp/{quality,control} 通过。red.log 为缺 BindReviewSource，lint-first.log 为复杂度超限，拆出快照校验后复验通过。
- 此步复用帧契约，采用单独受信夹具。04.3h 签名入口与此测试的租户、站点及广告主配置不同，不能直接复用其拍卖 ID 作为真实胜出证据。仍需统一受信清单和 IAM 归属，从同一实际获胜 bid 及签名曝光取得源事件与品牌授权回执。未验证端到端同拍卖，C 不计，冻结 1/4。

### 04.3k 签名拍卖与工单夹具归属负控

- f16c3b6293670b047c5bf04bfacf44732794df09，仅测试。ssp/internal/ssp/adapter/http/server_test.go:27–34、132–164 的 manifest v3 使用前缀 018f7a3b2c9d7e1fa3b4c5d6e7f890 加 01/02/03/05/06/07（租户、媒体主、站点、广告位、供给端、DSP），publisher.test、728×90。brand_media_test.go:52–59 的 A 广告主为首字节 3 余零。tenant 和 advertiser 来自受信配置，不由 manifest 证明。
- ssp/internal/ssp/control/ticket_source_test.go:19–35 的 tenant 末字节 85（十进制），advertiser 首字节 22，拍卖首字节 9、bid 固定。inventory_live_test.go:75–114 在 example.test 动态建站，publish_driver_test.go:15–21 的媒体主、广告位、DSP 夹具分别为 03、02、04 重复 16 次。ticket_live_test.go:17–27 绑定审核组织及媒体会员。不能只复制 auction ID。
- GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly。d=/tmp/oa04k.KgC4yf9u，red.log 为缺匹配函数，signed.log 为实测。go -C dsp build -race -tags measurementlive -o "$d/bidder" ./measurementtest/cmd/bidder；ssp 下 tags=measurementlive,medialive,qualitylive,consentlive，MEASUREMENT_BIDDER="$d/bidder" go test -count=1 -race -v -tags "$tags" -run '^TestSignedBrandReviewScope$' ./internal/ssp/adapter/http 通过 1/1。相同包和标签 go vet、golangci-lint 通过。真实回环签名拍卖保留同一 ID，逐一替换 tenant、advertiser、property、publisher、placement、DSP 均不兼容。仅检查夹具，不作 IAM 授权。未运行 Docker 或重新统计覆盖。
- 下一步以 dsp/internal/dsp/control/win_live_test.go:16–54 paidPair 的批准计划为准，沿用 delivery_http_live_test.go:22–25 openMediaOn，按实际计划注入媒体快照、BrandSlot 和 IAM 组织（现有胜出样本为 example.test、8×2）。取真实单一胜出 bid 和曝光 token，保留跨租户拒绝、202/200、payable 与重试断言。用该次曝光的源 event、实际 bid/DSP 和同笔独立品牌许可回执接入 04.3j，禁止再手工补记账。尚未接线，C 不计，冻结 1/4。

### 04.3l 同笔胜出、品牌回执、TLS 申诉和双端对账

- 3b59331f6b786b371f1ec1f00bf0e5918e94c407 将观察限定于隔离 inventorylive 入口和显式 --brand-win。实际 Provision、发布和 Flush 后用 tenant、publisher、placement 找到生效 property。签名、单 imp、站点和广告位检查后只读规范化 schain。请求上下文将观察绑定到出站竞价的真实 X-Request-ID。独立本地清单与 BrandSlot 决定影子结果。响应 bidid 与唯一 seatbid[0].bid[0].id 必须一致，impid=1，crid 必须是计划已审核资产。保留原签名胜出、交换 token 400、错媒体 401、首曝 202、重复 200、丢确认恢复、Valkey 预算与 60 micros 结算。只通过实际曝光生成源行，未调用手工补账。
- 667b594142486ef142cc3c7f5ad7f927841186c9 先按真实 auction、bid、imp、tenant、publisher、property、placement、creative、DSP 核对唯一源行及已交付 outbox。独立 DMP 子进程经私有控制管道固定机会、截止时间及计划广告主，独立配置内容、分类、卖方、策略版本和结果。mTLS 仅传摘要。无许可、错策略、错租户、重发、撤回均 403，唯一许可发送 204。DSP 独立接收进程和专库只记录两条 review。DMP 只读回查并确认排空后通过私有管道返回所核对的摘要。该摘要仅用于合成测试内部比对，不充当可转授许可。
- 39c79c23608cd1d1d404aed6b52c17a30bb83484 两租户分别用原 event_id 开单。错分类、对方回执、空摘要、重复开单均拒绝。真实 IAM 专属动作授权、供给写栅栏与回环 TLS 分别执行判定、媒体申诉、独立终审，跨租户和错角色 404。每次精确重放，关闭后查三张回执，核对三名不同操作者、当前 epoch、来源摘要、版本及组织。前后核对两端分录 ID、记录时间、源事件、金额、outbox 和预算。每租户 SSP 应付、DSP 支出各一笔 60 USD micros。底账只读，工单不触发拦截或调账。
- 实测候选 325240d9f8a0b2f125e8a35194dab884813cd573。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa04l.rDO58XiW。以下均 race，无跳过。不同脚本共用准备测试，不相加计 E2E。
  - sh dsp/scripts/synthetic/worker.sh --brand-win，run.log，TestPausedWorkerLive 和 TestPaidBrand 2/2，$TMPDIR/spec02-publish.jX4q9alQ/supply.out，ssp/synthetic 67/74，brand.go 28/30，review.go 4/4。sh dsp/scripts/synthetic/worker.sh --win，old-win.log，原 2/2、35/40。ack failure 与 retain synthetic delivery audit 均为原有故障/回退保护负控。
  - sh dmp/scripts/synthetic/consent.sh --brand，consent.log，$TMPDIR/consent.6iXGYjvE，33/33，联合 DMP 340/388、SSP inbox 77/85、SSP media 553/637、DSP HTTP 452/528。ssp 下 sh scripts/synthetic/ticket-iam.sh "$d/ticket"，ticket/ticket.log，10/10，quality 334/369，ticket_source.go 14/14。
  - go -C dsp build -race -tags measurementlive -o "$d/bidder" ./measurementtest/cmd/bidder。ssp 下 MEASUREMENT_BIDDER="$d/bidder" go test -race -count=1 -v -tags measurementlive,medialive,qualitylive,consentlive -run '^TestSigned(BrandReviewScope|SellerShadow|BrandShadow)$' ./internal/ssp/adapter/http，signed-final.log 3/3。签名链另测伪造、未授权、过期、清单刷新超时后不沿用旧值，分类缺失/过期和广告主策略差异。verified-lint.log 逐项列出 go vet -tags 与 golangci-lint run --build-tags 的模块、标签和包，五组均通过。
- red.log、ticket-red.log 为先写的测试缺接点。lint-first.log 为函数长度及复杂度，拆出启动与胜出解析。authority-first.log 首轮接收器未开启覆盖，不能使用 -test.coverprofile，改以 -cover -covermode=atomic 编译后通过。
- 仍是批准的本地合成计划与原 FixtureDecisioner.DecideSingle，实际签名 HTTP、真实 MariaDB/Valkey 与隔离回环证书。非生产竞价部署、真实供应商或自动拦截。负控另跑，SPEC-04 §4 C 要求的原 16 E2E 尚未在该候选复验，不提前计 C，冻结仍 1/4。未运行全仓门禁。

### 04.3m C 同候选补验（本地合成累计 B、C 2/4）

- 候选 1c6d9809a8611d8533fb042d3bd208ef41e1528d，d=/tmp/oa04m.oPihvmFz。独立克隆执行 python3 console/scripts/run-e2e.py --revision HEAD --label q04mopih --subnet 10.247.137.0/24 --output "$d/e2e-run" --check-scenarios。e2e.log、e2e-run/execution.log 和 e2e-run/summary.json，后者 SHA-256 b69f6f231c337cddea9321cd32f8144bd128f27176a2cddaae0523024dee6812。revision 与候选相同，passed=true，passed_ids 1–16 全部，mandatory_missing=[]，browser_tests=3，api_substitutes=false。
- 同 SHA，沿用 04.3l 离线环境及 MEASUREMENT_BIDDER 编译命令。go -C ssp test -race -count=1 -v -tags measurementlive,medialive,qualitylive,consentlive -run '^TestSigned(BrandReviewScope|SellerShadow|BrandShadow)$' ./internal/ssp/adapter/http，c-signed.log 3/3。sh dsp/scripts/synthetic/worker.sh --brand-win，c-paid.log，TestPausedWorkerLive 与 TestPaidBrand 通过，无跳过，ssp/synthetic 67/74。签名负控与同拍卖双租户胜出、许可、申诉、账本对照合计一项 C。无公网清单、真实第三方分类或生产拦截验收。

### 04.1a 补充合成统计程序与回归检查点（A 未计入）

- b4f7da1baf130053ebce2b9a13cce776b667f3ba，仅 qualitylive。EvaluateSynthetic 使用预先指定的簇日抽样计划、独立来源和未来连续 28 个 UTC 日，按纳入概率逆加权。分规模和周、总体、GIVT/SIVT 与去重并集，按来源整簇抽取，跨周保留簇内相关性。固定 4001 种子、10000 次，双侧 95% 最近秩。缺标、空层、无定义或退化区间不得用作放行证据。PPV 敏感性与样本下限沿用 04.1a。输入盲审与抽样计划为合成记录，未验证外部人员、抽样真实性或真实自然率。仅固定功效参数，缺独立先导数据，未执行真实功效模拟，PowerProven=false，错误输入与有效合成结果均保持 Blocked。
- 在 ssp 目录，tags=inventorylive,qualitylive,consentlive。go test -tags "$tags" -race -count=1 -run 'Test(SyntheticHoldout|StudyRejectsLeakage|Holdout|ClusterIntervals|EmptyLayer|Preregistered)' -v ./internal/ssp/quality 7/7。合成并集 TP 28、FP 112、TN 28、FN 28，precision 0.2、recall 0.5、FPR 0.8。go vet -tags "$tags" ./internal/ssp/quality 与 golangci-lint run --build-tags "$tags" ./internal/ssp/quality 通过。sh scripts/synthetic/ticket-iam.sh "$d/a-final" 同标签联合 504/541，unit.out 中 bootstrap.go 83/83、evaluation.go 87/89。d=/tmp/oa04m.oPihvmFz，a-final/{target.log,run.log,unit.out}。初测缺类型和 Counts 重名，重命名为 Confusion，拆分复杂函数后 lint 通过。无生产自动拦截、外部标注或 MRC 认证。
- 1c6d980 扩展回归的 finance-first.log 在丢确认后 drain=0，同 SHA 单独复跑通过，时钟偏差未证实。attribution.log 的 consentlive 单标签真实覆盖 300/354 低于门槛。be63501e91867429d2eb5ca4e175168983a8cb1e 在 TestPurposeSplit 验证拒绝缺接收证书、覆盖已有披露授权、缺少 mTLS。sh dmp/scripts/synthetic/consent.sh 初次修复 303/354（consent-fixed.log），随后改用 errors.Is 和 NewRequestWithContext，dmp 模块 consentlive 的 vet 和 golangci-lint 通过。未改覆盖门槛或授权行为。

### 同候选 24 项复验

- b4f7da1 在 final/joint.log 再现丢确认后 drain=0。夹具以数据库 UTC_TIMESTAMP(6) 设置立即到期，ClaimDue 以宿主时钟比较，存在跨时钟竞争，未实测失败瞬间偏差。5002baac8b2fa48f1a9d7ab0f99f3525d0dedf57 仅改 win_live_test.go 的 due，绑定宿主 UTC 减一秒。保留唯一更新、故障触发、重发一次及唯一账本断言。dsp 模块 draftlive,inventorylive 的 control vet/lint 和 worker.sh --measurement 通过（fix-joint.log）。
- 同一 5002baa，d=/tmp/oa04m.oPihvmFz/recheck。两个隔离克隆串行，sha、commands、status、time 及各步骤同名 .log。沿用 04.3m 的 python3 console/scripts/run-e2e.py，改用 --label q04redo --subnet 10.247.138.0/24 --output "$d/e2e-run"。summary.json SHA-256 e4a92c66c029b2b0dee085b65e33bc8d061d9b71b6ca275145d53e3057408776，1–16 全过，必测缺失空，浏览器 3，无 API 代替。
- sh "$d/extra.sh" 调用仓库原脚本，SPEC02 owner/agency/publisher/finance 4/4。SPEC03 attribution（含 consentlive 303/354）、signed、projection 与 joint 合计一项、paired 共 4/4。paired 的 cohort 56/61、dmp/synthetic 126/144。原 24/24，无必测跳过。另跑 sh dsp/scripts/synthetic/worker.sh --brand-win，brand.log 2/2、67/74，1644 为脚本要求的审计不可删除负控。未将重复执行计入分母。SPEC04 本地仍 B、C 2/4，未重跑全仓核心门禁。

### 04.4a D 本地回退检查点（仍 2/4）

- 实测代码 eb1ff59f14eb6ec8af5a302f1f126cbebf8ef7d5。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa04d.pp62A6tu。red 和 paid-red 记录缺 Trial 及未接撤回回调时的编译失败。显式测试标签下按 tenant/property 固定旧版 1、候选 2、同一卖方清单 1。两版均只观察，验证的是版本切换，未更改规则算法。错范围或版本不能撤回，撤回一次或到期后回到旧版，回拨测试时钟不能复活。仅进程内有效，未测重启持久配置。独立单测覆盖 unknown、重复不计、已知机器人拟拦截、GIVT/SIVT 按命中次数计、疑似取事件并集。
- go -C dsp build -race -tags measurementlive -o "$d/bidder" ./measurementtest/cmd/bidder，MEASUREMENT_BIDDER="$d/bidder" go -C ssp test -count=1 -race -v -tags measurementlive,qualitylive -run '^TestSignedTrial$' ./internal/ssp/adapter/http，原始 first。固定顺序 off、shadow，各 20 条单 imp、间隔目标 100ms，合法与错卖方各 10 条。同一签名模板和清单，独立新签名及拍卖 ID，回环独立 DSP。各 20 次 HTTP 200 与 20 次 DSP 200，首发至末回执分别 1.907s、1.907s。客户端请求 p50/p95/max 分别 4.822/5.701458/6.040292ms、4.518333/5.199709/6.682083ms。样本小且含 race，不能推断性能改善。候选另含 1 次合法控制，21 次中 seller 命中、疑似和复核各 10，拟拦截 0、实际拦截 0、unknown 0。撤回后 1 次合法控制为旧版。两阶段重放 401、错站点 403，未进入观察或 DSP。没有独立真假标注，误报数与 FPR 均 unknown。
- sh dsp/scripts/synthetic/worker.sh --brand-win，paid.log，真实隔离双租户 TestPausedWorkerLive、TestPaidBrand 通过，ssp/synthetic 72/79。每个受信拍卖观察一次，签名曝光、独立许可与 TLS 工单终审后撤回，第二次撤回拒绝。应付、支出各保留唯一 60 micros、已送达回执及原余额，1644 为审计防删负控。数据库 UTC 版本 2 判定至版本 4 关闭分别 29375、21314 微秒，非真实人工排队时长。
- sh ssp/scripts/synthetic/ticket-iam.sh "$d/gate" 的 race 联合覆盖 538/575，gate/unit.out 中 rollout.go 34/34。go vet 与 golangci-lint run 通过，ssp 的 adapter/http、quality 使用 measurementlive,qualitylive，ssp/synthetic 和 dsp 的 control 使用 draftlive,inventorylive,consentlive,qualitylive。未重跑全仓。ssp/scripts/release-load.py 的 300 QPS 发布档未运行。仍缺真实标注误报和未知率护栏、独立机双样本 30 分钟性能与灰度授权，D 未放行。生产默认和资金处理未改。

### 统一本地候选复验（Draft，B/C 2/4）

- 2026-12-31 06:59–07:12 JST，代码 fe2fa565f45f50b1ddfee07b61b8f1b28777b2ae。原候选 b46e8fb 的 /tmp/q04final.XKi9mAPO/quality.log 显示真实 Web 通过，但 qualitylive 单标签未覆盖工单 HTTP 入口，联合 474/561 未达 85%。补 actions 与 receipt 各 7 个解析负控，验证缺失和重复认证、重复幂等键和动作字段、伪造 actor、尾随对象、超限正文均在 IAM 前拒绝，无正文、无恢复提示且 no-store。仅测试变更，未改生产或门槛。上轮临时工作区路径和工具缓存安装失败另存 alias、tool-first，未计入本轮。
- d=/tmp/oa04final.WzJ9lyZt。两份独立克隆，物理路径 go.work，仅克隆使用临时缓存。bash "$d/all" 后 bash "$d/supplement"。62 项命令均退出 0，含准备步骤，不能按场景计数。目录内 status、expected、*.cmd、*.time、*.log、checked、skips.tsv、SHA256SUMS 保留原始证据，清单 SHA-256 f7ce48249eb3c4515b05e0602f9a49316cf4b315338e4d377aa198ca1a9a608b。可在目录内运行 python3 audit.py 与 python3 skips.py 复核，bash resume 仅在同 SHA 干净克隆续跑未成功项。独立 Compose 和回环端口，运行容器 before/after 一致，用户 go.work.sum 仍为 8672f2dd8115983c4dba63ee0b0a885aeae967d330cf694199108ee62bf3dcec。
- make coverage 和 make coverage-integration 均带 COVERAGE_FLAGS=--check，逐包 85% 达标 44/44 和 36/36，全部插桩语句总计分别 13905/16903、12480/14946。quality 两轮均 246/250。GOFLAGS="-mod=readonly -count=1" make test 五模块 race 顶层 632 次通过，84 项环境跳过按包和测试名匹配真实 integration 83、Jaeger 1，未补验 0。真实集成 race 顶层 642 次通过无跳过。nonceprobe 两轮 10 次，RBAC live 31 次 728/806。不同标签分别报告，quality.sh 同标签单测及真库联合 510/561，ticket-iam.sh 单测单独 84.5%、合并同标签真库后 538/575，工单 10/10。品牌 consent.sh --brand 33 次无跳过，343/388，SSP inbox 77/85、media 553/637、DSP receiver 452/528。
- 原 24/24。run-e2e.py --revision HEAD --check-scenarios 1–16，mandatory_missing=[]，浏览器 3、无 API 替代。e2e-run/summary.json SHA-256 5a807e28a1bb09cbb9b0f8c86625f1ed3da3e0df18ba344f072f8e2c92599876。SPEC02 owner/agency/publisher/finance 四项。SPEC03 attribution、signed、projection 与 joint 合计一项、paired 共四项。
- B 原生 Xvfb 可信隐藏 1327.4ms，恢复另计 1008.8ms，event/payable/outbox/sample 11/11/11/11，27500 micros。C 签名卖方、品牌、归属负控 3/3，同拍卖 worker.sh --brand-win 两项通过，ssp/synthetic 72/79。工单数据库判定至终审 26665、20001 微秒，保留审计防删断言。A 合成及回退定向 stats 共 9 项，合成 precision 0.2，blocked=true。A 真实自然标注、先导功效和误报率不可用。
- D 仅同机签名 HTTP 局部比较。go -C ssp test -tags measurementlive,qualitylive -count=10 -timeout=150s -v -run '^TestSignedTrial$' ./internal/ssp/adapter/http，独立非 race DSP helper。沿用 04.4a 输入和频率，每轮先 off 再 shadow，各 20 条，10 轮每组 200 个 HTTP 200 和 200 份 DSP 回执。各轮 p50 中位数分别 1.184/1.132ms，p95 中位数 1.617/1.550ms，全轮最大 2.747/2.449ms。另有 race 一轮及回退负控，不并入分母。非全样本分位数，不推断性能提升。独立机双样本 300 QPS × 30min、灰度、真实供应商、生产自动拦截和 R0 均未验收。
- make lint、五模块 vet、扩展标签 vet/lint、make migration-check、部署脚本 91 项、actionlint 七工作流通过。GOWORK=off 原始 go mod tidy -diff 及 verify 各 5/5，SSP/DSP Linux amd64 无 CGO 构建通过。Console 17/17、UI 37/37、consoleui race、两端 npm audit 零漏洞。govulncheck v1.10.0 五模块含测试与本轮四个 E2E 二进制未报漏洞。无远端 CI 或生产放行结论。
