# Iteration 7 开发与验收记录

基线为 main 的 e8929ae，工作分支为 codex/iteration-7。范围依据 [首期计划](../implementation-plan.md#L145) 与 [改进提案](../../reviews/iteration-7-improvement-proposal.md)。本机验证使用现有开发拓扑，面向共享沙箱的访问边界仍需单独验收。

| 顺序 | 工作项 | 当前结果 |
| --- | --- | --- |
| 1 | SSP 令牌测试稳定性 | 通过 |
| 2 | SSP 账务 outbox 认领与重试 | 通过 |
| 3 | DMP 撤回与恢复 | 受理回归通过，组合演练待验 |
| 4 | CI、迁移、对账与目标拓扑 | 本地验证通过，旧卷升级与 RC 拓扑待定 |
| 5 | 容量、故障及产品准出 | DMP 部分演练通过，完整准出待验 |

## 第 1 步 · SSP 令牌测试

2026-11-23，提交 `8c1e82e`。原用例修改 Base64 末尾字符，有时只影响未使用的尾位。审查阶段重复 30 次出现 2 次失败。改为解码后修改一个经认证的字节并重新编码，保留 audience 检查。

- 开发与审查：改动限于测试，令牌编码、解码及生产行为保持原有实现。
- 测试：`go test -race -count=100 ./ssp/internal/ssp/token -run '^TestOpenRejectsWrongAudienceAndTampering$'` 通过。
- 回归：`go test -race -count=1 ./ssp/... ./dsp/... ./dmp/... ./identity/... ./console/...` 通过。真库测试按环境变量启用，本次未启用。
- 准出：通过，进入账务 outbox 验证。

## 第 2 步 · 账务 outbox 认领

2026-11-23，提交 `9fbfdab`。用独立 MariaDB 10.6 容器和新卷运行现有迁移。回归测试用推进时钟触发认领过期与接手，在修复前实测旧认领把第 2 次认领误标为 delivered。

- 开发：发送结果携带其认领项。三个状态更新同时校验 sending、未发布及本次认领对应的 attempt_count。失效写回为空操作。沿用原计数与退避行为，无需 schema 变更。
- 审查：人工处理仍只操作 quarantined。新认领、已完成项及已隔离项均不接受旧 worker 的写回。通知仍按至少一次交付设计，DSP 结算继续承担接收方幂等。
- 测试：启用 SSP 和 DSP 的 MariaDB 测试 DSN 后，全五模块非缓存 race 通过，涵盖过期接手回归、outbox 并发及双方账务测试。本轮未模拟实际网络中的确认丢失。
- 准出：本地代码与真库回归通过，进入 DMP 撤回验证。

## 第 3 步 · DMP 撤回受理与恢复

2026-11-23，提交 `c8a619f`。注入墓碑写失败，修复前实测返回 202，且写入了 pending 状态。该响应可能进入幂等成功缓存，随后 Valkey 丢失时没有可重建的墓碑。

- 开发：保留先启用在线 deny 的顺序。墓碑和查询状态均持久化后才返回 202。写入失败返回可重试错误，保持已有 deny。同步更新 API 和 OpenAPI 文档。
- 审查：现有幂等中间件只缓存 2xx，失败可重试。未受理请求的临时 deny 在 Valkey 丢失时仍可能消失，调用方须重试。完整故障演练仍需覆盖 ClickHouse 写入中断、跨实例与缓存丢失组合。
- 测试：新增回归覆盖 503、保留在线 deny、重试后受理。隔离 Valkey 和 ClickHouse 上 `go test -race -count=1 ./dmp/...` 通过，包含现有墓碑、门禁恢复和保留用例。
- 准出：受理语义及现有真库回归通过，进入 CI 验证。

## 第 4 步 · 统一测试入口与迁移清单

2026-11-23。根 `make test` 加入 identity 与 Console。CI 把 Console 加入格式、vet 和竞态矩阵，并在集成作业用实际 ClickHouse 与 Valkey 执行 DMP 测试。DMP 000005–000007 的升降级脚本纳入迁移文件检查。

- 审查：沿用原有 GitHub Actions 版本与服务配置。Console 无 go.sum，因此该矩阵项关闭模块缓存。工作流 YAML 已在本机解析。
- 结果：连接隔离 MariaDB、Valkey、ClickHouse 的 `make test` 通过，测试日志未见跳过项。`make migration-check` 通过。新卷初始化与旧库带数据升级分别记录，当前仅验证前者。
- 本地运行：SSP 控制面冒烟通过，覆盖认证、配置发布、OpenRTB/SDK 入口及 Origin 检查。GitHub Actions 实际运行与共享 RC 部署尚待验证。

## 第 5 步 · 本地投放、恢复与对账冒烟

2026-11-23。隔离数据库来自 Compose 新建项目 open-ads-i7，MariaDB 10.6、Valkey 7.2 与 ClickHouse 24.3 分别映射到本机 13306、16379、19000。SSP、DSP、DMP 从当前源码编译为临时进程，使用本机回环网络和临时素材目录。旧容器和旧卷未用于此次验证。

- 首次运行发现两个缺少种子的入口。DMP 独立脚本在无 provider 时失败，现先创建命名空间、provider 和分群。DSP 新库中没有开发租户，创建广告主返回 422 invalid_reference，现增加独立的沙箱初始化种子。对本轮已初始化的隔离卷手动执行了同一 SQL，随后用第二个全新卷确认 Compose 会自动初始化该租户。
- SSP 控制面、filled-path、DMP 独立冒烟最终通过。投放验证覆盖 SDK 和 Supply、渲染、曝光去重、SSP 应付、outbox 投递、DSP 支出和点击跳转。filled-path 失败时显示 DSP 创建错误，常规日志去掉含令牌的完整投放响应。
- 用既有 gate-drills 的第 0–2 段，替换容器目标为隔离环境，并同时删除测试主体 deny 和 epoch。重建期间 resolve 返回 503，恢复后被撤回主体无分群、对照主体可正常解析。ClickHouse 停机时 readyz 和 resolve fail closed，恢复后撤回仍生效。
- [值班手册](operations.md) 的只读对账查询在隔离 MariaDB 验证。跨库币种比较显式指定相同排序规则，四条样本均已送达，通知、应付及支出均为 4,200 USD micros，双方分录可关联。
- 准出：本地冒烟和上述场景通过。未执行 3,000 QPS 全链路压测、带数据旧卷升级、完整依赖故障矩阵、组合隐私故障或共享拓扑安全验收。以上仍是 Iteration 7 正式准出工作。
