# SPEC-01 · 发布基线与跨副本安全

状态：Draft（01.1、01.2 已本地复验，安全策略待批）｜阶段 A｜基线 main @ df89189（2026-12-28 JST）

前置：无（起点）｜用户差距维度：4,6｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

现有 [迁移检查表](../../guides/middleware-migration.md) 已列出 SSP nonce 本地降级、DSP 全额冲正重放、GetStatus 错误、操作者审计和 25ms 预占排查；DSP seat 已签名但 nonce 为进程内状态。

先固化可复现基线，拆为 A1 只读证据、A2 账务/状态契约、A3 安全策略 ADR、A4 独立机验收。保留当前生产鉴权策略直至负责人批准 A3；不把沙箱默认值带进生产。

## 2. FR · 需求与架构契约

- 复用 identity/requestauth、SSP/DSP adapter/http、DSP lease、现有发布脚本与质量门禁。定义使用方 NonceStore（CheckAndClaim），共享原子 claim、TTL、seat/endpoint/用途隔离；敏感写入 store 不可用建议 fail-closed（待审批）；只读/竞价降级另做显式策略和告警，绝不默默重放。
- 固化等价重放判定在新增冲正累计限额之前；锁原单，先比对幂等业务键及请求摘要，再执行上限检查，负账和审计同事务。保留原有状态码，未知提交需查证。GetStatus 增加显式 unavailable/partial 兼容设计，不能用零值冒充成功。
- 定义审计 actor 来源与授权（01 先真实内部服务 principal，02 接用户身份）；轮换密钥版本、双钥过渡、撤销、可信代理来源、SSRF 及响应限长；不记录密钥或 nonce 原文。
- 依赖告警先逐模块 GOWORK=off 检查真实依赖图，确认修复后再处置快照告警；保留扫描和所有门禁。固定 300 QPS × 30 min 独立机发布档，先验证发压器实发量；本机 ≤10 min。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [x] 01.1 固化基线与风险 ADR；独立验证及记录证据。
2. [x] 01.2 幂等、状态与审计的针对性回归；独立验证及记录证据。
3. [ ] 01.3 经批准跨副本鉴权；独立验证及记录证据。
4. [ ] 01.4 独立机同候选发布证据；独立验证及记录证据。

## 4. AC · 验收测试

- A01 两副本并发同签名，仅一次通过；断共享存储、恢复、重启、TTL 边界和轮换窗口按批准策略验证，未授权/跨 seat 拒绝。
- A02 全额重复冲正、同键异额、不同键竞争、审计写失败、commit 丢回复，净额正确且最多一次；独立查询失败不为 200 假健康。
- A03 既有 40/40、34/34 核心与 16/16 E2E 全过；固定正向夹具实发 540,000 且按现有 release-gate strict 30 分钟、恢复/证书轮换及同候选真实 E2E 测量通过（不等于 release_approved；4h 仅属 16 R1+ 扩容资格），同候选证据完整；若独立机不可得标记 release-blocked，不替代为本机结果。
- A04 注入预占超时保留 25ms 期限，记录每个阶段与中断后账本；确认告警、密钥轮换与回退可复现。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

破坏资金一致性、重放门禁、状态可观测性即阻止发布；敏感鉴权变更未批准前可完成其余任务。旧凭据轮换只在过渡期支持，不恢复已撤销凭据。

## 6. 放行记录（待批准）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。

### 2026-12-28 · 01.1 只读取证

[基线、命令、风险 ADR 与回退契约](../../reviews/spec-01-1-baseline-2026-12-28.md)取自 main 4c79221。五模块独立解析完成，#50、#51 命中 DSP、SSP 模块图，保持开放。四项合成测试通过。仅文档，无配置或迁移变更。01.2 待契约确认和故障回归，01.3 鉴权暂缓待批，01.4 同候选 CI、双覆盖、真实 E2E、独立机 strict 与回退均未验收。保留 Draft，release-blocked。

### 2026-12-28 · 01.2 本地候选，未批准发布

[逐提交证据、失败复测与回退](../../reviews/spec-01-2-dsp-2026-12-28.md)对应 9035eb8161546f2b257dd949900c60a359ced9f4。DSP 000013 新增 resolution_principal，保留旧二进制身份列。使用修正后整组提交，禁止运行 018e0a0 的旧 down。冲正支持按原单隔离的可选幂等键，旧调用继续按内容去重；查询异常 503，审计归属服务，预占维持 25 ms。两端 compress 独立选版 v1.20.4，远端告警未处置。

同候选默认 40/40、集成 34/34 逐包 ≥85%、真实 E2E 16/16、源码与两端二进制漏洞检查通过。勾选仅表示子项本地实施并复验；提交响应丢失为驱动注入，冷连接尾延迟仍需独立机调查。跨副本鉴权、留存审批、远端 CI、独立机 strict 和发布批准仍待完成。整体维持 Draft、release-blocked。

### 2026-12-28 · 本地合入门禁复验

代码候选 `8b72863d8dc92a6f76bdbb980864c39bd16fb765`，Go 1.27.5 darwin/arm64。01.1、01.2 本地完成，[01.3 原型及命令](../../reviews/spec-01-3-nonce.md)本地完成。相对 9035eb8 只有文档和带 nonceprobe 标签的 _test.go，默认构建与生产鉴权均未改变。此后证据提交仅更新本文。保持 Draft、release-blocked，01.3 正式验收仍未勾选。

- 按 [01.2 命令](../../reviews/spec-01-2-dsp-2026-12-28.md)串行复验。SSP/DSP 独立 GOWORK=off tidy -diff、mod verify 通过，compress 均 v1.20.4。make migration-check、lint、test（race）、五模块 go vet、make vulnerability-check 通过。govulncheck 扫描五模块及本轮 E2E 的 SSP/DSP 二进制，均未报告漏洞。
- make coverage COVERAGE_FLAGS=--check 默认 40/40，make coverage-integration COVERAGE_FLAGS=--check 真实集成 34/34，均逐包 ≥85%。DSP control 分别 1226/1386、1271/1386，lease 1131/1283、1194/1283。集成 race 43 包、612 顶层通过、零跳过。核对冲正先查重放再限额、事务审计及未知提交回查，竞争、状态错误、租户处置与预占丢回复回归通过。
- 首次 Docker 自动分配地址池耗尽，测试未启动。改用隔离项目 spec018b7sd4、10.239.89.0/24、随机回环端口和新卷，按仓库 SQL、ACL 启动 MariaDB 13.1、Valkey 9.2、ClickHouse 26.9。000013 空库初始化后 down/up，确认旧 resolved_by binary(16) 和新增可空 resolution_principal varchar(64) 共存；写入合成归属后 down 按预期报 1644。隔离资源已清理。
- python3 console/scripts/run-e2e.py --label sp018b728 --revision HEAD --output "$out/e2e" --subnet 10.239.90.0/24 --check-scenarios 通过。场景 1–16 全过，必测缺失、失败、跳过均 0。浏览器 3/3，API 仅用于夹具，无替代。双账各新增一笔 USD 4200 micros，outbox 已送达；8 并发填充 3，支出 25200 micros，冻结 0。场景 13、16 核实 service:dsp-finance 与 service:dsp-admin。
- 单独启动临时 Valkey，按原型命令执行 nonceprobe race 两轮 10/10，带标签 vet、lint 通过。仅单进程双客户端，丢回复为注入。待鉴权负责人审批故障、轮换与撤销策略，验证真实多进程、存储重启与切主、告警和回退。01.4 独立机 300 QPS × 30 分钟、恢复、证书轮换、冷连接尾延迟、远端 CI 与发布批准仍待完成。
- 本机临时证据目录 `$TMPDIR/spec01.SD4eXFLj`，含 checksums、default-raw、integration-raw、首次失败 integration、复测 integration2、guard、probe、扫描日志及 e2e/summary.json（SHA-256 `09f4fcdba5aa93c1e2a8848138b9021b76e6489fa71e33783d43b8f9fbac7737`）。未上传，临时目录可能被系统清理。
