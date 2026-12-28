# Go 周期性重构计划与执行手册

先用 [Go 代码质量检查计划](code-quality.md) 核对工具、扫描范围和历史基线，再按本手册逐项复核候选。下文的只读命令也可在没有安装静态分析工具时用于初筛。

每轮先只读扫描项目下全部 Go 文件，按全仓统一优先级提交最多 3 个候选，等待维护者选定目标。确认前不修改 Go 代码、测试、依赖或配置。每轮优先处理一个函数及其必要的私有协作代码。建议每个迭代开始时扫描一次，涉及结算、并发或共享包的重大变更合并后复查。

## 直接复用的任务指令

> 按 docs/guides/go-refactoring.md 只读扫描项目全部 Go 文件（含未跟踪源码、测试、脚本和生成文件），结合上轮记录复查未完成项。按优先级只列 Top 3 的文件路径、函数名和主要问题。标明风险证据，等我确认后再改代码。

> 已确认本轮目标为 R1-01。按手册核对当前实现，先补行为测试，再执行五步重构并追加本轮记录。其他候选保持原样。

第二条仅作示例。执行时替换候选编号。扫描范围始终为全仓。若函数已迁移或行为已改变，重新核对候选，避免按旧行号修改。

## 历史局部扫描（非全仓排名）

提交 `41c1318` 仅扫描了 `dsp`、`ssp` 的部分生产代码。保留原始候选编号，后续与全仓其他候选统一复核。R1 当时仅有静态证据。R1-03 已在 R2 处理，R1-01 和 R1-02 仍待确认。行数包含签名和结束花括号。

| 编号 | 文件与函数 | 主要问题 | 确认后优先锁定的行为 |
|---|---|---|---|
| R1-01 | [sql_allocator.go](../../dsp/internal/dsp/lease/sql_allocator.go#L308) · `(*SQLBudgetStore).settleTx`，253 行 | 事务、重放校验、租约扣减、隔离和入账交织，直接依赖 SQL 与系统时间 | 覆盖重复事件、余额不足、宽限期边界和写入失败。先提取纯判定，保持锁顺序、回滚、释放连接后复查及账本写入顺序 |
| R1-02 | [server.go](../../ssp/internal/ssp/adapter/http/server.go#L619) · `(*Server).dispatchNotices`，29 行 | 无队列或入队失败时逐请求启动后台通知。[Notify](../../ssp/internal/ssp/auction/notices.go#L17) 每批限制 8 个并发，跨批次仍可能积压，未证实泄漏 | 覆盖空通知、入队成功、失败回退、请求取消和慢回调。保留响应后继续投递的语义。新增限流、丢弃或停机等待须单独评估行为变化 |
| R1-03 | [fixture_decisioner.go](../../dsp/internal/dsp/decision/fixture_decisioner.go#L40) · `FixtureDecisioner.Decide`，278 行 | 召回、素材筛选、预算预占和令牌生成混合，依赖快照与时钟，忽略 Seal 错误 | 固定候选顺序与时间输入，覆盖无候选、视频素材、预算拒绝与回退、取消和令牌失败，核对响应及预占次数 |

## 每轮只读扫描

从仓库根目录执行，不传模块名。文件清单直接读取工作树，包括新建未跟踪的源码、测试、工具、脚本、样例、生成代码、条件编译文件及工作区外的项目 Go 文件。仅跳过 Git 元数据、临时缓存和前端依赖目录。若项目源码被误放在这些目录，须单独补查并记录。以下命令适用于 Bash 和 zsh。

```sh
git status --short
git rev-parse --short HEAD
go version
project_go_files() {
  find . -type d \( -name .git -o -name tmp -o -name node_modules \) -prune -o \
    -type f -name '*.go' -print0
}
project_go_files | tr -cd '\000' | wc -c

# 从所有文件估算 gofmt 风格的顶层函数长度，显示最长的 30 项
project_go_files | xargs -0 awk '
  FNR == 1 { start=0 }
  /^func / { start=FNR; signature=$0 }
  start && /^}/ {
    n=FNR-start+1
    if (n>60) print n, FILENAME, start, signature
    start=0
  }
' | sort -nr | head -30

# 短函数也独立扫描，按命中行回看完整函数和调用方
project_go_files | xargs -0 grep -nHE 'go[[:space:]]+|context\.(Background|TODO|WithoutCancel)\(|make\(chan|map\[|\.(Lock|RLock|Wait)\('
project_go_files | xargs -0 grep -nHE 'time\.(Now|Since|Until)\(|os\.|sql\.|http\.|snapshot\.|\.(QueryContext|ExecContext|BeginTx|Do|Close|Flush)\('
```

文件清单用于核对分析工具的实际输入。另用 `git ls-files --others --ignored --exclude-standard -- "*.go"` 核查被忽略文件，对照工作树清单，补录遗漏的项目源码。临时下载的依赖源码、构建缓存和本地实验文件不计入质量基线，不能将所有 ignored 文件直接并入或一律排除。构建标签、目标平台或包加载失败都可能产生缺口，需逐项标明并补查。生成代码发现问题时追溯生成器或模板。行数脚本仅作初筛，单行函数、多行签名或特殊排版需回看源码。精确统计可用 Go 标准库 `go/parser` 和 `go/token` 读取函数起止位置。

1. **长度与复杂度**。超过 60 行进入复核。短函数也检查嵌套超过 3 层、重复校验、多出口清理和职责混杂。需要量化时，以 1 为起点，每个 if、for、range、非默认 case 或 select 分支、&&、|| 各加 1，闭包单算。未实际计数时只描述分支证据。
2. **并发与生命周期**。从入口追到阻塞点，核对每请求、每批及进程级上限，记录取消来源、退出条件、等待方和 channel 关闭方。追踪共享 map 的读写与锁范围，检查持锁 I/O。区分有意脱离请求的后台任务和遗漏的取消传播。
3. **依赖与测试**。检查时钟、随机数、全局快照、SQL、缓存、HTTP 和文件访问。回看同包测试，指出哪条失败路径必须启动真实服务或依赖时序才能复现。已有注入点应优先复用。

按影响范围、触发频率、证据强度和回归难度排序。优先复核资金一致性、服务可用性及热路径问题。每项保留触发条件与后果，区分已复现缺陷、静态风险、维护成本。关键词命中不能证明竞态，函数长度不能单独决定优先级。证据不足时少列。提交清单后等待确认。

## 确认后的五步流程

1. **代码诊断**。按高、中、低列出函数与行号、调用链、影响和已有测试缺口。先运行基线测试，再用特征测试固定现有返回值、错误、外部调用顺序与次数。
2. **方案与权衡**。写清纯逻辑和 I/O 的边界、依赖方向、候选拆分点及回退方式。若修复缺陷会改变行为，单列变更提案，保留原语义直到另获确认。
3. **完整代码**。小步修改，每步运行相关测试。按文件名交付完整可编译的 Go 代码，使用 go 代码块。遵守下方规则。
4. **不变性检查**。逐项记录 nil 与零值、空集合、超时与主动取消、并发竞争、部分失败与资源释放。对比前后状态码、响应体、错误身份、持久化结果和副作用。标明通过、失败、未验证或不适用及原因。
5. **单元测试代码**。按文件交付完整表驱动测试。使用 testing、可控时钟和小型 fake，覆盖正常、边界、错误注入及并发路径。用 channel 同步并发测试，避免靠 sleep 猜测时序。共享全局状态的用例避免并行，使用 t.Cleanup 恢复现场。

## 实施规则

- **契约优先**。保留包名、导出签名、字段、JSON 标签、接口、HTTP/gRPC 路由与响应。保留 nil 与空集合差异、错误判定、超时预算、重试次数、事务边界和幂等语义。禁止新增第三方依赖或顺改业务常量。
- **职责与依赖**。40–50 行以上按业务语义考虑拆分，使用卫语句，嵌套尽量不超过 3 层。只合并语义一致的重复逻辑。通过现有构造路径注入依赖，优先纯函数或函数参数，确有需要再在消费方定义 1–3 个方法的小接口。
- **错误与释放**。显式检查错误，包括 Close、Flush 和回滚。兼容时用 %w、errors.Is/As、哨兵错误及 errors.Join，避免字符串判错。合并或包装会改变对外结果时保留原返回值并按现有日志规范记录。普通业务错误不用 panic。成功获取资源后及时安排释放。
- **并发**。新增内部 I/O 函数首参传 context.Context，保留既有导出契约。明确 goroutine 的上限、取消和回收，发送侧协调关闭 channel。共享状态有明确所有者或同步保护，避免复制锁、递归加锁和持锁网络调用。
- **性能**。已知容量时评估预分配，热路径减少重复转换与拼接，必要时用 strings.Builder。保留零值语义和时钟读取时点。性能结论须有同环境、同输入的前后基准数据。

## 验证与归档

全仓扫描后，对已确认的目标追加专项测试。下例针对 R1-01，从仓库根目录执行，重构前后使用相同测试条件。

```sh
(cd dsp && go test -count=1 ./internal/dsp/lease)
(cd dsp && go test -race -count=1 ./internal/dsp/lease)
(cd dsp && go vet ./... && go test -race ./...)
git diff --check
git status --short
# 执行全仓竞态回归
make test
# 涉及性能且已有对应基准时执行，确认输出包含目标 benchmark
(cd dsp && go test -run '^$' -bench . -benchmem -count=5 ./internal/dsp/lease)
```

仅对本轮修改的 Go 文件运行 gofmt。涉及真实事务时补查集成测试及环境要求，使用隔离测试库。记录跳过项和基线失败，不能把未运行的测试记为通过。竞态检测仅覆盖实际执行路径。若出现新增失败或行为差异，暂停扩大修改，定位并修正或撤回本轮相关改动，保留他人工作。

每轮在下方追加记录，保留历史编号。未完成项下轮重新核实，已完成项附提交或变更链接。

| 轮次 / 日期 | 基线 / 范围 | 候选 / 确认项 | 状态 | 验证证据与遗留风险 |
|---|---|---|---|---|
| R1 / 2026-12-26 | 41c1318 / dsp、ssp 局部（非全仓） | R1-01、R1-02 待确认，R1-03 转入 R2 | 部分已处理 | 只读扫描，未运行测试或压测 |
| R2 / 2026-12-26 | 41c1318 / 用户授权 SSP、DSP、DMP 并行，各一项 | 下列三个目标，非全仓排名 | 已重构 | 三个目标包测试通过，全仓验证另报 |

### R2 实现与测试

- [`(*Engine).Run`](../../ssp/internal/ssp/auction/engine.go) · [测试](../../ssp/internal/ssp/auction/engine_test.go)
- [`FixtureDecisioner.Decide`](../../dsp/internal/dsp/decision/fixture_decisioner.go) · [测试](../../dsp/internal/dsp/decision/fixture_decisioner_test.go)，对应 R1-03
- [`(*Worker).RunOnce`](../../dmp/internal/dmp/retention/worker.go) · [测试](../../dmp/internal/dmp/retention/worker_test.go)
