# SPEC-01.1 发布基线与风险 ADR · 2026-12-28 JST

取证对象为 feature/spec-01-release-security 起点 main `4c79221771a20ce0d6ff57a9e4c347872abd10e0`，初始工作区干净。Go 1.27.5 darwin/arm64。仅文档，无配置、迁移、镜像或运行时变更。以下 ADR 待批准，发布阻塞。

## 依赖实证

GitHub 只读 GET 返回两条 open/high，均为 [GHSA-fpmh-frq8-7rj8](https://github.com/advisories/GHSA-fpmh-frq8-7rj8)，范围 <1.20.2，首修 1.20.2。2026-12-25 UTC 00:23:13 创建 [#50](https://github.com/songfei1983/open-ads/security/dependabot/50)（dsp/go.mod），下一秒创建 [#51](https://github.com/songfei1983/open-ads/security/dependabot/51)（ssp/go.mod）。远端状态会变化，复核需仓库读取权限。

| 模块 | 构建列表行数 | compress 选版 | 默认含测试依赖包数 | 其中 compress 包数 |
|---|---:|---|---:|---:|
| console | 25 | 无 | 228 | 0 |
| identity | 90 | 无 | 429 | 0 |
| ssp | 96 | v1.19.2 | 487 | 0 |
| dsp | 95 | v1.19.2 | 481 | 0 |
| dmp | 146 | v1.20.4 | 500 | 7 |

**两条均命中当前独立模块图，不能按旧快照关闭。** bd3f893 将两端 mysql 从 v1.10.1 升到 v1.11.0。两端唯一入边均为 github.com/go-sql-driver/mysql@v1.11.0 → github.com/klauspost/compress@v1.19.2，go.sum 也保留该版本。驱动的可选 zstd/zstd.go 导入 compress/zstd。两端 integration 含测试图分别仍为 487、481 包，按 Dockerfile 入口列 Linux amd64/arm64 包分别为 SSP 431/430、DSP 434/433，均含 mysql，未见 compress。此结论限上述包图，未扫描最终二进制或证明所有构建均不可达。

DMP 自身 indirect、ch-go v0.76.0、clickhouse-go/v2 v2.53.0 均指向 v1.20.4，实际含 huff0、zstd。根工作区合并选版也是 v1.20.4，会掩盖独立 Docker 构建的模块差异。[早期记录](../plan/iteration-8/baseline-decisions.md)中已删根 go.mod 的告警可能源自旧清单，本次路径不同。后续优先评估上游修复或显式间接约束，独立复核两图、构建产物和漏洞门禁，合入默认分支后再对照刷新时间与清单；若仍不符再调查快照滞后。未升级、豁免或处置。

## 复现与局部验证

在该提交根目录用 Bash，保留未过滤输出以便复核。首次默认缓存写入受限，离线缺 identity 元数据，允许补取后五模块完成。前轮测试中断未计入，补跑 DSP Linux 图与下列离线测试成功。四项顶层测试全部 PASS、无跳过，使用 SQL 脚本驱动和 HTTP 回环桩，仅说明现有断言成立。

```bash
set -eo pipefail
gh api --method GET 'repos/songfei1983/open-ads/dependabot/alerts?state=open&per_page=100' --jq '.[]|select(.dependency.package.name=="github.com/klauspost/compress")|[.number,.dependency.manifest_path,.security_advisory.ghsa_id,.security_vulnerability.vulnerable_version_range,.security_vulnerability.first_patched_version.identifier,.created_at,.security_advisory.severity]'
go list -m github.com/klauspost/compress
export GOWORK=off
for m in console identity ssp dsp dmp; do (
  cd "$m"
  echo "$m"
  go list -mod=readonly -m all | awk '/klauspost\/compress/; END{print NR}'
  go mod graph | awk '/ github.com\/klauspost\/compress@/'
  go list -mod=readonly -deps -test ./... | awk '/^github.com\/klauspost\/compress\//; END{print NR}'
); done
export GOPROXY=off
for m in ssp dsp; do (
  cd "$m"
  go list -mod=readonly -tags integration -deps -test ./... | awk '/klauspost\/compress|mysql\/zstd/; END{print NR}'
  for a in amd64 arm64; do
    CGO_ENABLED=0 GOOS=linux GOARCH=$a go list -mod=readonly -deps ./cmd/$m | awk '/klauspost\/compress|go-sql-driver/; END{print NR}'
  done
); done
(cd dsp && go test -mod=readonly -count=1 -v ./internal/dsp/lease ./internal/dsp/control -run '^(TestReversalAmountAndAudit|TestQuarantineAndStatus)$')
(cd ssp && go test -mod=readonly -count=1 -v ./internal/ssp/adapter/http -run '^(TestPartnerNonceScopeUsesSharedStore|TestSupplySignatureReplayUsesSharedNonceStore)$')
```

## 风险 ADR 与实施顺序（提案）

1. **01.2 / A02 冲正**。DSP lease/admin.go 的 AppendSpendReversalWithAudit 先通过 lockReversibleSpend 锁原单并求和，再查幂等键。原额 100 已冲 100，重试 100 会在查键前返回 422；加法还需防溢出。保留租户、原单锁和 billable 校验，先认等价重放并返回原 ID（201），仅新请求按剩余额度校验，负分录和审计同事务。保留 404/422/503。v1 键含原单、金额和原因，异额自然换键；同键异额须先约定独立业务键与摘要、旧键兼容，不能拿 request ID 替代。真库测全额重放、异额冲突、异键竞争、极值、审计失败与提交丢回复，查账确认净额和唯一审计后再重试。回退先停写对账，保留分录和键。
2. **01.2 / A02 状态**。DSP control/sql_store.go GetStatus 吞掉 manifest 和 outbox 查询错误，handler.go 可返回 200 双零。保留正常 JSON 和真实零值，先核实无行初始化与旧客户端错误处理，建议任一依赖失败返回 503，部分结果仅供显式协商的新版读取。分别注入单侧、双侧失败及恢复，对照直查和告警。回退时停用依赖该响应的自动放行。
3. **01.2 / A02 隔离处置**。同文件 ResolveQuarantine 先读再按租户和 ID 更新，仅存原因和时间，并发可覆盖首次结果。拟条件更新并回读，原子记录可信内部服务 principal，历史可空，02 再接用户；拒绝伪造头、跨租户及未授权请求。验证并发重复保留首次身份、时间和原因，双方账不变。身份来源、权限与保留期先审批，回退保留新增字段，无法审计则暂停处置。
4. **01.2 / A04 预占诊断**。dsp/cmd/dsp/main.go 固定 NewValkeyReserver 25 ms，FixtureDecisioner.reserve 失败不出价。[历史场景 11](core-acceptance-2026-12-27.md) 曾 8 次中 7 次超时，复跑通过仍未定因。固定 8 并发、新卷冷启动及预热对照，逐请求关联池等待、建连、写读、脚本、CPU 限流和慢日志，注入截止与丢回复，核对冻结、租约、释放和支出，保留失败轮。回退只撤诊断，期限不变。
5. **01.3 / A01、A04 鉴权暂缓**。SSP adapter/http/server.go consumeNonce 共享 SET NX PX 成功即返回，300 ms 调用出错后回落本机，可能重收已接受签名。DSP 同路径 acceptInboundSeatNonce 仅进程内按 seat 去重。拟保持签名格式，按用途和 endpoint/seat 原子共享 claim，覆盖签名有效窗；敏感写故障拒绝，读和竞价降级、可信代理、双钥窗口与撤销须单独批准。验证双副本并发仅一次业务调用、跨 seat 拒绝、断连恢复、重启、TTL 边界、轮换和告警，不记录原始 nonce 或密钥。回退先隔离旧实例，保留有效 claim，不恢复撤销凭据。

## 放行边界

[57ff271 历史报告](core-acceptance-2026-12-27.md)记录默认 40/40、真实集成 34/34 逐包 ≥85%、真实 E2E 16/16（必测缺失 0）。本次未重跑，不能转签。模块维护人逐项实现，质量与安全复核，资金、鉴权及发布负责人分别批准，均待确认。

01.4 在同一已提交候选按[迁移复验](../guides/middleware-migration.md#候选复验)和[统一标准](../specs/commercialization/README.md)跑双覆盖、lint、vet、race、迁移、漏洞、CI 与真实 E2E，保留 11/16 场景账证。独立机按 [release-gate](../plan/iteration-9/release-gate.md) strict --sustained，先校验发压器，固定正向夹具预热 120 秒另计，300 QPS × 1800 秒实发 540000，含恢复、回退与证书轮换。上述均未执行，无生产或商业效果结论，release-blocked。
