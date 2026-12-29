# SPEC-02 · 多租户、组织与细粒度 RBAC

状态：Draft（02.1、02.2 本地合成契约完成，运行时待验）｜阶段 A｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-01](01-release-security.md)｜用户差距维度：4｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

SSP/DSP 的 SQLStore/预算构造时绑定 tenant，DMP 有租户作用域，P12 只读核对；Console 通过服务端管理 token 代理，不是终端用户授权。

先组织/角色/资源范围及审计，再多租户 runtime 和运营 UI；第一期邀请/管理本地合成组织，不接真实身份供应商。

## 2. FR · 需求与架构契约

- 概念模型 tenant、organization(parent)、membership、role_binding(scope type/id)、principal、service_account、audit_event。tenant 是数据隔离边界，广告主/代理商/媒体主为租户内组织或有显式授权的合作方，不用角色代替资源隔离。角色建议 tenant_admin、agency_operator、advertiser_operator、publisher_operator、finance、reviewer、readonly；deny by default、最小授权和独立财务审批。
- 统一 Principal 从已验证 OIDC/服务凭据适配器建立，tenant 从可信 membership 或 partner mapping 导出，不信任请求自报 tenant/actor；授权在 application 与 repo 共同约束。新增管理资源（拟议 /admin/v2/organizations、/memberships、/role-bindings）先定义 OpenAPI、If-Match/版本和分页；现有 /admin/v1 仅兼容隔离的内部维护入口。
- 审计含 actor、tenant、action、resource、request ID、发生时间、策略版本、结果和脱敏变更摘要；重要审批双人规则；数据库、ClickHouse 查询、Valkey keys、素材路径、快照、异步任务和报表导出统一 tenant 作用域。Console 使用短时 HttpOnly 会话和 CSRF；不向浏览器分发服务 admin token。
- Phase A 先用现有 Store 按 tenant 装配实例；评估同进程 tenant runtime registry 的有界缓存与独立版本/连接池，禁止到处传可变全局 tenant。迁移旧默认租户，新增字段/索引先兼容后校验。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [x] 02.1 权限矩阵与 schema；独立验证及记录证据。
2. [x] 02.2 可信 principal、授权及服务契约（仅本地 synthetic，见放行记录）。
3. [ ] 02.3 runtime/Console/迁移；独立验证及记录证据。
4. [ ] 02.4 双租户 E2E；独立验证及记录证据。

## 4. AC · 验收测试

- A 权限矩阵自动化：两租户同名/同 ID 资源，读取、列表、创建、发布、上传、导出、回调、缓存和异步任务均拒绝越权，404/403 口径固定，无存在性泄漏。
- B 代理只可操作分配广告主，媒体主不能读出价/广告主订单，财务不能审核素材，管理员不能自行批准其付款；撤销角色后旧会话不可继续写入。
- C 并发两租户发布、竞价、归因、冲正，各自预算/账目独立；审计失败时敏感写不成功，伪造 actor 不生效；至少 4 个真实 E2E（拥有者、代理、媒体、财务越权）。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

暗开新 v2 查询，按合成租户启用；任何跨租户可见即关闭受影响入口。旧 v1 只保留已批准内部兼容；回退不得恢复撤销权限。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。

### 2026-12-28 · 本地合成验证

[矩阵、所有权、回退、冻结场景](../../reviews/spec-02-1.md)。基线 3f6fb10，c2fcc86 为独立库 schema 和 OpenAPI 草案，代码候选 3391edc0109857978062ae810ed95b158b6224be 包含 02.2 局部能力。Reader.Get 仅接受对象 ID，Resolver 由构造器注入；业务层要求精确读授权，仓储 SQL 同语句复核租户、主体、成员、组织、绑定及 epoch。未注册路由。仅支持合成人员读，无生产策略变更。

- python3 identity/migrations/check.py 在隔离 MariaDB 13.1 验证空库往返、现有两端迁移与 Sandbox 保留、跨租户外键、角色撤销、同 ID 不同内容、epoch 失效及有数据回退拒绝。首轮扩展夹具因二进制 ID 与数字比较报 1292，显式转换后通过。OpenAPI 仅做关键契约断言，未运行完整规范校验器。
- make migration-check 通过。新增库不在 Compose 自动迁移内。数据库真实执行预编译 SQL，Go 驱动路径另以替身测试，未做端到端 HTTP 验证。
- identity 下 go test -race -count=1 -cover ./rbac、go vet ./rbac、golangci-lint run ./rbac 通过。初轮 74.4%、复杂度超限，拆分后 79.4%，补齐仓储分支后 100%。覆盖工具单测 3/3。make coverage COVERAGE_FLAGS=--check 原 40 包加新包 41/41 逐包 ≥85%，rbac 34/34 语句，临时证据 $TMPDIR/open-ads-cover-_ot995mm。
- 02.2 待实现可信凭据适配、成员选择及多授权、服务账户、敏感写事务与审计、双人审批和跨库撤销栅栏。02.3/02.4 待实施。本候选未跑全量真实集成 34 包、原 16 与新增 4 个真实 E2E。外部审批与 01 发布阻塞保持。

### 2026-12-28 · 02.2 部分实现，未接生产

读路径 24d07f5，代码候选 `a5ebf78ec3da6bb420a7da6960f4ea001237dbf8`。显式构造 identity/rbac.NewSyntheticHandler 才启用两个端点。现有二进制未挂载，Console、v1 与生产凭据保持隔离。

- 仅合成环境，服务端预置独立随机 bearer 对应一个主体、租户、成员、纪元、到期时间与多个授权上限。构造时复制授权并只索引凭据摘要。请求头自报 actor、tenant 无效，查询参数拒绝。GET /admin/v2/organizations/{id} 逐项选择匹配授权，SQL 同语句复核完全相同的角色与范围、活跃人员或只读服务账户及组织，越界与不存在统一 404。
- DELETE /admin/v2/role-bindings/{id} 仅允许两个不同的有效人员管理员撤销非管理员绑定。强 If-Match 缺失 428、格式错误 400、旧版本 412。首次 202，按租户、不可变绑定 ID、版本、纪元限定五分钟提案，发起人重复请求 409，不重复计票。复核时查双方当前资格，拒绝服务账户。按租户先锁，事务内更新版本、提升 epoch、清除提案并追加可信 actor、资源、请求 ID、策略版本和变更类别。审计失败回滚。成功 204，旧纪元重试 404。提交响应未知返回 503，须核对审计与当前版本，尚无按客户端请求键回查接口。提案过期后重新发起。000002 先于写入启用，存在待审提案时禁止 down。
- 仅身份库本地事务。跨库尚无原子保证。目标服务须先冻结该租户写入，持久化新纪元并排空旧事务，所有目标确认后才恢复；任一超时、断连、版本落后均保持拒绝，禁止回落旧快照。此协议未实现，禁止接入业务库。真实凭据、同一自然人多账号归并、拒绝事件审计、其他管理接口、付款/授权审批、运行时及 Console 仍待完成。

复验命令与结果：

- `python3 identity/migrations/check.py`、`make migration-check` 通过，隔离 MariaDB 13.1 两版空库往返、升级与非空保护通过。
- identity 下 `GOWORK=off go mod tidy -diff`、`go vet -tags rbaclive ./rbac`、`golangci-lint run --build-tags rbaclive ./rbac` 通过。初轮编辑与编译错误、错误处理和函数复杂度 lint 问题均已修复。
- `go test -race -count=1 -cover ./rbac` 90.3%。`sh rbac/live.sh` 使用临时随机回环端口、真实 Go MySQL 驱动和 MariaDB，8/8 无跳过，race 94.3%。GET 经本机 HTTP，DELETE 经 handler 与 ResponseRecorder。覆盖同 ID 双租户、伪造头、服务与人员撤销、成员和角色撤销、旧纪元、独立复核、审计触发器故障回滚及并发复核仅一次成功。
- 仓库根目录 `make coverage COVERAGE_FLAGS=--check` 41/41，rbac 159/176，临时证据 $TMPDIR/open-ads-cover-0b6r7ts0。全量真实集成 34 包与 16+4 E2E 本轮未跑，冻结分母不变。

### 02.2 · 三库栅栏和管理契约本地候选

代码 `e23a379824901481c9fdf7c17df9011dcf7374dd`，基于 d01eacd。708efcd 栅栏，5ad5e45 管理查询，839cbaf 创建，e23a379 独立授权审批。替代上轮“栅栏未实现”的本地状态。生产仍关闭。身份库在 000002 后顺序执行 000003–000005；另在两个隔离目标库分别执行 identity/rbac/target/000001，显式配置每租户的 supply、demand 与初始 epoch。空表可逆序回退，已有数据保留审批、幂等与纪元，停止入口，不通过降版恢复权限。

**栅栏协议**。仅在可信配置中通过 NewFence 注入三个独立 MariaDB 主库。使用 NewFencedHandler 替代单库构造器并由目标适配器在授权后调用 WithWrite。目标持有租户行共享锁到事务结束，在线比对会话、目标、本次身份库 epoch 和 released_epoch。无记录、错目标、不匹配或不可达都拒绝。调用方仍须限定 DML 租户、禁止另开连接或提前提交。此接口只保证纪元，不能代替权限判断。

身份库同一事务确认角色变更、审计和递增 epoch，旧放行记录立即失配。已准入的事务可能在身份库提交后完成。Recover 只从主库读当前纪元，依次排他更新两目标，等候旧事务排空并回读持久值，最后按身份库当前纪元条件放行。没有跨库原子提交。目标超时可能已执行，不能据此降低 epoch。身份提交已知、后续确认失败返回 503 和对应 committed_fence_pending 错误；仅重做 Recover，禁止重放业务变更。最后放行丢回复时可能已经全部完成，须回查。目标提交未知返回 ErrCommitUnknown，业务按自身幂等键对账。身份提交未知仍须依据审计与申请记录核对。未实现自动恢复、主从切换、备份回滚检测和实际业务接流。禁止使用滞后副本或旧备份。

**管理范围**。显式构造的合成 v2 共 10/12 个操作。三种集合仅活跃人员管理员读取，游标绑定租户、主体、成员、纪元和集合，实例重建后须重新分页。组织详情保留显式只读范围。POST 组织和成员以租户、可信 actor、UUID Idempotency-Key 和规范内容校验重放，成员不自动获权。POST 角色绑定以租户内共享 UUID 申请，五分钟内两名不同人员管理员提交相同内容，复核对象版本、身份和范围。拒绝自授、服务账户非只读授权及新增 tenant_admin。确认、审计、绑定、epoch 同事务。申请过期或内容变化需新键。组织和成员 DELETE 尚未接入，需先冻结下属资源、最后管理员与级联撤销处理。拒绝事件独立审计、真实身份唯一性、付款审批及 02.3/02.4 仍待处理。

**同候选复验**。make migration-check、python3 identity/migrations/check.py、identity 下 go vet -tags 'rbaclive fencecheck' ./rbac 与 golangci-lint run --build-tags rbaclive,fencecheck ./rbac 通过。sh identity/rbac/fence-live.sh 三项 race 通过，独立三容器真实重启、部分确认、超时、双租户和 HTTP 撤销后恢复。首轮错误假设超时等于回滚，重启时实际目标已推进；改为单独核验未知结果，并用数据库触发器确定性制造部分失败。sh identity/rbac/live.sh 20/20 无跳过（含单测和真实驱动），90.7%。首轮默认覆盖 72.4% 和 lint 复杂度等问题已修正，最终 make coverage COVERAGE_FLAGS=--check 41/41，rbac 504/579（87.05%）。Mac 临时日志 $TMPDIR/spec022.umjMb09s，默认原始 profile $TMPDIR/open-ads-cover-6dm7f6sn。未重跑全量集成 34 包、16+4 真实 E2E，未验收生产或远端 CI。

### 02.2 · 本地合成契约收口

基线 43bbd79，实测候选 `a2b8fd2d14fff8ebedbb9f0195a7453ce405c4b1`。4a73ee9 受限软撤销，39e4edd 拒绝审计，f1108a8 合成双人决策，7d0fb44 防止旧创建结果重放，a2b8fd2 独立真实库门禁。仅更新本地验收状态。全 SPEC 保持 Draft。

- [OpenAPI v2](../../../identity/docs/admin-v2.json) 12 个操作均挂载在显式合成构造器。TestOpenAPIRoutes 逐项比对未登录 401 与 no-store，授权后路径另有按资源的真实驱动测试。没有做完整第三方规范认证。
- DELETE organizations 和 memberships 仅允许当前人员管理员，强 If-Match，限定租户且在同一租户锁下串行化。保留历史，不级联。活动子组织、成员、目标绑定阻止组织撤销，任一活动角色阻止成员撤销，不能借删除成员跳过双人审批或移除末位管理员。已撤销记录不可再授予；待审申请随 epoch 变化失效。实际业务资源尚未接入，接入前须补同等冻结保护。
- 成功时同事务追加审计、递增对象版本和租户纪元，204。重复删除或旧会话返回 404，无重复副作用。提交结果未知返回 503，使用新授权核对管理列表状态、版本及该租户对象审计，再决定是否重试。已提交但同步失败只重试 Recover。原创建键在撤销或变更后返回 409。拒绝审计仅使用已验证身份，403/404/409 单独追加，同请求 ID，目标 ID 置零，失败仅记录无敏感字段的警告，保持原拒绝。匿名 401 不向租户审计归属。未提供可靠外送。
- 新增独立身份库 000006，空表可回退，有记录拒绝 down。NewSyntheticDecisions 的 Propose/Approve 各自核验同组织不同人员、财务角色、成员、版本、摘要、五分钟窗口与 epoch。申请 ID 只对应一次不可变意图，同人同内容同阶段重放不重复记账审计，提交未知按原 ID 核实。无支付指令、凭证签发或账务副作用，真实资金权威仍归 SPEC-07。

**候选复验**。make migration-check、python3 identity/migrations/check.py、identity 下 go vet -tags 'rbaclive fencecheck' ./rbac、golangci-lint run --build-tags rbaclive,fencecheck ./rbac、go test -race -count=1 -cover ./rbac 通过。make coverage COVERAGE_FLAGS=--check 41/41，identity/rbac 637/738（86.31%）。sh identity/rbac/live.sh 含真实数据库、接口与单测共 28/28，672/738（91.06%），必测缺失或跳过即失败。sh identity/rbac/fence-live.sh 独立三库 4/4，包括软撤销同步失败与恢复。初轮变量声明、上下文 lint、延迟审计复制请求 ID 导致漏写、旧测试混计拒绝与成功事件均已修复复验。Mac 临时目录 $TMPDIR/spec022-final.dr1Izaws、$TMPDIR/rbac-live.SWtodKgY、$TMPDIR/open-ads-cover-tftpwlij。此次未重跑原 34 包真实集成及 16+4 真实 E2E，新增真实库包单独执行，不抵扣原门禁。

**02.3 接入前提（仅设计）**。由受信服务适配器为每个租户显式装配现有 Store 和目标主库，实例缓存仅复用连接与不可变配置，禁止缓存授权结果。请求和异步任务各自核验 live membership 与 epoch，目标写事务在 WithWrite 内以租户限定谓词执行。接入前证明全部写入口和下属业务资源纳入冻结，异常租户停止接流。Console 仅走服务端会话和 CSRF，v1 继续隔离。不接通真实 OIDC、供应商、用户数据、支付或生产实例。02.3 和 02.4 尚未验收。

### 02.3a · DSP 暂停草稿入口，部分本地验收

基线 d9bd390，授权适配 1bfb539，实测候选 `c91b932c8e9c4a90b7b2b0f598eafa9af8507571`。仅启用合成 DSP 控制面的一条业务路径。02.3 仍未完成。

**装配与请求**。在专用隔离库和独立监听器中显式构造 control.NewSyntheticCampaignHandler。可信配置最多 32 个租户、每租户 128 个广告主。注册表复制 ID，按租户构建已有 NewSQLStore，共用注入的连接池。身份组织与 DSP advertiser 必须由装配方事先核对同租户同 ID。独立凭据绑定合成人员与成员，授权上限不代替实时校验。不能与 v1、旧写入者或后台发布进程共用合成库。当前生产二进制不挂载。回退先停用和排空该监听器，保留业务表、纪元、审计和回执。

- POST /admin/v2/advertisers/{advertiser}/campaigns 要求 Bearer、32 位小写十六进制 Idempotency-Key 以及 starts_at、可选 ends_at（RFC3339，微秒精度）。仅创建 paused 草稿。GET 同路径追加 /{campaign} 只读当前广告主有合成回执的版本 1 暂停草稿。路径 ID 为 32 位小写十六进制。没有集合列表、修改、发布、素材、预算、v1 或其他写入口。
- 每次请求在 demand 栅栏事务中校验可信 epoch、放行记录、有效主体和成员、组织、实际角色与指定广告主。DSP 再核对注册范围、租户与广告主状态，使用同一事务和现有 CreateCampaign 共用的插入逻辑。回执以租户、广告主、真实主体、请求键隔离；相同内容重试返回同一 ID，异内容 409。提交未知 503，按相同键和内容回查。没有跨库原子承诺。启用前须由可信操作员配置双目标行并 Recover。

**同候选证据**。根目录执行 `sh dsp/scripts/synthetic/check.sh`，临时三个 MariaDB 13.1、随机回环端口、真实 HTTP 与 Go 驱动。应用 DSP 现有 up 迁移和旧 Sandbox 种子，另加两个目标栅栏及独立回执迁移。TestDraftLive、TestDraftRestart 均通过 race。验证 A/B 同主体、成员、广告主及相同 campaign ID 对应不同日期，跨租户详情拒绝，伪造头不生效，撤销、纪元过期、审计触发器失败回滚、重启幂等、旧租户行未变、outbox 为零。空回执库 up/down/up 成功，有数据 down 按预期返回 1644。首轮错误方法对已匹配详情路径实际返回 405，已修正并另测真实发布路径 404。上下文传递和预分配 lint 问题已修复。

`go test -race -count=1 -cover ./identity/rbac ./dsp/internal/dsp/control`、同两包 go vet -tags draftlive 与 golangci-lint run --build-tags draftlive、make migration-check 通过。make coverage COVERAGE_FLAGS=--check 默认 41/41；DSP control 1318/1498，identity/rbac 659/765。sh identity/rbac/live.sh 29/29、694/765。临时证据 $TMPDIR/spec023.HoIAHUpo、$TMPDIR/rbac-live.pc8QZ10n、$TMPDIR/open-ads-cover-5kcu8wz7。未新增核心包。原 34 包全量集成、16+4 真实 E2E 待最终复验。

**隔离边界**。supply 只验证目标纪元，未运行 SSP 业务。代码核对 SSP control.NewSQLStore 和 DMP control.NewClickHouseStore 已绑定租户；DSP UploadAsset 向文件库传租户、PublishPending 使用租户 manifest 键，但这些写入没有经过本入口的冻结协议。SSP/DMP、ClickHouse、Valkey、对象文件、快照、任务、报表及 Console 均未接线或验收。不得据此开放其他业务路径或迁移真实租户。

### 02.3b · SSP 媒体主广告位读取与发布

基线 c6b98c4，实测候选 `402c8b4eb5a9f346dcd8555353b53077f945992d`。NewSyntheticInventoryHandler 只装配最多 32 个显式租户的现有 SQLStore，默认无路由。仅隔离监听器和专用合成库，禁止共用 v1、发布 worker 或其他写入者。媒体组织 ID 预置为 SSP publisher ID。复用身份会话与 supply 栅栏，每次核验人员、活动成员、所属组织、角色、作用域和 epoch。管理表未给媒体主创建权，因此不开放创建、编辑或其他资源。

GET /admin/v2/publishers/{publisher}/placements/{placement} 返回名称、状态及版本。POST 同路径追加 /publish，JSON version 必须为正。事务锁定租户、广告位、站点和发布商，要求活动且父级当前版本已发布，复用既有发布校验、投影和 outbox。在同一事务记录媒体主、主体、请求版本、结果版本与纪元。原主体重放同一版本取原回执，其他陈旧请求 409。提交未知时相同身份和版本回查。202 仅表示已进入待投递队列，不证明 Valkey 或广告投放已更新。回退先关闭入口、排空事务，保留回执和事件；非空 down 预期拒绝。

验证：sh ssp/scripts/synthetic/check.sh 2/2，三台隔离 MariaDB 13.1 和真实 HTTP，双租户相同媒体及广告位 ID 各自读出不同名称，拒绝仅存在于另一租户的广告位和错媒体发布；伪造头无效、撤权和旧纪元拒绝、审计注入失败时版本/投影/outbox 全回滚、重启重放只有一次发布。sh dsp/scripts/synthetic/check.sh 2/2，两端空库回执 up/down/up、非空 down 均按预期返回 1644。sh identity/rbac/live.sh 30/30，699/771。make migration-check、定向 race、inventorylive lint 和 vet 通过，首轮测试嵌套 lint 已拆分。make coverage COVERAGE_FLAGS=--check 默认 41/41，SSP control 1496/1735、identity/rbac 664/771。临时目录 $TMPDIR/spec023b.huqc9oCT、$TMPDIR/rbac-live.PioXdOkU、$TMPDIR/open-ads-cover-4_jraiyh。未跑原 34 包全量集成和 16+4 E2E；DMP、Console、异步投递与全域隔离未验收。02.3 继续保持部分完成。

### 02.3c · DMP 分群定义版本

基线 38ebb7c，代码候选 `72255310679c91f274900919d4018938bec4569a`。仅显式 NewSyntheticSegmentHandler，最多 32 个租户，独立监听器。GET /admin/v2/segments/{id}/version 只返回 version 数字。仅本租户人员 tenant_admin 具有 segment.version.read。会话限定上限，IAM 主库在查询前及返回缓冲值前核验组织、人员、成员、绑定、epoch 和 fence_release。最后一次核验为读授权时点，不保证跨库原子性。失效凭据 401，缺失或越权 404，依赖故障 503。ClickHouseStore 使用绑定租户与分群 ID，按版本倒序取一条，限制读取行数、字节和时间，关闭查询缓存，HTTP no-store。未接 Valkey、成员、画像、快照、写入、生产、v1 或真实身份。

- sh dmp/scripts/synthetic/check.sh 在独立 MariaDB 13.1、ClickHouse 26.9 空库迁移，真实 HTTP + race 2/2。同 ID 不同版本、伪造租户头无效、仅 B 存在、更新后立即可见、绑定撤销、旧纪元、缺少放行记录、移表故障与恢复、容器及服务重启。无新表，回退移除独立处理器。
- go test -race -count=1 -cover ./identity/rbac ./dmp/internal/dmp/control 通过。相同两包 go vet -tags segmentlive 与 golangci-lint run --build-tags segmentlive 通过。初次 lint 三处错误处理已修复。make migration-check 通过。sh identity/rbac/live.sh 31/31，728/802。make coverage COVERAGE_FLAGS=--check 核心 41/41，RBAC 693/802，DMP control 666/732。全量 34 包集成和 16+4 E2E 留待最终候选。

### 02.3d · Console 合成会话与本组织读取

代码候选 `e9d7a98b8ceb5a380f129a5c948fca4cd75e5859`。仅测试装配 newSyntheticConsole，独立 TLS origin，最多 32 名合成人员，限定单项 readonly 本组织授权。测试装配方获得一次性随机票据，POST /session 用 X-Login-Ticket 交换 Secure、HttpOnly、SameSite=Strict、__Host- Cookie 和 X-CSRF-Token。两分钟绝对上限从装配计时，不续期。全部请求严格校验 Host 和 Origin，POST /organization 与 /logout 同时要求会话及绑定的 CSRF 头。服务端以全新请求调用进程内真实 IAM v2 组织详情，忽略浏览器身份头，后端凭据仅驻内存。重建实例丢弃会话。未挂载默认 Console、v1、真实身份或其他业务代理，尚无浏览器 UI、更多角色视图及真实浏览器 E2E。

sh console/session-live.sh 2/2（TLS HTTP + 隔离 MariaDB 13.1 双租户同组织 ID、撤权、伪造头、跨会话 CSRF、单次票据、注销、过期，含 race）。go test -race -count=1 -cover ./console、go vet -tags consolelive ./console、golangci-lint run --build-tags consolelive ./console 通过。初次 lint 的测试复杂度已拆分。make coverage COVERAGE_FLAGS=--check 41/41，Console 304/344。全量集成和 E2E 未复验。

### 02.3e · 媒体主浏览器入口（冻结场景 3 的局部证据）

代码候选 `1414984d77afdc31ab7fd72e26a48c83ecacc579`。newPublisherConsole 仅在隔离 TLS 测试监听器装配，复用 Console 样式与短时会话。独立页面使用一次性票据，服务器预置 SSP 凭据、媒体主及单一广告位。POST /placement 和 /publish 只重建固定 SSP v2 请求，发布仅接收非零版本号。SSP 每次复核授权和栅栏。202 表示待投递。退出或刷新失败清除当前展示，其他角色业务按钮禁用。未挂载生产或 v1。

- sh ssp/scripts/synthetic/browser.sh 通过。Playwright 用本机 Chrome 两个独立上下文并发登录，测试证书限定本次公钥。真实 TLS Console、回环 HTTP SSP、三台独立 MariaDB，Go 两端 race。同媒体与广告位 ID 在两租户分别读取 A、B，直接 URL、跨域业务接口及缺失 CSRF 拒绝，浏览器请求与响应无 Authorization 头。A 发布后读 v2，B 在读后撤权，发布 404、刷新清空并禁用。核查 A 版本、审计回执、投影、待投递事件各按预期，B 无发布变更。初次缺 Playwright 对应 Chromium，改用本机 Chrome。测试辅助函数初次 lint 复杂度问题已拆分。
- sh ssp/scripts/synthetic/check.sh 2/2，重启与迁移通过，非空回退按预期 1644 保护审计。sh console/session-live.sh 2/2。go test -race -count=1 -cover ./console ./ssp/internal/ssp/control 通过。两包 go vet -tags consolelive,inventorylive,publisherbrowser 和 golangci-lint run --build-tags consolelive,inventorylive,publisherbrowser 通过。make coverage COVERAGE_FLAGS=--check 41/41，Console 355/400，SSP control 1496/1735。
- 合成页面独立于常规 Console SPA，仍缺其他角色工作台、双租户同名并发发布与归因隔离、实际投递。未复验全量 34 包集成、原 16 和新增 4 个 E2E，不能计作冻结场景通过。

### 02.3f · 广告主和代理商暂停草稿、财务负向权限

委派测试 `04bedc127e9d1c11dd4ccc9e7e7647627564ac4a`，实测代码 `2254c05b197749b76f6f5140b6ee64d63a8ede83`。newDraftConsole 仅在隔离环境装配，共用媒体工作台 TLS 会话、一次性票据、HttpOnly Cookie 和 CSRF。工作台角色仅决定展示及权限上限。服务器固定广告主，重建 DSP v2 请求，只开放创建暂停草稿和按 ID 读取。相同开始时间在本页沿用请求键，刷新或重新登录后不保证沿用，提交未知须先核对。无发布、素材、预算、支付或导出。财务席位隐藏工具并拒绝直达。

- sh dsp/scripts/synthetic/delegation.sh 1/1。三台独立 MariaDB，真实 IAM fenced handler 双管理员授予和撤销 agency_operator，重复同人确认 409，两次操作合计四条允许审计。代理会话故意多声明一个实际存在的广告主，实时 SQL 拒绝未分配范围。广告主和代理跨租户互读、财务直接读写均 404。撤权后旧纪元 503，另一租户正常。首次遗漏回执迁移导致 503，补齐后通过。
- sh dsp/scripts/synthetic/browser.sh 1/1。真实 Chrome 三个独立上下文、TLS Console 和 HTTP DSP。两租户同广告主 ID 并发创建、重放，代理跨租户读取 404，直达越权、缺失 CSRF、财务越权拒绝。双管理员撤销后旧会话读写均 503。核实两个主体与纪元对应两条回执和两个草稿，发布 outbox 为零。sh dsp/scripts/synthetic/check.sh 2/2，含重启、审计失败回滚、同 ID 隔离和回退 1644 保留审计。sh ssp/scripts/synthetic/browser.sh 与 sh console/session-live.sh 回归通过。
- go test -race -count=1 -cover ./console ./dsp/internal/dsp/control，两个包 go vet -tags consolelive,publisherbrowser,draftlive,draftbrowser 及 golangci-lint run --build-tags consolelive,publisherbrowser,draftlive,draftbrowser，make migration-check 均通过。make coverage COVERAGE_FLAGS=--check 核心 41/41，Console 404/455，DSP control 1318/1498。
- 冻结 1 的所有者创建组织与成员、冻结 2 的上传发布、异步回调、缓存和竞价预算尚未完成。未验收财务正向场景、生产接线或常规 SPA。全量 34 包集成和 16+4 E2E 未复跑，以上仅局部证据。

### 02.4a · 冻结场景 1 所有者

实测代码 `9607957e51e83e1cf009449aabb510c83251ca81`。本地合成新增场景 1/4。独立复跑 sh console/scripts/synthetic/check.sh，TestFrozenOwner 两次通过，最终记录 $TMPDIR/spec02owner.IZ4wM6pY/console-scripts-synthetic-check.sh。未运行原 16 项或全量 34 包集成，未完成项 2–4 不计通过。

共享 TLS 会话与独立 Console 页面，4 个 Chrome 上下文、真实进程内 IAM NewFencedHandler、IAM/SSP/DSP 三个隔离 MariaDB 主库。两个租户预置同名同 ID 组织和相同成员 ID，以不同版本辨别。并发点击创建同名组织和成员，服务端独立分配新 ID。浏览器通过受保护的代理并发读取两类列表和详情，核对同 ID 的版本、私有 ID 互读 404、跨租户游标 400、自报租户及 actor 头 403、正文 actor 400 和空 CSRF 403。创建和登录用页面操作，详情、越权和复核请求使用同一浏览器会话的 fetch。

A 的另外两名管理员经代理撤销所有者兼任的 publisher_operator，202、同人 409、独立确认 204。按既有策略保留 tenant_admin 身份。A 旧会话新建组织 403，B 同时同键创建 201。验证两库栅栏与 IAM 放行纪元 A=2/B=1，绑定状态、提案清空、组织和成员数量、创建回执、真实 actor 的允许和拒绝审计，以及两名复核人的独立审计。代理层提前拒绝的伪造头未到达 IAM，未计作 IAM 拒绝日志。

go test -race -count=1 -cover ./console ./identity/rbac、go vet -tags consolelive,ownere2e ./console、golangci-lint run --build-tags consolelive,ownere2e ./console、make migration-check 均通过。初次 lint 两项已修正。sh identity/rbac/live.sh 31/31，728/802。sh console/session-live.sh 2/2，sh dsp/scripts/synthetic/browser.sh 与 sh ssp/scripts/synthetic/browser.sh 回归通过。make coverage COVERAGE_FLAGS=--check 41/41，Console 469/525，RBAC 693/802。

**场景 2 最小差距**。DSP control.SQLStore.UploadAsset 先写文件再通过 db 登记，000002 素材表仅按 tenant_id、asset_ref 索引。需独立广告主归属记录、失败文件隔离和重试策略。CampaignAccess.Do 当前仅允许 order.read/create。增加 creative.upload 和 campaign.publish 时，须在 demand 栅栏内核验分配广告主、素材归属及当前版本。SQLStore.Publish 自启事务且 publishProjection 直接提交，需先抽出调用方持有事务的投影与 outbox 写入，连同主体审计、幂等回执一起提交，保留 v1 行为。异步交付、缓存、回调及竞价预算隔离仍须单独验证。

### 02.4b · 场景 2 私有素材上传（局部，仍 1/4）

代码 `3522817e417dcd62c2ff319425c0cd5af8003eb8`。仅显式 NewSyntheticUploadHandler，隔离监听器必须设置读取超时，调用方提供独占私有 FileStore 根目录，禁止与 v1、静态服务或任何投递进程共享。POST /admin/v2/advertisers/{advertiser}/assets，Bearer、32 位小写十六进制 Idempotency-Key、已知长度的原始图片（最小 1 字节，最大 10 MiB），每实例最多四个在途请求。在锁外有界接收，随后 demand 栅栏内实时核验 creative.upload、分配组织、活动租户与广告主，使用现有图片校验和不可变文件适配器。201 仅返回服务端生成的素材 ID。POST 同集合下 /{asset}/verify 空正文，重新核权并按租户、广告主、素材查回执及校验文件，成功 204，越界 404。无下载、发布或 v1 注册。

合成迁移 dsp/scripts/synthetic/000002_upload.up.sql 独立于默认启动。单行归属回执记录主体、纪元、请求键、文件引用、摘要、尺寸与时间。相同租户、广告主、主体、键和内容重放返回原 ID，异内容 409。文件与 DB 无分布式原子性。文件失败不提交，DB 失败后文件在私有根内不可经路由访问。提交未知 503 必须以相同授权、键、内容重试并核对回执。缺失或损坏文件核验失败。相同内容可共享租户内不可变字节，禁止失败时按哈希删除。测试使用临时目录随隔离环境销毁。持久环境尚无自动清理，须停写排空、排除未知提交并核对全部归属记录后才可离线清理无引用文件。非空回退 1644 保留审计。

- 原始记录 $TMPDIR/spec02upload.RFHryaEG。sh dsp/scripts/synthetic/upload.sh 通过 TestScopedUploadLive，真实 HTTP、三台独立 MariaDB 与本地文件。空表 up/down/up，注入回执失败 503、孤立文件实际存在、路径访问与无归属核验 404、重试与服务重建、同内容不同租户 ID、同租户已授权其他广告主不能引用、未分配代理及财务拒绝、双人撤销后旧纪元拒绝。两条可信回执，v1 注册与 outbox 均零。非空 down 按预期拒绝。
- sh dsp/scripts/synthetic/delegation.sh 通过，sh identity/rbac/live.sh 31/31（728/803）。go test -race -count=1 -cover ./dsp/internal/dsp/control ./identity/rbac ./dsp/internal/dsp/assets 通过，88.2%、86.3%、85.2%。前两包 go vet -tags draftlive 与 golangci-lint run --build-tags draftlive 通过，初次 lint 预分配提示已修正。make migration-check 通过。make coverage COVERAGE_FLAGS=--check 41/41，DSP control 1415/1604，RBAC 693/803。
- 未接浏览器上传、素材投递、发布事务、缓存、回调或竞价。未复跑 34 包集成和 16+4 E2E。

### 02.4c · 独立审核及暂停投影（场景 2 局部，仍 1/4）

8ae5735 将提交移回 SQLStore.Publish，保留 v1 行为。93e80b7 独立合成审核和回执，最终实测 `650462ec1f5ec760654e9c4b978dd4066e59be1c`。专用需求库 000003_publication，私有文件根、无投递 worker。NewSyntheticPublicationHandler 仅 POST /admin/v2/advertisers/{advertiser}/campaigns/{campaign}/assets/{asset}/{operation}，强 If-Match。approved/rejected 需要独立 reviewer 及 X-Asset-SHA256，拒绝创建者和上传者。决定按版本、纪元不可改，绑定广告主、素材及摘要。publish 复核实时授权、活动广告主、暂停草稿、私有归属、文件、审核决定与人员分离。demand 栅栏内同事务写时钟、暂停投影、outbox 和含 actor、epoch、请求键、事件 ID 的审计回执。202 仅登记。提交未知 503 时同一主体、范围、版本、素材和 Idempotency-Key 使用 receipt 查事件或原样重放，旧会话须重新授权，冲突 409。回执仅证明既往提交。

- 初版记录 $TMPDIR/spec02publication.CdiS7J3C，sh dsp/scripts/synthetic/upload.sh、check.sh、sh identity/rbac/live.sh 31/31、make migration-check 通过。首次并发浏览器发布出现 503。保留广告主和草稿行锁，移除只追加回执和审核查询的空范围锁，未捕获数据库死锁日志。修正测试中重复决定的冲突预期及 lint。
- 最终记录 $TMPDIR/spec02release.CLJi2dd6。BROWSER_CASE=TestPublicationBrowser sh dsp/scripts/synthetic/browser.sh 两次通过。Chrome 双租户并发上传、审核前拒绝、独立审核后发布、回查和重放同事件，财务拒绝。审核由单独测试人员会话对已知合成 PNG 摘要提交，不是人工审核 UI。sh dsp/scripts/synthetic/publication.sh 2/2，含拒审、跨租户、未分配、审计故障全回滚、三库重启和撤销，非空回退 1644。DSP、SSP 各自 sh scripts/synthetic/browser.sh 回归通过。
- go test -race -count=1 -cover ./console ./dsp/internal/dsp/control ./identity/rbac，同三包 go vet -tags consolelive,draftlive,draftbrowser 和 golangci-lint run --build-tags consolelive,draftlive,draftbrowser 通过。make coverage COVERAGE_FLAGS=--check 41/41，Console 499/562，DSP control 1521/1732，RBAC 693/806。未接实际创意投递、跨组织任务、缓存、回调、竞价预算。未复跑 34 包与 16+4 E2E。

### 02.4d · 暂停投影异步消费（场景 2 局部，仍 1/4）

代码 6b1020f35846ec031a7d8cd2a994061db81368bd。显式构造 NewSyntheticPausedWorker，每次 Next 用新提供的合成凭据重验 IAM、广告主分配和 demand epoch，锁定 outbox、回执与审核记录，核对可信 actor、幂等键、版本、暂停投影及私有文件摘要。独立 Valkey 键 synthetic:paused:{tenant:advertiser}:epoch:campaign:version:event，TTL 300 秒。缓存先写、数据库后确认，确认失败可留下短期孤值。Read 需要实时权限、数据库确认和内容一致，Reconcile 按事件回查并恢复冷缓存。撤权事件留待处置。仅单次轮询入口，无常驻调度，不与投放发布器共享测试库，不激活投放。

- sh dsp/scripts/synthetic/worker.sh（race）通过 Live 0.18s、Restart 0.10s。独立三库 MariaDB 13.1、Valkey 9.2 和 FileStore，双租户同广告主及活动 ID、相同图片与幂等键。覆盖 HTTP 上传发布、确认故障与重试、跨租户缓存污染、未分配与财务拒绝、容器和服务重启、冷缓存恢复、文件引用篡改、双管理员撤权后拒读及拒消费，旧事件未确认且无新增键。
- sh dsp/scripts/synthetic/publication.sh 2/2，保留审计删除按预期报 1644。go vet -tags draftlive 和 golangci-lint run --build-tags draftlive 对 DSP control、identity/rbac、DSP valkey 通过，0 issues。go test -race -count=1 -cover 对上述包及 DSP assets 分别 87.2%、86.0%、90.5%、85.2%。
- make migration-check 通过，无新表。make coverage COVERAGE_FLAGS=--check 默认 41/41 逐包 ≥85%。本机临时日志 $TMPDIR/spec02worker.32U98Q8y/{worker,pub,migration,default}。未重跑全量真实集成和原 16 项 E2E，竞价、回调和统一场景仍待验收。

### 02.4e · 同 ID 竞价预算预留（场景 2 局部，仍 1/4）

f5cf39a0e6c013cc57ae0b28d67ba0900877fece 仅新增 budgetprobe 测试及隔离脚本。sh dsp/scripts/synthetic/budget.sh 运行 TestTenantBidHolds（race）1/1，0.08s。独立合成行，不使用暂停投影。MariaDB 与 Valkey 中两个租户共用相同广告主、活动、行、租约请求、owner、预留 ID 和失标事件键。每个日及终身租约 80，ReserveForBid 各冻结 60，重复安装后再次超额申请均被拒。另一副本依次处理 A、B 零费用失标，直接读取两种租约 held_micros 均为 (60,60) → (0,60) → (0,0)，可用余额始终 (20,20)。

首测 tenant 0 :daily available=20 want=80 err=<nil>。核对现有 Lua 失标仅扣 held，不向旧租约补额，修正断言并增加逐键检查。首轮 lint 三项复杂度报错已拆分，go vet -tags budgetprobe ./dsp/internal/dsp/lease 与 golangci-lint run --build-tags budgetprobe ./dsp/internal/dsp/lease 复验通过，0 issues。未改默认构建或迁移，默认覆盖沿用 02.4d 结果。此处直接调用预算及失标存储接口，未验收真实竞价入口、HTTP 回调认证和跨组织拒绝，也未覆盖并发统一场景。

### 02.4f · DSP 签名竞价与失标 HTTP（场景 2 局部，仍 1/4）

53848150deaec772d62f42cf6b476dddf6d08575。仅 budgetprobe 构建，独立双租户合成快照，不激活暂停投影。每个 HTTP 服务预配一个组织席位密钥和一个允许的广告行。POST /openrtb2/bid 使用现有入站签名、25ms 超时和 FixtureDecisioner，两个租户同广告主、活动、广告行、席位及请求 ID。取真实响应 LURL，经 requestauth 签名 GET /rtb/v1/loss/{bid_id}，限定无请求体、单 ref、租户、行、bid 和 nonce 后进入原失标处理器。两端共用测试令牌编解码器，以验证租户检查。

- sh dsp/scripts/synthetic/budget.sh（race）TestTenantHTTPBid 0.12s、TestTenantBidHolds 0.04s，2/2。独立 MariaDB 和 Valkey。交换引用、错误密钥、重复 ref、错行各 403。双侧插入故障各 500，预留和回执不变。恢复后各 200，日及终身冻结额依次 (60,60) → (0,60) → (0,0)，每租户结算行 0 → 2。重建 HTTP 服务和 SQLBudgetStore 后重新签名重放仍各 2 行，未重启数据库或 Valkey。
- go vet -tags budgetprobe 和 golangci-lint run --build-tags budgetprobe 对 ./dsp/internal/dsp/lease 与 ./dsp/internal/dsp/adapter/http 通过，首轮关闭错误检查与复杂度问题已修正。make migration-check 通过，make coverage COVERAGE_FLAGS=--check 默认 41/41 ≥85%（最后仅调整标签内测试库标记检查）。本机日志 $TMPDIR/spec02http.s15gV9IM/{http,migration,default}。
- 仍需 SSP 发起真实竞价和回调、实际组织映射及跨组织拒绝、统一并发 E2E。错行测试仅覆盖预配边界。未验证计费、跨进程 nonce 或生产鉴权，未重跑原全量真实集成及 E2E。

### 02.4g · SSP 引擎并发竞价及失标回调（场景 2 局部，仍 1/4）

b4fba0b4d47cead25a208818344be87d7d0197d1，仅 budgetprobe。SSP auction.Engine.Run 以相同 auction、placement 和 seat ID 并发向两个本机 DSP POST /openrtb2/bid。引擎使用端点密钥签名，测试 RoundTripper 限定目标 IP、端口、方法及路由并填写固定席位头。交换密钥两侧均实测 401。合法报价均为 60000 CPM micros，通过 SSP 素材和回调检查。RejectWinner 后仅允许一条 LossExchangeFilter 通知，Engine.Notify 分别向各自响应 LURL 发送两次签名 GET，均 200。直接核对真实 Valkey 日及终身冻结额 (60,60) → (0,60) → (0,0)，MariaDB 结算行 (0,0) → (2,0) → (2,2)，两个租户 SUM(spent_micros) 始终为零。

- sh dsp/scripts/synthetic/budget.sh（race）3/3，TestTenantHTTPBid 0.12s、TestSSPTenantLoss 0.05s、TestTenantBidHolds 0.04s。go vet -tags budgetprobe 和 golangci-lint run --build-tags budgetprobe 覆盖 ./ssp/budgetprobe ./dsp/internal/dsp/lease ./dsp/internal/dsp/adapter/http，修正首轮 QF1001 后 0 issues。make migration-check 通过，make coverage COVERAGE_FLAGS=--check 默认 41/41 ≥85%。本机日志 $TMPDIR/spec02ssp.uhZnKsKC/{budget,migration,default}。
- 入口为 SSP 引擎，未经过媒体请求 HTTP。DSP FixtureDecisioner 使用单独注册的合成快照，素材与审核状态为测试预置，未加载真实发布链，未激活暂停投影。两租户共享隔离的 MariaDB 和 Valkey 实例。组织映射、同租户其他广告主和媒体组织拒绝、组织审计及统一并发上传发布与异步消费尚未贯通。未重跑原 16 项真实 E2E 或全量真实集成，不计场景 2。

### 02.4h · 媒体请求与已确认库存（场景 2 局部，仍 1/4）

3e1002fffc47a34eb4b0f83a0f2fe1385caee1ad。inventorylive 显式装配 NewPublisherSupply，仅 POST /openrtb2/auction。会话指定媒体主及租户，supply 栅栏内检查实时 membership、角色和 epoch，SQL 按租户加载已发布快照，拒绝未确认 outbox。供给密钥必须唯一且属于同一个媒体主，只保留该属性广告位。复用原 HTTP 供给签名、防重放、广告位、域名和拍卖处理函数。每租户独立 Server，不切换进程全局快照。库存读取权限仅允许无 DSP 的请求核验，含 DSP 端点返回 503。HTTP 200 nbr=2 表示无填充，不计竞价成功。授权事务结束后只进行只读请求核验。

实测真实 MariaDB 三库、Valkey、HTTP。首测 HTTP 404 want 400，原因是未消费 outbox，缺少清单版本。改用 SQLStore.PublishPending 发布到隔离 Valkey 并确认。请求读取 SQL 投影。两租户同 ID、同名并发，草稿 400，待确认 503，已确认 200。错签名 401，混用租户、同租户其他已发布媒体主密钥、角色撤销 404，旧 epoch 503。初次 lint 构造器复杂度超限已拆分。go vet -tags inventorylive 和 golangci-lint run --build-tags inventorylive 对 SSP adapter/http、control 通过，go test -count=1 -race -cover 分别 86.0%、86.2%。原始日志 $TMPDIR/spec02media.AvdyEDkc，迁移回退保留审计按预期报 1644。

### 02.4i · 代理商固定复跑入口（部分证据）

962d9e7ad7b6da65ce2a69119eda7419239a55da。sh console/scripts/synthetic/check.sh --agency 校验干净工作区与固定 HEAD，依次调用已有委派、上传、发布、浏览器、worker、媒体、预算脚本，拒绝缺项、重复或跳过。真实双租户并发执行 HTTP 上传、独立审核、暂停发布，共用同一轮私有文件、数据库和缓存验证消费、故障、重启及撤权。七阶段共 13 个顶层测试通过，包括 TestPublicationBrowser 5.10s、TestPausedWorkerLive 0.15s、TestPublisherSupplyLive 0.24s 和两组 A/B 并发子测试。DSP control 的 draftlive vet、lint 通过。make migration-check 通过，make coverage COVERAGE_FLAGS=--check 默认 41/41。临时日志 $TMPDIR/spec02-agency.3WrRoVaj。

各阶段独立重建环境。结束打印 agency PENDING，退出零仅表示部分检查成功。仍缺少获准的媒体到广告主投放映射、由真实审核和资产生成的独立可投放 DSP 快照、对应回调归属和审计。既有预算阶段使用合成快照，未串联实际媒体入口。禁止将暂停投影激活。未复验原 16 个真实 E2E 和全量真实集成。

### 02.4j · 独立活动、签名媒体请求及真实失标（冻结场景 2 本地合成通过，累计 2/4）

实体提交 8db3f402580852ff10e62b007c208dde767ee45e，联调实测候选 a8a3f3def8217aa2c526945e66d00dce20ae6675。仅 draftlive、inventorylive 显式装配，隔离三库和两个独立 Valkey，真实私有 FileStore。A/B 共用实例并碰撞媒体组织、广告主、原活动、新活动、广告位、席位和广告行 ID。初始暂停草稿固定 ID，人工会话和本机席位密钥为合成凭据。两个发布者分别为广告主和已分配的代理。

1. 原 worker 阶段并发 HTTP 上传、独立审核和发布，拒绝代理向未分配广告主上传或发布。跨租户、未分配组织的任务和缓存访问失败。重启后使用原数据库和文件恢复，核对已确认事件、实时权限和原始文件摘要。
2. 可信装配明确绑定 tenant、publisher、placement、advertiser、seat、campaign、line、asset、事件、摘要、epoch 和合成价格及上限。新活动要求额外独立审批。单个 demand 事务插入新活动、行、日及终身预算与 synthetic_delivery 回执。审计故障回滚、相同计划重放、原活动仍暂停、角色撤销后拒读均已验证。未写全局投放索引。000004_delivery 空表 up/down/up，通过后带数据回退按预期报 1644 保留审计。
3. 媒体供给通过 SQLStore 创建、发布并经 PublishPending 确认。两个租户并发签名 POST /openrtb2/auction → SSP 原供给校验与 Engine → 锁定本机目的地的签名 POST /openrtb2/bid。DSP 按请求在供需栅栏内重取独立快照，DecideSingle 对唯一获准行调用现有 choose、eligible、reserve 和 bid。使用真实 SQL 租约和 Valkey 预留。未使用手写候选快照或全局激活。原引擎在仓库中的类型名为 FixtureDecisioner，本路径跳过全局索引召回。
4. 本地专用底价 61000 高于报价 60000 CPM micros，真实 SSP 发出 reason=100 失标。测试在处理原通知前暂挂请求。跨租户、错密钥、B 内另一媒体组织独立获批席位的回调返回 403，两类冻结额各 60，结算行 0。原通知完成后两类冻结额均 0，每租户两条零费用回执，重签重放不增加记录。通过租约关联同一授权广告行，核对发布者、媒体主体、审批人、上传摘要及纪元。双管理员撤销代理后旧回调 403。未启用渲染、胜出或计费。

同候选命令与证据：

- sh console/scripts/synthetic/check.sh --agency 七阶段 13 个顶层测试通过，无缺失或跳过。TestPublicationBrowser 4.02s。TestPausedWorkerLive 0.15s，TestPausedWorkerRestart 0.40s，内含必测 delivery/A 0.06s、B 0.08s。两个 worker 进程跨重启共享持久化业务数据。其余回归阶段各自隔离。旧 budgetprobe 仅作回归。
- sh console/scripts/synthetic/check.sh TestFrozenOwner 1.59s 通过。随后仅更正所有者脚本末行旧统计，复跑 1.60s 通过。make migration-check 通过，make coverage COVERAGE_FLAGS=--check 默认 41/41 逐包 ≥85%。各阶段 Go 测试启用 race。go vet -tags inventorylive,draftlive 和 golangci-lint run --build-tags inventorylive,draftlive 对 ./ssp/synthetic、SSP control、adapter/http 及 DSP control、decision、adapter/http 通过。首次 lint 发现复杂度及 SQL rows 关闭检查问题，修复后 0 issues。
- 本机临时日志 $TMPDIR/spec02-agency.kV4dHxGt/。未复验全量真实集成、原 16 E2E。显式装配只支持单行、PNG、本机签名失标。测试密钥按进程生成，未验收跨进程回调密钥轮换、跨库原子性、生产身份、真实计费及部署。未改变 v1 默认行为。
