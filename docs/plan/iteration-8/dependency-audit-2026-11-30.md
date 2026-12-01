# I8-01 依赖安全核查与修正

2026-11-30，基线 `ff1b62a`，分支 `codex/iteration-8`。核查对象为五个 Go 模块、Linux/amd64 发布目标与现有四项 GitHub Dependabot 告警。使用官方 Go 漏洞库与维护方公告，包含项目测试的静态扫描和实际 Linux 二进制扫描。结构化证据见 [结果归档](dependency-audit-results-2026-11-30.json)。

## 四项历史告警

| 告警 | 包与公告 | 当前源码核查 |
| --- | --- | --- |
| #45 | Echo v4，伪造 X-Real-IP 转发；[维护方公告](https://github.com/advisories/GHSA-99jh-6h7p-pp36) | 告警指向根 go.mod 的 v4.16.0；五模块依赖图及实际导入包均无 Echo |
| #46 | Echo v4，伪造 X-Forwarded-For 绕过限流；[维护方公告](https://github.com/advisories/GHSA-246p-cpwv-v3jq) | 同上，当前代码使用 net/http，不使用该中间件 |
| #47 | OpenTelemetry SDK，属性长度截断绕过；[维护方公告](https://github.com/advisories/GHSA-q7gw-24fr-5p69) | 告警指向根 go.mod 的 v1.46.0；当前项目含测试的导入闭包没有 SDK 包 |
| #48 | OpenTelemetry trace，同一属性截断问题 | 告警指向根 go.mod 的 v1.46.0；当前 DMP 实际使用 trace v1.47.0，已达到公告修复版本 |

根 go.mod 与 go.sum 在 `5e39cef` 删除，当前基线也不存在。GitHub SBOM 同时包含已删除根模块的 Echo v4.16.0、SDK/trace v1.46.0 与当前 DMP trace v1.47.0，说明远端依赖图仍留有历史条目。不能据此判断当前二进制仍使用旧框架。

DMP 的完整模块选择图另有 SDK v1.44.0 元数据，其源码包未进入当前应用或测试的导入闭包。这与旧根 manifest 的 #47 分开记录；本轮不新增未使用的 SDK 显式依赖。以后启用 SDK 插桩时必须至少采用 v1.47.0，并重新核查可达路径。扫描未报告该 GHSA，因此本项使用公告范围与模块/包图补充人工审查，不能仅依赖扫描器的零结果。

## 实际发现与修正

| 问题 | 扫描和代码证据 | 修正 |
| --- | --- | --- |
| GO-2026-6859，HTTP/1 MaxBytesReader header race | 四个 HTTP 应用有 net/http 符号路径；源码使用 MaxBytesReader。触发还要求并发读取 body 与写响应头，静态命中不代表已证明可利用。[Go 问题记录](https://go.dev/issue/82563) | 五模块和 go.work 最低 Go 从 1.27.3 提至 1.27.4，七处容器构建/dev 基础镜像固定为 1.27.4-alpine。[补丁发布说明](https://go.dev/doc/devel/release#go1.27.4) |
| GO-2026-6865，klauspost/compress zstd panic | DMP 的 ClickHouse 客户端依赖闭包存在解压调用路径，威胁主要来自数据库/压缩对端响应，未复现生产攻击样本。[维护方公告](https://github.com/klauspost/compress/security/advisories/GHSA-fpmh-frq8-7rj8) | 已有依赖 v1.19.1 → v1.20.2 |
| GO-2026-6888，brotli 畸形输入解压拒绝服务 | DMP ClickHouse HTTP 解压依赖有静态路径，当前使用的具体协议和输入边界影响可利用性。[维护方公告](https://github.com/andybalholm/brotli/security/advisories/GHSA-c9gr-gmg4-2vqv) | 已有依赖 v1.2.6 → v1.2.7 |

运行 go mod tidy 后只有 DMP 的两个已有依赖及对应校验和发生变化。业务处理、数据库 schema、300 QPS 标准和默认协议保持原有实现。

## 可重复执行的门禁

新增 `make vulnerability-check`，依次在五模块用 GOWORK=off 执行 go mod verify 与含测试的 govulncheck。使用默认文本输出，任一步非零立即失败。外部扫描器与漏洞库需可用；工具或网络错误同样阻止通过。

本轮工具固定为 govulncheck v1.10.0，以本机 Go 1.27.3 构建到临时目录，分析时使用 Go 1.27.4。复跑示例：

```sh
GOBIN=/tmp/openads-i8-tools go install golang.org/x/vuln/cmd/govulncheck@v1.10.0
GOTOOLCHAIN=go1.27.4 GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
  make vulnerability-check GOVULNCHECK=/tmp/openads-i8-tools/govulncheck
```

旧 govulncheck v1.8.0 用 Go 1.26.6 构建，分析 Go 1.27 源码失败，该次不算安全检查通过。换用新版后基线发现上述三项问题。JSON 模式在含 finding 时仍返回零，结果归档依据 finding 的 module/package/symbol 层级分析，不以该退出码判定无漏洞。另以基线 SSP 运行默认文本模式，确认退出码为 3；安全升级后的 make 门禁为 0，五模块均显示 No vulnerabilities found。

## 验证与审查

- 含测试的五模块 Linux 源码扫描与校验和全部通过；四个 Linux 应用二进制均使用 Go 1.27.4，二进制扫描全部通过。
- 隔离 MariaDB、Valkey、ClickHouse 下，五模块非缓存 race、vet、带余额旧模式升降级/重升及 migration-check 全部通过，日志无失败或跳过。
- 官方 golang:1.27.4-alpine 镜像清单存在 amd64 与 arm64；本轮未重建完整应用镜像，完整构建及升级链在 I8-03 验证。
- 差异审查限定工具链版本、两个既有依赖、扫描入口与文档，没有新增运行时依赖或漏洞忽略规则。零扫描结果仅针对本次工具、漏洞库及目标平台，不是完整渗透测试结论。

## 远端告警与 CI 闭环

四项历史告警已逐项校验编号、包、旧版本及根 manifest，再按 `not_used` 处置，备注保留删除提交和本报告链接。初次备注超过 GitHub 的 280 字符限制而返回 422，没有修改告警；缩短后四项均成功。此操作只处置已删除模块的具体告警，未添加未来漏洞忽略规则。首次列表短暂返回三个尚未同步的旧告警，随后重查开放列表为空。

依赖修正提交 `561c45a` 的 [首轮 CI](https://github.com/songfei1983/open-ads/actions/runs/46419828052) 暴露历史测试误报：TestSealOpenRoundTrip 判断随机 Base64 密文中不得包含三字符 USD。重复 10,000 次出现 16 次失败，与明文泄漏无对应关系。改为解码 wire 并检查完整 JSON 明文载荷，保留往返、用途、篡改及密钥版本断言，生产 Codec 未改。修正后 token 全包 race 重复 10,000 次和 SSP 非缓存回归通过。该次 SSP 回归未注入真库变量；前述独立五模块真库回归已完成，测试断言变化由本地重复及远端 CI 另验。

首轮 CI 的 DMP 矩阵作业被取消，不能算通过；修正测试后的六项远端 CI 仍待复验，I8-01 暂不标记完成。安全补丁目前在迭代分支，main 仍为 ff1b62a；关闭历史告警不代表 main 已部署本轮安全升级。

最终候选 `dc9257c` 的 [远端 Go CI](https://github.com/songfei1983/open-ads/actions/runs/46420474786) 六作业全部成功，包含首轮取消的 DMP 与完整集成。I8-01 验证、测试、审查通过，可进入 I8-02。上段保留首轮状态，最终结论以本段为准。
