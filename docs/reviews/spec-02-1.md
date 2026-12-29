# 02.1 合成组织授权边界

基线 main 3f6fb1037e866c97567df3adb2cf1aabdf28d2d3。01 本地范围已合入，生产鉴权与独立机仍 release-blocked。身份模块维护者执行，服务与安全复核，资金及身份负责人分别批准审批规则、留存、提供商和切换。只在独立 MariaDB 身份库试验，无默认配置、真实身份或资金。

## 冻结验收

原 40 默认包、34 集成包逐包 85%，新增 identity/rbac 默认同门槛。原 16 个真实 E2E 全保留，新增 4 个均必过（总计 20）。以下均使用 A/B 同名同 ID、并发操作并复核审计，执行进度见下表，原判据保持不变。

1. 所有者创建组织与成员，跨租户列表、详情与伪造 actor 拒绝，撤销后旧会话写失败。
2. 代理仅向已分配广告主上传和发布，跨组织任务、缓存与回调拒绝，双租户竞价预算独立。
3. 媒体发布自有库存，无法读取订单、出价或跨域导出，双租户归因隔离。
4. 财务发起冲正，独立审批人复核，拒绝自批及素材审核，审计故障回滚，双方资金净额独立。

## 所有权与版本

identity 独占 tenant（ID、授权纪元）、organization（不可变 parent，无继承）、principal（租户内已验证主体）、service_account（服务主体，可撤销，不存秘密）、membership（主体与所属组织）、role_binding（每项显式目标）、audit_event（仅追加）。SSP/DSP 各自保留 tenant、业务与账本，DMP 保留数据作用域。显式匹配 deployments/mariadb-init/03 的 Sandbox ID，两端状态和 ID 核对后才可启用；未知、冲突、停用均拒绝。导入只建边界，不授角色。独立空库手动执行 000001 up，未接 Compose。停写备份后空库可 down，有数据只关 v2 并保留审计、撤销与纪元。旧 v1 仅内部独立凭据，不接用户会话，禁止失败转发。Console 保留服务端令牌，后续仅短时 HttpOnly 会话及 CSRF。

## 允许矩阵 v1

|角色|显式范围|允许动作|
|---|---|---|
|tenant_admin|tenant|组织、成员、绑定的读与管理，合成人员可读本租户分群定义版本号，不含成员画像与付款|
|agency_operator|advertiser|订单读、创建、上传、发布，仅明确分配的广告主|
|advertiser_operator|advertiser|本组织订单读、创建、上传、发布|
|publisher_operator|publisher|本组织库存读、发布|
|finance|organization|账本读、导出、付款申请、付款复核|
|reviewer|advertiser|素材复核|
|readonly|organization|组织读|

其他组合全部拒绝。范围 ID 必须精确相等，组织父子不自动授权。服务账户必须同时验证工作负载映射，不继承人的权限。付款与特权授予须两名不同有效自然人，以稳定主体比较，禁止自授、自批与服务代批，绑定对象版本和内容摘要，变更作废，提交时重新查双方权限。矩阵只判断动作资格。

## 请求与事务

[OpenAPI](../../identity/docs/admin-v2.json) 为暗开草案，当前无 handler。验证 issuer/audience/有效期或服务凭据后由服务端可信映射选择唯一 membership，拒绝歧义。禁止从请求指定 actor 或 tenant。无认证 401，集合无权 403，对象越界与不存在同 404。列表先按 tenant 和 scope 过滤，再按 ID 升序分页，游标绑定主体、范围、过滤和纪元。创建由服务分配 ID，更新要求强 ETag，缺失 428、陈旧 412，冲突 409，依赖失败 503。

授权变化与撤销在事务内先锁 tenant 并递增 epoch，活动到撤销单向，重新授权用新 ID。每次敏感写同序锁定、比较会话纪元、复读有效成员与绑定、在仓储 WHERE 再限定租户和目标版本，与成功审计同事务提交。跨库写在目标库同步建立 epoch 栅栏并确认前禁止接流。拒绝事件独立追加，失败仍拒绝。审计只存允许的变更类别，不存令牌、正文或原始身份。缓存、对象、导出、后台任务均带可信租户与纪元，执行时复核。02.2 实现认证适配与事务边界，02.3 再接运行时。

## 冻结场景登记

本地合成累计 4/4，分阶段候选。财务复跑 `sh dsp/scripts/synthetic/finance.sh`，候选 4507888。媒体主复跑 `sh ssp/scripts/synthetic/publisher.sh`，候选 67a06e7。前两项分别复跑 `sh console/scripts/synthetic/check.sh` 和 `sh console/scripts/synthetic/check.sh --agency`。实测 a8a3f3d，详见 [SPEC 02.4a、02.4j](../specs/commercialization/02-tenant-rbac.md)。两条命令均不代表完整门禁。

|序号|场景|实测状态|
|---|---|---|
|1|所有者|TestFrozenOwner 通过，双管理员撤销所有者兼任的媒体角色，旧会话写失败|
|2|代理商|通过，A/B 同 ID 并发上传发布、跨组织任务与缓存拒绝、独立活动审批、签名媒体竞价及失标回调、两类预算和审计。仅本地零费用失标|
|3|媒体主|通过，自有库存发布与审计、双租户签名点击和转化归因、浏览器越权拒绝与撤权|
|4|财务|通过，真实计费后独立复核、冲正、故障回滚、回查、重放和撤权，A/B 净支出分别 40/30 micros|

### 02.4 场景 3 · 双租户胜出与曝光结算检查点（仍为 2/4）

实测代码 `27881bbc145618857b5aab8560c97f000bf8c9bc`，起点 `55bdcb8`。补上 DSP 持久化断言后，旧传输复现 `signed win never reached DSP`。SSP 固定目的地和 DSP 合成路由仅支持竞价、失标，测试观察器还会挂起 GET。仅在显式 Win 计划下接入本机固定端口的签名胜出和计费，计费任务领取限定租户、席位、媒体、广告位、素材。保持独立审核活动、暂停投影和生产默认。两端 SQL 各自提交，跨库靠 outbox 重试和幂等收敛，Valkey 独立更新。

- `sh dsp/scripts/synthetic/worker.sh --win` 成功。隔离 MariaDB、Valkey 和文件，draftlive,inventorylive 下 -race -count=1。TestPausedWorkerLive 与 TestPublisherWin（0.38s）通过。A/B 同 ID，实际 SSP → DSP HTTP 胜出重签重放后各 1 条 win。错误租户令牌 400，错误凭据 401，签名曝光 202、重放 200，撤权后 B 返回 503。每租户 SSP 应付 1 笔 60 micros，DSP 实扣 1 笔 60 micros，日和累计预算各记 60，两个 Valkey 预留均归零。仅合成金额。
- 两租户分别注入 DSP spend 插入失败，验证零实扣、零 billable 回执、两份预留各保持 60。再注入 SSP 标记 delivered 失败，验证发送中状态及已扣款，提前到期重领后 delivered 且无重复扣款。日志两次 `ack failure` 和末尾 `1644 retain synthetic delivery audit` 均为预期拒绝。未模拟进程崩溃。
- `make coverage COVERAGE_FLAGS=--check` 默认核心 41/41 ≥85%，总 13469/16454（81.86%）。`pkgs=(./ssp/synthetic ./ssp/internal/ssp/adapter/http ./ssp/internal/ssp/ledger ./ssp/internal/ssp/control ./dsp/internal/dsp/adapter/http ./dsp/internal/dsp/control)`，zsh 下 `go vet -tags draftlive,inventorylive $pkgs`、`golangci-lint run --build-tags draftlive,inventorylive $pkgs`（修正初次 funlen 1、gocyclo 2 后 0 issues）、`make migration-check` 通过。无 schema 变更。
- 本检查点未验收真实点击、归因、媒体只读与订单/出价/跨域导出拒绝，也未复验全量真实覆盖和原 16 E2E。场景 3、4 保持未通过。

### 02.4 场景 3 · 媒体主本地合成通过（累计 3/4）

点击 99ebf1b、签名转化 1653242、完整实测候选 `67a06e74bbddb0701badf0c9e57a5ee5cde0f43a`。运行 `sh ssp/scripts/synthetic/publisher.sh`，两个独立隔离阶段，Go race。固定检查 6 项均出现一次，无失败或跳过，只新增一个冻结场景。临时原始日志位于本机 $TMPDIR 下的 publisher-stage.8FrCqq2q 和 publisher-stage.VLY0KKjI。

- TestPausedWorkerLive、TestPublisherWin（0.66s）、attribution/0 和 /1。隔离 IAM、SSP、DSP MariaDB、Valkey 和私有文件。同名同 ID 的两个媒体用真实库存 HTTP 读取和发布，错组织读写 404，错租户凭据 401，重复发布各一条对应 actor、epoch 和版本的审计回执。确认投影后复用批准的独立合成活动，走 SSP → DSP HTTP、签名胜出、曝光和每租户 60 micros 合成结算。沿用现有 FixtureDecisioner.DecideSingle 和真实预算适配器，未验证生产竞价服务部署。前一检查点的故障注入仍启用。
- 从响应 iframe 取签名页面，解析真实链接，GET 点击 302，不跟随外部跳转。串用页面或点击令牌 404，错凭据 401，重放返回相同引用，账本无新增。撤权后 B 的库存、点击和曝光拒绝 503。广告主签名 HTTP 并发上报同订单号，错误租户签名 401，首次 202、重放 200、改绑 409。另一个带外租户点击的独立签名订单正常入库，不能获得本租户归因。按 deployments/demo/performance.sql 的七日窗口和最新版本规则，分两库读取实际 ssp_click、曝光、DSP billable、支出和 dsp_conversion，A/B 各归因一单，分别 100/101 micros。归因在测试中跨库核对，无跨库服务授权，未运行整份报表 SQL 或 ClickHouse 管道。
- TestPublisherBrowser（1.42s）、TestInventoryBrowser（2.73s）。另一组独立三库、Chrome、TLS Console 和真实 SSP，两个上下文并发读各自库存。订单、出价、导出 GET 空响应，POST 及直达路径拒绝。A 发布单条回执，B 撤权后禁止发布并清空库存。浏览器不持有后端凭据。首测合法 frame 404，已补受限路由。浏览器首测误期望带查询参数的导出为 404，按 TLS 查询参数拒绝逻辑改为精确断言 403 和空响应体，其他未开放 GET 为 404 空响应。
- `make coverage COVERAGE_FLAGS=--check` 默认核心 41/41 ≥85%，总 13469/16454。上节相同六包 vet、lint 通过。另运行 `go vet -tags consolelive,inventorylive,publisherbrowser ./console ./ssp/internal/ssp/control`、对应 `golangci-lint run --build-tags consolelive,inventorylive,publisherbrowser ./console ./ssp/internal/ssp/control`（0 issues）、`node --check console/scripts/publisher-browser.mjs`、`make migration-check` 均通过。复用隔离审计表，无生产迁移。原 16 E2E、全量真实集成覆盖和场景 4 本次未运行。

### 02.4 场景 4 · 合成财务冲正（冻结累计 4/4）

代码 `1643998` 提取原有冲正事务写入逻辑，`ce3017a` 接入合成财务授权，实测候选 `45078885fa8208c53e262fde0b5d3de5e615cfdd`。仅 draftlive 下显式构造独立 HTTP 监听器。没有新资金执行器、生产挂载、真实授信、外部支付或生产迁移。

- `sh dsp/scripts/synthetic/finance.sh` 成功。日志 `$TMPDIR/finance-stage.B9z8pLVi`。TestPausedWorkerLive、TestFrozenFinance（0.66s）及 concurrent/A、B 四个必检项各出现一次，无失败或跳过，只计一个冻结场景。复用三库、双 Valkey、独立文件、已审核合成计划和胜出计费夹具。末尾 1644 retain synthetic delivery audit 为预期回退保护。
- 真实 HTTP POST /synthetic/v2/reversals/{request,approve,status}。同名同 ID 组织、相同申请人和复核人 ID 及相同申请号跨租户碰撞，原始计费账本 ID 由各库实际产生。只允许本组织财务人员，可信会话、实时 membership/role、demand epoch 栅栏与原账本锁。原始账本仅追加，版本固定 1。摘要绑定租户、组织、申请号、原账本及来源事件、币种、原额、版本和冲正额。拒绝自批、错租户/组织、金额或版本替换、失效复核人及财务调用实际素材审核入口。伪造 actor/tenant 头无效。
- IAM 审计写失败时审批回滚。审批已提交后，分别注入 DSP 账本和支出审计 INSERT 失败，均未留下冲正，净额仍为 60。IAM 复核记录跨库保留，未承诺跨库原子。未到期且 epoch 一致时使用同一申请原文重新复核执行，重查双方有效性。另一笔已批准但审计失败的申请在申请人撤权后重试 404。成功提交后丢弃 A 的 HTTP 回应，status 在新连接取回原回执，再次 approve 返回同一 ID。此项覆盖 HTTP 回执丢失，未注入数据库 COMMIT 断线或主从切换。若提交未知，先按原文查 status，404 也可能为拒绝，不能据此换号重复执行。
- 两租户各原扣 60 micros，A 冲正 20、B 冲正 30，净额 40/30。逐库校验各两条支出、一条关联冲正审计及申请/复核各一条成功审计。旧 epoch B 被拒，A 仍可查。沿用原广告主账本冲正语义，SSP 应付和 DSP 日/累计预算仍各为 60，Valkey 持有为零。未执行媒体退款或补回预算。
- `sh dsp/scripts/synthetic/worker.sh --win` 复验 TestPublisherWin 0.62s 通过。令 `pkgs=(./identity/rbac ./dsp/internal/dsp/lease ./dsp/internal/dsp/control)`，zsh 下 `go test -race -count=1 -cover $pkgs` 默认包分别 86.0%、88.2%、87.2%。`go vet -tags draftlive,inventorylive $pkgs`、`golangci-lint run --build-tags draftlive,inventorylive $pkgs`、`make migration-check` 通过，初次 lint 两处 errcheck 已修正。`make coverage COVERAGE_FLAGS=--check` 41/41 ≥85%，总 13475/16460（81.87%）。默认覆盖率不含合成标签代码。
- 本阶段验证财务服务 HTTP，没有财务 Console。场景 1–3 既有分阶段证据保留，同候选全量真实集成、原 16 E2E 及新增四项整体复验仍待执行。未标记 Verified 或 Released。

### SPEC-02 同候选本地门禁 · 2026-12-29 JST

实测代码 `45d0b7d697351100e4ef3373c1a982e00ea50d1e`，14:32:00–14:39:20，另于 14:39 复验 DSP Linux 构建。上文各阶段的待复验状态由本节更新。文档提交在测试之后。私有临时证据 `$TMPDIR/spec02-gate.t2g3DJwV/final`，含 results（34 条命令组，退出码全 0）、checksums、原始 profile、阶段日志、E2E summary 和 UI 报告。未上传，临时目录可能被系统清理。

**首轮与修复。** 14:21 起核对 41be4e1，原双口径、RBAC、16+4 均通过。扩展真库覆盖发现 ssp/synthetic 30/40。另有 GOWORK=off 下 DSP tidy 找不到同仓 ssp/synthetic、ssp/budgetprobe，独立构建上下文缺少 ssp/go.mod。cea4f2a 补本地模块映射和构建元数据，compress 仍选 v1.20.4。45d0b7d 增加无效租户、取消、重复发布商、建站故障和错误胜出签名等拒绝实测，媒体 runner 强制检查新包 ≥85%。首次 macOS awk 字符类解析失败，改用前缀匹配。Docker 默认网段池已满，Jaeger 使用专用子网，保留原网络和卷。首轮日志在 final 的上级目录。

**覆盖与回归**

- `make coverage COVERAGE_FLAGS=--check` 五模块默认核心 41/41 逐包 ≥85%，总 13475/16460。临时 integration.sh 复用 SPEC-01 隔离 Compose 模板，项目 sp02t2g3djwv、10.239.171.0/24，回环随机端口、空库初始化、独立 MariaDB/ClickHouse/Valkey，退出仅清理该项目。注入六个测试端点后 `make coverage-integration COVERAGE_FLAGS=--check`，原核心 34/34 逐包 ≥85%，总 12199/14656，race 43 包、620 顶层、跳过 0。没有改原固定清单。
- `sh identity/rbac/live.sh` 31 项 728/806（90.32%），`sh identity/rbac/fence-live.sh` 4 项。带标签真实执行另采 atomic profile，媒体 `--win` 对 ssp/synthetic 独立实测 35/40（87.50%）。`sh dmp/scripts/synthetic/check.sh`、`sh dsp/scripts/synthetic/check.sh`、`sh console/session-live.sh` 各 2 项，`sh dsp/scripts/synthetic/browser.sh` 1 项。Console 会话单项仅覆盖 15.1%，不单列为全包达标。
- 补充统计用 `go test -race -count=1 -covermode=atomic -coverpkg=… -coverprofile=…` 给上述真库脚本以及 `sh dsp/scripts/synthetic/worker.sh` 的 --finance、--win 和无参三轮增加采样。临时 union.py 只合并同 SHA 的集成、RBAC live 和上述相关真库 profile，按文件与语句块位置去重，块大小须相等，任一命中计一次。未混入默认 profile。结果如下，不能解释为单一场景覆盖率。

|真库扩展包|命中/语句|覆盖率|
|---|---:|---:|
|identity/rbac|757/836|90.55%|
|DSP HTTP|458/534|85.77%|
|DSP control|1776/1974|89.97%|
|DSP decision|229/263|87.07%|
|DSP lease|1262/1363|92.59%|
|SSP HTTP|573/674|85.01%|
|SSP control|1624/1839|88.31%|
|SSP ledger|622/674|92.28%|
|SSP synthetic|35/40|87.50%|
|DMP control|692/732|94.54%|

- `GOFLAGS=-count=1 make test` 五模块 race 未用缓存，597 顶层通过、84 项按环境跳过。按名称核对 83 项在 integration 通过，剩余 TestJaegerExport 在独立 Collector→Jaeger 通过，未匹配 0。按 SPEC-01.3 命令独立 Valkey nonceprobe race 两轮 10/10。

**真实 E2E 20/20**

- `python3 console/scripts/run-e2e.py --label sp0245d0b --revision HEAD --output "$out/e2e-run" --subnet 10.239.172.0/24 --check-scenarios` 原 1–16 全通过，mandatory_missing 为空，浏览器 3/3，api_substitutes=false。summary.json SHA-256 `f6f005d8a4065098d4be81987b310202dc5ebeb0fa51446c852cf083d78e8aa0`。
- 顺序执行 `sh console/scripts/synthetic/check.sh`、`sh console/scripts/synthetic/check.sh --agency`（7 阶段 13 顶层）、`sh ssp/scripts/synthetic/publisher.sh`、`sh dsp/scripts/synthetic/finance.sh`，同候选 4/4，必测无缺失、失败或跳过。代理脚本末行旧 pending 文案只涉及该脚本范围，媒体、财务均有独立日志。

**静态与安全**

- `make lint`、五模块 `go vet ./...`、`make migration-check` 通过。对 RBAC、DSP control/lease/decision/HTTP、SSP synthetic/control/HTTP/ledger、DMP control 和 Console 另跑 vet 和 golangci-lint，标签 rbaclive,fencecheck,draftlive,inventorylive,draftbrowser,publisherbrowser,consolelive,ownere2e,segmentlive,budgetprobe,nonceprobe，0 issues。部署脚本 unittest discover 91 项通过，actionlint v1.7.12 校验四个安全工作流通过。
- 五模块 GOWORK=off mod verify、tidy -diff 通过。`make vulnerability-check` 用 govulncheck v1.10.0 扫描五模块含测试源码，另以 -mode=binary 扫描同轮 E2E DSP、SSP、DMP、Console，均未报告漏洞。按 Dockerfile 对应输入独立 go mod download 和 CGO_ENABLED=0 GOOS=linux GOWORK=off go build ./cmd/dsp 通过，未构建生产镜像。
- 在 HEAD 临时归档执行 Console npm ci、npm test 16/16、make ui、npm --prefix ui test 37/37、go test -tags consoleui -race -count=1 ./...，两端 npm audit --audit-level=high 均 0。原日常容器名单前后一致。
- 仅本地合成验收。财务没有 Console，归因按真实两库记录核对，未跑完整报表 SQL/ClickHouse 归因管道。独立身份提供方、生产租户全域隔离、真实资金和外部系统、独立机压测、远端 CI 与发布审批仍未验收。没有生产切换，未标记 Verified 或 Released。
