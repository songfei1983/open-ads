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
