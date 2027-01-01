# SPEC-05.1 上下文定向（Draft）

基线 1697b2ca286dfe83dcfe0dfc8162f0aceda9cb97，Roadmap B D3。03、04 已合入本地范围，真实数据、生产权限和独立机未验收。沿用默认 44、真库 36 逐包 ≥85%，新增 DSP targeting 后为 45、37。保留原 24 和 04 的 A–D（本地 B/C，真实 A/D 未过），05 新增以下 3 个业务场景，总分母 31，当前新增 0/3。单测和重复运行不计场景。

|场景|开工冻结判据|
|---|---|
|A|05.2 以种子 5001 生成 100、1000、10000 条规则，每档 1000 请求逐个比较全扫与索引候选精筛、赢家和无出价。固定同分顺序，含缺失 geo、排除、跨午夜、IANA 错误、23/25 小时与重复墙钟。|
|B|05.3 DSP 唯一权威，双副本 20 并发 cap=3。按稳定 advertiser/campaign/line 与所有触及日窗原子预占，发布不重置。正常每次准入 committed+active+uncertain≤当时 cap。未知过期仍占并冻结，第 4 次拒绝，只有 SSP 终态或完整水位证明才 fenced release。有效期内接受的迟报按实际窗提交一次，截止后首报拒绝。错误释放后发现有效接受事实必须记 4、overage=1、冻结、重放仍 4 并对账。含跨午夜、降额、TTL 丢失、重启、旧 fence、异租户、撤回、故障恢复与预算双成功或补偿，未知先回查。|
|C|05.1 旧 JSON 与发布兼容。05.2 真实签名入口验证未经授权 Geo/Subject 不进缓存或训练，05.4 同硬件同负载比较候选数、匹配延迟、cap 拒绝与 unknown，按 SPEC01 与 release-gate 原阈值。独立机 300 QPS × 30min，预热另计，本机 ≤10min。|

## 05.1 边界

DSP control 拥有 tenant、line 和 targeting_version。000001 的 line_item_targeting_version 主键含三者。control/dto.go 的 Targeting 严格解码旧字段，sql_store.go 编码，published.go 取最新版本映射 domain.LineItem，snapshot/index.go 召回，decision/fixture_decisioner.go 过滤域名、路径、尺寸和受众后才可进入后续决策。保持默认行为与旧读者，禁止把扩展写入旧 JSON 后静默忽略。新增上下文仅作为旧条件的附加 AND。未配置沿用旧行为，配置非法不得降级为无约束。后续先扩展存储及发布能力，再按租户启用，回退须暂停受限活动或恢复明确旧配置，不解除隐私和频控。

独立 v1 JSON 只允许 version、zone、include.<维度> 与 exclude.<维度>。同维 OR、跨维 AND、任一排除优先，仅排除也要求有效信号。版本为格式号，非发布序号。daypart 以开始日和当地墙钟 [start,end) 判断，跨午夜归开始日，跳时缺口没有瞬间，回拨两次均匹配。只认合成受信来源、同租户与同一机会，天气要求预先取得、区域相符且在有效期内。禁收坐标、原始 IP 和身份。独立来源授权由可信装配提供，客户端不能自报。03 DMP 仍是身份用途唯一权威，未许可不读写身份状态。纯函数无存储、日志、网络或训练出口。05.2 才接 HTTP 归一化、异步快照和索引，05.3 才接 frequency，05.4 做管理预览、灰度、回退和性能。真实供应商、精确位置与生产启用须另批。

### v1 合成字典与接线

- ff598e0533eb1474edd761bb258f4b9b49a6acea 引入独立 DSP targeting 包、兼容负控和核心清单，fc607a4a3d68abaf039adddaa9421fbeba9c475d 将输入绑定私有化，只在 targetinglive 标签提供 MatchSynthetic。调用者传受信 Scope（Tenant、Line、Revision 均非零）、机会和服务端时钟；编译器拒绝无约束扩展、重复键/值、未知字段、无效版本、额外 JSON、超过 16 KiB 或单组超过 64 值，统一 ErrPolicy。策略不持有原始字节。未匹配只返回 false，无权限授予、计费、持久化或隐式回退。
- 示例 `{"version":1,"zone":"America/New_York","include.country":["US","JP"],"exclude.region":["US-NY"],"include.daypart":["Sat 22:00-02:00"]}`。zone 仅随 daypart 出现，接受 UTC 或可加载的带斜线 IANA 名；周日到周六 Sun–Sat，HH:MM，起止相同非法。只使用固定测试值 US/JP、US-CA/US-NY/JP-13、mobile/desktop/tablet、ios/android/linux、精确 OS 版本 ios/17.1、android/14、linux/6、en/ja/zh、test-a/test-b、rain/clear/snow。字段分别为 country、region、device、os、version、language、carrier、weather。未支持范围比较或全球码表。
- 逐次检查可信预授权回调成功后才读进程内快照，按规则去重并排序最少字段，天气需 region 和 country，version 需 os。来源仅 synthetic，绑定租户、机会、时效及地区。daypart 单独使用时无需读取信号。预授权与读回调由测试装配提供，未实现真实授权协调或撤回排空，不能把来源字符串当凭证。无身份字段或缓存训练出口，尚未验证实际 HTTP 到全部出口。旧 DTO 未知字段产生 ErrUnsupportedTargeting，实际 POST /admin/v1/line-items 在解码层返回 400 invalid_request，禁止当作旧空策略接受。

### 验证记录

- 实测代码 fc607a4a3d68abaf039adddaa9421fbeba9c475d，原始目录 /tmp/oa05a.xsHonexG。red.log、live-red.log 首测缺类型和方法，lint.log 初测复杂度超限后拆分；legacy-red.log 初始预期 422，复核 handler.go 的解码分支后修正测试为 400 并断言错误码。source-red.log 证明首版公开输入可直接反序列化伪造来源，私有化后拒绝。期间未接生产。
- GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，在克隆 dsp 内 go test -tags targetinglive -count=1 -race -v -coverprofile="$d/final.out" ./internal/dsp/targeting，final.log 9/9、121/124。覆盖 DST 23/25 小时、回拨双实例、跨午夜、缺失、排除、变更原始字节、错误范围、天气过期及撤权后零新增读取。相同标签 go vet 和 golangci-lint run --build-tags targetinglive 均通过。compat.log 以 go test -count=1 -race -v -run '^Test(LegacyTargetingJSON|AudienceTargeting|PublishProjectionPipeline|FixtureDecisionerTargeting|TargetingPrecedence)$' ./internal/dsp/control ./internal/dsp/decision 通过 5/5。另对 control、decision、snapshot、targeting 默认 vet/lint 和核心清单脚本单测 3/3 通过。
- 克隆使用自身 go.work，独立 Compose q05axsho、临时卷和回环随机端口。make coverage COVERAGE_FLAGS=--check 与 make coverage-integration COVERAGE_FLAGS=--check 两项 status 为 0，默认 45/45、真库 37/37 核心逐包 ≥85%，targeting 两轮均 102/104。integration race 顶层 650 次，零失败零跳过，含 TestPublishedProjectionSurvivesStaleDraft 与 TestPublishedProjectionTenantBoundary。真库验证旧管理和投影路径，新谓词仍为纯计算。运行容器 before/after 一致。未运行全部业务 E2E、生产热路径、真实外部提供方或频控。下一步 05.2，冻结 A/B/C 仍 0/3。

### 05.2a 不可变索引与候选对照

- 91edac5df06d1622e048366773aafc2fcb77954c，仅 targetinglive。CompilePreview 在控制面验证独立合成清单，使用 snapshot.buildIndex 的 CPM 降序、ID 升序。复制清单和素材白名单，逐行校验 tenant、line、非零 revision 及完整扩展，构建正负倒排位图。版本不可复用由受信发布方保证，目前未接耐久版本登记。按整版规则所需字段的排序去重并集一次授权、一次本地读取，授权失败不读，缺失使相应受限行失配，纯时段仍独立判断。请求不修改索引。精筛继续执行旧 eligible 与 choose，未配置 Reserver，首选行仅是候选，始终 NoBid。
- 独立参照直接遍历原清单，自行按价格和 ID 排序，对每行重放内存值并执行 05.1 谓词与旧资格过滤，不读取倒排或其排名。精确比较所有有序合格行、首选 ID 和无候选状态。全扫包含逐行构造最小字段投影的成本，无远端调用。两侧共享谓词及旧资格语义，不能据此证明谓词本身无误。另测同价、缺失、版本、跨租户、拒绝后不读、并发、深拷贝、23/25 小时、跨午夜和无效时区。

|种子 5001，每档 1000 请求|全扫行次|倒排召回|合格|无候选|索引均值|参照均值|
|---|---:|---:|---:|---:|---:|---:|
|100|100000|36185|25692|110|12.794 µs|38.924 µs|
|1000|1000000|348977|255880|110|68.478 µs|260.127 µs|
|10000|10000000|3549173|2569279|110|815.912 µs|2742.584 µs|

以上是同机非 race 单次测试均值，无压力门禁结论。3000 次一致，未验证真实预算成交或把索引测试计作业务 E2E。

### 05.2b 独立签名预览

- 最终实测 06de3ffaa14aa7206bb66ea11bf8249cfcc51f08。仅合成回环 POST /openrtb2/bid，单独构造 TargetPreview，复用真实座席签名、nonce 和 decisionInput，未注册默认 Server.Handler。受信本地配置绑定座席、租户、版、机会、完整正文摘要、有效期及固定七字段组合。仅单 imp 1 的规范 JSON，设备 2/4/5，USA/JPN 与粗地区，OS/版本、语言和受控运营商。仅本地观察候选布尔值，响应无出价。无真实 geo/weather、外部身份、缓存或训练写入接口。撤回终审为本地二次检查，非跨进程授权 fence，不能替代 DMP 身份许可。
- 回环 HTTP 验证正确签名，错误密钥和重放 401，错座席、租户、版、机会、过期、字段、摘要、撤权 403。含 user、自报许可或追加带 IP 和坐标的 device 拒绝 400，检查日志哨兵。初测机会不符返回 400，改为授权错误 403。withdraw-red 在读取后撤权仍观察到候选，已加终审复核。未验证任意 OpenRTB 变体、通用来源置信度、多服务缓存训练出口或真实撤权排空。
- 原始目录 /tmp/oa052.MRhtfp8v。red、decision-red、http-red 为缺接口初测，http-first、withdraw-red 保留失败。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，在 dsp 目录对 ./internal/dsp/{targeting,snapshot,decision,adapter/http} 执行 go test -race -tags targetinglive -count=1 -v -coverprofile="$d/verified.out"、go vet -tags targetinglive、golangci-lint run --build-tags targetinglive。verified.log 顶层 66 项无失败跳过，四包依次 98.4%、92.1%、88.8%、85.5%，新增文件 65/66、9/9、33/35、57/65。vet.log、lint.log 通过。go test -count=1 -tags targetinglive -run '^TestFrozenContext$' -v ./internal/dsp/decision 见 timing-final。未重跑全仓，新增业务场景仍 0/3。下一步先补实际受控清单发布版绑定与签名入口下的独立候选对照，再进入 05.3。

### 05.2c 单行发布绑定与签名预览

代码 945fbd45e8e652387e77d18451c32b884f52a1c9，仅 targetinglive。TestPublishedTargetPreview 走管理 handler 上传 PNG、发布活动/素材/行项目。锁定同租户 line_item 与实际 targeting_version 行、aggregate_version 相符的已发布投影和 manifest clock，在同事务读旧清单。独立合成审批表保存 tenant/line/config_generation 唯一摘要，绑定资源版本、定向修订、清单时钟和离线规则字节。相同输入允许重建，冲突不覆盖，撤回不可原代复活。批准输入和素材白名单来自可信测试装配，未接生产 IAM。仅支持单行完整清单，其他清单变化使旧版暂停，需重发并明确批准。真实回环签名绑定随机机会及原文。USD 合法命中，EUR 沿用原资格无候选，错机会、草稿更新、重发后旧请求、撤回返回 403。新 JP 策略不匹配 US。错租户/行/版本/空策略被拒绝。

原始目录 /tmp/oa052c.3KY25gxp，start、run 为隔离脚本，独立 MariaDB 13.1 应用 dsp/migrations 全部 up，Valkey 9.2，测试后停止。red 缺接口，green 字段授权集合不符，green2 缺币种导致无候选，cur-red 证明原规范预览拒绝 cur，增加可选签名 cur 后 cur-green 通过。trial 新文件 37/44，补负控后 checked 与提交后 final 均 40/44 (90.9%)。dsp 下 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，go test -race -tags targetinglive -count=1 -v -coverprofile=$d/final.out ./internal/dsp/{control,adapter/http}，final.log 顶层 72 通过无跳过，89.6%/85.5%。同包 go vet -tags targetinglive 和 golangci-lint run --build-tags targetinglive 通过，见 final.vet、final.lint、sha。

索引本地只读，测试装配在预览前后查库复核审批，未证明无 I/O 热路径或跨进程原子切换。HTTP 只返回 no-bid，尚缺同一签名多行清单的独立全扫候选和排序对照，不计 A/B/C（0/3）。未接预算、频控、真实信号、缓存或训练，未复跑全仓。

### 05.2d 完整清单与签名机会对照

实测代码 c57af376b9842e65fb2095ae3c6122f136049a22。仅 targetinglive。沿用真实管理 handler、隔离 MariaDB 13.1、Valkey 9.2 和回环签名入口。控制面按行 ID 顺序锁定全量审批，行摘要绑定 tenant/line/version/targeting_version/config_generation/原策略摘要，整版另绑定 manifest clock 和有序摘要向量。重发一行可复用未变行审批。旧单行 v1 摘要与新 v2 不兼容，命中旧记录时暂停，须重新发布新代次，不覆盖旧审批。未发布草稿不参与清单，已发布行与草稿版本分叉则暂停。部分、重复、未知版本输入均失败，查表确认失败事务零残留。错租户、撤回、旧代次和原代复活被拒绝。

TestPublishedSlate 实际发布三行，含 v1/v2 同价及高价排除行。二次授权复核后仅进程内观察，使用同一请求、时刻和规范化信号，独立逐行执行纯谓词与旧资格并按 CPM 降序/ID 升序排序。USD、EUR、缺国家依次 2、0、1 个候选，顺序/首选/无出价一致。缺国家时只有无地理限制的语言行保留；没有把空扩展当无限制。更新至 v3 后旧请求 403、新清单可用，再撤回 403。HTTP 始终不发真实 bid。签名测试仅三行，未将 3000 次内存对照算作 3000 笔 HTTP 或成交。前后控制面各一次整版查库，索引无远端调用，未证明分布式原子切换或整条链无同步 I/O。

原始目录 /tmp/oa052d.raZceTa9，start/run/sha/stopped。red 缺接口，first 定向通过，trial.lint 首轮报错后修复资源关闭、预分配等。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，dsp 下对 ./internal/dsp/{control,adapter/http,decision,targeting} 执行 go test -race -tags targetinglive -count=1 -v -coverprofile=$d/final.out、go vet -tags targetinglive、golangci-lint run --build-tags targetinglive，final.log 顶层 98 通过零跳过，四包 89.5/85.6/89.0/98.4%，改动文件 82/92、60/68、38/40，final.vet、final.lint 通过。

冻结 A 本地算法判据满足。seed 5001 三档各 1000 请求，逐项一致 3000/3000，各 110 空候选，召回 36185/348977/3549173；同候选另过跨午夜、时区错误和 23/25 小时用例。真实成交 E2E 未计，新增完整业务仍 0/3。B/C 未验，未触预算、频控、外部数据、生产路由或全仓门禁。隔离容器已停止。

### 05.3a DSP 频控纯领域检查点

窗口计划 09dc4bd2884c85f16a6659755d80ba9c5368dae5，状态与容量实测 a414ba93875dd0ee7f3951589ea81a8dc2ac8d82。dsp/internal/dsp/frequency 未接任何路由。仅合成 calendar 日窗。稳定计数键含租户、opaque subject、层级、资源、UTC 起止，策略版本和 generation 固定于 hold，变更不重置计数。各层 hold 绑定 opportunity、auction、imp、bid。输入 ID 是合成定长值，真实外部字符串必须建立无碰撞映射。时区变更未迁移前暂停。按 [最早可能时间−偏差，最晚签名截止+偏差) 枚举，左闭右开，宽限仅延迟 pending。合成本步保守限制最多三层、两日窗、偏差 ≤1h、宽限 ≤24h，超界拒绝。只覆盖普通午夜及纽约 23/25 小时，未验证全部历史时区跳变、周窗或 rolling。

仅纯计算，不能据此签发或投放。占用须有完整锁定快照，旧 fence、降额、不确定或缺失拒绝。expiredPending 仍占用，完整无接受水位证明方可释放，未实现 loss 快捷释放。SSP 有效迟到只在实际日各层增一次，已误释放也记账，原 cap=3、已有3时记4、超1并冻结。冲突必须隔离，外层需保留全部历史证明、跨 hold 唯一事件、全 scope 冻结及最新限额，不能用 reducer 最后一次输入代替耐久去重。未实现认证、存储、并发或 TTL 回收。

接线阻塞与下一步：

- identity/consent.go 的 frequency 只是合法用途名。dmp/internal/dmp/application/consent/handoff.go 的 Admit/Finalize 是唯一许可边界，需独立签发和实时核验租户、接收者、主体、用途、机会摘要、版本、撤回和有效期。未接前频控活动不得投放，不能借 audience/brand。
- ssp/internal/ssp/adapter/http/server.go 胜出时才生成 EventTokenTTL 截止。须先约定并强制执行覆盖签发延迟的可信上界。render/tracker.go 的 token 校验使用服务 now，makeImpression 允许客户端 occurred_at；ledger/store.go 的 received_at 是写入另取时间。都不能直接当首个有效接受窗。需将校验用服务时间、签名截止和全键在首次有效曝光事务中固定，重复取原事实，生成可认证接受/无接受终态或完整水位。
- DSP 独占频控。下一步隔离 MariaDB 以稳定键锁定所有窗，耐久 hold、全键幂等回执、事件去重、终态和重建 fence 同事务；先验证双副本、丢回复与恢复，Valkey 只做可重建原子热执行，失联与旧代不得补额度。decision/fixture_decisioner.go 的 ReserveForBid 保持预算独立，双成功前不出价，确定失败补偿、未知先查证。未改原资金或投放。

原始日志 /tmp/oa053a.lqE341QO，red、state-red、cap-red 为缺类型/方法的初测，首轮 lint 复杂度超限后拆分。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，在 dsp/internal/dsp/frequency 执行 go test -race -count=1 -v -coverprofile=$d/final.out .、go vet .、golangci-lint run .，final.log 8/8，97.8%，plan 47/49，transition 44/44，vet、lint 通过。后续统一门禁纳入新包，本轮未跑真库与全仓。B 未验，完整业务仍 0/3。

### 05.3b 隔离真库预占

代码 19cb145e75b50efd08d981a39ab3cc03d9f04302，仅 frequencylive 和 testdata/frequency.sql。合成实验中一个 tenant/subject 预配一个固定层级集合，fc_guard 是 DSP 内部串行锁，不能代替 DMP 授权。事务先核 generation、policy_version、配置摘要和冻结标志，再将超宽限的 held 转 expired_pending，未决时提交状态并暂停整个主体。按租户、主体、层级、资源和 UTC 窗口秒边界计数持久分配，版本不参与计数。fc_hold 的接受区间/宽限及 fc_fact 的时间均为 Unix 纳秒。tenant/opportunity 唯一，另约束 tenant/auction/imp/bid，等价 held 重放返回相同摘要，冲突拒绝，不授权再次出价。暂未接终态转换，所有分配保守计占。仅测试库结构，非生产迁移。

原始目录 /tmp/oa053b.O03Yv7Sc。start 启动独立回环 MariaDB 13.1，空 frequency_live 导入 testdata/frequency.sql，FREQUENCY_DSN 指向该库。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，在 dsp/internal/dsp/frequency 运行 go test -tags frequencylive -count=1 -race -v -coverprofile=$d/final.out .、go vet -tags frequencylive .、golangci-lint run --build-tags frequencylive .。red 缺接口，trial/check 的复杂度超限已拆分。verified 与提交后 final 均通过，final.log 12/12 无跳过（纯领域8、真库4），93.2%，store_live.go 74/84；final.vet、final.lint 通过。stopped 已停止临时实例。

双独立连接池各限一连接，20 并发预占同一三层两日窗，3 成功、17 拒绝、18 分配。末层 trigger 1644 错误后 hold/分配 0/0。另验新连接等价回查、改 bid 冲突、到期未知仍 1/6、错租户、旧 fence、冻结、升版不重置、同事件跨 hold 1062。事件仅 SQL 唯一性负控，未验真实来源或持久结算。下一步补独立进程、COMMIT 丢回复只查证、重启恢复、可信 SSP 首次接受时间和截止上界、终态与异常纠正。未接 Valkey、DMP、预算或生产入口，不计 B，完整业务仍 0/3。

### 05.3c 独立只读恢复

代码 41ad2201ebc1c7fc9e41279625bf91d10020ec6c，frequencylive。inspect 单条一致性 SELECT 核对 tenant/subject/opportunity/auction/imp/bid、原版本/代次和当前 guard、策略与回执摘要、时间界限及逐层逐窗明细。只返回持久状态观察，缺失或不确定不授予重试、出价或释放权。实际 MariaDB 回滚后查无结果，另一个机会成功提交后主动丢弃应用返回值。五个新进程只带独立 SELECT 账号，依次核实 unknown、held、held、expired_pending、stale（最后为旧代查无可用结果）。同一已提交记录仍 1 hold/6 分配。另租户测试未提交不可见、提交可见、取消、篡改及缺行拒绝。未注入 COMMIT 协议丢包或 SIGKILL，未重启数据库。

/tmp/oa053c.gPusdfjC 的 start/run/sha/stopped。隔离回环 MariaDB 13.1 的 frequency_live 空库导入 testdata/frequency.sql，observer 仅 SELECT。dsp/internal/dsp/frequency 内 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，go test -tags frequencylive -count=1 -race -v -coverprofile=$d/final.out .、go vet -tags frequencylive .、golangci-lint run --build-tags frequencylive .。red 缺方法，trial 子进程覆盖未合入为 78.8%，增加独立父进程只读事务负控，check.lint 复杂度拆分后 verified、final 均通过。final.log 顶层 14/14（五个进程不另计），92.5%，store_live.go 105/119；final.vet 和 final.lint 通过。尚待真实协议故障与持久终态、授权及预算接线，B 不计。

### 05.3d MariaDB COMMIT 协议断连与重启

实测代码 8f0caaef3d96e53fead72f0ddc41df992742049f。仅 frequencylive 测试，复用 SSP ticket_commit_test.go 的未压缩回环连接故障注入模式。TestFrequencyCommit 各调用 reserve 一次。before_send 识别 COM_QUERY COMMIT 后在写入前关闭，server_ok_lost 则读取服务器序号 1 的 OK 标志才断连，驱动均报错且无可用回执。用独立事务重取同一 guard 锁等待原事务结束。每例两次新 SELECT-only 子进程回查，分别 unknown 0 hold/0 allocation、held 1/6。缺失仍是未知，任何观察都不授权重发、释放或出价。

原始目录 /tmp/oa053d.g5NJ5Ml8。red 缺故障包装，first 两例触发，check 后换全新隔离 MariaDB 13.1 的 frequency_live 空库，导入 testdata/frequency.sql。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，在 dsp/internal/dsp/frequency 执行 go test -tags frequencylive -count=1 -race -v -coverprofile=$d/final.out .、go vet -tags frequencylive .、golangci-lint run --build-tags frequencylive .。final.log 顶层 15/15 零跳过，包 92.9%，final.vet、final.lint 通过。协议断连产生的 closed connection 和 unexpected EOF 为预期故障。

同一代码用 go test -race -tags frequencylive -c 编译独立读进程。临时脚本 restart 和 restart.log 记录同容器 docker restart，StartedAt 从 2026-12-31T03:01:15Z 变为 03:01:40Z，启动期首次健康探测尚未就绪，恢复后以 observer 重新连接原两租户，仍为 unknown 0/0、held 1/6；仅测试控制端推进后者 generation，再以新 observer 进程查 stale，仍 1/6。两临时容器均已停止。此为真实协议断连及正常数据库重启，未测 SIGKILL、断电或主从切换。未改生产或 SSP，可信首曝服务时间与签发上界、终态、DMP 和预算仍待，B 不计。

### 05.3e SSP 首次服务接受事实

实测代码 0ace9ccf87d20ad795bb871ca25a07c0e3cda15b。frequencylive 显式 SDK 回环入口，复用 Tracker 的解封、tenant 与过期检查、真实 ledger.Store 事件/应付/ssp_billable_outbox 事务。默认 Handle 继续使用 time.Now 且不绑定频控，默认 RecordImpression 不追加事实。独立表 ledger/testdata/frequency.sql 仅供临时库。受信合成装配提供完整预期 EventClaims、密封令牌摘要、最晚上界、机会与不透明 hold 引用、代次及策略，要求客户端事件键与已认证 claims.EventKey 一致；真正的 event_id 由 SSP 生成。仅保存关联键、摘要、首次校验服务 UTC 纳秒及实际签名截止。此处未接真实 DSP hold 签发，最晚界限是受控输入，未改 mintAd，未证明跨服务时钟边界。

真实 token.Codec.Seal 和 HTTP + MariaDB，服务时钟受控。2026-01-01T23:59:59.999999999Z 首曝 202，客户端回填 2025 时间只留在旧事件字段，频控按原服务时刻。次日重放 200，在数据库禁止再次 INSERT 事件时也成功，按原事件查验绑定。四表各 1、应付 4200 micros。错误代次重放拒绝。精确截止及之后首次请求、损坏令牌、同 claims 重新密封、错误事件键/租户/bid、超出可信截止均拒绝。事实 AFTER INSERT 故障回滚四表为 0，旧路由已记账的事件不得补造频控事实。

原始目录 /tmp/oa053e.Lo6gOeXG。start 创建独立回环 MariaDB 13.1 frequency_supply 并加载 ssp/migrations/*.up.sql，再导入上述测试表。red 缺接口；replay-red 禁止重插时原路径 503，增加预查并保留并发唯一键兜底。trial/check lint 超长函数与 ExecContext 修正；predefault render 84.9% 且临时 lint 参数拼接错误，修正脚本并补旧 CPM 正负控。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，在 ssp 对 ./internal/ssp/{ledger,render} 运行 go test -count=1 -race -v -coverprofile=$d/finaldefault.out 和加 -tags frequencylive -coverpkg=./internal/ssp/ledger,./internal/ssp/render 的 final.out，分别运行对应 go vet 和 golangci-lint run（标签用 --build-tags frequencylive）。finaldefault.log 顶层 49/49，91.2%/86.8%；final.log 顶层 53/53（含原 49，新增 4），无跳过。按 cov 合并同标签相同语句块逐包 638/695、290/325，新增两文件 16/16、14/14，go tool cover 总 91.0%，两套 vet/lint 通过。stopped 已停止独立实例。

下一步仍需 SSP 可信终态与水位、DSP 持久消费和结算、真实机会绑定、DMP 独立许可及预算协同。本次未接生产路由、未验证端到端 B，完整业务 0/3。

### 05.3f SSP 逐机会持久封口

代码 8a3ef0bab00217bb4e61182485b5bb698bbd261b，仅 frequencylive + 隔离 ledger/testdata/frequency.sql。Tracker.RegisterFrequency 在令牌可见前解封验证，可信装配固定 tenant/机会/hold、源键、完整 claims 摘要、令牌摘要、代次、策略、登记服务时间、最晚签发、签名截止和预占上界。重复注册拒绝。不可从客户端 occurred_at、过期或查无记录直接得到无曝光终态。

验签后在取接受时刻之前锁定 fc_gate，写入、首次事实和计费共用此事务。未拿锁的请求尚未接受。封口用相同全键 FOR UPDATE；先查已提交事件与匹配事实，返回原事件与首次 UTC。缺一、冲突、锁超时或提交报错不返回证明。仅已登记、准确截止已到、无在途持锁事务、无事件也无事实才提交 closed_ns，重复只读原终态。隔离库触发器限制已注册源键仅该事务连接可写，封口后禁止插入；已有旧路由事件拒绝补登记。普通默认路由不注册，触发器不进生产迁移。Terminal 仅进程内回查结果，未签发跨服务凭证。尚未接 mintAd、DSP 真实机会或 DMP，可信上下界与时钟来自合成装配。

原始 /tmp/oa053f.RL54vSSP。red 缺接口；check 反序争用测试的 INNODB_LOCK_WAITS 没有出现预期行，改用专属连接 ID 和 PROCESSLIST 观测实际锁查询后再放行。locks.log 两种顺序各 3 次通过，不重复计数。time-red 发现 UnixNano 超界别名，先校验时间范围后拒绝。另验证精确截止前拒绝、边界封口、回拨不能复活、旧路由不能伪造、错代次/摘要/租户/最晚签发、跨午夜先接收后封口和封口写失败回滚。未做 SSP COMMIT 协议丢包、数据库崩溃或主从切换。

同 SHA 新建独立 MariaDB 13.1 frequency_supply，加载 ssp/migrations/*.up.sql 和 internal/ssp/ledger/testdata/frequency.sql。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，在 ssp 对 ./internal/ssp/{ledger,render} 执行 go test -count=1 -race -v -coverprofile=$d/finaldefault.out，另以 -tags frequencylive -coverpkg=./internal/ssp/ledger,./internal/ssp/render 写 final.out。两组对应 go vet、golangci-lint run（带标签用 --build-tags frequencylive）均通过。finaldefault.log 49/49，91.1%/86.9%；final.log 59/59 含前述49，无跳过，按 cov 合并同标签语句块逐包 701/765、317/353，ledger/terminal_live.go 55/60，ledger 与 render 的 frequency_live.go 各 19/21、40/41。两次独立容器均已停止。B 仍待 DSP 持久 commit/release/correction、授权与预算协同，完整业务 0/3。

### 05.3g DSP 持久终态消费（仅 frequencylive）

首步 a97c27ac7ac7cad26caf580b3ca64860a6f65994，最终代码 aa561d4b2f5fc7c9c7ac5c8b11e851177d2002c0。settler.consume 仅取原请求与证明 ID，事实种类、时间和来源摘要来自独立注入的 authority.verified。测试用可信合成映射，不具备 SSP 验签或跨服务认证能力。缺证明、绑定错误、过早无事件证明均不释放。沿用保守的完整截止含偏差条件，SSP 实际截止较短时不能自行补齐水位。

同一个 DSP 事务锁定 tenant/subject guard 及全量原 hold/分配，核对原请求摘要、代次、策略、三层稳定 scope 和全部窗。当前限额快照核对 config_hash，仅支持原时区与单层级集合、单调策略及代次。升版、撤权冻结或降额不抹去已验证历史事实。持久分配保留，准入仅统计未决占用和实际窗 used。接受先到则拒绝冲突释放，释放先到允许后来发现的真实接受纠正；历史释放回执只作观察。按 tenant/event 唯一及完整摘要重放，不同事件或矛盾摘要隔离到 fc_conflict 并冻结该主体，不覆盖原始结果。独立库不含财务权威。

真实 MariaDB 两池并发同事件仅提交一次；正反顺序分池顺序调用。跨午夜只计实际日三层，未知超时占用，完整无事件证明释放后仅多一空位。错误释放后在次日重新填满 3 个位置，再收原有效事实，实查 line committed_after=4、cap_at_commit=3、overage=1，三层共12条实际分配，重复不增。回执 AFTER INSERT 故障回滚计数、状态与回执。COMMIT 未送达与 OK 丢失分别经新 SELECT-only 连接查得仍 held/零已用和 committed/三已用，保留 1 hold/6 分配。未验证结算跨进程崩溃或主从切换。

日志 /tmp/oa053g.CVPb7Dun。red 缺类型、first 多余导入、second/third/fourth 复杂度与静态检查问题、conflict-red 缺隔离表，均已修正。最终 SHA 在新建隔离 MariaDB 13.1 的 frequency_live 导入 testdata/frequency.sql。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，在 dsp/internal/dsp/frequency 执行 go test -tags frequencylive -count=1 -race -v -coverprofile=$d/final.out .、go vet -tags frequencylive .、golangci-lint run --build-tags frequencylive .。final.log 顶层 24/24 零跳过，91.3%，settle_live.go 106/120、store_live.go 106/119；final.vet、final.lint 通过。临时容器已停止。仍待真实 SSP 终态认证及契约对齐、DMP 独立许可、Valkey 重建和预算协同，B 不计，完整业务 0/3。

### 05.3h — isolated signed SSP terminal → DSP settlement

Tested code `57472494aaca13456080989fc152e7efb359358a`. Only frequencylive, paired test additionally requires frequencypair. The DSP test starts an independent race-built SSP binary. Its private inherited pipes pin the per-process Ed25519 public key and exact registration before allowing the SSP to proceed. An untrusted packet cannot set that key or registration. Fixed-width, domain-separated v1 binds issuer, seat, tenant, opportunity, auction, imp, bid, hold hash, generation, policy, latest issue, upper bound, source/token/claims digests, deadline, terminal kind, event/proof ID and UTC ns. Synthetic IDs are canonical 32-hex. Signing queries the locked durable fact with nil clock. Neither an unregistered nor an open opportunity signs. No raw subject or token on the proof port.

* Real loopback signed impression 202 then 200. SSP delivery/payable/outbox/acceptance each remain one through repeated signing. DSP recomputes the original hold, commits three actual midnight allocations of six and replays the same result through a new pool.
* Durable no-event seal with full skew coverage releases once, expired first report 400 and zero SSP rows. A signed token ending 1 ns short, even sealed at the upper bound, leaves phase held, one hold and six allocations. Wrong event, seat and policy fail. Wire tests mutate every packet byte and separately sign mismatched scopes and invalid times.
* Initial red missing contract/issuer/adapter, then two test complexity lint failures fixed by extracting helpers. Final race top-level 1 identity + 61 SSP + 25 DSP, zero skips, paired subcases 3/3 included. Coverage identity/frequencyproof 95.0%, SSP ledger 701/765 (91.63%), render 340/377 (90.19%) by union of identical blocks in combined coverpkg profile, DSP frequency 91.6%. Matching tagged go vet and golangci-lint run --build-tags passed.
* Local evidence /tmp/oa053h.twfsrdkC/ (check, final.check, final.log, ssp/{run,final.log,final.out,cov}, dsp/{pair,final.log,final.out}, wire-red, ssp/red, dsp/red). Ran `bash /tmp/oa053h.twfsrdkC/check final` with GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly. Dedicated MariaDB frequency_supply and frequency_live, existing SSP migrations plus each package testdata/frequency.sql, isolated test DSNs including DSP read-only recovery. Stopped both owned containers.

Equivalent commands from module roots with isolated test env loaded and tmp directory $d:

```sh
(cd identity && go test -race -tags frequencylive -count=1 -v -coverprofile=$d/final.out ./frequencyproof)
export FREQUENCY_SSP_BIN=$d/issuer.test
(cd ssp && go test -tags frequencylive -count=1 -race -v -coverpkg=./internal/ssp/ledger,./internal/ssp/render -coverprofile=$d/ssp/final.out ./internal/ssp/ledger ./internal/ssp/render && go test -race -tags frequencylive -c -o "$FREQUENCY_SSP_BIN" ./internal/ssp/render)
(cd dsp/internal/dsp/frequency && go test -tags frequencylive,frequencypair -count=1 -race -v -coverprofile=$d/dsp/final.out .)
```

B remains open. No network key provisioning, mTLS, persistent pin recovery across issuer restart, cross-service commit-loss orchestration, actual bidding, DMP permission, budget or Valkey integration tested here. Unknown outcomes require lookup only. No production path enabled.

### 05.3i — independent synthetic DMP frequency permission

Code `bce02b3acf2d8cf2a195fb0ddf1bba3198b374b1`. Under consentlive + frequencylive only, local trusted GrantFrequency uses the existing immutable synthetic_consent row, DMP Ed25519 Issue, online Admit, Finalize, claim and BeginDeny. The tenant's opaque 32-byte DMP reference remains stable across seat, policy and opportunity changes. The v1 digest binds a seat-specific pseudonym to the tenant, seat, opportunity, auction, imp, generation, policy, revision, deny epoch and exact UTC microsecond expiry (at most one minute). No receiver payload leaves this adapter. One immutable grant per tenant/subject limits this fixture to one opportunity. No renewal or second authority.

Red missing Frequency/FrequencyScope, then from dmp with GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly:

- `bash scripts/synthetic/consent.sh --frequency` exit 0, race, 28 top-level passes, zero skips including Grant/Fence/Pending/Invalid/Restart 5/5. Disposable MariaDB and Valkey restart checked the tombstone. Separately, a fresh connection with the same key verified the still-live signature but refused re-admission, finalization and claim after deny. An already claimed unknown handoff stayed undrained. Wrong purpose, tenant, seat, subject, opportunity, versions, digest and expiry denied. Expiry uses a controlled authority clock.
- Union by statement block across tagged runs: DMP consent 323/371, frequency.go 17/17, SSP inbox 77/85, media 551/637, DSP receiver 428/501. Existing SSP/DSP counts cover prior disclosure routes only. `go vet -tags consentlive,frequencylive ./internal/dmp/application/consent` and `golangci-lint run --build-tags consentlive,frequencylive ./internal/dmp/application/consent` exit 0.
- Logs /tmp/oa053i.vWtx69Tw/{red,trial,final,vet,lint}, profiles /var/folders/3x/b0yshfmx7qx_m4522sy8m54w0000gn/T/consent.Q18x4a6m/.

B remains open. Next bind a dedicated authenticated DSP receiver to the seat pseudonym and immutable hold digest, serialize new reservations with withdrawal, reconcile unknown commits by lookup only and test historical SSP acceptance settlement after withdrawal. No DSP hold, production identity, hot-path I/O claim, Valkey frequency execution, budget or bid here.

### 05.3j — authenticated inbox and local closing fence only

Tested `84a38ac2e423e9a6df05f5963afbd8efb8c1ec40`. Synthetic DMP binds a required trusted fixture hold digest into the signed opportunity binding. The minimal frequency v1 body has the seat pseudonym and binding. Its exact SHA-256 is the signed normalized digest. A private setup pipe pins that digest, ticket, expiry and DMP client cert before the dedicated DSP child receives TLS 1.3 requests. DMP uses Issue, Admit, Finalize and one durable sending claim. Generic routes cannot send or reconcile frequency tickets. No reusable grant, original subject or hold is sent.

Real isolated MariaDB primaries and Valkey. POST and authenticated close PUT serialize on the DSP tenant/ticket primary key. PUT requires the DMP durable deny and newer epoch at the sender, preserves existing receipt evidence and creates a tombstone if first. Repeated POST fails. GET can only acknowledge a matching received row. Lost HTTP acknowledgement after insert left sending undrained through deny until lookup. Close before delayed POST rejected it and GET could not clear pending. After DB restart three closed rows, two received. Wrong purpose and forged pseudonym denied. Initial red missing APIs, then a deliberate subject/hold alias caught redundant raw hold disclosure. Removed it from the payload and retained the alias regression.

With GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly, `bash dmp/scripts/synthetic/consent.sh --frequency` passed 31 top-level race tests including 8 frequency tests, no skips. Tagged union DMP 350/398 (frequency 37/41), DSP HTTP 453/530 (frequency inbox 25/29), SSP inbox 77/85 and media 551/637. In dmp and dsp respectively, `go vet -tags consentlive,frequencylive $pkg` and `golangci-lint run --build-tags consentlive,frequencylive $pkg` passed for ./internal/dmp/application/consent and ./internal/dsp/adapter/http. Logs /tmp/oa053j.uMgPX5pP/ (red, dsp-red, trial, second, final, *.vet, *.lint), profiles /var/folders/3x/b0yshfmx7qx_m4522sy8m54w0000gn/T/consent.MlS4Ozxp/.

B open. This is a manually invoked receiver fence, not atomic across databases. A claimed in-flight message can arrive before close. No hold or bid authority follows receipt. Next derive the digest from DSP receiptID, order closure against guard-locked reservation, require durable fence acknowledgements and recover unknown commits by read-only lookup. No actual reserve, historical SSP settlement after deny, budget, Valkey frequency execution or bidding validated here.

### 05.3k — atomic DSP permit consumption, isolated databases

Code `d5138291703e1ff2875bba40f939c72c9de7719f`. Shared disposable testdata/inbox.sql. The synthetic mTLS receiver persists the trusted hold digest and microsecond deadline from its private registration. The DSP transaction locks the tenant/subject guard, stages the existing full plan, then locks the exact tenant/ticket and checks received, open, unused, receiptID and the SHA-256 of the canonical frequency body reconstructed with the seat pseudonym and request binding. A separate primary-clock statement after lock acquisition consumes an unexpired receipt. Consumption and every allocation commit together. Close needs only the ticket lock. Accounting-only bypass exists in test code. Synthetic hold/v2 includes skew because shifting earliest and deadline can preserve the same expanded windows. No v1 migration or old digest fallback in these disposable databases.

- Two pools, one ticket, one success. Changed binding, ticket, bid, grace, equivalent expanded window with changed skew and expired permission denied. Blocking both lock orders with bounded contexts proved close waits for consumption and reservation waits for close. After committed close the first ordering retained 1 hold/6 allocations, the second 0/0. Pre-send COMMIT disconnect and lost server OK returned no authority. Separate SELECT-only child saw unknown and held respectively, consumption matched, no second attempt.
- Independent SSP signed HTTP terminal test now closes the local receipt after terminal creation and before settlement. Accepted, absent and short-bound subcases passed. No historical acceptance discarded.
- TDD initially failed on missing permit. Initial lint required smaller functions, checked rollback, distinct channel reads and the paired tag for the existing signed verifier. Final `bash /tmp/oa053k.VAPGNP5M/check final` with GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly. DSP frequency `go test -tags frequencylive,frequencypair -count=1 -race -v -coverprofile=$d/final.out .` with separately race-built SSP issuer, 30 top-level passes, 91.8%. `bash dmp/scripts/synthetic/consent.sh --frequency` 31 passes, DMP 350/398, DSP receiver 453/530, SSP inbox 77/85, media 551/637. Zero skips. Matching tagged vet/lint passed. Logs final.log, final-wire, final*.lint and final*.vet under the check directory. Profiles also in consent.QWPEX1ae under the macOS temporary directory.

B remains open. These are separate suites. The DSP reservation test seeds its pinned receipt from the actual plan. The real DMP delivery test still uses a synthetic hold digest. Next connect the same tenant, pseudonym, binding and plan through one authenticated registration and require durable close acknowledgement plus pending reconciliation before declaring withdrawal complete. BeginDeny is not cross-database atomic. No real bid, budget or Valkey frequency execution.

### 05.3l — one real ticket from DMP to DSP reserve

Code `634b8eae0f3241df3564d86005bca34f6a4ec89f`. TestFrequencyPaired uses separate race-built DSP processes. A fixed synthetic seat pseudonym is provisioned independently, with the same tenant, opportunity, auction, imp, generation and policy on each side. The planner has no DB credentials and returns receiptID from Build. DMP binds this exact digest before GrantFrequency, Issue, Admit, Finalize and single-claim mTLS POST. Only the authenticated receiver inserts the receipt. The consumer reads its opaque binding by tenant/ticket/hold, reconstructs the digest with the pinned pseudonym, provisions only the synthetic cap guard and calls permit.reserve with service time. It checks one hold, all planned allocations, consumed once, replay and a changed opportunity denied. No DMP subject or signing key supplied to the DSP child.

After BeginDeny, new issuance and resend failed. completeFrequency requires the pinned receiver close ACK, a delivered or cancelled matching handoff and Drained. The lost-ACK control rejected completion until lookup. A new DSP process verified consumed+closed, zero additional reservations and original held state. After MariaDB restart SQL joined the only hold to the consumed closed row by tenant and exact receipt digest. Cross-DB completion is coordinated, not instantaneous or atomic. The fixed synthetic plan does not establish dynamic identity provisioning or a production withdrawal worker.

TDD missing completeFrequency, then functional pass but inbox 32/39 below threshold and bridge complexity lint failure. Split verification and added malformed JSON, absent and invalid binding tests. No gate change. Final from repo with GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly:

- `bash dmp/scripts/synthetic/consent.sh --frequency` race 32 top-level passes, including TestFrequencyPaired (1.65s). Union DMP 356/406 (frequency 43/49), DSP HTTP 463/540 (inbox 35/39), SSP inbox 77/85, media 551/637.
- Separate DSP frequency `go test -tags frequencylive,frequencypair -count=1 -race -v -coverprofile=$d/final.out .` with independent SSP issuer, 30 passes, 91.8%. No skips in either run. Matching vet/lint and consentlive,frequencylive static checks including frequencybridge,frequencypair on DSP frequency passed.
- Raw logs /tmp/oa053l.vUJVOm5t/{red,trial,check,final-wire,final.log,static.log}, profiles in consent.YIwt2h3p under macOS temporary directory. Owned isolated containers stopped.

B open. The same ticket preserves its hold. Historical signed SSP settlement is covered separately, not on that DMP ticket. Real bidding, budget coordination, Valkey frequency execution, multi-opportunity grant lifecycle and production activation remain unverified.

### 05.3m — historical acceptance on the same withdrawn ticket

Tested `85eff8f85de43b3cc7deb4f986a7bc49264cba25`. In TestFrequencyPaired the DSP verifier reads the consumed, open receipt and same held plan. It pins the private SSP child registration before loopback HTTP first impression 202 and duplicate 200. Service clock samples are from time.Now at the scheduled start. The signed acceptance must already exist before the parent begins denial. The original verifier retains the key, registration and proof locally across the close/drain barrier. Only after completeFrequency and rechecking the consumed, closed DSP row does it settle, then replay through a new pool. Three levels counted in the actual accepted window, no correction or freeze. Another process checks the original committed hold, rejects replay reservation and changed opportunity. No synthetic inserts into acceptance, payable or facts.

After DSP restart the runner requires one consumed closed ticket joined to the only committed hold, one DSP accepted fact, and one SSP event, payable, billable outbox row and acceptance each. It compares tenant, hold digest, opportunity, event ID and acceptance nanoseconds across the separate databases. SSP remains online for comparison. The test uses an inherited process channel, not production key management.

Initial red missing phase-aware retention assertion. Extracted actual-window checks after lint complexity failure. Final GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly:

- `bash dmp/scripts/synthetic/consent.sh --frequency`: 32 race passes including TestFrequencyPaired 6.69s, “SSP/DSP historical acceptance matched once”. Tagged union DMP 356/406, DSP receiver 463/540, SSP inbox 77/85, media 551/637.
- Separate isolated SSP `go test -tags frequencylive -count=1 -race -v -coverpkg=./internal/ssp/ledger,./internal/ssp/render -coverprofile=$d/ssp/final.out ./internal/ssp/ledger ./internal/ssp/render`: 61 passes, union ledger 699/765 and render 340/377. DSP frequency `go test -tags frequencylive,frequencypair -count=1 -race -v -coverprofile=$d/final.out .`: 30 passes, 91.8%. No skips. Tagged vet and lint passed.
- Evidence /tmp/oa053m.N5WntlWc/{red,trial,final,final.log,ssp/final.log,static,final.static}, consent.pRsKYjKH in macOS temp. Isolated resources stopped.

B remains open. No production activation, live bid, budget coordination, Valkey frequency execution or general multi-opportunity lifecycle proven.

### 05.3n — pure admission classification only

Code bea7fb55f3e0fe8e3e552338938722c29d2ea8b8. Exact Bid, generation, policy, budget reservation ID and hold digest must agree. Only fresh dual confirmation can be ready. Explicit frequency refusal requires the exact confirmed budget receipt and trusted durable never-issued seal to classify a compensation candidate. Unknown or conflicting inputs yield observation only. No IO. Verification of seal durability, freshness and authority provenance remains an adapter prerequisite. No live release, SSP no-event proof, bid or B acceptance.

Red missing types, then missing generation/policy rejected a valid pair. From dsp/internal/dsp/frequency with GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly, go test -race -tags frequencylive -count=1 -run '^TestDual' -v -coverprofile=/tmp/oa053n.uKpK9tMa/out . passed 2/2. File 8/9 statements, package 2.4% for this narrow selection only. go vet -tags frequencylive,frequencypair . and golangci-lint run --build-tags frequencylive,frequencypair . passed. Logs beside profile. No containers.

### 05.3o — isolated Valkey budget and SQL frequency admission

Tested `e1ceb425b72e9c4a1875bd527311416a43fb9cbb`. Only frequencylive + budgetpair. A unique SQL attempt binds tenant, opportunity, auction, imp, bid, permit ticket, amount, fresh internal reservation ID and v2 hold digest (including subject, generation and policy) before ReserveForBid. Synthetic daily and lifetime line scopes use the real ValkeyReserver. Both the original response and LoadReservation must match the exact ID, open state, demands and lease IDs. The attempt stores only a receipt digest, never an authoritative budget balance. Guarded MariaDB commit records ready and consumes the permit alongside the hold. Only the fresh caller can return dualReady after another receipt check and time check. A failed or unknown path cannot retry this opportunity.

Only definitive locked window capacity refusal can consume the matching permit and seal this isolated attempt instead of creating a hold. Terminal SQL rows are immutable. Review requires sealed state, matching receipt, consumed ticket, no opportunity hold and a matching open Valkey reservation. The seal is a consistency digest backed by trusted SQL state, not a cross-service signature. Review returns at most a compensation candidate. No Settle, release, fallback, TTL recovery, fake loss notice, SSP callback or actual bid. Unknown or closed permit and seal write failure leave budget held. Pending cases need separate reconciliation.

Red missing coordinator. Initial file coverage 62/78, lint flagged ignored errors, duplicate expressions and later a boolean simplification. Added independent SELECT-only SQL child recovery with Valkey lookup, COMMIT fault cases, insufficient budget, mismatched receipt, immutable row, two-pool race and seal rollback. In the synthetic 100-per-scope tests, a single 7-unit hold left 93 available on both scopes including when frequency rejected. Before-send rollback and lost server OK both yielded observe-only, respectively zero and one frequency hold. No implicit compensation.

From dsp/internal/dsp/frequency, GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly, isolated MariaDB 13.1 (testdata/frequency.sql, inbox.sql and attempt.sql, observer SELECT only), password-protected loopback Valkey 9.2, separate race-built SSP test issuer and supply DB for the existing paired regressions:

- `go test -tags frequencylive,frequencypair,budgetpair -count=1 -race -v -coverprofile=$d/final.out .` 39 top-level passes, zero skips, TestBudget* 7/7, package 92.1%, new coordinator 73/78.
- `go vet -tags frequencylive,frequencypair,budgetpair .` and `golangci-lint run --build-tags frequencylive,frequencypair,budgetpair .` exit 0.
- Logs /tmp/oa053o.Rb9OKwDi/{red,trial.log,trial.lint,ready.log,final.log,final.out,final.vet,final.lint}. Stopped all three owned containers.

B remains open. The coordinator uses a fixture-issued SQL permit and synthetic installed leases. The existing SSP and DMP chains were not integrated into this budget attempt. Next bind actual preallocated bidder IDs and authenticated consent delivery to this sole issuance path. Prove budget-authority atomic conditional compensation, pending reconciliation and restart fencing before any release. No production activation, Valkey frequency execution, monetary action or cross-store atomicity claimed.

### 05.3p — authenticated permit and budget attempt

Tested 6b0ee2906ea9310868dbec9218ef655c556b9e7b with GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly. The initial test build lacked prepare/enterPrepared. The isolated planner now persists the reservation and binds risk into the bid before consent. Only a fresh attempt matching the open authenticated inbox and prepared opportunity can reserve budget. Only fresh dual success reaches ready.

- bash dmp/scripts/synthetic/consent.sh --frequency passed 32 top-level race tests, zero skips. Combined coverage DMP 356/406, SSP inbox 77/85, media 551/637, DSP receiver 463/540. TestFrequencyPaired used GrantFrequency, admission/finalization and independent mTLS delivery without seeding a permit. Wrong binding left both balances at 100. One reservation left 93 each. Fresh processes observed the same attempt, hold and receipt across deny, close and drain. Historical SSP acceptance matched once.
- In dsp/internal/dsp/frequency, go test -tags frequencylive,frequencypair,budgetpair -count=1 -race -v -coverprofile=/tmp/oa053p.G83VxGBX/final.out . passed 43 top-level tests, zero skips, 92.6% including prepared_live.go 34/34. Separate fixture-permit tests intercepted frequency COMMIT before send and after server OK. Both required lookup only, with absent and committed holds respectively and no second debit. Closed permit prevented debit. Capacity denial produced only a sealed compensation candidate.
- Tagged vet and lint passed. Local evidence /tmp/oa053p.G83VxGBX/{red,static,pair,final.static,final.log,final.out,final.lint,final-wire,stopped}. Stopped the isolated resources.

B remains open. Synthetic leases and fixed risk only. No cross-store atomicity, actual bid, budget settlement or compensation. Next prove conditional compensation inside the budget authority and recovery fencing. Multi-opportunity consent and Valkey frequency execution remain pending.

### 05.3q — isolated lease return after definitive non-issuance

Tested 5023afbdc0e446711bc93bcd0499d3ba4fe312fa. Build tags frequencylive + budgetpair only. Preallocated one-use runtime leases per reservation (100 per daily/lifetime constraint, risk 7). SQL locks the active guard and exact prepared, consumed and sealed refusal with no hold, commits a unique immutable dispatch intent, then rechecks under lock. The lease allocator compares the original serialized reservation, owner, both runtime IDs, server generation, expiry and full 93 available + 7 held state before a single Lua mutation to 100 + 0 and a distinct terminal receipt. No notice or spend settlement. EVAL_RO checks the receipt and both current states. The SQL intent outlives Valkey expiry and forbids a second dispatch even without an acknowledgement.

TDD initially lacked returnRisk. Legacy test leases lacked scope and server generation and correctly failed CAS. Switched to InstallRuntimeGrants. The first expanded run lacked SSP ledger/testdata/frequency.sql in frequency_supply. Loaded that schema and corrected lint errors before retesting. Local evidence /tmp/oa053q.phWsjkgu/{red,trial.lint,second.log,ready.log,run,final.log,final.out,final.vet,final.lint,cov,stopped}. Isolated MariaDB 13.1 and Valkey 9.2 stopped.

From dsp/internal/dsp/frequency with GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly and isolated DSNs, SSP race test issuer and cache credentials:
- go test -p 1 -race -tags frequencylive,budgetpair,frequencypair -count=1 -v -coverpkg=./...,../lease -coverprofile=/tmp/oa053q.phWsjkgu/final.out . ../lease passed 48 frequency + 70 lease top-level tests, zero skips. Union by statement block across binaries was 463/500 frequency and 1251/1346 lease, including 15/16 and 51/57 new statements respectively.
- go vet -tags frequencylive,budgetpair,frequencypair . ../lease and golangci-lint run --build-tags frequencylive,budgetpair,frequencypair . ../lease passed.

Two pools produced one return. Wrong ticket/tenant, ready, stale guard or second runtime generation prevented return. Lost MariaDB COMMIT OK left the intent and balances at 93 with no retry. A TCP proxy observed Valkey's actual returned response and dropped it. A fresh connection verified 100 and the exact terminal state without replaying the mutation.

B remains open. Synthetic permit fixture and dedicated grants only. No shared grant recycling, durable SQL budget reconciliation, server restart/failover proof, cross-store atomicity, live DMP-to-compensation chain or actual bid. Missing evidence stays unresolved. Before generalization prove reconciliation and runtime rebuild fencing against the durable budget authority.

### 05.3r — durable return evidence and cold restart fence

Code 08d0eb28d49e1008bc84ad54afaa7fd6f8c693ac. Synthetic frequencylive + budgetpair only. The prepared opportunity pins its line. AllocateRuntimeGrants on the existing SQLBudgetStore funds the two dedicated 100-unit constraints. ClaimRuntimeInstall supplies one-shot creation authority. InstallDedicated accepts no cached creation flags. A disposable schema trigger pins installed frequency-pair leases against mutation including ordinary time-based reclaim. Neither renewal nor retirement is enabled here.

A checkpoint requires the sealed refusal, unique dispatch intent, current locked frequency generation/policy, exact pair of original active SQL grants and fully leased accounts plus a read-only match of the terminal reservation and runtime generation in Valkey. SQL stores one immutable seal, reservation, generation and lease pair. The cache return moves 7 from held to available in each constraint once. Each SQL constraint stays 100 leased, zero spent. These are two limits on one risk. No SQL credit comes from a cache balance. A checkpoint proves an observation only and cannot authorize reinstallation.

Local evidence /tmp/oa053r.y3Rb0v5f/{red,red2,trial.lint,start,run,cov,final.log,final.out,final.vet,final.lint,final.restart,final.wire,stopped}. Initial missing reconcile and InstallDedicated tests failed to build. Split the dispatch claim after a complexity lint failure. Recreated the isolated databases from scratch. Apply DSP migrations plus frequency/testdata/{frequency,inbox,attempt,reconcile}.sql to disposable frequency_live (reconcile last), DSP migrations to dsp_db, SSP migrations and ledger/testdata/frequency.sql to frequency_supply. Use loopback DSNs, SELECT-only observer, SSP race issuer and private Valkey. GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly.

- From dsp/internal/dsp/frequency, go test -p 1 -race -tags frequencylive,budgetpair,frequencypair -count=1 -v -coverpkg=./...,../lease -coverprofile=/tmp/oa053r.y3Rb0v5f/final.out . ../lease passed 51 + 70 top-level tests without skips. Statement union across binaries was 465/502 frequency and 1276/1376 lease. The two return_live.go files covered 17/18 and 76/87. Same-tag go vet and golangci-lint passed. Missing second scope blocked confirmation and refill. Lost SQL checkpoint COMMIT OK left exactly one independently observed checkpoint. Grace reclaim rolled back and another grant was refused.
- bash testdata/restart.sh reran TestReconcileReturn separately with SAVE and actual docker restart. All three keys restored, run ID changed b42ffab7 to 3bf195ad. Stale reservation and fresh install failed, original checkpoint remained unique. This repeat does not increase the denominator.
- From root, bash dmp/scripts/synthetic/consent.sh --frequency passed 32 top-level runs, zero skips. Same prebound attempt matched the closed ticket and hold, historical acceptance once. This separate regression does not exercise compensation. Owned containers stopped.

B remains open. Dedicated grants stay frozen without a complete retirement watermark. No shared grant recycling, failover proof, production migration, actual bid or distributed atomicity. The refusal fixture still uses a synthetic permit. Next prove the authenticated refusal chain and a safe retirement watermark before allowing reallocation.

### 05.3s — authenticated refusal and withdrawal controls

Tested afab24dfa73df72f2bdfee3727499effc8b1acec. Only synthetic tests and their runner changed. The new Refused and Withdrawn cases initially failed at DSP planning. Fixed the new tenant-specific seat bindings and removed a redundant return flagged by lint. The DSP helper gets the prebound hold from its own plan and the request binding from the independent authenticated inbox. Neither new case inserts a fixture permit.

- TestFrequencyRefused uses three prior synthetic SQL holds to fill the guard. Only the fourth opportunity uses the new DMP grant, signed decision, Admit/Finalize and one mTLS delivery. Exact capacity refusal consumed the ticket and sealed the attempt without creating a fourth hold. Wrong ticket, tenant, opportunity and open receipt failed. Each dedicated runtime constraint went 100 to 93 to 100. A TCP proxy discarded the real successful CAS reply. After deny, receiver close and drain, a new DSP process read the terminal result and wrote one checkpoint. Duplicate dispatch, repeat checkpoint, stale generation, another allocation and time-based reclamation failed. Both SQL limits retained 100 leased and zero spent.
- TestFrequencyWithdrawn provisions grants before consent. A lost delivery reply followed by withdrawal and receiver close left drain pending. The closed ticket stayed unconsumed, no attempt, hold or return was created and both balances remained 100. DMP reconciled before completing withdrawal. Independent SQL checks joined the single checkpoint to its seal, prepared attempt and consumed closed ticket, with zero ordinary budget settlements. Original successful admission and historical acceptance still matched once.

GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly. Local logs /tmp/oa053s.PWhRrpeB/{red,trial,pre.static,run,static,final.wire,final.log,final.out,final.lint,final.vet,final.static,stopped}.
- bash dmp/scripts/synthetic/consent.sh --frequency passed 34 top-level race runs, zero skips. DMP consent 356/406, frequency 43/49, DSP receiver 463/540, frequency inbox 35/39.
- From dsp/internal/dsp/frequency, go test -p 1 -race -tags frequencylive,budgetpair,frequencypair -count=1 -v -coverpkg=./...,../lease -coverprofile=/tmp/oa053s.PWhRrpeB/final.out . ../lease passed 51 + 70 top-level tests without skips. Union frequency 465/502 and lease 1276/1376. Tagged vet and golangci-lint passed for this pair, the consentlive,frequencylive,frequencybridge,budgetpair assembly and consentlive,frequencylive DMP consent package.

B remains open. The three prior holds are controlled occupancy, not three independently authorized bids. No actual bid, shared grants, retirement watermark, reusable SQL credit, multi-opportunity DMP grant or frequency hot path. The SQL pin remains in force.

### 05.3t — multiple opportunity decisions under one subject fence

Tested fcb1e605cba6c1458dcaf56d87014c6af6ab10d3. Only synthetic consentlive + frequencylive registration and decision issuance. The original subject primary key remains the sole deny authority. Registration locks that row and inserts an immutable opportunity, hold digest, epoch, exact scope ticket and deadline in the same transaction. The first registration pins the common seat, revision, policy, epoch and maximum expiry. Both issuance and live admission check the subject and child under the parent lock. No readable identity or full decision is added to the child.

Two independent connections issued decisions for different opportunities with the same seat pseudonym. Duplicate/rebound grants, wrong seat/tenant/epoch/policy, extended deadlines, cross-opportunity signatures, pending withdrawal and retries after recovery failed closed. Concurrent registration and Finalize admitted exactly one path. Once a handoff exists the grant set cannot grow. Multiple grants disable Finalize and dispatch until per-ticket close acknowledgements and full drain enumeration exist. Drained still describes existing handoffs only. No multi-opportunity delivery, bid, budget retirement or B acceptance.

Initial TDD hit the old duplicate subject key. An update negative control exposed mutable child rows. Added update/delete rejection. A partial local SQL reset retained the previous Valkey deny fence and correctly blocked issuance, so final verification used fresh disposable resources. Local logs /tmp/oa053t.CAxerxB0/{red,pre.log,immutableRed.log,guarded.log,final.wire,final.off.log,final.static,stopped}. Runner evidence consent.xkDHo36b under the Mac temporary directory.

- GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly bash dmp/scripts/synthetic/consent.sh --frequency passed 38 top-level race runs, zero skips, including four new multi tests and the prior authenticated budget and historical acceptance checks. Consent union 398/452, frequency_grant.go 40/44, frequency.go 43/49, DSP receiver 463/540.
- In dmp/internal/dmp/application/consent with the same environment, go test -race -tags consentlive -run '^TestFrequencyDisabled$' -count=1 -v passed separately. go vet -tags and golangci-lint run --build-tags passed for consentlive and consentlive,frequencylive. Disposable resources stopped. Existing production settings and budget pins unchanged.

### 05.3u — pending multi-ticket withdrawal manifest

Tested ff93f20be764d111d77b7111844bbc7926f82d53. TestFrequencyMultiDrain initially reproduced a false drained result for two grants without handoffs. The synthetic withdrawal transaction now enumerates every opportunity and scope ticket for a multi-grant subject under the existing exclusive lock. The immutable manifest records the withdrawal epoch and nullable handoff state. Missing handoff stays unknown. Repeated denial and fresh replica recovery preserved both exact tickets and Drained remained false.

With GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly, bash dmp/scripts/synthetic/consent.sh --frequency passed 39 top-level isolated race runs without skips, including Lost, Closed, Pending and MultiDrain. Consent 401/456, frequency grant 40/44, frequency 43/49. Tagged go vet and golangci-lint passed in DMP consent with consentlive and consentlive,frequencylive. Logs /tmp/oa053u.T2PrYcBp/{red,green.log,final.static,final.wire,stopped}. Disposable resources stopped.

Every multi-ticket manifest remains pending. No authenticated per-ticket close ACK processing or positive completion yet. Multi Finalize/dispatch remains disabled. Single-ticket closure and budget pins remain unchanged. B stays open.

### 05.3v — synthetic per-ticket close acknowledgements

Tested 327d5d839bd38cab4f51758d2df661a74b75b5c6. Red reproduced HTTP 204 on conflicting digest and failure to complete after both closes. DSP now returns 409 without closing the mismatched delivery. DMP requires authenticated mTLS PUT 204 with matching X-Closed-ID and X-Closed-Digest, then records an immutable manifest-bound ACK under the denied subject lock for the exact tenant, ticket, digest and withdrawal epoch. A single ACK, SQL insert failure or discarded response leaves the pair pending. Retrying only the exact close and reading from a fresh replica confirmed two unique ACKs. Wrong scope and stale epoch cannot advance completion.

GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly. bash dmp/scripts/synthetic/consent.sh --frequency passed 41/41 distinct top-level race tests, zero skips or failures, isolated MariaDB/Valkey and mTLS. Statement counts were consent 424/480, ACK 21/24, grant 40/44, frequency 45/49, DSP inbox 43/47, DSP receiver 471/548, SSP inbox 77/85 and media 551/637. In DMP consent and DSP adapter/http, go vet -tags consentlive,frequencylive . and golangci-lint run --build-tags consentlive,frequencylive . passed. Logs in /tmp/oa053v.KlGMBhjI/{red,trial,pre,final.wire,static,final.static}, runner evidence in /var/folders/3x/b0yshfmx7qx_m4522sy8m54w0000gn/T/consent.JmMD2GvA.

Multi Finalize and dispatch remain disabled. Positive multi proof covers two unfinalized tickets closed at DSP. An existing sending handoff still requires delivered evidence and ready requires confirmed cancellation. No live multi-delivery completion claim. Single-ticket Lost/Closed/Pending, pinned budget and historical acceptance passed. B remains open.

### 05.3w — paired synthetic frequency handoff

Tested b904e0b436e29b42fbdb772fdd29bc9f7d55c5d8. PairLost and PairPending first failed at paired Finalize on 642a0d0. Under the existing subject lock the exclusive grant lookup now permits at most two registered grants. Registration still stops on the first handoff. A subject with three grants cannot finalize. Signed scope, ticket, epoch, expiry and claim checks still apply to each opportunity.

Two independent mTLS DSP peers received concurrent sends. The second POST reply was lost. The withdrawal manifest held delivered/sending. Neither two close ACKs nor a cross-ticket lookup or cancellation cleared the unknown. An exact receipt GET resolved delivery and repeated lookup was idempotent. In the separate sending/ready case only ready could cancel. A claim without a received body remained pending after both closes and replica recovery. PairRace started a claim, second Finalize and withdrawal together. This run observed ready/absent, matching both SQL rows and operation outcomes. Post-deny claims and Finalize failed. Aggregate DSP checks required 12 closed and 8 received, including the pre-existing open conflict control. Existing budget pins and single-ticket history checks passed.

GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly. bash dmp/scripts/synthetic/consent.sh --frequency passed 45/45 top-level race tests with zero skips using isolated MariaDB, Valkey and mTLS. Combined consent 424/480, grant 40/44, frequency 45/49, ACK 21/24, DSP receiver 471/548, frequency inbox 43/47, SSP inbox 77/85 and media 551/637. In dmp/internal/dmp/application/consent both go vet -tags consentlive,frequencylive . and golangci-lint run --build-tags consentlive,frequencylive . passed. Logs /tmp/oa053w.642a0d0/{red,green,final,final.static}, runner evidence /var/folders/3x/b0yshfmx7qx_m4522sy8m54w0000gn/T/consent.VkgPpj02.

Only synthetic paired delivery was opened. No paired budget or bid authorization inferred. Twenty opportunities, cap-three real bidding and SSP issuance remain unverified. B stays open.

### 05.3x — twenty real synthetic permits under one seat cap

Tested ee64043c07e9b82886f6a0774985cebcd2c1fc61. Red on 6c7d137 accepted grant 21 and denied Finalize at 20. Registration now counts under the subject lock and exclusive use also rejects oversized sets. Two pools raced for the last slot with exactly one success. The first handoff still pins the set.

TestFrequencyTwenty used one independent DSP mTLS listener with 20 preconfigured ticket routes and the existing single-ticket handler. DSP computed the plan receipts with a pinned synthetic seat pseudonym. DMP issued, admitted, finalized and sent each distinct scope. The first POST response was dropped after receipt. DSP independently verified all 20 bindings and digests. Swapping permits rolled back to zero holds. Only the MariaDB permit reservations were concurrent, using two pools. Three exact receipts won and 17 returned capacity refusal. Neither grants nor holds were seeded. All 20 authenticated closes still left drain pending until GET reconciled the unknown POST. A fresh DSP process checked each original plan, retained allocation and consumption flag. After database restart SQL confirmed 20 closed received tickets, 3 matched held reservations and 17 unconsumed tickets. These 17 are closed, with no durable budget refusal claim.

GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly. bash dmp/scripts/synthetic/consent.sh --frequency passed 46/46 top-level race tests without skips. Combined consent 426/482, grant 42/46, ACK 21/24, frequency 45/49, DSP receiver 471/548, inbox 43/47, SSP inbox 77/85 and media 551/637. Separate isolated run from dsp/internal/dsp/frequency used go test -p 1 -race -tags frequencylive,budgetpair,frequencypair -count=1 -v -coverpkg=./...,../lease -coverprofile=/tmp/oa053x.6c7d137/core.out . ../lease with 121/121 top-level passes and no skips. Combined frequency 465/502 and lease 1276/1376. Vet and golangci-lint passed for both core packages and the bridge, consent, consenttest and HTTP assemblies. Logs and commands in /tmp/oa053x.6c7d137/{red,trial,final,static,final.static,coverage,run,core.log,core.out,core.lint,stopped}, runner consent.fRWyZiTB.

Synthetic only. The twenty-ticket path has no budget coordination, actual bid or SSP issuance. Existing separate budget tests do not qualify this batch for B. Next bind those decisions to the same plans and preserve lookup-only handling of unknown outcomes.

### 05.3y — twenty prepared attempts, dedicated daily and lifetime leases

Tested 19896337bf15640b7a37e780d2ea91d0709c5b31. The red check on c77d2a2 found no batch of twenty independent budget plans. The first integration returned unknown because the process that installed the runtime grants exited before admission. The test now prepares accounts and immutable reservation-bound bid IDs before disclosure, then installs each dedicated pair once in the actual reserving process. The fresh observation process never reinstalls grants. Wrong line, swapped ticket, foreign advertiser, paused line and overriding an explicit line cap were rejected.

One synthetic advertiser and campaign share the same seat pseudonym and campaign cap of three across twenty distinct financial lines. Each line has its own SQL-backed 100-micro daily and lifetime constraints. The same twenty DMP tickets went through the independent mTLS listener and concurrent budget-first coordinator. All twenty were consumed. Three remained ready with exact SQL holds and 93 available per constraint. Seventeen definitive capacity refusals sealed the attempt, returned 7 once per constraint via the existing Valkey authority and retained 100 available. The test rejected duplicate compensation and fresh admission on replay. All closes still required GET recovery of the missing POST response. Fresh-process receipt checks and SQL restart confirmed 17 unique generation-bound checkpoints and 40 pinned leases with zero spend. The suite total of 18 checkpoints includes one prior single-opportunity control. No ordinary budget settlements. The two constraints cap the same risk and must not be added as separate spend.

GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly. bash dmp/scripts/synthetic/consent.sh --frequency passed 46/46 top-level race tests without skips. Combined consent 426/482, DSP receiver 471/548, frequency inbox 43/47, SSP inbox 77/85 and media 551/637. Separate isolated DSP run from dsp/internal/dsp/frequency used go test -p 1 -race -tags frequencylive,budgetpair,frequencypair -count=1 -v -coverpkg=./...,../lease -coverprofile=/tmp/oa053y.c77d2a2/core.out . ../lease and passed 52 + 70 without skips. Combined frequency 478/515, lease 1276/1376, budget_pair_live.go 72/77, prepared_live.go 41/41 and frequency/return_live.go 17/18. Tagged vet and golangci-lint passed. Local logs /tmp/oa053y.c77d2a2/{red,trial,trial2,final,final.static,core.log,core.out,core.vet,core.lint,stopped} and runner consent.bWd2p3Gl.

This covers dedicated synthetic grants only. SQL leased balances remain pinned, with no retirement, reallocation or shared return proof. No actual batch bidding, SSP token issuance or acceptance was exercised. The 3 ready observations confer no new bid rights. B remains open.

### 05.3z — signed DSP auction entry and irreversible issue fence

Tested 9e1fe8be8ffe6dd441f8319f8e004186afd85399. The red restart check found no fc_issue table on 7bc0d50. The first fault test cleanup used a cancelled context and was moved before cancellation. The first HTTP child mixed diagnostic stderr and JSON stdout. Separating these streams restored strict response decoding. Lint findings on unchecked rollback and complexity were fixed.

The isolated client signs exact single-imp OpenRTB requests with requestauth.SignRequest. One loopback DSP Server.Handler at POST /openrtb2/bid authenticates a pinned seat, nonce and bytes. Test-only manifests use synthetic banner metadata and the active SQL line price of 7000 CPM micros (risk 7). FixtureDecisioner performs recall, eligibility, demand construction and rendering with fallback disabled. Its injected reserver ignores temporary IDs, requires fresh dual admission and checks the budget receipt. Under guard and inbox locks the issuer requires current generation, live consumed ticket, held allocation, exact ready attempt and unexpired deadline. A unique immutable issue record binds the request hash, opportunity, bid, ticket, reservation and receipt before response publication. The fixture's temporary IDs never reach the wire. An issue record burns the authorization even if the response is lost.

On the same twenty DMP grants and mTLS receipts, 3 HTTP BidResponses matched prepared IDs, reservation token claims and persisted request hashes. The other 17 returned no-bid with sealed compensation. Invalid signatures and repeated nonces returned 401, changed imp 400, fresh nonce replay, unavailable SQL and swapped auction returned no bid. SQL/Valkey restart checks retained three issue records, seventeen checkpoints and forty budget pins. Separate isolated SQL fault tests cover prior ready, frozen guard, closed inbox, issue insert failure and loss of server COMMIT OK at either hold or issue. Neither acknowledgement loss authorized a response, and only the latter left one issue row. No blind retries or ordinary settlement.

GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly. bash dmp/scripts/synthetic/consent.sh --frequency passed 46/46 top-level race tests without skips. Tagged bridge files decision 24/28 and HTTP 5/5. Combined consent 426/482 and DSP receiver 471/548. Separate run from dsp/internal/dsp/frequency used go test -p 1 -race -tags frequencylive,budgetpair,frequencypair -count=1 -v -coverpkg=./...,../lease -coverprofile=/tmp/oa053z.7bc0d50/core.out . ../lease and passed 53 + 70 without skips. Combined frequency 503/543, issue_live.go 25/28 and lease 1276/1376. Tagged vet and golangci-lint passed. Evidence /tmp/oa053z.7bc0d50/{red,cleanup-failed.log,trial,trial2,final,final.static,core.log,core.out,core.vet,core.lint,stopped} and runner consent.FXxssNcX.

The synthetic signer is not the SSP auction engine. No actual approved asset delivery, SSP mintAd, pre-visibility RegisterFrequency, impression, financial settlement or production latency claim for these bids. B remains open. Next pass the exact response through the SSP and register the opportunity durably before revealing any token.

### 05.3aa · SSP 签发前登记

代码 cc03bc65e01442f8b007fe8b09377a473ea3ef9b。仅 frequencylive 在隔离 Server 固定一个可信计划。合成 Outcome 进入实际 finalizeAuction → mintAd，完整 EventClaims 除服务端生成的截止时间外逐字段匹配，Tracker.RegisterFrequency 提交 fc_gate 后才返回令牌。核对机会、hold、代次、策略、密文摘要及截止。错 auction/imp/bid/seat/creative/金额/reservation、请求取消、提交后应用层丢确认均无令牌、不构造 loss。同实例一次尝试，已提交后新 Server 和新 SQL 池重放由唯一键拒绝。未模拟进程崩溃或数据库协议丢包。

在 ssp/internal/ssp/adapter/http 以 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly 运行。初次 lint 长度、复杂度和 context 失败已修复，默认覆盖初测 84.9%，补默认签发与登记异常测试。最终 go test -race -count=1 -cover -v . 通过 23/23，85.6%。独立 mariadb:13.1 导入 SSP up migrations 和 ledger/testdata/frequency.sql，go test -race -tags frequencylive -count=1 -coverprofile=$d/verified.out -v . 通过 24/24，85.7%，新增登记文件 11/12 语句。均按顶层测试计，零跳过。两配置 go vet 和 golangci-lint run 均通过。原始 /tmp/oa053aa.933c803/{run,default.log,verified.log,verified.out,stopped}。

未挂生产路由，未接同票据真实 SSP→DSP 竞价、曝光和结算。下一步需由可信装配传递登记后 scope 到专属曝光入口，隔离旧路由。B 未验。

### 05.3ab · 实际签名拍卖到 SSP 登记

候选 `11f62d33d8652b7577c4af1026bcc02ff76ca581`。在 05.3z 的同批 DMP mTLS 收件、独占预算和 SQL 频控上，20 个一次性回环 POST /auction 由受信装配固定参数。SSP auction.Engine.Run 编码并签名发送至 DSP /openrtb2/bid，DSP 仍独立核签、检查请求字节和签发栅栏。预绑定 imp 仅由 frequencylive 设置，默认仍校验 "1"。观察实际 HTTP 回复，逐笔核对原 reservation、issue 和 token claims。3 个真实 winner 用验证过的 reservation_ref 进入 mintAd，达到各自持有窗口起点后才允许签发。逐笔验证返回 token SHA-256、fc_gate 的 tenant/opportunity/hold/generation/policy/upper、签发下界和源事件键。其余 17 个无出价、封口归还、保留原 SQL pin。错误密钥和错误 imp 实际 DSP 401/400、SSP 204 零正文且登记数为零。重复触发 409。20 次关闭，1 个未知回执经独立查询恢复。

离线 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly。原始目录 d=/tmp/oa053ab.1a6142f。首次缺 PinImpression 编译失败，初跑期间修改覆盖采集导致 shell 读取中断，固定脚本后重跑。最终 bash dmp/scripts/synthetic/consent.sh --frequency 退出 0，verified 和 consent.cQNKYXhP，46/46 顶层 race，无跳过，consent 426/482，DSP receiver 471/548。独立 DSP frequency 目录 bash $d/coverage，frequencylive,budgetpair,frequencypair 的 frequency + lease 123/123，503/543 和 1276/1376。默认 go test -race -count=1 -v -coverprofile=... 对 SSP auction、adapter/http、DSP frequency、DMP consent 共 66/66，分别 85.4%、85.6%、97.8%、100%。SSP adapter/http 目录 bash $d/supply supply，frequencylive,frequencybridge,consentlive,budgetpair 真实 MariaDB race 59/59，含 05.3aa 丢确认无 token 无伪 loss。HTTP 单跑 79.3%，以 $d/report 按同标签语句合并 supply.out 和 issue-reserve.out 后 HTTP 560/652、auction 435/505、frequency_auction_live.go 43/49。bash $d/static 默认与同标签 vet/lint 全过。各组分列，存在重复测试。

合成库存和素材元数据，独立 HTTP 监听但 SSP 与 DSP 同进程，使用测试内预算令牌校验闭包。未接真实审核发布、媒体 SDK、通知或曝光结算。等待窗口的合成触发器不代表线上延迟。丢确认负控仍是 05.3aa 的合成 Outcome。下一步按同一登记后的 scope 接专属曝光入口及 SSP 终态，核对 DSP 结算。B 未验。

### 05.3ac · 原始胜出令牌、曝光和撤回后频控提交

候选 `cb72b648dc633bb1b52cc4517da68ca465b42ad9`。仅隔离 frequencylive + consentlive + frequencybridge + budgetpair。合成库存改用账本可编码的固定 ID，受信 seat 映射到对应 DSP ID。按既有 signedAuthority 约束在 Earliest 前登记，窗口开始前不发布令牌、不开放跟踪。保留同一已确认 scope、原 codec 和令牌摘要。实际拍卖和 DSP 出价在同一进程不同回环监听，三个胜出 HTTP 响应的原字节分别提交到各自 POST /sdk/v1/impressions。真实 DMP、独立 mTLS inbox、隔离 MariaDB 与 Valkey。没有重新签发事件令牌。

- 早报 403，跨机会 token、错误 event key、真实过期后重放 400，旧 supply 路径 404。首笔先注入 fc_acceptance AFTER INSERT 故障，503 后四表本批均零、无终态。解除故障后 3 笔到达 202，其中 1 笔在提交后写 HTTP 状态前主动断连，客户端 EOF。先用只读 SignTerminal 查证，再重放 200，签名结果不变。未模拟数据库 COMMIT 协议丢包。
- 每笔逐行核对 event、7 micros billable 应付、原 reservation_ref 的 pending outbox、fc_acceptance。原 occurred_at 保留 2020 测试值，频控使用服务端首次 accepted_ns。SSP 在曝光前固定公钥和登记 scope，私钥留在原进程。父测试通过管道转交固定公钥和 scope，独立临时目录仅存签名终态包。DMP 撤回和逐票关闭后，新 DSP 子进程无 SSP DSN，独立验证 Ed25519、租户、机会、原 hold 和时间边界，拒错事件、seat、策略。3 次 committed 各占实际窗两层，新连接重放结果相同。含既有单票，双库对齐 4 个事件的 tenant/hold/opportunity/event/accepted_ns。
- 17 个拒绝归还检查点、40 个 SQL 租约 pin 不变，普通资金 settlement 仍 0。没有发送 billable 通知或执行 DSP 资金扣款。签名服务、测试管道及临时证明未验证跨主机容灾，B 未验。

离线 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa053ac.cc90427。初测等待 30s 过期撞上 30s 租约和收件进程上限，归还失败。只将合成 Earliest 偏移改为 12s、token TTL 18s，保留权威截止、过期拒绝及资金检查。拆分测试修复 lint。最终 bash dmp/scripts/synthetic/consent.sh --frequency 退出 0，verified 和 consent.7L2QXSWg，46/46 顶层 race，consent 426/482、DSP receiver 471/548。bash $d/local 运行默认 go test -count=1 -race 和独立真库脚本，默认 66/66，SSP auction 85.4%、HTTP 85.6%、DSP frequency 97.8%、DMP consent 100%。tagged SSP 59/59，另 render 4/4，HTTP 单跑 76.3%，按 $d/report 对 supply.out 与 issue-reserve.out 同标签语句取并集，HTTP 587/683、auction 435/505、session 14/14、mint 15/17、auction adapter 52/61。DSP frequency/lease 独立核心 123/123，503/543 和 1276/1376。各组无跳过，分组有重复，不合计。bash $d/static 默认和 tagged vet/lint 均过。日志 red、trial、trial2、verified、local.log、render.log、static.log、result。

### 05.3ad · 同批签名通知与 DSP 合成支出

实测代码 `acf0a869d63d31673f94b20db6d4a044f82b3a40`。限 frequencylive + consentlive + frequencybridge + budgetpair。TestFrequencyTwenty 的 reserve、closed、billing 是独立子进程。临时测试装配通过 stdin 向 reserve 和 billing 提供同一随机 AEAD 密钥，closed 仍无 SSP DSN。billing 内 SSP Sender 与 DSP Handler 在同一进程，分别访问隔离的 SSP、DSP 库，POST 使用真实回环 HTTP。只把测试 BURL 的 127.0.0.1:8081 映射到随机监听端口，保持原 Host 和路径。逐票复验原 Ed25519 终态，RoutedOutbox 只认批次租户、座席和批准库存，从原表读取并签名发送。校验请求签名、nonce、原 reservation_ref、实际 event/source/auction/imp/bid、USD 风险 7、两份 lease、原收据摘要及已消费关闭票据。入账时间使用首曝 accepted_ns，忽略客户端回填的 2020 时间。

- SQLBudgetStore 在同一事务锁定已发行计划、历史 committed 和 accepted 摘要。仅本连接临时授权同笔两条独占租约各从 100 到 93，调用原 settle_runtime_pair_v1、recordBillable，核验两份回执与单笔支出后提交。随后用原 Valkey allocator 的 Settle 校验已加载的预占指纹并回读。已结算缓存只准核查 SQL。未删除 pin，普通结算绕行失败。无跨库原子承诺。
- 三次真实 spend 插入故障均回滚，授权表写入或删除故障亦回滚。错租户、金额、事件、来源、缺收据、交换租约、缺 SQL 时只读查证均拒。一次 204 在服务处理完成后断连，SSP 留一条 pending。对真实请求参数四路并发重查，再由原 Sender 重签重投，成功数依次 0（故障）、2、1、0。仅重试调度时钟每轮前移 5 秒。未注入数据库 COMMIT 协议故障，也未证明 SQL 成功后 Valkey 丢失的自动恢复。
- DSP MariaDB 重启后，原三条 SSP 通知与 DSP 事件、支出、首次接受时间逐笔相符，3 × 7 = 21 micros。daily/lifetime 共 6 份回执，同一风险只记一次。34 条租约各占用 100，另 6 条各占用 93，17 个拒绝检查点保留。无新分配、无退役或 loss。既有另一租户单票不参与扣款。B 未验，真实资金、生产启用、跨主机容灾均不在范围。

离线 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa053ad.472b826。旧代码在新余额断言失败（red），首次断连位置被中间件截获（trial），移到 Handler 返回之后（trial2）。首次联合通过但 charge 33/39，补测授权建立/清除失败及低金额后重跑。最终 `bash dmp/scripts/synthetic/consent.sh --frequency` 退出 0，verified、consent.vwSBKu3X，46/46 race，consent 426/482、DSP receiver 471/548、charge 36/39。参考 `bash $d/local`（local.log、render.log），默认定向 66/66，SSP auction/HTTP 85.4/85.6%、DSP frequency 97.8%、DMP consent 100%。tagged SSP 59/59、render 4/4，DSP frequency/lease 真库 123/123。各组无 skip，重复项不相加。按 `bash $d/report` 和 `bash $d/combined` 语句并集，SSP HTTP 587/683、auction 435/505、frequency_live.go 7/7，DSP frequency 503/543、lease 1312/1415。local 之后仅补四标签 billing 测试与 runner 断言，最终四标签已实跑。默认和四标签 `bash $d/static` vet/lint 均过（static4.log）。脚本与测试证据留本机临时目录。

### 05.3ae · SQL 入账后丢失运行时预占

实测代码 `4a647586dbf93c2518a8a8fe2297c8e721ed2157`。沿用 05.3ad 同批真实签名通知，限隔离合成标签。首次故障测试 TestFrequencyTwenty 失败（red）。预算 SQL 提交后、运行时结算前，仅删除第一笔原 Valkey reservation 键，DEL 返回 1。重试以 AEAD 绑定的原始需求及租约计算收据摘要，通过只读可重复读事务核对历史发行、接受事实、两份范围回执、原事件和支出。错收据拒绝，旧写请求返回 ErrRuntimePending。四路并发回查保持未决，故障钩子仅触发一次，结束时原键仍不存在。

- `PAIR_DROP=reservation bash dmp/scripts/synthetic/consent.sh --frequency` 退出 0，verified 46/46，charge 44/47。两笔 204，一笔在两次签名重试后仍 pending，累计 4 次尝试（含前置回滚），末次 HTTP 500。
- `bash dmp/scripts/synthetic/consent.sh --frequency` 原 normal 日志完整但中断时未取回退出码。复跑 normal_exit.log、normal.status 退出 0，46/46，charge 43/47，三笔均 204。两组均在重启后逐笔对齐，3 笔支出共 21 micros、6 份范围回执、该批 17 个返还检查点、40 条租约仍受保护。
- GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa053ae.59ec3e3。五文件 candidate 校验一致。bash $d/static 默认及四标签 vet/lint 通过。DSP frequency 目录 bash $d/coverage 独立真库 race 123/123。bash $d/combined 按语句合并 core.out 和故障组 issue-*.out，frequency 503/543、lease 1320/1423。DMP consent 426/482、DSP receiver 471/548。各组无跳过，不累计重复项。

未自动重建、解冻、共享或重新分配资金。仅验证原键丢失，未验证整机断网、跨库原子性或跨主机容灾。仍需独立证明退役水位和频控热执行重建栅栏，B 未验。

### 05.3af · 独占租约退役前的单次终态取证

候选 `6b9c04747b7ac70a4fc492780086f2f835762ac7`。仅隔离测试。原 SQLBudgetStore.reclaimExpiredLease 按单条租约和账户提交，无法原子核销同一风险的日限与累计限。runtime_grants.go 的 30 秒租约另有 15 分钟结算宽限，而本批 Valkey reservation 保留 11 分钟。宽限结束时不能以原键缺失推断安全。保留 fc_runtime_pin 原保护，实际释放为零。

- TestFrequencyTwenty 在原签名通知结束后调用 SQLBudgetStore.PinTerminal。锁定原代次、策略、主体、机会、已关闭票据及双租约账户。拒绝路径核对 never-issued seal、return intent、checkpoint、无发行及无 hold；成交路径核对真实签名历史接受摘要、发行、已提交 hold、事件、支出和双范围结算。EVAL_RO 同次读取原 reservation 和两份租约，核对指纹、运行实例、余额、零在途、原到期毫秒及终态。只向隔离库追加唯一证据与原宽限下界，拒绝错误代次、票据、摘要、终态类型及二次写入，新连接查证，重启后按双租约复核。
- `bash dmp/scripts/synthetic/consent.sh --frequency` normal 退出 0，46/46，新增文件 30/33，17 封口 + 3 已结算。`PAIR_DROP=reservation bash dmp/scripts/synthetic/consent.sh --frequency` verified 退出 0，46/46，31/33，17 + 2；缺键的一笔仍 pending，无终态记录。均保留 40 条 pin、6 份范围回执和 21 micros 支出。两批不累加。
- GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，d=/tmp/oa053af.bb11734。red2 为缺少 PinTerminal 的编译红测。DSP frequency 目录 bash $d/coverage 隔离真库 race 123/123，无跳过。bash $d/combined 合并 core.out 与 verified 的 issue-*.out，frequency 503/543、lease 1351/1456。bash $d/static 默认及四标签 vet/lint 通过，见 static2.log。五文件校验见 candidate。

未证明最终退役水位。取证仅是观察，不能阻止观察后旧 worker 活动。后续须在原权威证明停止使用、来源无未决及真实截止已过，双范围同事务核销并可按原键只读查证未知提交。本次未注入取证 COMMIT 丢回复，未重建缓存、共享或再分配，未验收 B。

### 05.3ag 独占合成租约退役

代码 `6c3e825a3e5caa6627682a52104cee0d0c5fb891`。本机日志目录 `/tmp/oa053ag.3188927`，candidate 记录 8 文件哈希。red 为缺少退役接口，trial 首轮业务通过但重启断言仍要求全锁定。仅 PAIR_RETIRE=1 使用新增断言，默认保留原保护。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly。

* `PAIR_RETIRE=1 PAIR_DROP=reservation bash dmp/scripts/synthetic/consent.sh --frequency`（verified）和取消 PAIR_DROP 后同命令（normal）各 exit 0，race 各 46/46，零跳过。同组 20 次机会，17 个未发行 seal 与返还 checkpoint，3 个签名接受，6 个限制维度回执，支出仍为 3×7=21 micros。重启后正常 20 对退役，每个维度核销 1979；丢键 19 对、每维度 1886，1 笔 outbox pending、两项 93 继续锁定。
* 监督进程等待本批唯一 bidder 和 billing 子进程退出，独立 retire 进程核对 SSP 登记、首曝和已投递 204 或未发行且无登记，锁原代次、票据、账本与独占租约。Valkey Lua 比对原运行实例和终态后停用两个 scope，成功后持久记录 stop。旧授权再次 reserve 失败。缺来源、错票、错代、取消均拒绝。原 SQLBudgetStore 同事务写唯一回执、扣减 leased 和关闭两份租约；累计约束更新注入错误时整笔回滚。首笔实际 COMMIT OK 丢失后新连接只读查证两次。受控 UTC 测试钟检验原库存 expires_at + 15 分钟下界前 1μs 拒绝、边界允许，未实等 15 分钟。
* `cd dsp/internal/dsp/frequency` 后使用日志目录 coverage/start/run 脚本，`go test -p 1 -race -tags frequencylive,budgetpair,frequencypair -count=1 -v -coverpkg=./...,../lease -coverprofile=$d/core.out . ../lease`，core.log 123/123 无跳过。combined 合并 verified 下 issue-*.out 同语句，frequency 503/543、lease 1421/1533，新增 retire_live.go 67/74。static.log 和 core.lint 记录目标包默认与对应标签 go vet、golangci-lint 通过。首次临时 core 包装脚本错用了 relative path，未执行测试，恢复 05.3af run 后完成上述结果。
* 仅隔离测试进程和独占 grant。没有跨库原子性或跨主机故障切换保证，未知 stop 不补发、不重新安装或分配。共享额度、生产资金、频控 Valkey 热执行与耐久重建、完整 B 仍未验收。

### 05.3ah 合成 Valkey 热检查与同批签名拍卖

候选 `2f51ed7650f3393ff2c2cf68c4a87dfb0c5f2936`，原始证据 `/tmp/oa053ah.105807b`（下文 d），candidate 为 6 文件哈希。仅 frequencylive 和隔离 schema。MariaDB 仍是唯一耐久权威。重建持主体锁，核代次、策略、配置、冻结与所有过期未决，按请求覆盖的完整窗口集读取 held 与已使用的实际分配；未决直接冻结准入。新缓存写成功后才在 guard 发布随机 epoch。每次热检查仍在 SQL 锁内读取各窗完整占用，单次 Lua 核对实例 run_id、epoch/主体/版本、有效期、每窗计数和 cap，全部符合才递增，SQL 复核并同事务消费票据、写 hold。旧入口不能绕过已登记 epoch。丢回复、漂移、缺键均不作为明确容量拒绝或补偿依据；TTL 只淘汰视图，不能释放 hold。签发与历史结算仍走原逻辑。

- GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly。在 dsp/internal/dsp/frequency 中运行 `bash "$d/restart"`（调用 coverage/start/run，独立回环 MariaDB 和 Valkey）。`go test -p 1 -race -tags frequencylive,budgetpair,frequencypair -count=1 -v -coverpkg=./...,../lease -coverprofile=$d/core.out . ../lease`，core.log 顶层 129/129、无跳过，含 6 项 TestHot。两个 SQL 池并发 20 个合成收件夹许可，跨日 3 层 6 窗，3 hold、18 分配、17 拒绝。验证丢 EVAL 回复、删键、过期、错误版本、冻结、旧 epoch、SQL COMMIT 未发送和 OK 丢失。TestHotHistory 用 HOT_RESTART_DIR 的 ready/done 同步，SAVE 后由外部脚本重启本次独立容器，等待 PONG；证实恢复的旧 hash 存在且不能准入。独立连接从 1 个已提交实际窗和 2 个未决 hold 重建仍拒第 4 次。此历史测试的终态使用测试验证端口；无环境变量时仅断连接。
- `PAIR_RETIRE=1 PAIR_DROP=reservation bash dmp/scripts/synthetic/consent.sh --frequency`（verified）和取消 PAIR_DROP（normal）各 exit 0、46/46 无跳过，同一清单两种运行。真实 DMP 票据/mTLS、SSP 签名拍卖及 DSP 双准入，检查实际所有热窗口计数均为 3。两组各 3 胜出及曝光、17 封口返还，3 笔共 21 micros；重启核对正常 20 对退役，预算丢键 19 对退役、1 对仍锁定。combined 按语句合并 core.out 和 verified 的 issue-*.out，frequency 564/611，lease 1421/1533，单独 hot_live.go 48/54。static.log、core.vet、core.lint 对应默认及标签目标包 vet/lint 通过。
- red 为接口缺失，bypass-red 实证原路径绕过，修复后复验。first.log 既有 TestRuntimeReserveLostReply/caller 一次未触发预期超时，未复现，未改 25ms 门槛。restart-port.log 首次 Docker 重启动态映射变化导致旧端口拒连，改为独占固定回环端口后复验。未证明跨主机双副本、无 SQL 热路径、全量跨版本连续切换或正式性能，尚不将 B 全项计过。下一步按冻结矩阵核双副本与历史更正、A/C、05.4。

### 05.3ai 冻结 B 本地合成矩阵 1/3（A、C 待统一验收）

代码 `6b5c2e248cc4aaffc34b8193b506964f92fb6304`，仅测试。原始目录 `/tmp/oa053ai.2c3b807`（d），candidate 三个文件 SHA256。按 §4 B 同候选组合验证，以下三组独立隔离数据，未把运行次数相加计为多个场景。

|冻结要求|实际证据|
|---|---|
|双副本 20 并发、正常 cap=3、跨午夜不重置|TestHotReplica 起两个独立本机 DSP 测试子进程，各自 SQL 池及 Valkey 客户端，各 10 goroutine 就绪后父进程放行。共享同主体 guard 与 Lua，合成已授权 inbox。3 次成功、17 次明确容量拒绝，18 个分配（广告主、活动、行 × 两日）。升 generation 和 policy 后旧策略拒绝；一个副本重建在 SQL COMMIT 成功后丢 OK，不发布未知结果，另一副本拒旧 epoch，重建后仍满 3。TestReplicaTenantScope 同 ID 双租户错视图拒绝，各自 1 hold。|
|未知不释放、无事件封口、有效迟到与截止拒绝|TestHotSignedRelease 复用 05.3h 真实 SSP 子进程及 HTTP。三笔过期待查，先提交两笔签名接受，每步重建及同张有效第 4 票都被拒绝，余一笔未知也不能准入。最后验证 SSP 签名 absent 才 release，重建后原票准入一次。真实接受按午夜后的实际窗提交，独立连接重放结果一致。TestPairedSettlement/short 拒绝不完整上界，TestFrequencyReject 精确截止及之后首报 400。|
|异常更正不得漏账|TestHotSignedCorrection 只在 DSP 验证端口注入错误释放。独立 SSP 真实接收、HTTP 重放、签发 4 笔接受，每次核对同租户事件、应付、outbox、首曝各增一条。后 3 笔先结，首笔迟到提交并独立回查重放，实际窗 12 项，行 cap=3、committed=4、overage=1、冻结，禁止重建准入。此异常组核对 SSP 原账记录数，未执行额外 DSP 资金动作。|
|故障、降额、撤回及双准入|TestHotHistory 真 Valkey 保存及容器重启，旧 run 拒绝，重建含历史和未决；TestHotGuard/HotRebuild/HotCommitUnknown、TestSettlementFence 覆盖 TTL、丢键、未知提交、降额及冻结。独立 TestFrequencyTwenty 真实 DMP 票、mTLS、SSP 签名拍卖、DSP 3 胜出及曝光、17 封口补偿、20 撤回关闭、3 次历史提交。三笔支出共 21 micros，预算丢键仍 pending，19 对退役、1 对锁定。|

GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly。DSP frequency 目录 `bash "$d/restart"`（独立回环 SQL/Valkey，ready/done 重启），run 内 `go test -p 1 -race -tags frequencylive,budgetpair,frequencypair -count=1 -v -coverpkg=./...,../lease -coverprofile=$d/core.out . ../lease` 133/133，SSP `go test -race -tags frequencylive -count=1 -v -coverprofile=$d/render.out ./internal/ssp/render` 30/30、90.2%。仓库根 `PAIR_RETIRE=1 PAIR_DROP=reservation bash dmp/scripts/synthetic/consent.sh --frequency` 46/46，均无 FAIL/SKIP。combined 合并同候选 core 与 issue-* 同语句，frequency 564/611、lease 1421/1533。static.log、core/render.vet 和 .lint 均通过。red 初测同租户第 2 笔未取得终态，扩展 SSP 隔离 issuer 逐笔检查前后累计条数；初版子进程顺序处理已改为各 10 并发并重验，修复 lint 后仅计最终 core.log、render.log、verified。

本地同机进程验证，双副本故障为协议丢确认。未验证跨主机容灾、线上供应商、真实身份/资金、生产吞吐。未改变上限、生产路由或默认开关。下一步 05.4 和统一门禁。

### 05.4a 按租户启用与暂停，A 算法复验

候选 `3454e715826962d2b11aa1e9f5f09f70a347fafc`，仅 targetinglive。真实管理 handler 发布后，审批和启用分开。受信装配在事务内锁定所有行并复核真实发布版本和审批，按租户、manifest clock、整版摘要与 coarse-preview/v1 显式启用。关闭选择暂停；先关闭后迟到启用、重复暂停、旧版重建、撤权均不能恢复该版。新发布须重新审批、显式启用；旧暂停不影响新版。无生产迁移或路由。该开关没有频控表写权限需求，也没有回退到旧出价逻辑的分支；未在本轮将发布库与真实频控 hold 联库做切换试验。

- 原始目录 /tmp/oa0534a.5783c8e（d）。red.log 证实仅审批就得到 200 和候选；trial.lint、second.lint 为 contextcheck/复杂度，均已修复。dsp 下 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly，`bash "$d/test" final`，隔离 MariaDB 13.1 全部 DSP up 与 Valkey 9.2，退出后停止自建资源。run 执行 `go test -race -tags targetinglive -count=1 -v -coverprofile=$d/final.out ./internal/dsp/{control,adapter/http,decision,targeting}`、同标签 go vet、golangci-lint。final.log 顶层 100/100 零跳过，exit 0，依次 89.6%、85.6%、89.0%、98.4%，rollout_live.go 15/16，lint 0。
- TestRolloutPausedByDefault、TestPreviewRollout、TestPublishedSlate、TestPublishedTargetPreview 走真实签名回环 HTTP；错租户/能力/版本、未启用、草稿漂移、暂停/撤回均保持关闭。403 空正文且无观察回调；200 只有机会 ID 与 nbr=2，均 no-store。TestLegacyTargetingJSON 旧 JSON 回读等价并拒绝未知扩展。TestAuthorizedProjection 未授权不调用信号源；TestSignedTargetPreview 和 TestTargetWithdrawalAndReplay 核对伪造身份/精确位置、日志和二次复核。此入口无训练或缓存写入接线，不据此推断全域数据出口。
- TestFrozenContext，seed 5001，每档 1000 次，共 3000/3000 有序候选、首选及无候选均与独立全扫相同。100/1000/10000 行分别召回 36185/348977/3549173，精筛 25692/255880/2569279，各 110 次无候选。race 下的均值只供诊断。冻结 A 算法判据通过，B 证据沿用 05.3ai，未作同候选全量复验。C 同机同负载、cap/unknown、独立机 300 QPS × 30 min 等尚未验收，仍 Draft。

### 05.4b 非 race 对照及暂停时的持久占用

基线 `15bc4ee27e82bba24a44035ea09463e4a2844212`。本机 Apple M4，10 逻辑核，16 GiB，macOS 26.7.3，Go 1.27.5 darwin/arm64。证据目录 `/tmp/oa054b.15bc4ee`（d），host 为恢复后复核。GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly。dsp 下 `go test -tags targetinglive -run '^TestFrozenContext$' -count=1 -v ./internal/dsp/decision`（run、log、status=0）。seed 5001，每档同请求先索引后全扫，候选顺序、首选、无候选 3000/3000 一致。以下为一次非 race 进程内算术均值及每档累计量。

|规则|请求|全扫|召回|合格|空|索引 µs|全扫 µs|
|---:|---:|---:|---:|---:|---:|---:|---:|
|100|1000|100000|36185|25692|110|12.737|38.343|
|1000|1000|1000000|348977|255880|110|67.627|257.735|
|10000|1000|10000000|3549173|2569279|110|810.951|2722.815|

测试提交 `5b4ebafeb99c45af503a57fd34b638700f40faaa` 仅增加两份测试。独立 MariaDB 13.1 应用 DSP up 和 frequency/inbox 测试表，独立 Valkey 9.2。dsp 下 `bash "$d/pair" final`（pair-final、pair.status=0），标签 frequencylive,frequencypair,budgetpair,targetinglive,rolloutpair。先 go test -race -c 构建频控子进程，再以 -race -count=1 -run '^TestRolloutHolds$' 运行 control。真实管理发布、签名回环预览与独立频控进程共享库和受信 tenant/line ID。fill、paused、republished、enabled 各自从 SQL 重建 Valkey，3 个原始 held 回执和 9 条分配均保留，各阶段用不同新机会验证 errCapacity 且票据未消耗。旧版暂停及重发后一直 403；新版显式启用前 403，启用后预览仅 no-bid。频控用合成许可与固定时间，未把两条入口当成同一生产请求或重新验收 B。

pair-red 缺 worker；trial 真库通过后 lint 报复杂度及签名测试缺标签，拆出 rolloutRequest 并补齐 frequencypair。最终 vet/lint 均通过。check 的 control.log 42/42、89.6%，rollout_live.go 15/16。hot.log 六项仅覆盖频控包 48.6%，hot_live.go 47/54。另在 dsp/internal/dsp/frequency 用 pkg/check 按 frequencylive,budgetpair,frequencypair 运行独立包 race 全测，pkg/frequency.log 63/63、92.0%，无跳过，未将不同标签覆盖率合并。脚本仅停止各自隔离容器。

C 仍待实际入口同负载 cap 拒绝、unknown、延迟分位数与原门禁。按 SPEC01 A03 和 release-gate strict，独立机 300 QPS × 30 min、540000 实发、完整操作 P99 ≤100 ms 及错误、账务、安全、恢复和证书轮换要求不变。本机 ≤10 min，以上均值不证明正式压力通过。

### 05.4c 同机有界负载对照（Draft）

代码 7994b5e45201f08f60d6c24897389dd6092a0679。仓库根执行 `bash dsp/scripts/synthetic/targeting-load.sh`，非 race 退出 0。原始证据 `/tmp/oa054c.3b4c1e0/oa05load.jrfbKPVP/{environment,run.log,status,stopped}`。Apple M4 10 逻辑核 16 GiB，Darwin arm64 Go 1.27.5，GOMAXPROCS=4，Docker 8 CPU / 8290402304 B，独立 MariaDB 13.1、Valkey 9.2-alpine，两容器已停止。每 40 ms 投放 4 个，最多 4 并发，目标 100/s，每组 200 次约 1.97 s，交叉次序减少顺序偏差。下表为各组 P50/P95/P99，单位 µs，排期耗时含队列等待。两个独立入口，不能相加推算整场拍卖。

|顺序|匹配|HTTP 或双准入操作|从排期至完成|
|---|---|---|---|
|全扫 1|43/67/78|6702/9002/11501|8750/11093/13719|
|索引 1|50/71/84|7597/9666/10947|9417/11716/12637|
|索引 2|40/69/118|6756/9124/10401|8689/11093/12475|
|全扫 2|46/69/83|7200/9108/10195|9276/11249/12339|
|SQL 1|—|14277/16020/19735|16020/18084/21809|
|SQL+Lua 1|—|14334/17138/19581|16082/18279/21624|
|SQL+Lua 2|—|14150/16482/21417|16046/18126/23496|
|SQL 2|—|14144/15751/18931|15895/17788/21029|

- 签名回环 POST /openrtb2/bid，实发/有效 800/800，失败 0。每组先另预热 8 次。真实管理发布 30 行，同轮同机会及正文、独立签名 nonce、相同授权与版本复核，全扫仅移除倒排召回限制。每组精筛输入 6000→3500，减少 41.7%，合格均 2500，空候选均 50，逐请求排序和首选相同。匹配仅计 Index.Match，HTTP 包含发布复核且一律 no-store、no-bid。小清单未见稳定延迟改善。
- 双准入实发/有效 800/800，失败 0。每组另预热 40 次。相同请求结构、限额和时序，独立租户键与合成许可夹具，20 租户各 10 个机会、风险 7。两侧均经真实 Valkey 预算及 SQL 频控，候选额外经频控 Lua。每组持久 ready 60、明确容量拒绝封口 140、unknown 0，逐租户 3 hold、两预算范围各余 30。另两组各一次 COMMIT OK 丢失，两次均 unknown，只读查到 ready，issue 0、容量拒绝 0。未在此负载中接入真实 DMP 授权或实际发行。
- 定向验证日志根 `/tmp/oa054c.3b4c1e0`。初版未用变量与 contextcheck 已修复。DSP 模块 `go test -race -count=1 -v -coverprofile=... -tags targetinglive,loadpair -p 1 ./internal/dsp/{control,adapter/http,decision,targeting,loadcheck}`，httpcov/res 顶层 103 通过，覆盖 89.6/85.6/88.1/96.9/100%。frequency 包用 frequencylive,budgetpair,frequencypair,loadpair，pkg/final/frequency.log 顶层 65 通过 92.1%。均零跳过，同标签 vet、golangci-lint 通过。旧 JSON、暂停切换、错域/撤回与重放、拒绝自报授权、用户字段及 IP/精确坐标、未授权不读投影负控通过。预览无训练或信号缓存出口，不推及外部系统。
- A 固定种子 5001 再验 3000/3000，B 沿用 05.3ai。C 本地分段对照已测，统一端到端同负载、独立机 300 QPS × 30 min、SPEC01 release-gate 原阈值及同 SHA 全仓门禁尚待。保留 2/3，不作生产 SLA 结论。

### 05.4d 同一签名拍卖的定向、双准入与结算（本地合成，Draft）

实测代码 `3cedba0089be22834fb5228f40698f564920a45b`。在仓库根设置 `GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly`，依次执行 `PAIR_TARGET=scan PAIR_RETIRE=1 bash dmp/scripts/synthetic/consent.sh --frequency` 和 `PAIR_TARGET=index PAIR_RETIRE=1 bash dmp/scripts/synthetic/consent.sh --frequency`。原始日志根 `/tmp/oa054d.9f71ed9`，scan / index 退出均为 0，目录 consent.VHeSkalu / consent.w7CcanWi。每组 46 项顶层 race，零失败零跳过，包含同一个 TestFrequencyTwenty，各自独立的 MariaDB、Valkey 和测试进程。DMP 与 DSP 收件端独立进程，SSP 与 DSP 拍卖在同一测试进程经回环 HTTP 通信。

- 每组同机一次 20 并发。固定租户、机会及席位，隔离重建资源。20 条受签名约束的 OpenRTB 正文按机会顺序汇总，SHA256 前 16 字节均为 `a068dfb0cfea9e90973b35264b462b23`。签名、票据、预算预留与时间独立生成。并发抢占下不要求两轮同三个 ID 先到。
- 存量独占预算行各 100 micros，实际上传 PNG、发布活动、素材和 20 行，批准完整策略和启用版本。受信测试装配只提供设备、语言、运营商、OS 四个合成字段，未从请求读取身份或 Geo。两组使用相同的规则、原生资格排序和发布复核，全扫只移除倒排过滤。独立频控票据和预算仍是必要条件。受限预绑行只能在完整清单的唯一首选与它相符时进入原发行流程。缺失、错租户、过期或选中另一行的上下文在真实签名 HTTP 下无出价且零 hold。未引入训练或信号缓存，未验证外部数据源和生产授权。
- 原无测量链红测缺 timing.json。首次联测中 DSP 有 3 个 bid，SSP 因占位白名单与实际上传不符全部拒绝。改为竞价前由可信装配固定 PNG 原字节摘要、租户资源引用及落地页，保留交易所原校验。原始失败见 red、try2。lint 初次函数复杂度超限已拆分。

|模式|实发/有效/失败|召回/合格|匹配 µs|DSP handler ms|SSP /auction ms|
|---|---|---|---|---|---|
|全扫|20/20/0|400/20|93.834/233.875/249.208|75.377/106.193/107.735|78.361/10948.067/10948.321|
|索引|20/20/0|20/20|27.208/123.458/201.708|76.253/104.286/106.061|78.481/10865.820/10866.061|

P50/P95/P99 取第 10/19/20 项。匹配仅含 Index.Match，DSP 含验签、两次发布状态核对、双准入与响应。SSP 从首次 HTTP POST 到读完响应，包含赢家登记后等待预定 Earliest 才可返回 token，不含后续曝光及通知。两组 DSP P99 均超过 100 ms，SSP 尾部约 11 秒。带 race 和覆盖探针的小批数据没有证明正式性能通过，不能扣除等待后代替验收。

每组 3 个真实返回 token 均实际曝光并重放，17 个明确容量拒绝经封口和预算返还，准入 unknown 0。丢曝光回复、撤回待核清、撤回后按历史事实提交、签名通知回滚及丢 204 均经过原测试断言。源应付与支出逐行相等，3 × 7 = 21 micros，每个预算范围退役未用 1979。重启保留 20 个已消费票据、3 个已提交 hold、17 个封口检查点。脚本另有单独拒绝用例，不并入这 20 个机会。准入 COMMIT 丢确认见 05.4c 独立故障证据，未在该批注入。

定向验证记录（同一源树，原始命令与退出状态在日志根）：

- `static`、`static.log`、`static.status` 下默认和组合标签 frequencylive,consentlive,frequencybridge,budgetpair,targetinglive,loadpair 的相关 go vet、golangci-lint 均通过，旧 bridge 标签亦可编译。未改生产默认。
- `core/run` 下 frequencylive,budgetpair,frequencypair 真库 frequency/lease race 顶层 133 项；`http/httpcoverage` 下 targetinglive,loadpair race 顶层 103 项，无跳过，含旧 JSON、暂停、隐私和 A 3000/3000，也随包运行了原预览负载测试，不将其计作联合测量。verify.status 为 0。
- `unionall` 按源码块去重合并 core/core.out、http/http.out 与每组 issue-*.out、dsp-*.out 的命中，分别见 scan.full 和 index.full。两组最低 frequency 92.1%、lease 92.6%、control 89.7%、decision 87.9%、targeting 96.9%、DSP adapter/http 86.6%（漏算独立收件进程时为 76.5%）。新增 auction_pair.go 13/13，SSP frequency_auction_live.go 57/66。独立脚本 DMP consent 426/482、SSP media 557/642、DSP receiver 471/548。不同标签的联合覆盖仅说明本轮相关代码，不能替代统一候选默认及真库门禁。
- 冻结 A/B 本地证据已具备。C 的同笔合成链和隐私负控已测，独立机 300 QPS × 30 min、无性能门禁回退及生产 SLA 仍未证实。保留 2/3，Draft / release-blocked。下一步同候选全仓门禁。

### 统一候选验收 · 2027-01-02 JST · Draft / release-blocked

实测 `8e04b2873e9d6c7f0777fdcc0a22833e8ab27763`。本地可执行检查均通过，冻结场景 **28/31**（原 24、04 B/C、05 A/B）。仍缺 04 A 真实代表性自然流量标注、04 D 正式性能及上线条件、05 C 无性能门禁回退证明。未放行生产、R0 或 SLA。

- 证据根 `/tmp/oa05final.CvWRq4SL`。repo、extra、spec5/tree 三个隔离克隆，验后 SHA 一致且工作区干净。主清单 `all`、`supplement` 和专项 `spec5/verify`，对应 status 62 + 12 个命令退出 0，包含准备和重复执行。每项保留 cmd、log、time，核对结果见 checked、spec5/checked、skips.tsv。默认覆盖命令先单独执行，时间按日志创建和退出文件时间记录。final-check 核对前后容器清单一致。245 个证据文件经 `shasum -a 256 -c SHA256SUMS` 通过，清单 SHA256 为 `56b8d5e890aee4cd2d0c4a2043e90c4b8321eb430c9f0e2e17d18244be96d9a9`。
- `make coverage COVERAGE_FLAGS=--check` 和 `make coverage-integration COVERAGE_FLAGS=--check` 固定核心逐包 ≥85% 为 45/45、37/37，targeting 均 102/104。全部插桩语句分别 14125/17127、12697/15170。五模块 `make test` race 顶层 650 通过，84 个环境跳过按包名与测试名逐一核销至真库 83、Jaeger 1。integration-race.raw 顶层 660 通过，零失败零跳过。独立 nonce 10 次，RBAC 31 项 728/806。默认三服务命令依赖与基线以来变更文件求交，49 个带标签的 Go 实现文件均未进入默认构建，SSP 四个兼容接点仍编译。
- `console/scripts/run-e2e.py --revision HEAD --check-scenarios` 场景 1–16 全过，mandatory_missing 空，api_substitutes=false，3 个浏览器测试。另验 02 owner/agency/publisher/finance、03 signed/projection/joint/attribution/paired 及授权恢复链，按冻结场景仅各计 4。04 真浏览器 B 事件/应付/outbox/观察均 11、27500 micros；C 两租户、工单 10 项、品牌许可与签名请求通过。04 A/D 仅合成统计、回退负控及 10 轮 off/shadow 每侧 200 个 HTTP 200 和回执，不计真实 A/D。
- 05 A seed 5001 三档共 3000/3000，B 真实双副本、Valkey 重启、未知占用、签名封口、迟到纠正及冻结复验。core/core.log 133 项，core/render.log 30 项，contexts.log 103 项。rollover 四阶段保持 3 hold、9 分配。bounded 独立负载和两次 COMMIT 丢确认均按原断言通过。scan/index/missing-runtime 各 46 项，无跳过。每组真实 20 票三笔成交、17 封口、原始支出 21 micros。正常重启退役 20 对；丢键组两次查证仍 pending，退役 19 对、冻结 1 对。分标签语句并集见 spec5/unionall、coverage-{scan,index}.log，取两侧最低 frequency 92.3%、lease 92.6%、control 89.7%、decision 87.9%、targeting 96.9%、DSP HTTP 86.6%、新增 auction_pair 13/13，SSP frequency_auction_live 57/66，DMP consent 426/482。
- 05 C 同机同正文集合 `a068dfb0cfea9e90973b35264b462b23`，每侧实发/有效/失败 20/20/0，cap 拒绝 17、准入 unknown 0。全扫/索引召回 400/20，合格均 20。匹配 P99 为 256.375/116.333 µs，DSP handler P99 **108.347/112.160 ms**，均超过 100 ms。SSP /auction P99 **10109.882/9939.828 ms**，包含预定 Earliest 等待。保留 05.4d 原测，未扣等待。联合入口脚本固定 race 和覆盖探针，回归期间同机另有隔离测试，不能据此认定性能变化原因或满足正式阈值。非 race 分段仅诊断。未进行独立机 300 QPS × 30 min。
- make lint、vet、标签检查、migration-check、部署脚本 91 项、五模块独立 tidy -diff 与 verify、SSP/DSP Linux amd64、actionlint 七工作流通过。Console 17/17、UI 37/37、consoleui race 通过，两端 npm audit 零漏洞。govulncheck 五模块及四个浏览器 E2E 使用的服务二进制未报漏洞。未触发远端 CI。
