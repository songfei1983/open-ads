# SPEC-01.3 共享 nonce ADR（提案，待批准）

依赖 01.2 b99dab0（实测代码 9035eb8）。SSP 维护者负责试验，DSP 与安全复核，鉴权负责人批准切换。仅 nonceprobe 标签的测试文件，复用 requestauth.Verify 与 SSP Valkey 客户端，无生产接线、配置、schema 或 v1 变更。原 16 个 E2E 不变，新增业务 E2E 0。冻结五项试验：双副本单次放行、授权和作用域、时间边界与过期、断连及丢回复恢复、轮换撤销与实例重建。全部须通过。

使用方 NonceStore.CheckAndClaim 在可信路由绑定主体和用途、授权且验签后调用。认证服务拥有临时记录。用途和主体来自服务配置，禁止从未签名 seat 头推导或在不同主体复用密钥。按用途、主体和 nonce 分隔后摘要，不含密钥版本。缺失 → SET NX PX 成功 → 已占用，重复拒绝，到期释放。Verify 按秒含两端，TTL 至少 2×整秒偏差+1 秒。试验假定同步时钟、固定窗口和无驱逐。上线前还须限定验签到写入延迟、跨机钟差、故障切主丢写与窗口变更，超界隔离。

敏感写故障或回复未知一律拒绝，不回落本机。读与竞价降级另批。按用途统计拒绝、延迟与故障并告警，不输出原值。双钥过渡共用 claim，先部署新验签钥再换签发端，旧钥末次签发过完整有效窗后移除，泄漏立即撤销并隔离未更新实例。回退保留 claim 和撤销清单，禁止旧实例直接接流。真实代理、告警、持久性、生产路由和轮换演练待验，保持 release-blocked。

## 本地复验

首轮五组通过，lint 因复杂度、长度与请求上下文失败。拆分函数、绑定测试上下文，补充断连与重放错误类型断言。最终两轮各 5/5，零跳过，vet、lint 通过。默认 HTTP 包 race 覆盖 85.9%，不含测试文件。仅同进程两个客户端、32 并发、真实单节点、不可达端口及写后注入丢回复，重建客户端模拟实例重启。未覆盖真实双进程或存储重启。未重跑全仓门禁、迁移和 E2E。

从仓库根目录运行：

```sh
set -e
id=$(docker run -d --rm -p 127.0.0.1::6379 valkey/valkey:9.2-alpine)
trap 'docker stop "$id" >/dev/null' EXIT
export NONCE_PROBE_ADDR=$(docker port "$id" 6379/tcp)
cd ssp
go test -race -tags nonceprobe ./internal/ssp/adapter/http -run '^TestNonceProbe' -count=2 -v
go test -race -cover ./internal/ssp/adapter/http
go vet -tags nonceprobe ./internal/ssp/adapter/http
golangci-lint run --build-tags nonceprobe ./internal/ssp/adapter/http
```
