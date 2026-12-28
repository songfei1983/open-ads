# SPEC-02 · 多租户、组织与细粒度 RBAC

状态：Draft（02.1 本地完成，02.2 只读原型）｜阶段 A｜基线 main @ df89189（2026-12-28 JST）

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
2. [ ] 02.2 可信 principal、授权及服务契约；独立验证及记录证据。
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
