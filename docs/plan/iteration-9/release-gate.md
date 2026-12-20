# 手动运行 I9-02 发布门禁

[文档首页](../../README.md) · [共享窗口判读](../../../deployments/scripts/shared-capacity.md) · [发布脚本](../../../deployments/scripts/release-gate.py)

## 从候选到发布证据

```mermaid
flowchart TD
    A["固定候选和兼容回滚版本"] --> B["预检、源码与依赖检查"]
    B --> C["构建、镜像身份和恢复演练"]
    C --> D["独立组件与共享沙箱"]
    D --> E["300 QPS 持续窗口与轮换验证"]
    A --> F["同一候选的 Console 真实 E2E"]
    E --> G["汇总报告与恢复证据"]
    F --> G
```

按验证目标分组，执行顺序和阶段名以报告为准。先做短窗冒烟，再在新输出目录运行完整参数。持续窗口和证书轮换需要显式选择。手动 E2E 为独立步骤，图中两条路径共用候选，使用同一组本地端口时应串行执行。

从I10开始，每次发布还须对同一候选执行[Console真实服务E2E](../../../console/README.md#发布前真实服务-e2e)。这是独立的手动发布前检查，不计入本文既有八阶段或历史I9容量结果；失败须修正后以新标签完整重跑。

在本机 Docker 沙箱执行，保持回环 8080、8081、8082、8083、18081 空闲。需要 Git、Go 1.27.5、Python（支持 tarfile 的 data filter）、Docker Compose、OpenSSL、curl、bash、make、ps。首次执行可能下载官方 Go 模块和既有固定摘要基础镜像。只启动可丢弃的合成测试数据，不连接生产实例。

先提交要测试的代码，从仓库根目录手动运行：

```sh
python3 deployments/scripts/release-gate.py \
  --revision HEAD \
  --rollback-revision d054434 \
  --arch arm64 \
  --label rc-20261202-a \
  --output /tmp/openads-rc-20261202-a
```

示例回滚版本是已完成 I8 共享能力验收的检查点。实际发布时填写已批准且兼容当前 schema/托管租约协议的旧版本。架构须等于本机 Docker 原生 Linux 架构；AMD64 主机使用 amd64。两个 revision 会解析为不同的完整 commit 并写入报告；源码从提交导出，不读取未提交修改。

2026-12-12起，候选和兼容回滚源码均由本轮固定的Go 1.27.5工具链重新构建，manifest必须记录该版本；不能复用Go 1.27.4历史归档通过当前门禁。原始历史验收及hash仍只对应当时工具链，不因升级而改写。

退出码为 0 表示 I9-02 的八个阶段全部完成：预检、源码质量、源码漏洞、重复构建和二进制漏洞、四镜像身份、升级/回退/离线恢复、12 项组件容量、共享 mTLS 与撤回增量恢复。组件各 300 QPS / 20 秒，按窗口内实际写入 6000 次判断，检查 P99 ≤100 ms 和场景业务断言。组件 fanout 使用同一个 DSP 的两个端点；共享阶段使用真实独立 DSP A/B，并检查实例替换。

I9-03 工具复审后，组件 SDK/fanout 的正式窗口前各增加 5 秒负载预热，预热写入/填充/no-fill 单列在私有报告；正式 6000 次及错误/超时/P99 检查保持独立。该结果描述预热后的容量，不声称冷启动立即达到零错误。

某个阶段返回失败后，统一门禁停止后续阶段，`report.json` 记录失败阶段与退出码。共享压测阶段内部采用持续观测，普通业务错误会留下诊断并在完整窗口后判定，资金、资源或采集安全无法保障时仍会中止。先检查对应 `<阶段名>.log`，修正后提交新版本，以新 label 和新输出目录重跑。已有目录、项目资源或并发门禁会被拒绝；不会覆盖旧证据、删除其他沙箱或复用旧数据卷。每个沙箱阶段结束后只回收本轮已确认全新项目的容器和网络，保留数据卷、镜像及私有文件，防止 Docker 地址池持续耗尽；回收验证失败也不能准出。不要使用全局 docker prune 清理。

## 留存

输出目录 0700、文件按 0600 创建，必须在仓库外。report.json 是允许选取公开归档的脱敏摘要：固定 revision/tree/target、阶段时间/状态/退出码、产物摘要、镜像 ID、容量计数/分位数及布尔检查。证书、环境、命令输出、完整子报告、备份和合成主体留在原始私有目录，不能整目录提交。报告里子任务 SHA-256 可用于检查私有证据是否变化，不构成远程签名证明。

默认短窗报告固定 `release_approved=false`，`pending_milestones` 列出 I9-03/I9-04；短窗不能代替持续窗口或证书轮换。五模块独立测试未注入数据库测试变量，真实数据存储与账务行为由后续实际沙箱阶段验证，不能据此宣称全部 Go 真库测试均执行。

## I9-03 持续共享窗口

先完成短窗真实冒烟，再用同一已提交候选、新 label 和目录运行正式门禁，追加 `--sustained`：

```sh
python3 deployments/scripts/release-gate.py \
  --revision <固定候选提交> --rollback-revision d054434 --arch arm64 \
  --label rc-soak-20261202-a --output /tmp/openads-rc-soak-20261202-a --sustained
```

该选项保持前七阶段，最后共享容量阶段改为 120 秒预热和 1800 秒正式窗口，540000 次主写入；持续记录四应用 Go runtime、八容器和发压器资源、预算、Outbox 与数据库状态。每约一分钟输出采样进度，私有 `shared/capacity-report.json` 持续更新，阶段日志仍为 `shared.log`。标准见 [持续共享方案](shared-soak-plan.md)。

只有实际完整通过后才将 scope 写成 `I9-02+I9-03`、待验收列表剩 `I9-04`；仍不批准生产发布。正式窗口结束后继续进行独立撤回恢复，再回收本轮容器/网络，保留数据卷和私有证据。此窗口不等于 DMP resolve 的持续 300 QPS 验收；既有 DMP 各逻辑 20 秒场景保留。

正式共享拓扑要求每台 DSP 返回自身稳定通知地址，跨 owner 结算/重放仍由前置功能场景验证。旧的全部通知集中到 B 的额外压力场景已留失败证据，不属于该正常拓扑的通过声明；可直接在共享启动器使用 `--concentrated-notices` 诊断复现，统一发布门禁不接受此标志。正式窗口任意 HTTP/决策/bidder/notice 错误计数变化都会失败，先尝试保存私有 InnoDB 锁现场，再停止本任务发压并保留局部快照。私有服务日志在清理前保存，不能提交整个目录。

## 本机开发验收档位（负责人已确认）

2026-12-18 起，单独运行 [共享沙箱](../../../deployments/scripts/shared-capacity.md) 的 `local-dev` 默认采用 100 QPS。以下统一发布命令始终使用 300 QPS，两者独立验收。

2026-12-03 新增显式 `--acceptance-profile local-dev`，默认仍为 `strict`。完整运行示例：

```sh
python3 deployments/scripts/release-gate.py \
  --revision <固定完整提交> --rollback-revision d054434 --arch arm64 \
  --label <全新标签> --output /tmp/<全新私有目录> \
  --sustained --acceptance-profile local-dev
```

该档位仍须300 QPS、30分钟、540000次实写及整体P99<=100 ms，仅拍卖阶段已分类超时/no-fill有0.1%总预算，每分钟成功率>=99%。曝光发出后全部明确accepted，双边账本按实际accepted数和金额对账；500、未知错误、notice失败、资金/安全差错不放行。详见 [本机验收方案](local-acceptance-plan.md)。

共享子报告和统一报告必须声明相同档位，不能用local-dev子报告冒充strict。12个组件窗口、恢复及安全场景保持原要求；默认短窗不清除I9-03待验收。完整local-dev成功才写 `gate_set=I9-02+I9-03-local-dev`、`strict_capacity_accepted=false`、I9-04仍待验收、`release_approved=false`。新档位必须真实重跑，不改写历史严格失败。

2026-12-04，固定候选`d45943a`已完整通过本机local-dev持续门禁，[验收结论](local-acceptance.md)、[正式报告](local-acceptance-results-2026-12-04.json)。该结果仅对应此候选，I9-04仍待验收，后续发布须对新revision重新执行。

## I9-04 程序化证书轮换

```mermaid
flowchart TD
    A["仅信任旧 CA，验证新客户端被拒"] --> B["五个服务逐个扩展为双 CA 信任"]
    B --> C["逐个换新叶子证书，检查投放"]
    C --> D["一个 DSP 回退旧叶子，再换回新叶子"]
    D --> E["移除旧 CA，确认旧客户端被拒"]
    E --> F["DSP A 换过期证书，确认新连接失败"]
    F --> G["恢复有效新证书，复核曝光与账务"]
    G --> H["使用新证书独立恢复 DMP"]
```

图中回退旧叶子只在双信任阶段进行。退役后出现故障，应恢复有效的新证书，保留新 CA。每轮都用新连接验证，并用正常握手排除网络故障。详见[演练方案](certificate-rotation-plan.md)。

在上述命令增加`--rotate-certificates`，先完成既有容量计量，再演练双CA信任、五服务叶子轮换、双信任期间回退、旧CA退役和过期服务端故障恢复，随后使用新证书执行独立DMP恢复。采用受控逐服务重建，检查使用新连接，不承诺零停机或已有连接自动重新认证。

```bash
python3 deployments/scripts/release-gate.py \
  --revision <候选提交> --rollback-revision <兼容回滚提交> \
  --arch arm64 --label <全新标签> --output /tmp/<私有结果目录> \
  --sustained --acceptance-profile local-dev --rotate-certificates
```

本机需有支持`openssl ca -startdate/-enddate`的OpenSSL，脚本在启动沙箱前检查；本轮已分别验证Linux 3.0.2和本机4.1.0。密钥、CA、环境及业务令牌仅保留在私有目录，公开轮换摘要只含固定步骤、指纹与核对计数。六个阶段必须完整、有序且全部通过；共享恢复必须在轮换之后通过。故障阶段保留失败状态，不自动重新信任已退役CA。

只有短窗加轮换成功时，仍保留I9-03待验收；持续窗口加轮换及后续恢复全部通过，才使用`gate_set=I9-02+I9-03-local-dev+I9-04`并清空I9待验收任务。`release_approved`始终为false。未传轮换选项时，原流程与I9-04待验收状态保持。

## 隔离原生Linux手动入口

负责人已确认以GitHub标准`ubuntu-24.04-arm`补做最终候选验收，保持本机失败。当前I9分支在显式包含`[run-release-acceptance]`的手动提交推送时运行`.github/workflows/release-acceptance.yml`；普通推送不运行长窗。该引导不需提前合并I9，入口合并后可workflow_dispatch。固定当前提交和原local-dev/持续/轮换参数，标准Runner不创建GCP资源。

动态证据以CMS AES-256-GCM/RSA-OAEP-SHA256加密，工件上限256 MiB、保留1天，只有密文和inventory公开；私钥在本机`tmp/private-i9-runner-evidence/recipient-key.pem`，不要提交或上传。下载后先核对cipher SHA256与recipient证书指纹，再使用`openssl cms -decrypt -binary -inform DER -recip recipient.pem -inkey recipient-key.pem -in evidence.cms -out private-evidence.tar.gz`。必须检查退出码成功后才用tar安全过滤器解包；解密失败输出不得使用。完整方案和范围见[原生Runner方案](native-runner-proposal.md)。

原生Linux应用沙箱使用执行者UID/GID，保持资产0700/0440与宿主备份兼容；数据库镜像用户保持。一次性Runner中封装由sudo读取原始私有文件并直接加密，仅密文/inventory所有权交还工件上传用户，原始文件权限不批量放宽。

## 2026-12-04确认的DMP组件放宽档位

负责人确认仅将四个DMP resolve组件改为P95≤200ms、P99≤500ms，其余组件及共享SDK/完整操作仍100ms，300 QPS、30分钟、实发、账务/安全/错误硬条件保持。显式添加`--component-latency-profile dmp-relaxed`；默认standard和历史报告保持原100ms。当前原生手动入口已选择新档位，具体标准、完整命令和scope见[放宽验收方案](dmp-relaxed-acceptance-plan-2026-12-04.md)。实际完整通过前仍不得标记I9完成；新报告不会冒充原严格通过。
