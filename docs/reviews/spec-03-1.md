# SPEC-03.1 · 本地合成契约 v1

起点 main ca2c9e8011e10e3b928c98d92da0b7d80a6c99e4（含 01、02）。遵循 [SPEC-03](../specs/commercialization/03-measurement-contracts.md) 和 [统一标准](../specs/commercialization/README.md)。DMP 维护者执行授权，SSP/DSP 维护者执行最小化与各自事件映射，安全与数据质量复核，隐私及生产负责人批准真实来源、地区策略、保留期限、密钥与上线。以下数值限合成验收。无服务接线、生产配置、迁移或账本改动。

## 输入与用途

现有 identity/policy.go 只做标识分类和校验。SSP adapter/http/server.go → auction/engine.go 的 user/device/regs 为原始 JSON。新路径只允许入口短暂解码，未知 GPP 版本、适用 section 缺失、TCF 不完整、信号冲突、no_identity 或撤回均拒绝身份。禁止将历史透传当作许可。CMP 和伙伴提供信号，不能签发内部决定。

|用途|最少输入和接收方|失败或越权|
|---|---|---|
|contextual|独立合同许可下 SSP → 指定 DSP，仅 media_type、正整数 width/height、受控语言码 language。供给链另按下节授权|无合同拒绝请求。无身份时禁送标签、伪名、原始 DTO 和精确位置|
|audience_lookup|DMP 对受控 subject_ref 求值，仅向指定 SSP 返回授权标签|不查、不返回，不能复用旧缓存|
|audience_disclosure / frequency|每个 DSP、用途分别授权，分别最小化标签或有期限用途隔离伪名|禁出站、禁读写频控身份状态|
|measurement / attribution|SSP、DSP 分别记录允许的事实，按用途许可关联短期引用，分析端仅见必要列|禁身份关联，已确认财务事实保留|
|training / export|默认关闭。训练需另授用途，导出另需 02 资源授权及水位快照|禁止以计量许可代替，拒绝跨租户或跨组织|

原始邮箱、电话、IP、原始同意串、可重用断言不进事件、日志、指标或训练集。日志仅低基数结果码。合成数据独立库和凭据，synthetic=true 由可信入口固定。测试保留至本轮结束，清除可关联样本、缓存、DLQ 副本和训练派生物，保留无原值审计计数。不可逆汇总仅保留不含标识和关联键的粗粒度计数，小组未获披露策略批准不导出。生产期限未定，禁止启用。

## ConsentDecision 与撤回

[无签名字段金样](../../identity/testdata/measurement-v1.json) 的摘要是占位符，绝不可用于授权。DMP consent application 独占 ConsentAuthority。identity 只承载共享契约和校验。DMP 持久化许可、版本和 tombstone，复用 gate/gate.go、revocation/journal.go 和 DMP 000001 的 dmp_identity_revocation、status 表做后续适配。现有查询屏障尚不证明跨服务 handoff 完成。

- schema_version=1，issuer=dmp。tenant、provider、region、purpose、recipient 从可信租户配置和服务身份约束，subject_ref 为受控引用，仅匿名上下文可空。decision=allow/deny，未知即拒绝。policy_version、consent_revision、deny_epoch 分别是策略、授权修订、共享拒绝代次，正整数，不回退。版本不符拒绝并重新取证。
- request_binding 唯一绑定本次请求和 imp，normalized_digest 为规范化授权输入的 SHA-256 小写十六进制摘要。key_id 指定受信签名键。03.2 需固定规范化字节金样、验签及 mTLS 身份。UTC 时间满足 issued_at ≤ now < expires_at ≤ min(issued_at + 60s, 上游许可截止)。无正有效期拒绝。缓存键覆盖全部作用域、绑定、摘要和版本，不能续期或替代实时检查。
- 每个用途和接收者执行 admission → finalize → handoff。两次均实时核对作用域、有效期、签名、修订、epoch 和撤回。finalize 是授权提交点，提交时须同时登记有界交付租约。撤回先设共享 deny fence 并推进 epoch，拒绝新 admission 和尚未 finalize 的旧请求。已提交交付须等送达或有证据取消，超时、掉线和重启未知均 pending，不能用 TTL 当作取消。排空、持久化撤回并确认各副本生效才可确认撤回。恢复先重建拒绝状态，未就绪拒绝身份。已披露不可收回，禁止后续复用并传播删除。

## 单 imp 和事件

03.2 SSP 负责 OpenRTB 2.6 source.schain，合成 v1 接受 ver="1.0"，complete、hp 为整数 0/1，nodes 按原序 1–16 个，asi 为合法域名 ≤253 字节，sid 非空 ≤64 字节，首期不透传可选字段。拒绝非法类型、超限、重复规范化 (asi,sid) 环路。缺失或未验证标 unknown，保留来源及完整性，不造节点。仅授权最小透传。04 独立校验卖方，06 不签发许可或处理链，13 扩展多 imp/pod。

- envelope v1 的 tenant、source、event_id 构成去重键。event_type、occurred_at/received_at（UTC）、synthetic 必填。auction_id、imp_id、bid_id 在对应阶段产生后必填，未知不得补造。config/policy/model/experiment_version 缺项显式 null，consent_decision_ref 仅为不可重放引用。金额仅适用时成对给出 currency 与整数 amount_micros，冲正另记关联原条目的负向事实。
- 机会、出价、胜、负、加载、曝光、可见、点击、计费、转化、退款各自独立。SSP/DSP 000001 的 delivery_event 与 source_event_key 保持原义。SSP 000005 ssp_click 关联曝光，DSP 000008 dsp_conversion 按订单最新版本计净收入。支付以各自账本为准。现有 config、notice 和 billable outbox 用途不变。03.3 由源事务追加分析 outbox，ClickHouse 仅作独立投影。同键同内容无操作，异内容或未知版本隔离，确认后推进 checkpoint，迟到修订保留版本。影子双读可停、按水位重放，禁止回退至旧身份许可。

## 冻结真实场景与证据

保留默认 41/41、真实 34/34 逐包 ≥85%，新增核心同门槛。保留原 16+4，新增以下 4 项均必测，目标 24/24。本轮新增真实场景 0/4，未执行。

1. 两副本相同修订，实测错签名/作用域、过期、断联、撤回与 finalize 双顺序、未知交付及重启恢复，逐出口检查无泄漏。
2. 单 imp 经 SSP 到 DSP，检查合法链、缺失、错版本、越限、环路、禁止透传与纯上下文降级。
3. 两租户同 ID，真实源事务到独立 ClickHouse，重复、乱序、坏版本、丢回复、崩溃恢复、迟到退款逐事件核账。
4. 固定 UTC 截止及 USD，与 deployments/demo/performance.sql 对比。两次曝光、一次点击、成本 2000 micros、一次购买 6000 后退款 1000，CTR=0.5、CPC=0.002 USD、ROAS=2.5。归因窗 [点击,点击+7天)，满 7 天成熟，零分母未知。验证撤回删除、合成隔离和越权导出拒绝。

候选 544ab53b1d2761ae215a775b673fe40682da9bbb。首次 lint 因函数复杂度 17 超限，拆出读取后复验。go test -race -count=1 -run '^TestMeasurementV1' -v ./identity 通过 2/2，go vet ./identity、golangci-lint run ./identity 通过。只验证金样字段和时间边界。未运行全量门禁、真实依赖或生产互操作。

## 03.2 · 签名契约与签发边界

- e4ba61dbc195b7be8b5e6bb46d0e67cab4427d08 固定 [v1 字节金样](../../identity/testdata/consent-v1.txt)。域分隔行 open-ads/consent/v1/Ed25519，字段顺序见 identity/consent_signature.go，单行 ASCII、十进制整数、UTC RFC3339Nano，每行含末尾 LF。分离式 Ed25519 原始签名。验签者按独立可信作用域的 key_id 查 DMP 公钥，禁止请求指定算法或公钥。测试先因缺少 SigningInput 和 VerifySignature 失败，添加实现后验证改签名、改字段、未知和截短密钥、错请求、错版本及过期拒绝。相同请求的重复验签不提供一次性消费保证。
- 36d25d4bd7797d070b1fca47573fe0a91652ec3a 新增 DMP application/consent。仅 DMP 生成断言，拒绝原始标识，采用规范化 64 位小写十六进制受控引用。03.1 中 ephemeral-a 仅为共享格式示例，不可直接签发。签发期限取上游与 60 秒的较小值，授权检查结果未知则丢弃签名。先测缺少 Authority，后用注入的授权回调核验。将该包加入受控核心清单，原有 41/34 全部保留，扩展分母 42/35，阈值仍为 85%。
- go test -race -count=1 -cover ./identity ./dmp/internal/dmp/application/consent 通过，分别 92.3% 和 100%。两包各自 vet 和 golangci-lint 通过。均未注册服务或启用生产密钥。验签不能取代 mTLS、实时检查和交付确认。

### 03.2 · 隔离授权原型与撤回初始栅栏

候选 `37bc3903dc940a0c746c98622b26d1eb01539aab`，仅 consentlive 标签装配。合成操作方预置每租户每个受控引用一份不可覆盖的精确请求许可。MariaDB synthetic_consent 存作用域字节、截止时间和 deny_epoch。DMP 持共享锁读取完全匹配的许可，复用 gate.Admit/Finalize 保护内部签发查询。签名在检查成功后才返回。此处未开放 HTTP 或生产路由。

BeginDeny 先以单条 SQL 写入不可逆 tombstone、清除许可并仅首次推进 deny_epoch，再写共享 Valkey deny。SQL 未确认时不得返回成功，同主体重试。缓存失败时 SQL 仍阻止新签发，重试或 Recover 可修复漏写，重建时先写拒绝再发布运行期 gate epoch。两种 epoch 分别服务于主体撤回与缓存重建。合成 SQL 表只用于本实验，不能代替既有 ClickHouse 撤回事实与 journal，禁止在共享生产 keyspace 运行本恢复器。

- `sh dmp/scripts/synthetic/consent.sh` 从空库运行 MariaDB 13.1、Valkey 9.2，随机回环端口、独立临时卷，结束自动清理。四项必测 race 全过，无跳过。TestConsentLive 两个独立连接与租户、精确请求绑定和拒绝覆盖。TestDenyOutage 通过不可达端口注入断联，另一个客户端仍拒签并修复共享拒绝。TestConsentFailures 检查 SQL 取消、短期限和在途撤回。TestConsentRestart 实际重启两容器，保留 SQL、清空易失缓存，重建拒绝且另一租户仍可签发。
- 首次先测缺少 Synthetic，lint 首报未检查 rows.Close。修复后首轮三项通过但仅 66/85 条语句，门禁失败。补失败路径后已提交候选复跑，前后进程按同一语句块取并集 76/85（89.4%）。临时证据 `$TMPDIR/consent.E8bTLW70`，首次不足见 `$TMPDIR/consent.m1AAYYZi`。
- 同候选 `go test -race -count=1 -cover ./identity ./dmp/internal/dmp/application/consent` 分别 92.3%、100%。两包 `go vet -tags consentlive`、`golangci-lint run --build-tags consentlive` 通过。test_core_coverage.py 3/3，`make coverage COVERAGE_FLAGS=--check` 默认 42/42。未重跑全量集成 35 包或既有 20 E2E，新增真实 0/4。

BeginDeny 不代表撤回完成。当前仅覆盖签发时检查，同一进程内两客户端，未完成跨进程交付租约、未决排空、缓存断言每次出站重验、真实来源规范化摘要生成、mTLS、生产密钥轮换、单 imp schain 与入口最小化。已签断言在密码学上可重复验签，禁止据此单独放行。移除标签即可停用隔离适配器。

### 03.2 交付登记与排空（2026-12-29 19:11 JST）

代码候选 `7130bfb07ae8eedf1f0666c836fc5fca8d126f75`。沿用 consentlive 单份不可覆盖的精确许可。Admit 只预检。Finalize 在 MariaDB 主库锁定许可行，与 BeginDeny 串行，实时核验签名、范围、版本、epoch、期限、拒绝状态和 Valkey gate，同事务按范围摘要唯一登记 ready，最长两秒且不超过断言期限。重复登记不续期、不重开，登记成功本身不能发送。Send 复核后仅一次抢占 sending。撤回后 ready 可原子取消，sending 只接受匹配回执，查不到则持续 pending，包括超时、断联及进程崩溃。Drained 仅确认该主体已拒绝且本地交付表排空，不能代替所有副本确认或下游删除。

- 先测分别缺 Admission 与 Outbound。初步登记测试重启前覆盖 82.0%。补交付与故障后，提交候选复跑 `sh dmp/scripts/synthetic/consent.sh`，隔离 MariaDB、Valkey 空库建表与实际重启，race 必测 8+2 全过，零跳过，合并 173/198（87.4%）。原始记录 `$TMPDIR/consent.TYjY2ptg`。
- TestHandoffOrder 用两个独立 Go 测试进程，各自装配 DMP application 和独立连接池。验证先拒绝再登记、并发重复登记后撤回、撤回后拒发和重复取消。TestHandoffInvalid 覆盖错签、错范围、过期、epoch 改变。TestHandoffFaults 注入登记 SQL 失败、错误接收者和不受信客户端，日志中 TLS 握手失败符合预期。
- TestDelivery 并发争用只产生一次 POST。TestLostReceipt 在接收方写入回执后断开，另一租户同引用独立过期和取消。TestReceiptRestart 重启后只用 GET 回查，重复确认无重发。仅回环 TLS 1.3 双向认证，传输不透明票据，接收方使用同一隔离库独立表。未验证独立接收方存储、生产服务进程、实际身份载荷或全部出口。没有可证回执的 sending 仍需后续人工核查机制。
- `go test -race -count=1 -cover ./identity ./dmp/internal/dmp/application/consent` 分别 92.3%、100%。`go vet -tags consentlive ./dmp/internal/dmp/application/consent` 和 `golangci-lint run --build-tags consentlive ./dmp/internal/dmp/application/consent` 通过。仅测试标签与隔离脚本变动，未复跑默认 42、集成 35 和既有 20 E2E。新增冻结场景仍 0/4。

### 03.2 单 imp 合成 HTTP 场景 #2（2026-12-29 19:19 JST）

解析及核心清单 `de4b372ed7823907a198f67fcaa176a338067cc4`，实测代码 `861669d5aaf6dd80fe7ad6be072a52aabde6503b`。冻结新增 **1/4**，本次只计 #2。

- `go test -tags measurementlive -race -count=1 -v -run '^TestSingleImpHTTP$' ./ssp/internal/ssp/adapter/http` 通过 10/10 子例，无跳过。工作区同一测试进程两个独立回环 HTTP 服务。签名 POST /openrtb2/auction 使用已激活合成清单，SSP 验签、核对供给和广告位，按 DSP ID 与 URL 限制扇出，重新签名 POST /openrtb2/bid。DSP 真实座席验签、解析、最小请求体逐字节比对，采用默认无出价处理。成功用例同时断言 DSP 收到一次并返回 200。没有实际投放、预算或账本操作。
- 合法双节点顺序、大小写归一、可选字段剥离、缺失链、禁止透传、未列入合同的 sid、错误类型、错误版本、环路、长度越限与缺少上下文合同。另直接请求 DSP，未签名 401，合法签名附加 user 400。最小载荷仅新拍卖 ID、固定 imp ID、banner 宽高与可选精确授权链。未传 language。合成敏感值未在捕获的服务日志出现。04 可复用 `identity/schain.Read` 和测试金样，Origin 为 source.schain，Trust 始终 unknown，缺失链为 nil。域名采用 ASCII 多标签，sid 拒绝空白与控制字符，输入限 256 KiB、深度 32、节点 1–16。
- `go test -tags measurementlive -race -count=1 -cover ./identity/schain ./ssp/internal/ssp/auction ./ssp/internal/ssp/adapter/http ./dsp/internal/dsp/adapter/http` 依次 95.2%、85.7%、86.6%、86.3%。上述包加 ./dsp/measurementtest 的 `go vet -tags measurementlive`、`golangci-lint run --build-tags measurementlive` 通过。首次缺解析器与 DSP 装配，lint 报复杂度等问题，拆分后通过。默认首轮 42/43，auction 84.88%，标签下 DSP HTTP 83.3%。补端点错配、签名后非最小请求与超限测试，候选 `make coverage COVERAGE_FLAGS=--check` 43/43（含新增 schain 72/74）。记录见 `$TMPDIR/measurement.imSo9upZ` 下 default.log、tagged.log、default-final.log、tagged-final.log、http.log。
- 仅 measurementlive 显式组装，原默认入口保持兼容。此路径只测上下文 banner，身份一律关闭。未接入独立身份出口、训练或事件存储，未证明生产 mTLS、跨进程服务或完整日志链。#1 仍须独立接收服务、分用途实时门禁和逐出口验收，既有回环票据不计。未重跑真库 35、原 20 E2E 或其余 3 个新增场景，最终目标 24/24。

### 03.2 冻结 #1 的单出口检查点（2026-12-29 19:26 JST）

出口 `1b3049d94ea79162828d1329fc8b52bf385d3988`，收窄传输日志并复验 `1e93929710bc2407e8aa81aa79429428de74ffac`。仅 consentlive，新增 E2E 仍 **1/4**（#2）。

DMP 按独立预置的 audience_lookup、ssp-a、测试地区与提供方绑定完整许可范围。签发和实时 Admit 后，另一 DMP application 测试进程可在相同授权主库 Finalize，发送副本在抢占时再次校验。TLS 1.3 双向认证 POST /internal/v1/synthetic-lookup/{ticket} 只携一枚固定合成标签。独立编译的 SSP 测试进程仅继承接收库地址和凭据，启动管道预绑定证书和用途隔离票据。SSP 严格校验载荷后使用现有 decodeSegments，独立 MariaDB 仅存唯一票据与匹配位。GET 仅确认回执。未向接收方传递授权签名或原始信号。

- `sh dmp/scripts/synthetic/consent.sh` 两个独立 MariaDB 和 Valkey，race 11+3 必测全部通过。TestLookupExit、TestLookupFence、TestLookupSend、TestLookupRecovery 覆盖两个顺序、错签、过期、错接收方、未登记、缓存失联、无客户端证书、用途越权、回执丢失与重启。接收方已提交后断开，撤回保持待排空，重启三容器和进程后凭回执排空。前后各两条记录。标签覆盖按包同语句取并集，DMP 186/211（88.2%），SSP 单测 74.1%，加入独立服务进程后 77/85（90.6%）。证据 `$TMPDIR/consent.vfKbI3Eo`。
- 两包 `go vet -tags consentlive` 和 `golangci-lint run --build-tags consentlive` 通过。`go test -race -cover -count=1 ./ssp/internal/ssp/dmp ./dmp/internal/dmp/application/consent` 默认分别 87.9%、100%。
- 初测缺 bindLookup。首轮子进程因测试上下文先取消而被杀，改为关闭 stdin 后等待退出且硬限 30 秒。第二轮 SSP 71/85 未达标，补真实错误路径、方法和载荷。发现默认握手错误输出回环地址，已仅记录固定类别，成功运行的前后日志扫描未命中测试地址、标签、签名字段等指定模式。

边界：新合成收件路由只验证接收和匹配，不允许标签再次使用。未接媒体请求触发的实际查询、DSP 身份披露、频控、计量、训练、导出或删除传播。其他用途只验证本出口拒绝装配，尚须逐个真实业务入口与事件检查。上下文降级沿用独立 #2 证据，未与本轮故障串联。未重跑默认 43、真库 35、原 20 E2E 或新增全量，最终目标 24/24。

### 03.2 签名媒体触发查询

候选 `f9df4fd32ca07d2c8daad293886d3540aeb0514c`，`sh dmp/scripts/synthetic/consent.sh` 在 `$TMPDIR/consent.jHDEcw56` 记录 15/15 race、DMP 201/229、SSP 收件 77/85、SSP HTTP 538/622。TestMediaLookup 启动独立 SSP 媒体测试进程，真实 POST /openrtb2/auction 验签、校验库存和来源后才触发双向 TLS 查询。只接受一种固定规范字节，SHA-256 输入为 synthetic-media/v1、NUL、已认证供给端 ID、NUL、signedSupplyBody，DMP 独立固定摘要 17cac85851be7b748ea019a3a82a8846e89e0c641c9aba9da30ef6935d28ff3e 及请求绑定 rtb-signed-1/1。该金样只表示合成操作方已登记的精确输入，未解析真实 CMP 信号。无签名 401，改 ID 或附加 user 只走匿名合同。两次重新签名的相同请求中首次匹配 SSP，另一个 DMP 实例撤回后第二次拒绝。四次合法供给均检查实际匿名 DSP 座席响应。尚无 DSP 标签披露，#1 未计通过。

### 03.2 同一媒体请求的分用途披露检查点（2026-12-29 19:39 JST）

许可 `957a9d0f2074918e1d0173f34f3ae3c5bc8490dd`，实测候选 `11feeba8e84dd02393ff57a1ee66856a0f104722`。冻结 #1 未计通过，新增仍 **1/4**。

- 合成主库在同一主体撤回行上独立预置 audience_lookup → ssp-a 与 audience_disclosure → dsp-a。披露另有精确范围、修订、策略版本和截止时间。只在首次交付前允许预置。SSP 当场确认匹配后，DMP 才能按披露许可重新签发、验签、Admit、Finalize 并抢占独立交付。披露有效期取两份许可和本次匹配租约的最早截止，且受签发上限约束。普通票据与事后 GET 回执不能开启披露。两次提交共享 deny_epoch 和主体锁，各有唯一票据。
- 真实签名媒体 POST /openrtb2/auction 触发 mTLS 查询和 SSP 独立匹配。DMP 直接向指定 DSP 独立接收进程 POST /internal/v1/synthetic-disclosure/{ticket}，只发送固定合成标签，使用固定客户端证书和独立短时 audience 签名。DSP 复用 trustedSegments，并在第三个 MariaDB 仅登记唯一回执。普通 /openrtb2/bid 仍只接受本测试的匿名最小请求，无披露许可、已撤回或丢回复时同样检查匿名响应。未把标签用于竞价决策。
- `sh dmp/scripts/synthetic/consent.sh` 三个隔离 MariaDB、Valkey，race 必测 15+4 全过，无跳过。TestMediaLookup 正常送达一次后撤回，TestPurposeSplit 检查错绑定、先匹配、独立期限、撤回后拒发和取消，TestMediaNoDisclosure 证明仅有 SSP 匹配仍拒绝且不能追授。TestDSPUncertain 在 DSP 写入后断开，保持 pending，TestDSPRecovery 重启后只读回查两次并排空。全套重启前后均为 SSP 6 条、DSP 2 条（正常与丢回复各一）。检查合成服务日志与子进程退出状态，未启用生产事件、训练、广告投放或外部服务。
- 同候选独立分包语句并集 DMP 235/266（88.3%），SSP 收件 77/85（90.6%），SSP HTTP 538/622（86.5%），DSP HTTP 428/501（85.4%）。接收包合并相应标签单测及独立进程覆盖，未借用默认覆盖。`make coverage COVERAGE_FLAGS=--check` 默认 43/43。consentlive 下 DMP consent、SSP dmp、DSP HTTP、identity/consenttest 及 measurementlive,medialive 下 SSP HTTP 均通过 go vet 和 golangci-lint run。证据 `$TMPDIR/consent.WlPfOh41`。最初 runner 漏列新测试被行数校验拦截，DSP 初次 420/501 未达标，补接收端拒绝、查询和未授权链路后复跑通过。
- 仍为单个预绑定媒体金样、固定标签与测试进程。未证明通用 CMP 规范化、生产多副本、全部用途的真实业务出口及事件/训练/导出无泄漏、删除传播。未复跑全量真库 35 和既有 20 E2E，最终分母 24 不变。

### 03.2 未启用用途的拒绝回归

实测候选 `ce7acc77f988c93faa50e8c68dc54768c22f6e1b`，仅测试文件。TestMediaLookup 在成功匹配和披露后、撤回前确认 lookup 仍能签发。SSP 与 DSP 两个 mTLS 回执原路径 GET 均为 204，只返回各自回执头。以 frequency、measurement、attribution、training、export 逐一改用途，DMP 拒绝签发、复用 lookup 断言 admission 及变更范围回查。原票据附加用途参数的 2×5 次真实 GET 均为 403，正文为空且无回执头。

TestSignedMediaFlow 为上述五种用途分别发送携合成敏感标记的签名请求。额外字段只能走独立匿名合同，DSP 按字节验证最小载荷，TestMediaLookup 的查询次数仍为 2。每次媒体进程开启 Debug 捕获 10 条 SSP auction、9 条 DSP bid 访问记录，检查用户、IP、同意串、回执标记、绑定摘要和固定标签均未出现。

`sh dmp/scripts/synthetic/consent.sh` race 19/19，重启前后 SSP 6 条、DSP 2 条。DMP 235/266、SSP 收件 77/85、SSP HTTP 538/622、DSP HTTP 428/501，日志在 `$TMPDIR/consent.OhwgLJFN`。DMP consent（consentlive）和 SSP HTTP（measurementlive,medialive）的 go vet、golangci-lint run 通过。未运行全量门禁。只验证现有入口的拒绝与实际捕获日志，事件投影、删除及未接入的业务出口待后续验收。冻结 #1 未计通过，新增仍 1/4。

### 03.3 事件头纯校验

TestMeasurementV1EventHeader 从 measurement-v1.json 合成金样验证 v1、tenant/source/event_id 三元键隔离与金额成对出现。此步约定 currency 仅校验三位大写 ASCII 形状，amount_micros 使用有符号 int64，允许零和负值，拒绝单边、null、小数、字符串及溢出。金额不改变去重键。首测缺 EventKey 和 MeasurementKey，补齐后 `go test -race -cover -count=1 ./identity` 通过（93.7%），`go vet ./identity` 与 `golangci-lint run ./identity` 通过。仅校验已解码字段，未接入生产、真库、实际去重或分类型校验，未验证冲正关联、事件投影及删除。新增 E2E 仍 1/4。

### 03.3 阶段字段与退款契约

UTC 候选 `9656b79313a6c9681c909d126f75be98a1876f9e` 初测缺 occurred_at 未被拒绝，补齐后 `go test -race -count=1 -run '^TestMeasurementV1Event' ./identity`、vet、lint 通过。两时间允许 Z 或 +00:00，不假定到达顺序。

`6098e023b99f7f56477a1e2901544b56228c56f1` 初测 bid 缺 auction_id、config_version=false 未被拒绝。拆分阶段校验后 `go test -race -count=1 -cover ./identity` 95.9%，`go vet ./identity` 和 `golangci-lint run ./identity` 通过。合成 v1 将 SPEC 11 类映射为 opportunity、bid、win、loss、load、impression、viewable、click、billable、conversion、refund。impression 来自金样，win/billable 沿用 DSP SQL，loss/viewable 沿用已有结果名。缺少统一英文枚举的类别按 SPEC 语义给出本地映射，未声明外部兼容。机会要求 auction/imp、无 bid，出价到投递要求三个 ID。SSP 000005 点击可早于曝光，DSP 000008 转化只有点击引用，下游未关联时允许缺竞价 ID。synthetic 必须为布尔值，四个版本键必须显式存在，允许 null，非空策略版本为正整数，其余允许非空字符串或正整数。RefundOf 校验调用方解析的原转化键、同租户同来源同币种与单笔负增量，未计算累计退款差额或核销。

### 03.3 SSP 曝光事务到 ClickHouse（2026-12-30 00:05 JST）

实测代码 `353a3fcef79dc1ddb19d54612038dcc7d8c28da8`。仅 `projectionlive` 和隔离脚本。在一次性供给库应用 SSP up 迁移后挂载 synthetic_enqueue，真实 Store.RecordImpression 写入 billable 应付行时，触发器按原曝光事件和实际策略版本在原事务内追加独立分析 Outbox。序号在同租户事务内分配，回滚不留空洞。仅写合成曝光，不复制预留令牌、回调或标签。原资金表、生产迁移和默认业务代码均未修改。

- `sh ssp/scripts/synthetic/projection.sh` 使用 MariaDB 13.1、ClickHouse 26.9-alpine 的独立容器和回环端口，带 race 的 ledger 包重启前 35 个顶层测试、两库重启后新进程重跑恢复测试 1 次，零跳过。覆盖并集 682/749（91.1%），projection.go 67/76（88.2%）。原始记录 `$TMPDIR/projection.ZiyN00CD`。同候选 `go test -race -count=1 -cover ./identity` 95.9%，`go vet -tags projectionlive ./identity ./ssp/internal/ssp/ledger` 和对应 golangci-lint run --build-tags projectionlive 通过。初测缺 Projector，扩展取消测试漏导入 context，修正后复验。
- TestProjectionCommit 注入分析写入失败时，曝光、应付、计费队列、流序号均回滚。成功重放沿用原 event_id，只入队一次。TestProjectionQuarantine 验证未知版本、同键不同内容、摘要损坏、额外字段和缺金额对的隔离，阻塞后续水位。TestProjectionAckFence 使用相同 auction/bid/imp 和不同真实 event_id，验证两租户独立、分析服务不可达、确认事务失败后重放。TestProjectionRecovery 代理转发真实 INSERT 后丢回复，水位为 0。重启后读回同一份内容才推进到 1，物理记录仍为 1。核对 USD 2500 micros、策略 3。
- SSP 只处理本租户连续下一行。以 tenant/source/event_id 查询并比较完整字节，确认后更新本地水位。跨库无原子提交保证。并发或未决远端写仍可能产生相同物理行，视图按键折叠相同内容并排除多值冲突，原始分析表不承担账本职责。隔离行无自动跳过或修复。仅验证受控合成输入，未认证任意外部事件或消费方。未完成 DSP 源、双租户完全相同 event_id、真实乱序迟到退款、下游权限与删除、报表双读或完整故障矩阵。冻结 #3、#1 未计通过，新增仍 1/4。本轮未重跑默认 43、真库 35 包和既有 20 E2E。

### 03.3 DSP 转化与迟到退款投影

实测代码 `f0f36ca7141c5e3e0723247eb5ab0ae294182752`。仅隔离合成库挂载 DSP 触发器，签名 HTTP 经原 conversion Handler 写入 dsp_conversion。同一事务维护订单最高版本与累计退款并追加 Outbox，SSP 和 DSP 复用 `projectionlive` 下的 identity/projection。首次观察记录毛额，退款只记录累计新增部分，关联原转化。迟到低版本保留在源表，不重复扣减。缺少独立退款发生时钟时按接收时刻记录。重放以已提交队列为准，按不同到达顺序重建可能改变退款拆分。

- `sh ssp/scripts/synthetic/projection.sh` 串行使用两组隔离 MariaDB 和 ClickHouse，带 race。SSP 35/35、DSP 9/9 顶层测试通过，两端分别重启两库后由新进程复测恢复各 1/1，零跳过。原始日志及 atomic profiles 在 `$TMPDIR/projection.ycMERC4S/{ssp,dsp}/`。各包按语句并集计算，ledger 616/674（91.4%），conversion 67/69（97.1%），共享 projection 合并两端 94/107（87.9%）。
- `go vet -tags projectionlive ./identity/projection ./dsp/internal/dsp/conversion ./ssp/internal/ssp/ledger` 和 `golangci-lint run --build-tags projectionlive ./identity/projection ./dsp/internal/dsp/conversion ./ssp/internal/ssp/ledger` 均通过，lint 0 issues。
- 首次真库调试发现 BIGINT 被编码为 JSON 字符串，显式转有符号整数后通过。TestProjectionVersions 按 v2、v1、v4、v3 到达，同版重放 200，冲突与累计倒退 409。两租户相同转化 event_id，A 的 6000、-400、-600 净值 5000 micros 与源最新版本一致，B 独立为 6000。两条退款均链接 A 的转化。A 空库支出账本、预留结算和预算账户保持零行，未验证非空账本余额。
- TestProjectionRollback 验证入队失败源事务回滚。TestProjectionQuarantine 验证未知版本、内容冲突、损坏和无关联退款阻塞水位。TestProjectionRecovery 验证远端写入丢回复、确认失败与重启后恢复。跨库无原子保证，沿用 SSP 逻辑去重限制。未覆盖独立资金冲正、完整下游授权与删除或全量对账。冻结 #3 尚未计通过，新增仍为 1/4。本轮未重跑默认 43、真库 35 或原 20 E2E。

### 03.3 同一分析端与非空账本联合核对

实测代码 `47ec838907d54e27ca56160f43b48644f756949c`。运行 `sh dsp/scripts/synthetic/worker.sh --measurement`，复用 TestPausedWorkerLive 和 TestFrozenFinance，两个独立源库在计费前装载分析触发器，共用一个隔离 ClickHouse。带 race 的 TestJointProjection 在重启前后各通过一次。主日志 `$TMPDIR/tmp.cj5M1gfwKf` 记录子日志目录，1644 为既有保留交付审计的预期回退拒绝。

- 两租户 SSP 应付按 source_event_id 核对各 60 micros。DSP 每笔原扣款 60，由原双人审批及资金执行器独立冲正 -20、-30，按 reverses_entry_id 关联，净额 40、30。重启前后对比两组原条目、冲正、曝光引用与金额摘要一致。
- 同租户另经签名 HTTP 提交合成订单 v2 再 v1，同版重放 200、冲突 409。两租户转化 ID 相同，逐条核对 6000 和关联退款 -400，净额各 5600。订单独立于计费活动，未证明点击归因。资金冲正只在权威账本核对，未把它当作归因退款或新增资金执行器。
- 两次退款写入后丢回复，重启双源与分析库，新进程恢复。首租户额外注入分析队列坏版本，重复隔离且水位保持 2，另一租户可恢复。未强制消费者在提交窗口崩溃，冻结 #3 暂不计通过，仍 1/4。
- `sh ssp/scripts/synthetic/projection.sh` 复测通过，原始证据 `$TMPDIR/projection.OmFyPrTI`，ledger 616/674、conversion 67/69、共享 projection 94/107，均超过 85%。对 ./dsp/internal/dsp/conversion、./identity/projection 和 ./ssp/internal/ssp/ledger 执行 `go vet -tags projectionlive,financeprojection` 与 `golangci-lint run --build-tags projectionlive,financeprojection` 通过。未运行无关全量门禁。

### 03.3 冻结 #3 通过，新增 2/4（#2、#3）

候选 `2f6ead73009825cf5a105376b813ce6fa5e7ecec`。本地合成 `sh dsp/scripts/synthetic/worker.sh --measurement` 带 race，TestFrozenFinance 两租户并发审批通过，TestJointProjection 重启前后 2/2。主日志 `$TMPDIR/tmp.JAdmUCYkA0`，子日志 `$TMPDIR/spec02-publish.q6AA33z2/{before,after}.log`。首测缺失 killRefundConsumer 和 verifyWindow，补齐后整理错误处理与函数长度。以下按冻结 B 判据核对。

- 真实签名订单 v2 先于 v1，同版重复 200、异内容 409，两租户相同转化 ID。每租户独立子进程运行真实 Step。代理收到 ClickHouse 成功 INSERT 完整回复后通过管道通知父进程，阻塞响应。父进程读到 seq 2 待确认、ack 1、指定退款物理与逻辑各一条，才对该子进程发 SIGKILL。Wait 确认 PID 28172、28173 都由该信号退出。没有按延时猜测提交窗口。
- 强杀后及两 MariaDB 和 ClickHouse 重启后 ack 仍为 1。新进程回查已有内容、本地确认到 2，每租户物理和逻辑行数均保持 3。按曝光 ID 核对应付 60，逐笔核对扣款 60 及关联冲正 -20、-30，净额 40、30。前后账本引用及金额摘要相同。独立转化 6000 与关联退款 -400 对应源净值 5600。
- A 的下一条坏版本连续两次隔离，ack 保持 2。B 继续接收 v4、迟到 v3、重复 v4，累计退款 1000，只追加 -600，按原转化 ID 读取物理与逻辑退款明细均为 [-600,-400]，净值 5000，ack 3。
- `sh ssp/scripts/synthetic/projection.sh` 带 race，覆盖独立丢回复、错误内容、回滚和重启，记录 `$TMPDIR/projection.3HDS0NEZ`。ledger 616/674、conversion 67/69、共享 projection 94/107。对 ./dsp/internal/dsp/conversion、./identity/projection、./ssp/internal/ssp/ledger 执行 `go vet -tags projectionlive,financeprojection` 和 `golangci-lint run --build-tags projectionlive,financeprojection` 通过。仅测试代码和隔离脚本变化。未验证任意并发写入下的物理唯一性，未宣称跨库原子、真实点击归因、生产上线或全量门禁通过。

### 03.4 点击、支出与成熟度离线双读

候选 `07f37ee1bf7f27bb6ae357832e654af5d2e1ebff`。实测 `sh dsp/scripts/synthetic/worker.sh --report`，带 race 的 TestPausedWorkerLive 与 TestReportSource 通过，零跳过。主日志 `$TMPDIR/tmp.63zCRxKFwg`，对照在 `$TMPDIR/spec02-publish.lzWD5VrU/{base,want,got}{0,1}`。1644 是预期的审计保留检查。初次仅跑通真实源，随后补齐离线脚本并拆分测试函数。`go vet -tags draftlive,inventorylive ./dsp/internal/dsp/control` 和 `golangci-lint run --build-tags draftlive,inventorylive ./dsp/internal/dsp/control` 通过。仅测试与隔离脚本，无新增核心包，未复跑全量覆盖门禁。

- 合成审批活动走真实 HTTP 竞价、曝光和计费，每租户两笔 DSP 账本成本共 2000 micros。首租户实际点击并重放，去重后一次。两源停止写入后复制指定表到无外网的离线 MariaDB，运行未改动的 deployments/demo/performance.sql。以 SQL 匹配后的每曝光最小列在独立 ClickHouse 重算，不传 click_ref。混合视图 16 行含非合成标记、错误版本及 EUR 负控，按 v1、synthetic、USD 过滤，分租户、广告主、活动比较。
- 本次以实际点击时刻固定两端 UTC 截止，Unix 微秒 1799162799988441、1799162799988442，分别为满七天前一微秒及满七天。两端成熟数从 0 变 1，CTR 0.5、CPC 0.002 USD。无点击租户 CTR 0，CPC 为未知。运行间点击时钟不同。仅静态快照，不代表连续水位或独立 ClickHouse 原始事件关联。
- 当前授权仍拒绝 attribution，明确断言订单表为空。未关联购买 6000、退款 1000 或验证 ROAS 2.5。未覆盖购买窗口上下界、零曝光与零成本、删除及越权导出。冻结 #4 未通过，新增仍 2/4。

### 03.4 独立 attribution 许可与真实点击订单

候选 `aa63629a2743344ab447df852ada90e577dbdf0f`。仅 consentlive、reportlive 联合测试装配，`sh dsp/scripts/synthetic/attribution.sh` 通过。原始记录 `$TMPDIR/attribution.3znmrewa`，授权回归 `$TMPDIR/consent.LDlLYTvF`。首测缺 DMP 合成适配器。单跑订单不足以覆盖共享授权包，最终按同一候选的订单及原 19 项真实授权测试对同包取语句并集，consent 251/287（87.5%），新 dmp/synthetic 独立 18/20（90%）。两套均带 race。对 ./dsp/internal/dsp/control、./dmp/synthetic、./dmp/internal/dmp/application/consent 执行 `go vet -tags draftlive,inventorylive,reportlive,consentlive` 和 `golangci-lint run --build-tags draftlive,inventorylive,reportlive,consentlive` 通过。

- TestReportGrant 从签名媒体链路、真实计费及点击重放开始。合成可信装配限定一个租户和广告主的独立短期 attribution 用途、dsp-report 接收方、专用合成主体与两个版本的完整批次摘要。DMP 使用独立 MariaDB、隔离环境 Valkey 及原签发、Admit、Finalize、发送认领和交付状态机。无许可、改动批次、重复发送均未调用交付；单独的未知结果测试保持 sending，重试未再次交付。未复用 audience 回执。
- 同进程 DMP 适配器获批后经回环 TLS 1.3 双向认证与签名 POST 调用受保护 DSP 订单入口。真实点击引用在合成源内匹配，不写日志或分析库。仅两条 USD 快照，购买时间等于点击时间，v1 毛额 6000、v2 累计退款 1000，净值 5000 micros。两次 POST 属于一次许可批次，非跨库原子，未验证部分交付恢复、独立 DMP 服务进程或生产身份。
- 本次许可限订单批次，未复用为分析出口许可。尚未验证授权订单与报表双读 ROAS 2.5、七天购买窗口边界、全部零分母、连续水位、撤回删除或越权导出。冻结 #4 不计，新增仍 2/4。

### 03.4 独立 measurement 出口与 ROAS 双读

实测候选 `6e51e13fc302837ea2ea2aec8c58638e1c27587f`。首测缺 Measurement 方法。仅合成测试装配，DMP 同一主体和撤回 epoch 下独立保存 measurement 许可，30 秒有效期，绑定 local-analytics、租户、广告主、活动、USD、7d、v1 与报文摘要。复用在线签发、准入、finalize、持久发送认领，两个 delivered 记录。只有订单许可时、活动或摘要不匹配、重放均未调用分析接收方。对两用途分别注入未知交付，重复调用未重发，两个 sending 保留。未注入真实 ClickHouse 断联。

- `sh dsp/scripts/synthetic/attribution.sh` 通过。日志 `$TMPDIR/attribution.3w6xnRbr`、`$TMPDIR/consent.3W5e7QHr`。真实签名来源、两租户隔离计费、单一获准租户专用无网络 ClickHouse，按租户和业务范围从静止源取数，仅交付版本、合成标记、币种、曝光数、点击数、成本、净额与购买相对点击微秒差。分析表无租户、订单、点击或用户标识。另以 EUR、非合成、错误版本视图作负控。非共享多租户分析库。源侧限本例单笔订单、单点击和两次曝光。
- 实际购买恰在点击时，未改动的 deployments/demo/performance.sql 与 ClickHouse 一致，2 曝光、1 点击、成本 2000、净值 6000−1000=5000 micros，CTR 0.5、CPC 0.002 USD、ROAS 2.5。其余位置为只读时间偏移对照，旧查询仅替换订单视图，ClickHouse 使用相同偏移。−1、604799999999、604800000000 微秒对应 ROAS 0、2.5、0。未伪造三笔实际购买。零点击租户原 SQL 的 CPC 为 NULL，ClickHouse 零曝光、点击和成本分母均用表达式负控验证 NULL，未声称有实际零成本订单。
- 带 race 的订单路径及原 19 项授权套件通过，按包汇总 synthetic 26/28、consent 264/303。`sh dsp/scripts/synthetic/worker.sh --report` 独立复测无订单双读与成熟度 0→1，日志 `$TMPDIR/tmp.H9OYXQlBBF`。对 ./dsp/internal/dsp/control、./dmp/synthetic、./dmp/internal/dmp/application/consent 执行 `go vet -tags draftlive,inventorylive,reportlive,consentlive` 与 `golangci-lint run --build-tags draftlive,inventorylive,reportlive,consentlive` 均通过。
- 当前为本地离线核验，未验证连续水位、撤回删除、越权导出或生产接线。#1、#4 未计，新增仍 2/4。

### 03.4 订单和分析许可撤回，专用分析库清理

候选 `20c818e1cd29587d08a5fe53e9b47416369bd121`。执行 `sh dsp/scripts/synthetic/attribution.sh`（含 `worker.sh --withdraw`、独立未撤回双读及原 19 项 DMP 回归），race 通过，日志 `$TMPDIR/attribution.xeBvPzKx`。合并同包语句覆盖 synthetic 32/35（91.4%）、consent 266/304（87.5%）。对 ./dsp/internal/dsp/control、./dmp/synthetic、./dmp/internal/dmp/application/consent 执行 `go vet -tags draftlive,inventorylive,reportlive,consentlive` 与 `golangci-lint run --build-tags draftlive,inventorylive,reportlive,consentlive` 通过。

- 先测缺 Prepare 和 Withdraw。拆开准入与实际发送，保留实时 finalize。真实订单与分析交付各成功一次后，另持两份已准入请求，连续撤回两次，SQL deny_epoch 从 1 到 2，两个用途的 scope 和到期字段清空，旧请求无法发送，新准入、重放和重新授权均拒绝，已完成票据保留。另一合成主体两次发送结果未知，撤回后两条 sending 仍在，未排空且未重发。
- 首次尝试运行时建用户被 ClickHouse 拒绝，改为只在本次无外网容器启动时挂载无 SELECT 权限的 restricted 用户。分析行仍存在时，TSV 读取及 CSV 导出均返回 497 ACCESS_DENIED、零行输出。受限账号本来就无权限，未验证应用层动态 RBAC 或原有授权读者的撤权。
- 隔离脚本对单主体专用 MergeTree 执行同步删除，合成 USD v1 可见行 1→0。前后两租户支出及应付行数、金额和交付记录状态、数量、票据校验和一致。已核对目标租户支出及应付各 2000 micros。此处为脚本清理，未实现持续删除传播、备份/磁盘物理擦除、源点击和订单去关联、跨副本恢复或完整导出流程。未运行全量门禁，冻结 #1/#4 均未计，仍为 2/4。

### 03.4 撤回任务检查点纯契约

实测 `01138f7e1f4995777cc617b7f155fd73f7e55688`。在 DMP consent 包先测缺类型，再运行 `go test -tags consentlive,reportlive -race -count=1 -covermode=atomic -coverprofile="$prof" -run '^TestCheckpoint' -v ./dmp/internal/dmp/application/consent`，3/3 通过，checkpoint.go 13/13 语句；本次定向整包 4.4%，未复验整包门禁。相同标签 go vet、golangci-lint 通过。已接入 attribution.sh 联合覆盖分母，单独运行新增片段通过，未启动真库。

- 合成任务按 tenant、subject_ref、目标资源 scope 摘要、deny_epoch、action 全键隔离。仅允许分析删除或撤销导出。JSON 往返后仍 pending，未知结果不推进，已确认重放不回退。错租户、主体、范围、纪元、动作、损坏状态和资金或审计删除请求拒绝。
- 后续由 BeginDeny 所在 MariaDB 事务写入 tombstone 与唯一任务，冲突不得覆盖已确认状态。适配器须核对当前锁定纪元、排空状态及可信目标回执，按全键条件更新。未知先查回执，不自动重发。纯状态转换不提供持久化、验签或实际删除。#1、#4 仍未计，新增 2/4。

### 03.4 隔离撤回任务表

候选 `74a4dcfcad108248a4037b92f4bb75797ff1233b`。运行 `sh -n dmp/scripts/synthetic/withdrawal-schema.sh` 和 `sh dmp/scripts/synthetic/withdrawal-schema.sh`。首测 1146 缺表，增加 consent.sql 后在无网络、无宿主挂载的一次性 MariaDB 13.1 建表通过，提交后复测通过。同键直接重复报 1062，重复入队保留 pending 和 confirmed；逐一改变 tenant、subject_ref、scope_digest、deny_epoch、action 后共 6 行，仅原行 confirmed。零纪元、非法状态及删除账本或审计动作均报 4025。

仅验证存储与幂等 SQL，测试直接设 confirmed 仅为构造已确认状态。BeginDeny 只有主体参数并清空许可，尚无可信资源到目标摘要的映射，未接同事务入队。表允许历史纪元并存，校验当前撤回、认证回执及状态单调性仍由后续事务适配器负责。未改生产迁移、未跑全量，冻结仍 2/4。

### 03.4 可信目标与撤回同事务入队

实测候选 `87de7106379d8b1b864b0a0b6edad8c0095a9f4d`。摘要 `7947d7b`，事务 `78d5ed2`。仅 consentlive 隔离装配，未接生产迁移。GrantMeasurement 同次写入许可及按用途分域的 SHA-256 摘要，绑定租户、固定 local-analytics 接收方、逻辑资源 synthetic-metrics-v1 和受控 USD/7d 广告主与活动 RequestBinding。无可信导出目标，不生成导出任务。

- BeginDeny 先单独持久化 deny_requested，阻止签发、准入、最终发送和新授权。随后锁定主体，复核许可与摘要，推进纪元、清空许可和插入 pending erase_metrics 在同一事务提交，之后传播 Valkey deny。入队失败回滚该事务，先前拒绝标记保留，需重试 BeginDeny。首次拒绝标记写入本身失败时返回错误，不能宣称已撤回。
- 先测旧实现未拒绝入队故障、无任务。最终 `sh dsp/scripts/synthetic/attribution.sh` 通过，原始日志 `$TMPDIR/attribution.42B2w7cg`。内含 `sh dmp/scripts/synthetic/withdrawal-live.sh`，独立 MariaDB/Valkey、两连接 race 4/4。触发器故障后保持旧快照和旧纪元但不可使用，跨租户同主体不受影响。并发首次撤回只增一次至 8，唯一任务。HTTP 提交后主动丢回复，人工设置 confirmed 测试重试不回退，未注入数据库 COMMIT 协议丢包。损坏许可或摘要拒绝入队，无绑定主体不生成任务。另复测未知交付两条均未排空，账本不变。
- 初次联合运行独立 consentlive 覆盖 259/308 未达标。将摘要测试对齐实际编译标签并增加持久绑定反例后，原 19 项加 2 项通过，独立覆盖 267/308，联合 consent 315/357、synthetic 32/35，新 withdrawal.go 定向 27/31。原 SSP inbox 77/85、media 538/622、DSP receiver 428/501。独立 `sh dmp/scripts/synthetic/withdrawal-schema.sh` 通过。对 ./dsp/internal/dsp/control、./dmp/synthetic、./dmp/internal/dmp/application/consent 以 draftlive,inventorylive,reportlive,consentlive 执行 go vet 和 golangci-lint run 通过。
- 任务仅入队。持续消费、可信执行回执、源去关联、动态导出撤权、连续水位尚待。隔离脚本清理不代表任务执行。冻结 #1/#4 未计，仍 2/4。

### 03.4 合成删除任务单次认领与签名回执

实测候选 `62deeddd831c329c87519ee77e91806de35ba749`。仅 consentlive、reportlive 装配。首测缺 executeErase。运行 `sh dsp/scripts/synthetic/attribution.sh`，原始记录 `$TMPDIR/attribution.mVbu9Uvz`。独立 MariaDB/Valkey 任务 7/7、TestEraseDelivery 1/1、原授权 21/21、检查点 4/4，带 race、零跳过。联合 consent 362/408、synthetic 32/35，新增 erase.go 47/51，独立 consentlive 267/308。另跑 `sh dmp/scripts/synthetic/withdrawal-schema.sh`、`go vet -tags consentlive,reportlive ./dmp/internal/dmp/application/consent` 和 `golangci-lint run --build-tags consentlive,reportlive ./dmp/internal/dmp/application/consent` 均通过。

- DMP 检查 Drained，MariaDB 按全键、当前持久拒绝纪元且无 ready/sending 交付条件认领。仅首次写入 claim_id 的连接允许 POST，仍为 pending。两个连接并发仅一次发送。错租户、主体、scope、动作、实际存在的旧纪元记录及未知交付均不能认领，伪造签名不能确认。
- 原 withdraw.inc 不再直接删除。独立 Go 测试接收进程使用固定合成活动绑定、双向 TLS 1.3 和单主体专用断网 ClickHouse。仅固定合成 USD v1 指标允许删除。目标先记意图，同步删除、回查零行后写入绑定全键摘要及本次认领标识的 Ed25519 回执。主动中止 POST 回复后，另一 DMP 连接经新接收进程 GET 回查。首次保存回执用触发器注入故障，第二次 GET 后确认，重复执行仅验本地签名。目标日志同一认领各一条 started、deleted，指标 1→0，交付记录和两租户支出、应付摘要未变。
- 证据仅覆盖一次显式执行，未接持续调度。目标单实例串行，未验证多接收副本并发、密钥轮换或长期密钥恢复。认领后未发出、删除后未写回执等未知窗口只查回执，缺证据保持 pending，需后续核查。未验证源去关联、备份擦除、动态导出撤权或连续水位。冻结 #1/#4 不计，仍 2/4。

### 03.4 受限队列与接收端恢复

队列 231070d，实测代码 17e8f7189af8d40d82ef546d98a8354b77709b2a。运行 `go vet -tags consentlive,reportlive ./dmp/internal/dmp/application/consent`、`golangci-lint run --build-tags consentlive,reportlive ./dmp/internal/dmp/application/consent` 和 `sh dsp/scripts/synthetic/attribution.sh` 均通过。临时日志 $TMPDIR/attribution.q0OpwNdM。真实任务 8/8，授权 21/21，检查点 4/4，删除恢复 2/2，未见跳过。race 合并覆盖 consent 378/427 (88.5%)，queue.go 17/19 (89.5%)，dmp/synthetic 32/35 (91.4%)。

- 固定租户、主体和 scope 轮询当前拒绝纪元，认领仍由 DMP 控制。实测轮询取消及重连。两组各启动两个独立消费者进程各消费一步，分别访问两个 mTLS 接收进程，共享独立 MariaDB 唯一意图与回执。每组一次 POST、一次 GET。无进程锁。
- 专用 ClickHouse 指标均从 1 行变成 0 行。同步删除后保存的签名 applied 凭据绑定目标及 claim。中断回复后，新接收进程核实意图、凭据及零行，补存回执。DMP 首次确认回滚后仅回查即恢复。另一组省略完成凭据，两次回查后无回执且任务仍 pending。交付历史及两租户账本摘要不变。
- 跨库无原子保证。仅有意图或零行须继续核查。未验生产常驻调度、数据库重启、长期密钥恢复、源去关联、动态导出撤权及连续水位。冻结仍 2/4。

### 03.4 合成 DSP 订单源去关联

实测候选 d047bed5c445650563b4ac67502c0733e6f22759。仅隔离库加载 dsp/scripts/synthetic/unlink.sql，使分析关联 click_ref 可空。保留原订单两个版本的金额、时间和退款事实，不改权威资金、SSP 点击或交付审计。合成保留规则不代表生产法律保留期已确定。

- DMP 从锁定许可派生 unlink_order 范围，同一拒绝事务入队，沿用排空、当前纪元和唯一认领。单一固定合成订单、纪元 2，受控本地 Go 适配器独立核对目标和锁定的两版本批次摘要。DSP MariaDB 同事务清空关联并写 Ed25519 回执。DMP 与 DSP 不跨库原子。
- A/B 各由真实媒体点击、独立许可、签名订单和累计退款建立同键记录。未许可、旧授权重放被拒。A 两条关联清空，B 两条仍在，四条金额保留，A 支出和应付各 2000 micros。丢回复后仅查回执确认，签名 v3 追加被拒（隔离库触发器，HTTP 503）。故障组在更新时注入 SQL 错误，四条关联仍在、零回执，查询无法确认，保持 pending。
- 0e8b183 首轮联合失败，分析测试把另一动作待处理记录计入，bd5e984 改全键。随后独立 consentlive 272/326 未达标，补真实 TestStoredOrderBinding 验错主体、错资源与重复撤回唯一入队。最终运行 `sh dsp/scripts/synthetic/attribution.sh`（race，临时日志 $TMPDIR/attribution.Wdu7AMxK），源正常/回滚 2/2、分析删除 2/2、任务 8/8、授权 22/22、检查点 4/4，零跳过。独立 consent 281/326，联合 consent 396/452、dmp/synthetic 39/42、unlink 35/40，均 ≥85%。双读 ROAS 2.5，零分母 unknown。
- `go vet -tags consentlive,reportlive,draftlive,inventorylive` 与 `golangci-lint run --build-tags consentlive,reportlive,draftlive,inventorylive` 均通过，包为 ./dmp/internal/dmp/application/consent ./dmp/synthetic ./dsp/internal/dsp/unlink ./dsp/internal/dsp/control。
- 本步只测进程内源适配器丢回复回查，未验源进程重启、长期密钥恢复、所有副本和备份、动态导出撤权、连续水位与全部出口。未跑全量，冻结 #1/#4 仍未验收，新增 2/4。

### 03.4 导出用途预检与撤回拒绝

实测 cb806e210554beab17d07be80eabd0b0104196d7。SPEC-02 的 finance 只有账本导出权限，不能替代活动报表资源授权。当前小组无披露批准，也无已核准的分页水位快照和接收方。因此本步不开放数据导出。

- 仅 consentlive + reportlive 构建允许合成 export 预检。DMP 在同一主体行独立持久化不可续期许可，最长 10 秒，受原资源有效期限制。计量记录只限定租户、活动、版本与内容，预检使用独立用途、摘要及固定接收名。两连接验证无授权、计量签名复用、错活动/租户/接收名/版本、取消 SQL、重授及过期被拒。有效预检也不能 finalize 或通过 PrepareReport 发出正文。撤回同事务清空许可，旧签名、旧 admission 及新申请均被拒，零 handoff，无真实目标不入队 revoke_export。
- `sh dsp/scripts/synthetic/attribution.sh` 通过，临时日志 $TMPDIR/attribution.g4YGy0se。隔离 MariaDB/Valkey 任务 10/10（含 TestExportPreflight、TestExportExpiry），授权 22/22，检查点 4/4，源和分析恢复各 2/2，零跳过。race 下 export.go 17/19，独立 consent 284/330，联合 consent 419/475、dmp/synthetic 39/42、unlink 35/40。
- `go test -race -count=1 -cover ./identity` 默认 96.7%，加 `-tags consentlive,reportlive` 为 94.3%。默认 identity 及上述双标签 identity、dmp/internal/dmp/application/consent 的 go vet、golangci-lint run 均通过。
- 没有成功导出或远端撤权回执证据。仍待资源授权、披露规则、水位与真实接收方接线，源重启、全部出口及全量门禁未验。冻结 #1/#4 不计，仍 2/4。

### 03.4 真实双源连续序号与成熟度契约

候选 f4038cac959a12ae308dc885d70f8a3619c93be2，仅 projectionlive + financeprojection。运行 `sh dsp/scripts/synthetic/worker.sh --measurement`，日志 $TMPDIR/tmp.nB02qJXaM8 与 $TMPDIR/spec02-publish.HeosvW9V。两个阶段 TestJointProjection 均通过。race 真库覆盖 watermark 15/17，合并 TestWindow 17/17。`go vet -tags projectionlive,financeprojection ./identity/watermark ./dsp/internal/dsp/conversion` 和相同包的 `golangci-lint run --build-tags projectionlive,financeprojection` 通过。

- 只读同租户隔离主库，按 SSP、DSP、SSP 顺序核对单调流，要求两次 SSP 相同，非空 ack=tail、唯一序号连续 1..tail、每条 acked、摘要及 USD v1 合成来源和事件键匹配。仅返回序号 confirmed。无行、异常、空洞、隔离或未确认均 pending，不使用最大时间戳。
- 两租户真实 ClickHouse 写入后 SIGKILL，确认前及重启后均阻断，回查后均为 SSP 1 / DSP 2。交换来源不通过。A 坏版本隔离，B 迟到退款后 1 / 3。B 在回滚事务内注入中间缺号、已确认行改坏版本并重算摘要，均阻断。回滚恢复，账本快照一致。
- UTC 7 天及双源事件时间完整性仅纯契约。撤权输入为 unknown，截止不足、序号改变、缺任一时间证明为 pending。尚无可信事件时间证明签发、实时撤权与报表计算入口的联合接线，不能用序号替代成熟度。未开放导出，未跑全量，冻结仍 2/4。

### 03.4 合成报表 HTTP 准入拒绝

实测 b5b93f3eaf3ad97a8ccf963cc7d0054e6bc47042，`sh dsp/scripts/synthetic/worker.sh --admission`（race，日志 $TMPDIR/tmp.xoOK6OYp46）。TestReportAdmission 通过，入口 admission.go 21/21，定向多包合计 41.7%，未代替全量逐包覆盖门禁。对 ./dmp/synthetic 和 ./dsp/internal/dsp/control 运行 go vet 和 golangci-lint run 均通过，标签 draftlive,inventorylive,consentlive,reportlive,projectionlive,financeprojection。

- 独立合成 mTLS GET /report，固定租户、活动、计量用途及请求摘要。真实点击和签名订单后，未授计量许可、自报租户、缺来源均 403 unknown。独立许可后真实 SSP/DSP 待确认时 202 pending/sequence。两边各两条实际投影至 ClickHouse 后仍缺可信事件时间证明，202 pending/event-time。DMP 撤回排空后 403 unknown。六次响应均无正文，交付回调未触发，无新增 handoff（已有订单交付）。
- 该入口仅做准入，不计算或导出。既有离线双读仅作静态对照，本次未重跑。未实现时间证明签发、成熟窗口成功放行或生产接入，冻结仍 2/4。

### 03.4 单源封闭元数据契约

b474bb70365e9077cb277bcd712aaa4d5b4a458b 在 identity 模块用 GOWORK=off、GOFLAGS=-mod=readonly、GOPROXY=off 复验。运行 `go test -race -count=1 -tags projectionlive,financeprojection -v ./watermark`，TestSealBinding、TestWindow 2/2，通过同标签 go vet 和 golangci-lint。仅校验租户、来源、UTC 区间、tail 及非零修订一致性，不证明来源已封闭。

### 03.4 DSP 单源购买日显式封闭

候选 55f589cdbaf38908e297b15440906703160d533f。仅 projectionlive + financeprojection 下的隔离源操作。固定 UTC [2026-01-02, 2026-01-03) 合成购买日、单广告主、单订单、USD、6000 micros。源侧显式调用 closeDay，在同一租户 stream 行锁下校验独立规定的订单版本及累计退款清单、连续已确认前缀，再持久化时间区间、修订与 tail。来源固定 DSP。没有按时间最大值推断封闭。

- 每次成功插入订单快照都在同一事务递增修订并清空旧封闭，即使迟到低版本不产生新的退款增量。两租户 ack=2 时均须显式封闭。拒绝错租户、来源、窗口、修订及 tail，取消、缺流和封闭写故障均不留下有效证明。
- 真实签名 HTTP 冲突 409 回滚保留旧证明。B 的 v4 累计退款 1000 立即使旧证明失效。未确认时拒绝重封，确认后缺 v3 仍拒绝。补齐 v3、重复 v4 不重复扣减，按 revision=4、tail=3 重封。ClickHouse 退款增量 -400、-600，净额 5000。A 的坏版本保持阻断。DSP MariaDB 再重启后两租户旧证明都无效，仅 B 新证明有效，三阶段账本快照一致。
- 环境 `GOWORK=off GOFLAGS=-mod=readonly GOPROXY=off`。运行 `sh dsp/scripts/synthetic/worker.sh --measurement`，日志 $TMPDIR/tmp.3cTamgbOIi、$TMPDIR/spec02-publish.IuYCiIIZ。race 联合投影 before/after/sealed 3/3、边界 4/4，未见跳过。预期拒绝删除审计的 SQL 1644 保持。初版新增文件 26/34，补故障验证后 33/36。最终 conversion 真库场景 84/105，合并同标签请求校验和写失败测试 100/105；watermark 联合 19/19。分别在 dsp 和 identity 模块运行同标签 go vet、golangci-lint run，目标 ./internal/dsp/conversion、./watermark，通过。
- 只覆盖这份源侧固定清单。尚未验证 SSP 点击封闭、双源封闭一致性、线上来源授权、成熟报表成功放行及导出，未重跑全量。下一步接 SSP 点击和曝光的源事务失效与重封。冻结仍 2/4。

### 03.4 SSP 单源曝光与点击封闭

实测 f7dc5af837c92775daa15fb6fd175d34725611fd，仅隔离 SSP runner 追加 seal.sql。固定 UTC [2026-01-02, 2026-01-03) 合成日，调用实际 Store.RecordImpression、Store.RecordClick。测试连接固定点击时钟，未改服务器时钟。独立清单按修订 1、2、3 分别规定首笔曝光、关联点击、第二笔曝光。真实曝光插入和点击插入各在源事务锁同一租户 stream 行，增加修订、清空旧证明。曝光序号仍由应付触发器推进，点击单独入队随机事件 ID，无金额、click_ref 或竞价标识。

- 显式 CloseSyntheticDay 核验真实曝光及匹配点击、窗口、清单和已确认连续前缀。未确认不能重封，确认也不自动封闭。旧修订、错范围、未匹配点击、额外 click_ref 或 bid_id 拒绝。重复曝光及点击不改证明，真实入队故障回滚不破坏旧证明，封闭写故障无残留。首笔应付 2500 micros，点击前后不变；第二笔合法曝光后两条共 5000，数据库重启后金额、笔数和修订 3 保持，修订 1、2 无效。
- GOWORK=off GOFLAGS=-mod=readonly GOPROXY=off。运行 `sh ssp/scripts/synthetic/projection.sh`，日志 $TMPDIR/projection.ucIYP2aV。race SSP 重启前 38、重启后 2，DSP 9、1，零跳过。ledger 649/708、seal.go 33/34、共享 projection 102/115、DSP conversion 67/69。运行 `sh dsp/scripts/synthetic/worker.sh --measurement`，日志 $TMPDIR/spec02-publish.BHVBxzje，三阶段通过，watermark 19/20、DSP seal 33/36、conversion 联合 100/105。两模块 go vet 和 golangci-lint run 通过，标签 projectionlive,financeprojection，SSP ./internal/ssp/ledger 与 identity ./projection ./watermark。
- 尚未在同一租户和同一批数据上联合签发双源证明，单日封闭不证明 7 天成熟，未启用报表成功返回或导出。未跑全量，冻结仍 2/4。

### 03.4 双源元数据一致性

61e6859a5608d6ec4f1e0479a07a72a23dfe9ede。Pair.Check 核对同租户、同 UTC 区间、各来源及其独立 tail 和修订。不同源无需同修订。迟到低版本只改修订也使旧绑定失效。结果至多 confirmed，不产生 ready。沿用上述离线模块环境，identity 下 `go test -race -count=1 -v -tags projectionlive,financeprojection ./watermark` 3/3、同标签 vet 和 lint 通过。重跑 `sh dsp/scripts/synthetic/worker.sh --measurement`，$TMPDIR/tmp.p7krNThL3j，三阶段通过，watermark 联合 25/26。Pair 仅纯契约，未把单源测试拼成双源实测。下一步需同一批数据、可信当前证明读取与失效复核，仍不开放报表正文和导出。

### 03.4 同批双源封闭与真实报表拒绝

d44672b811a1b3cabda1c54d82127126236738e8 首次跑通真实双源与报表拒绝。ca38f01a79af1d71d27aeed3c20a37711af2a89b 增加点击时刻与 7 天判断，两个入口通过但 DMP 联合覆盖 77/91 未达标。84d0f6e100bcf4a913a192b3ccb55be8c57cf3d7 补订单许可误用报表摘要及无接收者拒绝，原门槛复跑通过。

- 使用 GOWORK=off GOFLAGS=-mod=readonly GOPROXY=off，运行 `sh dsp/scripts/synthetic/paired.sh`，证据 $TMPDIR/tmp.CKlb8gq5ja/{paired,admission}.log。DSP 离线单模块缺 workspace 内 DMP 映射，脚本使用临时 paired.mod 指向本地 ../dmp，未改仓库依赖。真实 race TestPairedAdmission 6.11s、TestReportAdmission 0.89s 均通过，无跳过。cohort 52/58（89.7%），dmp/synthetic 两次联合 79/91（86.8%）。标签 draftlive,inventorylive,consentlive,reportlive,projectionlive,financeprojection，identity 模块 go test -race -count=1 -v -tags "$tags" ./watermark/cohort 的 TestScope 通过。同标签三个模块分别对 ./watermark/cohort、./synthetic、./internal/dsp/control 执行 go vet -tags "$tags" 和 golangci-lint run --build-tags "$tags" 均通过，DSP 使用临时 modfile。
- A/B 各自在真实媒体请求前固定 UTC 起点，绑定受控活动清单及签名订单批次。独立 MariaDB 流锁内核对事实、连续确认前缀、窗口及清单，双端证明在前缀读取前后均需匹配。DSP v3 累计退款未变，读间 revision 2→3、tail 仍为 2，旧证明拒绝，重封恢复。A 迟到点击使 SSP 3→4，未确认及旧证明拒绝，重封后 B 保持独立。ClickHouse 物理与逻辑统计均通过，A/B 各 2 曝光、成本 2000、购买 6000 减退款 1000 等于 5000 微美元，点击分别 2/1。双读仅核对稳定性，无跨库原子承诺。
- mTLS /report 读前后均检查独立 measurement 权限，错租户、非法修订、读间撤回拒绝。两端核对本批次真实点击与购买同刻，6 秒封闭区间按 Window.Check 不足 7 天，返回 202 pending，无正文及新增报表 handoff。未证明完整 7 天封闭或成熟出报，未开放导出，未跑全量，冻结仍 2/4。

### 03.4 受控 UTC 七日双源准入

实测代码 `a5bacd88f4b59ce256f0ac86f22e39dc9275e460`。仅在 paired 测试中，流量前固定 T 为八天前 UTC 零点。真实签名曝光请求携带 T，隔离 SSP 写连接使用 MariaDB 会话 timestamp 固定点击为 T+1s，签名购买的购买时间取自真实点击。独立 DSP 转化连接固定购买和退款接收时间为 T+2s，退款按累计版本及接收时间核对。未修改已写事实。认证、DMP 和封闭事务仍用实际时钟。

- 两个租户分别从 T 封闭至点击后 168 小时和 168 小时减 1 微秒。两库各自锁定并核对清单、时间、确认前缀与 revision/tail，拒绝直接延长 1 微秒。mTLS GET /report 在独立 measurement 核权及双读后，A 返回 204 ready / delivery-disabled，B 返回 202 pending / maturity。均无正文。只验证两个受控合成区间，未实等七天，不提供跨库原子保证。
- DSP 两次读之间 v3 同额退款仅改变修订，旧证明失效。A 第二曝光的点击在封闭后到达，其事件时间仍在窗口内。未确认禁止重封，确认后重封恢复 204。读间撤回 A 返回 403，B 仍为 202。仅有两个订单 handoff。ClickHouse 物理及逻辑统计一致，A/B 各两曝光、成本 2000、净购买 5000 微美元，点击 2/1。
- 沿用上节离线环境和六个标签。初次 lint 报复杂度与时间比较，拆分时钟校验后通过。identity 下 `go test -race -count=1 -v -tags "$tags" ./watermark/cohort` 2/2，三模块同上节 vet 和 lint 均 0 问题。根目录 `sh dsp/scripts/synthetic/paired.sh`，$TMPDIR/tmp.9nwbF6OW7r/{paired,admission}.log，race TestPairedAdmission 1.78s、TestReportAdmission 0.84s，零跳过。cohort 56/61（91.8%），dmp/synthetic 联合 83/95（87.4%）。
- ready 仅表示该批次时间覆盖达标。正文仍缺独立受控交付、最终授权与回执。实际导出关闭，未运行全量，冻结 #1/#4 未计，仍 2/4。

### 03.4 固定合成接收方的单次内部聚合

实测代码 `6fa0c584e5737c0f443450f6e1053b405b577fb3`。仅 paired 标签装配，A 的独立 measurement 许可预先绑定 local-analytics、活动、清单、SSP revision/tail 3/3、DSP 3/2、指标顺序和完整预期 TSV 字节摘要。实际在双源证明复核之间读取真实曝光、点击、广告主账本和对应订单 v3 累计退款，重算并比对摘要。派发前检查旧证明，复用 DMP PrepareReport、Finalize 和一次性 sending 认领，发送前再次读源。专用隔离 ClickHouse 表 paired_metrics 只收到一行 CTR 0.5、CPC 0.002 USD、ROAS 2.5。同步回查该唯一行后确认，两个订单和一份聚合共三条 delivered。无原始标识或支付明细出站。

- 错摘要、跨租户、无接收方、缺源、B 未成熟、重复派发、迟到后旧证明及重封后旧授权均拒绝。读间撤回仍 403。mTLS /report 只返回状态，ready 不触发交付。内部接收适配器仅用隔离容器本地客户端。无跨库原子保证，未实测本次发送丢回复、接收确认前崩溃或这张表的持续删除，未知结果不自动重发。导出关闭，冻结仍 2/4。
- 沿用上节离线模块、六标签和临时 modfile。拆分测试函数后，定向 race TestScope、TestWeek 2/2，三个模块对应 vet 和 lint 通过。根目录 `sh dsp/scripts/synthetic/paired.sh`，$TMPDIR/tmp.isVqrM9qkP/{paired,admission}.log。race TestPairedAdmission 2.04s、TestReportAdmission 0.77s，无跳过。原始及逻辑行对账和唯一接收行检查通过。cohort 56/61（91.8%），dmp/synthetic 两次联合 119/136（87.5%）。未跑全量。

### 03.4 paired_metrics 丢确认只读恢复

实现 bef75531aa9e092eb7af0de477a8f90191e06e10，最终测试候选 7855c3929a0d6d552976f66d8df7a3005fcec2fe 仅追加撤回检查。ClickHouse 同行保存一次性 ticket 的 SHA-256 与三个聚合值。ticket 覆盖完整 measurement scope 和原绑定摘要。写入成功后故意返回失败，缺行、错误回执、跨租户票据、未固定服务端证书均拒绝。MariaDB 复查真实 deadline 已过且仍 sending，重复派发失败。固定证书 mTLS GET 只读核对唯一行、票据摘要及规范 TSV，复用 Outbound.Reconcile 两次得到同一确认，未再次写入。A 撤回后仅一条 erase_metrics，匹配撤回前 DMP 资源摘要、主体、租户和新 epoch，pending 且未认领，B 无任务。A 原支出仍 2 笔合计 2000 微美元，三条交付记录仍 delivered，审计保护检查通过。

- 沿用离线模块环境与六标签。定向 race TestScope、TestWeek 2/2，三模块 vet/lint 含 consent 均通过。`sh dsp/scripts/synthetic/paired.sh` 证据 $TMPDIR/tmp.RykB4n2ea7，TestPairedAdmission 4.14s、TestReportAdmission 0.77s，零跳过。cohort 56/61，dmp/synthetic 123/140。接收表仅一行 0.5、0.002、2.5。
- DMP 授权补测日志 $TMPDIR/tmp.ZrgLbt1opO/{live,recheck,erase}。初次跨模块缺 DSP 测试映射及版本，使用 go -C 分模块运行 consent.sh，临时 SSP modfile 映射本地 DSP 并沿用 DSP 已有 sys/text/image 版本和校验和。bef7553 的 consentlive 22/22，284/330。孤立跑 StoredOrderBinding 缺端点失败，未计该轮。最终候选以 withdrawal-live.sh 扩展原过滤器加入 Checkpoint.*、Stored.* 后 16/16。worker.sh --withdraw 沿用临时 DSP modfile，跨模块调用改用 go -C ../../../dmp，TestEraseDelivery 双进程通过。consent 代码两 SHA 相同，按文件及语句区间合并 consent.gREOtIaQ/{before,after}.out、withdrawal.7nlDYxji/tasks.out、最终 paired.out、spec02-publish.mNle5wrp/{grant,erase}.out 得 424/480（88.3%）。这是跨测试联合覆盖。
- 旧删除测试只涉及其专用 metrics 表。paired_metrics 仍需可信任务到接收行的持久映射、独立接收进程强崩溃及持续删除验证。此次为真实写入后注入确认失败，同进程 mTLS 回查。未验收跨库原子、全量或冻结 #1/#4，仍 2/4。HTTP 正文与导出关闭。

### 03.4 接收行纯匹配

d275ff65634d218f3b303dc692f48a93504dc19f。DMP consent 包执行 `go test -race -count=1 -tags consentlive,reportlive -run '^TestPairedTarget$' -coverprofile=target.out -v .`，1/1，paired_target.go 10/10 语句，单项包覆盖 4.3%，同标签 vet、lint 通过。验证完整任务键、主体派生、原授权与 ticket、接收行摘要。未接持久化或删除。

### 03.4 paired_metrics 持久映射

892904ea6e2628a5a72aebd4f69d360e1b07148f 实现，e5db44923aada1c8bde5d1bce5fd17c12dcc02e9 最终实测。独立授权时由 DMP 固定 paired_ticket。撤回在清空许可前锁定授权与对应 handoff，重算比对票据，同事务持久化新纪元、唯一任务、票据及当时状态，MariaDB 生成接收摘要。解析要求当前同租户/主体/作用域/纪元、已拒绝、排空和原票据 delivered。未发送或未知均不可删，旧接收器不认领。并发、重复、错票据、回滚后持久阻断、重试、跨租户及重启通过。未知转已确认的事务单测直接调用 finish，实际 mTLS GET 在 paired 测试中发生于撤回前。

- 沿用上节离线模块设置。withdrawal-schema.sh 通过。最终候选 withdrawal-live.sh 20/20，重启 MariaDB 后新测试进程 1/1。paired.sh 真实 race 4.33s、0.74s，两项通过，cohort 56/61、dmp/synthetic 126/144。旧 worker.sh --withdraw 双进程回归通过。定向 vet/lint 同上节，含单标签授权包。
- consent.sh 初次 288/343 未过，新增单标签真实事务缺行及错票据测试后 23/23、295/343。临时 modfile 和 go -C 方法同上，日志 $TMPDIR/tmp.cMmlt4A3aj/{tasks,live,erase} 与 $TMPDIR/tmp.bYyve92FjS/{paired,admission}.log。consent 包按语句合并 before、after、tasks、restart、paired、旧 grant 和 erase 得 468/523。此步未删除 paired_metrics，冻结仍 2/4。

### 03.4 接收进程强杀、持续删除及冻结 #1 / #4

16dc786bcf7017f67383e8c9b8ce1045798b8198 将固定内部接收表移至独立、无网络、带专用标签的临时 ClickHouse。独立写入进程在数据库确认插入后发出同步标记，父进程在回执前 SIGKILL 并核对退出信号。原 DMP sending 到期限后仍不重发，只读 mTLS GET 两次恢复，表中仅 1 行。写入进程被强杀，GET 服务仍在，不主张整个接收集群同时失效。

2ab93122f7bfe3dd685bf1aff75502e4d8324342 将 paired 与旧任务分流。专用队列从持久任务读取 epoch，认领、回查与确认都复核原交付、拒绝、排空及接收摘要。任务标识绑定完整任务键和票据摘要。独立接收进程核对容器标签、网络、固定配置、唯一摘要和三个数值。只删除该合成行，同步变更完成后持久化签名见证。首个接收进程中断回执，另一接收进程通过独立意图库和见证恢复，持续消费者只 GET，不再 POST。确认后队列空闲。账本逐租户行数和总额、交付状态和票据校验值前后相等。未改变原始账本或审计。

**实测与修正**

- 5348ee5f5ab4468da44d0cafc3f6b45913f982b9 对齐离线模块运行方式。最初白名单漏列必填 synthetic，11 行均被拒绝。172448e、4cfd8aa 拆分检查并恢复该字段，仍要求真值。诊断编辑误改删除后零行断言，引起脚本语法错误。994bc864ef58a4b757c36293309b0f546350902d 修复，相关 sh -n 全过。以上失败均未计通过。
- 环境 GOWORK=off GOFLAGS=-mod=readonly GOPROXY=off。本地脚本只在临时目录映射现有模块。最终代码 994bc864ef58a4b757c36293309b0f546350902d 运行 `sh dsp/scripts/synthetic/paired.sh`，$TMPDIR/tmp.Uyghjp6Pp9。TestPairedAdmission 3.98s，TestPairedErase 2.80s，TestReportAdmission 0.69s。cohort 56/61，dmp/synthetic 126/144。实际接收行 0.5 / 0.002 / 2.5，删除 1→0，签名见证与认领各一份。
- `sh dsp/scripts/synthetic/attribution.sh` 在 5348ee5 和 4cfd8aa 启动的两轮均通过，后者日志 $TMPDIR/attribution.QaxuaYal。相对 994bc86 唯一差异为该脚本不加载的 check-paired.inc。任务 21/21，授权 23/23，核心联合覆盖 consentlive 295/343、SSP inbox 77/85、媒体 538/622、DSP receiver 428/501、dmp/synthetic 39/42、consent 464/539、unlink 35/40。七份主日志合计 57 次顶层 PASS（含重复环境检查），无 FAIL/SKIP。两套真实 race 按相同源码语句位置联合统计 consent 484/539。改动 Go 包同上节标签 vet、lint 均通过。
- **冻结 #1 本地合成通过。** 两副本同修订、错签名/作用域/过期/断联、撤回与 finalize 双顺序、未知交付及重启恢复均有实测。签名媒体入口与独立 SSP、DSP 接收进程覆盖 lookup 和 disclosure，十个跨用途复用负控，合成标记未进入竞价和捕获日志。真实投影原始表和去重表逐行核对字段集合、synthetic 真值、空授权引用及敏感标记。归因、计量使用独立许可，训练与导出仍拒绝。各出口用独立隔离套件验证，未接真实供应商。
- **冻结 #4 本地合成通过。** 固定 UTC/USD，未改动 performance.sql 对真实点击和签名订单与 ClickHouse 双读一致。2 曝光、1 点击、2000 成本、6000 购买、1000 退款，CTR 0.5、CPC 0.002 USD、ROAS 2.5。购买窗上界与前后位置为只读视图偏移负控，零点击来自真实第二租户，零曝光与成本为 SQL 表达式负控。另用实际受控写入与双源封闭验证整 7 日及提前 1 微秒。混合版本、合成标志和币种隔离，撤回后源关联 A 清除 2 条、B 不变，保留 4 条订单，故障回滚及无见证 pending。两种隔离接收表的受限 TSV/CSV 均拒绝且零正文，导出预检不产生授权交付。
- 本地新增场景累计 **4/4**，含此前分别验收的 #2、#3。本轮没有统一重跑 24/24、默认和全部真实核心门禁。无生产就绪、全域物理删除或跨库原子承诺。HTTP 报表正文、实际导出及生产入口继续关闭。

### 2026-12-30 同候选本地验收

实测代码 `6ee77ae00d312282f96b5a7e0bdc61a82869254f`，11:14–11:24 JST。相对 ca2c9e8 为 126 文件，+10479/−19。Mac 上独立本地克隆，隔离 Compose 项目 sp03ae0svo9p 与独立临时容器，日常运行容器名单前后一致。原 go.work.sum SHA-256 保持 8672f2dd8115983c4dba63ee0b0a885aeae967d330cf694199108ee62bf3dcec。临时原始证据目录 `/tmp/oa03.Ae0sVO9p`，各项 .cmd、.time、.log 与 status，子脚本输出的 Evidence 和 Synthetic objects 指向独立临时日志。

- `make coverage COVERAGE_FLAGS=--check` 核心 43/43，总 13657/16650。首轮 integration 临时环境未传两端 Valkey ACL 凭据，保留 integration-raw。修正脚本 int2.sh 在新空库运行 `make coverage-integration COVERAGE_FLAGS=--check`，real-raw 35/35 逐包 ≥85%，总 12232/14696，race 44 包 622 个顶层通过，零跳过。五模块 `GOFLAGS="-mod=readonly -count=1" make test` 611 次顶层通过，84 个环境跳过按包和测试名逐项核对，83 在真库通过，另一个在 Collector→Jaeger 通过，见 skips.tsv。nonceprobe 5 项两轮 10 次通过。
- `sh identity/rbac/live.sh` 31 项 728/806，fence-live.sh 4 项。额外真库语句并集见 union、union.log 与 cov/。以真实 integration、RBAC、带采样的 x-dmp、x-dsp、x-fence、x-win、x-finance、x-agency、真实媒体及 DSP 接收进程和 TestSingleImpHTTP 合并，按文件与语句块去重并检查块大小，不含默认 profile。RBAC 758/836，DMP control 692/732，DSP HTTP 479/559、control 1778/1974、decision 230/263、lease 1262/1363，SSP HTTP 614/718、control 1629/1839、ledger 622/674、synthetic 35/40。单开 measurementlive 的 SSP HTTP 83.4%，含 medialive 的对应单测和真实接收合计 538/622。没有把单标签结果当作完整覆盖。
- 原 16/16 见 e2e-run/summary.json，SHA-256 90b3570e6d628e2d38e0fbcd763f38fe2a0e2533e676d56879e8a53c2c5620cb。run-e2e.py --revision HEAD --check-scenarios，mandatory_missing 为空，浏览器 3/3，api_substitutes=false。SPEC-02 四项分别运行 console/scripts/synthetic/check.sh、同脚本 --agency、ssp/scripts/synthetic/publisher.sh、dsp/scripts/synthetic/finance.sh。代理首次因 Python 缓存触发干净检查，第二次缺 Playwright，另一个同 SHA 干净克隆离线 npm ci 后 agency3 七阶段 13 顶层全通过。覆盖采样重跑不增分母。
- 新增 4/4 按冻结清单分别重跑。#1、#4 使用 dsp/scripts/synthetic/attribution.sh 和 paired.sh，summary.log 中 orders、withdraw、unknown、tasks、consent、paired、admission 依次 2/3/3/21/23/3/2 次顶层通过，含重复准备步骤。接收进程写后强杀、丢确认、两次 GET、撤回删除 1→0 及账本和交付留存比对通过。最小聚合 0.5、0.002、2.5。consentlive 295/343，跨场景 consent 483/539，SSP 收件 77/85，DSP 接收 428/501，unlink 35/40，cohort 56/61，dmp/synthetic 126/144。
- #2 见 signed.log，measurementlive 的 TestSingleImpHTTP 10/10 子例。#3 见 ssp/scripts/synthetic/projection.sh，SSP 前后 38+2、DSP 9+1，ledger 649/708、conversion 67/69、projection 102/115。dsp/scripts/synthetic/worker.sh --measurement 真库两次 SIGKILL，TestJointProjection 三阶段和 4 项边界通过，watermark 25/26、conversion 100/105。合计 24/24 是同 SHA 分项复验，无必测缺失或跳过。
- make lint、五模块 vet、扩展标签 vet/lint（tagvet.cmd 与 taglint.cmd）、migration-check、部署脚本 91 项、actionlint 1.7.12 四个安全工作流、DSP Linux 构建通过。Console npm test 16/16、make ui、UI 37/37、consoleui race、两端 npm audit 0。默认 govulncheck 1.8.0 用 Go 1.26 构建，源码扫描失败。用本地缓存按 CI 版本 1.10.0 重建，make vulnerability-check 五模块含测试和 E2E 四个二进制扫描均未报告漏洞。
- **独立模块整理仍有缺口。** 五模块 go mod verify 通过。GOWORK=off GOPROXY=off go mod tidy -diff 在 identity、dmp、console 通过，SSP 缺本地 dsp/measurementtest，DSP 缺本地 dmp/synthetic。仅在临时 modfile 添加相对映射并整理后，两者 verify 和 tidy -diff 通过。SSP 需对齐 DSP 的 x/image、x/sys、x/text。仓库模块声明未改，不能将临时文件验证计作原始五模块 tidy 全绿。
- 仅本地合成证据。HTTP 报表正文、实际导出和生产接入保持关闭。未验远端 CI、真实外部身份或资金、全域物理删除、独立机压测及发布审批，不标记生产 Verified 或 R0。

### 2026-12-30 模块解耦与统一复验

- 16b641c 给 DSP 增加仓库内 DMP 测试映射，Docker 构建只另复制 DMP 模块声明。独立 Linux 构建、control/conversion race、五模块 verify 通过，当时 tidy 4/5。日志 /tmp/oa03mod.0g5atN7b/final.log。临时反向引入 DSP 会改变 SSP Linux 二进制的 sys/text 版本，因此未采用。
- 812ce55 的 measurementlive 独立 bidder 使用真实 DSP HTTP adapter。三项 race 覆盖 85.7%，vet、lint 通过。回环进程实测未签名 401、单次状态和空报告、再次读取排空及访问日志。该步尚未切换 SSP。
- **统一实测候选 ff20b4a1d89b456b3a58b45b69546c39a88c4175**。相对 ca2c9e8 共 131 文件 +10774/−20。SSP 两个测试通过回环 HTTP 调用独立助手，保留请求签名、状态、次数、链结构与日志断言。consent.sh 在私有目录预构建助手，媒体子进程从自身文件旁启动，不再使用 SSP 临时 modfile。标准输入给定合成链和读取指令，标准输出限 128 KiB，日志限 64 KiB，超时或子进程异常退出均失败。
- 15:58–16:06 JST 独立克隆与临时容器，原始目录 /tmp/oa03final.QERW2m6O，status 43 项命令均退出 0，含依赖准备及覆盖采样。按文件前缀查 .cmd、.time 和 .log，子日志由 Evidence 或 Synthetic objects 定位。原 go.work.sum SHA-256 仍为 8672f2dd8115983c4dba63ee0b0a885aeae967d330cf694199108ee62bf3dcec，运行容器名单前后一致。
- modules.log 使用 GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly 对仓库原始五模块逐个 go mod tidy -diff 和 go mod verify，均 5/5。SSP、DSP 独立 CGO_ENABLED=0 GOOS=linux 构建成功。go version -m 的 SSP dep 行与变更前 Linux 基线逐行一致，未升级生产依赖。
- make coverage 和 make coverage-integration 均带 COVERAGE_FLAGS=--check，逐包 85% 门槛 43/43、35/35，总计 13657/16650 和 12232/14696。GOFLAGS="-mod=readonly -count=1" make test 五模块 race 611 次顶层通过，84 项环境跳过按包和测试名核对，83 项在真实集成通过，1 项独立 Jaeger 通过，见 skips.tsv。真实集成 622 项零跳过。nonceprobe 两轮 10 次通过。RBAC live 31 项 728/806。
- 原 16 项用 run-e2e.py --revision HEAD --check-scenarios，mandatory_missing 空，浏览器 3/3，api_substitutes=false。e2e-run/summary.json SHA-256 311c009d403091f48905bf6809af2768cf8b9452dfdf08178963b041b9b129b8。SPEC-02 owner、agency（7 阶段 13 顶层）、publisher、finance 四个 runner 全通过。
- SPEC-03 #1、#4 使用 attribution.sh、paired.sh。$TMPDIR/attribution.l3q9tprm 和 $TMPDIR/tmp.1pB8fx8c3f 的 orders、withdraw、unknown、tasks、consent、paired、admission 日志分别 2/3/3/21/23/3/2 次顶层通过，无失败或跳过，含重复准备。真实写后强杀、一次插入两次 GET、撤回 1→0、留存文件 cmp、最小聚合 0.5/0.002/2.5 通过。#2 TestSingleImpHTTP 10/10 子例。#3 projection.sh 和 worker.sh --measurement 通过，两次 SIGKILL 后恢复，TestJointProjection 三阶段通过。**同一 SHA 本地合成 24/24**，复测和采样未重复计数。
- 按上一轮相同语句块规则，只读汇总本轮真实 profile。RBAC 758/836，DMP control 692/732，DSP HTTP 479/559、control 1778/1974、decision 230/263、lease 1262/1363，SSP HTTP 614/718、control 1629/1839、ledger 622/674、synthetic 35/40。单独 measurementlive 的 SSP HTTP 83.4%，纳入对应媒体进程 538/622。DSP 接收 428/501、SSP 收件 77/85、consentlive 295/343、跨场景 consent 483/539、unlink 35/40、cohort 56/61、DMP synthetic 126/144、projection 102/115、watermark 25/26、conversion 100/105、投影 ledger 651/708。独立 DSP helper 85.7%。汇总脚本副本保存审批超时，以上数据从本轮 profile 直接复算。
- make lint、五模块 vet、扩展标签 vet/lint、migration-check、部署脚本 91 项、actionlint 四工作流通过。Console 16/16、UI 37/37、consoleui race、两端 npm audit 0。govulncheck v1.10.0 五模块含测试及四个实际 E2E 二进制均未报告漏洞。
- 本次仅本地合成。未验远端 CI、生产镜像、真实外部身份或资金、独立机压测、全域物理删除及发布审批。实际导出、HTTP 报表正文及生产入口保持关闭，未标记生产 Verified 或 R0。
