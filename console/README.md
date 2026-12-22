# Open Ads Sandbox Console

Console是独立的Go HTTP服务，提供测试门户、三个真实服务控制台及管理API代理。管理令牌保留在Console进程中，由服务端注入上游请求；浏览器不直接连接数据库或Valkey。

## 浏览器访问哪条路径

```mermaid
flowchart LR
    W["浏览器"] -->|管理与只读账务| P["Console · 8083"]
    P -->|注入服务凭据| A["各服务管理接口"]
    W -->|真实投放| S["SSP · 8080"]
    S -->|竞价| D["DSP · 8081"]
    P -->|读取静态快照| J["local-performance.json"]
```

[Portal](http://127.0.0.1:8083/?mode=live) 通过 `/api/ssp/admin/v1/placements` 读取候选。自动填入只对默认地址生效，要求启用状态、已发布且版本一致、ID 为 32 位小写十六进制，来源白名单同时包含当前浏览器和测试站点。选中示例后检查尺寸，再点击发送。管理页可用但投放失败时，按[请求路径](../docs/guides/delivery-troubleshooting.md)排查。

## 数据来源

| 页面 | 模式与数据 |
| --- | --- |
| `index.html` | 默认模拟。连接 API 默认指向 `http://127.0.0.1:8080`，尝试预选已发布广告位，点击发送后才发起投放 |
| `ssp.html` | SSP真实管理API：供给配置、版本化发布、配置Outbox、实例状态 |
| `dsp.html` | DSP真实管理API：活动、Line Item、素材、预算/租约与隔离记录 |
| `dmp.html` | DMP真实API：Provider、Segment、快照导入/发布、撤回与保留维护 |
| `performance.html` | 读取 `make analytics` 生成的本地快照，展示活动效果和 90 天贡献。样例与真实汇总分开展示 |
| `ledger.html` | SSP应付/计费Outbox与DSP消耗只读查询，可按当前结果中的事件引用筛选 |

三个服务控制台遇到API不可用时显示错误，不回退成演示数据。当前能力及I10补齐范围见[能力矩阵](../docs/plan/iteration-10/capability-matrix.md)。

## 启动

以下命令从仓库根目录执行：

```sh
OPENADS_SNAPSHOT_GID=$(id -g) docker compose -f deployments/docker-compose.yml up -d --build
```

打开 <http://127.0.0.1:8083>。Compose已经配置沙箱服务地址及管理令牌。

只在本机启动Console需Go 1.27.5+：

```sh
make -C console run
make -C console test
```

真实管理代理需要成对配置`SSP_ADMIN_URL`/`SSP_ADMIN_TOKEN`、`DSP_ADMIN_URL`/`DSP_ADMIN_TOKEN`、`DMP_ADMIN_URL`/`DMP_ADMIN_TOKEN`。服务配置、端口、集成冒烟和令牌边界见[本地开发指南](../docs/guides/local-development.md)。共享Sandbox另要求工作负载mTLS，不将本机HTTP入口当作共享部署配置。

## 界面预览

Console监测`web/`变更，并向Portal首页注入约1.5秒间隔的版本检查；其他控制台脚本以no-store响应，修改后刷新页面。

仅预览静态界面时可以运行：

```sh
python3 -m http.server 4173 --bind 127.0.0.1 --directory console/web
```

静态服务器没有`/api/*`代理：Portal模拟可用，真实控制台会显示连接失败。直接打开file URL还可能被浏览器限制模块脚本。沙箱只使用合成身份与测试租户，不构成生产投放或真实付款能力。

## 界面行为回归

新增的Node/Playwright依赖仅用于开发测试，不进入Console运行镜像。需要本机Go、Node/npm、Python和Docker：

```sh
python3 console/scripts/run-ui-tests.py --output /tmp/openads-ui-<全新标签>
```

输出目录必须在仓库外且不存在。命令编译Console，执行纯逻辑测试，并在无外网、无宿主端口的固定浏览器容器中测试界面，完成后回收自身容器。API由测试替身提供，用于稳定重现输入、权限、版本冲突与重复提交，不等同于真实投放E2E。原始报告留在私有目录，不提交或上传。

## 发布前真实服务 E2E

先提交待测代码，再从仓库根目录执行；`<全新标签>`使用1至25位小写字母、数字或连字符。需要Go 1.27.5、Node/npm、Python 3.12+、Docker、curl，以及可下载工具链/npm/官方浏览器镜像的网络：

```sh
python3 console/scripts/run-e2e.py \
  --revision HEAD --label <全新标签> \
  --output /tmp/openads-e2e-<全新标签>
```

脚本从指定提交构建Linux发行物，启动全新MariaDB/Valkey/ClickHouse和SSP/DSP/DMP/Console；端口28080至28083必须空闲，仅绑定本机。数据服务不发布宿主端口。业务源码、Compose及其挂载配置必须与指定提交一致；不会测未经提交的运行代码。

API先建立合成广告主、素材、供给链和namespace脚手架。三个真实浏览器流程分别执行：SSP界面创建广告位并发布→无身份真实曝光→双边账务各新增1条/4200微单位USD与Outbox投递完成；DSP界面新建/发布Campaign；DMP 界面新建 Provider 和 Segment，导入、校验并发布合成成员快照，再登记身份撤回，核对在线拒绝状态。DSP与DMP的新增对象独立验证，不冒称本次新Campaign或Segment参与了该曝光。无API替身，不测试受众定向，也不扩展为共享mTLS部署或容量验收。

退出码0且`summary.json`的`passed=true`才表示完整通过；失败使用全新标签重跑，不拼接不同运行结果。截图、原始响应及日志留在权限收紧的仓库外目录，公开仅使用挑选过的计数/hash摘要。脚本回收自身容器与网络，保留专属数据卷以便复核，不清理既有数据。CI执行Go/race、纯逻辑测试与依赖审计；真实浏览器E2E按上述命令在每次发布前手动执行。

若修改Dockerfile或运行系统包，可添加`--runtime-image-prefix openads-security`测试实际runtime镜像。先从固定提交的`git archive`源码构建四个镜像，使用宿主Docker原生架构（arm64或amd64）；每个服务的构建参数如下：

```sh
docker build --platform linux/<架构> --target runtime \
  --build-arg TARGETARCH=<架构> --build-arg VCS_REF=<完整提交SHA> \
  -f <归档源码目录>/<服务>/Dockerfile \
  -t openads-security-<服务>:<提交SHA前12位> <归档源码目录>
```

服务分别为ssp、dsp、dmp、console。随后用同一提交运行E2E并添加该参数。脚本要求镜像的提交标签、架构、四个Go二进制及Console静态文件hash均与该提交的发行物一致，然后锁定image ID运行；不会重新构建或接受其他提交的镜像。四个服务仍使用隔离网络及合成数据，实际在各自runtime镜像中以宿主UID/GID运行。此模式额外在`summary.json`记录四个image ID，其他浏览器与账务断言不变；不等同于验证镜像默认USER或生产部署安全。

## 只读财务查询

SSP与DSP导航均有“只读账务查询”。可选的`SSP_FINANCE_TOKEN`/`DSP_FINANCE_TOKEN`仅由服务端用于指定财务GET路径；未配置时沿用admin授权。页面不提供冲正、付款或Outbox处置按钮，也不承诺最近记录等同全量对账。仅配置finance凭据时，指定财务查询可用，配置API与写操作仍不可借用该凭据。

## React 控制台启动与回滚

从仓库根目录执行以下命令。构建阶段需 Node 24 和 npm，运行阶段沿用 Go 服务。使用本地快照时，先按仓库文档运行 `make analytics`。缺少快照时，投放效果页会提示如何生成快照。

```sh
cd console
make build
./tmp/console
```

[投放总览](http://127.0.0.1:8083/ui/) 和 [测试投放](http://127.0.0.1:8083/) 共用端口。生产构建通过 `-tags consoleui` 嵌入前端资源。生产镜像与发行包仅在静态目录保留启动检查所需的 index.html。Docker 镜像不包含本机快照，需要只读挂载到 `/app/web/local-performance.json`。独立发布脚本从本次迁移起也需要 Node 和 npm，历史版本无 UI 工程时沿用原有构建流程。

生产版的根路径和上表中的 HTML 地址通过 HTTP 307 跳转，保留查询参数。切回标签页时如提示版本更新，请先保存草稿再刷新。若需回滚，重新部署上一版 Console 镜像，沿用原有端口、管理代理配置和快照挂载。检查 `/healthz` 与 `/ledger.html?view=payable`，核对账目后再恢复新版。无需修改数据库。详见[回滚演练](../docs/reviews/console-ui.md#ui-10--整体验收与旧代码清理)。

开发时在 `console/` 运行 `make run`，另一个终端在 `console/ui/` 运行 `npm ci --ignore-scripts && npm run dev`，打开 Vite 提示的 `/ui/` 地址。Vite 只监听回环地址，代理目标端口默认 8083，可通过 `CONSOLE_PORT` 指定。仅运行普通 Go 构建时只提供旧页。

回归命令在 `console/` 执行。浏览器测试使用固定 Playwright Docker 镜像自动启动嵌入版服务，拦截快照请求，不写入账务。

升级 `@playwright/test` 时，同步更新 [浏览器测试脚本](scripts/run-ui-tests.py) 中对应版本的镜像摘要。真实服务测试复用同一镜像。若截图变化，先检查文字换行、数据完整性和控件可用性，再逐张更新基线。

真实服务测试启动 DMP 前，会通过容器网络查询 ClickHouse 的 `dmp_idempotency` 表。初始化实例仅监听回环地址，容器内本地查询成功时迁移可能仍在执行。若新增迁移，请同步核对[就绪探针](scripts/run-e2e.py)。

```sh
make ui
npm --prefix ui test
go test -tags consoleui -race ./...
python3 scripts/run-ui-tests.py --output "/tmp/openads-ui-$(date +%s)"
```

### React 浏览器与视觉验收

[Console E2E 工作流](../.github/workflows/console-e2e.yml) 在 PR、推送 main 和手动触发时分别执行浏览器与真实服务套件。普通提交的 Go 工作流执行 Vitest 和 React Testing Library。合并前应核对两套 Console 检查均成功。仓库分支保护策略另行配置。

- 浏览器套件覆盖总览 1440、1024、390、360 px 布局。1440 和 390 px 进行全页截图比较，差异像素比例上限为 0.1%。常规执行禁止更新截图。失败时在私有输出目录的 results 中查看差异。
- 设计有意变更时，另选空路径执行 `python3 scripts/run-ui-tests.py --update-overview --output /tmp/openads-candidate-新标签`。人工比对 candidate 中的两张图片后才可替换 `tests/overview.spec.mjs-snapshots/` 对应基线并重跑标准套件。候选输出始终标记为未验收。
- 真实服务套件从嵌入式 React 总览进入 SSP，验证发布、曝光、应付、消耗与投递。发布包未携带开发机分析快照，此处验证缺失提示和跨页跳转。SSP、DSP、DMP 管理、测试投放和只读账本均经过 React 页面。Docker 地址池不足时，可向真实服务脚本传入 `--subnet` 指定未占用的私有 /24 网段。

### React SSP 供给

从侧栏进入 [SSP 供给](http://127.0.0.1:8083/ui/ssp)，也可直接打开[广告位](http://127.0.0.1:8083/ui/ssp#placements)。生产版访问 `/ssp.html` 会跳转至此。

1. 先核对媒体方、媒体资源和拍卖策略。新建广告位时指定资源、策略、尺寸、币种、隐私策略和允许的页面来源。底价 CPM 最多六位小数。
2. 保存只生成草稿。发布前核对名称和版本。若提示版本冲突，先复制需要保留的输入，再关闭编辑窗口、刷新并核对最新版本。
3. 发布后检查配置发布与实例状态。至少一个可用且未过期的实例加载到目标配置版本，且该资源已发布到相应版本，页面才提示确认。未确认时先排查同步状态，避免重复发布。
4. 在广告位行点击“测试投放”，核对页面来源后手动发起请求。启用且当前版本已发布的网站广告位可获取 Tag。编辑 Supply 时凭据留空保留原值。

在 console 目录运行 `python3 scripts/run-ui-tests.py --update-ssp --output /tmp/ssp-review` 生成候选截图。使用新的输出目录，审阅后再替换基线并运行不带更新参数的回归。

### React DSP 投放

从侧栏打开 [DSP 投放](http://127.0.0.1:8083/ui/dsp)，可直接访问[广告活动](http://127.0.0.1:8083/ui/dsp#campaigns)。生产版访问 `/dsp.html` 会跳转至此。

1. 在广告活动页选择或新建广告主。活动起止时间按浏览器本地时区显示，提交时转成 UTC。结束时间留空表示不设置截止日期。
2. 在广告素材页上传不超过 10 MB 的 PNG、JPEG 或 WebP，填写 HTTPS 落地页。仅编辑落地页时可保留原图。发布后核对 SSP 素材白名单。
3. 新建投放单元，选择所属活动和至少一个素材，填写 CPM、每日和累计预算。金额均为整数微单位，例如 4.2 USD 填 4200000。可指定站点、路径、尺寸及人群。
4. 核对草稿版本后分别发布。若状态未确认，先检查配置版本、待发布数和竞价实例加载进度。遇到版本冲突时先复制输入，再刷新核对。
5. 在预算与租约页核对消耗、租约占用、待回收及可分配余额。待回收金额已计入租约占用。处置隔离记录前须核对账本，确认通知不可重放。

在 console 目录执行 `python3 scripts/run-ui-tests.py --update-dsp --output /tmp/dsp-review` 可生成候选截图。审阅后更新基线，常规回归不带更新参数。

### React DMP 受众

从侧栏进入 [DMP 受众](http://127.0.0.1:8083/ui/dmp)，或直接打开[快照管理](http://127.0.0.1:8083/ui/dmp#snapshots)。生产版访问 `/dmp.html` 会跳转至此。

1. 在数据提供方页选择已有命名空间，核对许可版本后创建。再创建受众定义，关联启用的提供方。保存修改会生成新版本。
2. 在快照管理中选择提供方，核对命名空间，填写来源版本并导入 JSON 数组。单次 1 至 1,000 行。每行仅包含 `subject_token`、`subject_key_version`、`segment_ids`。只使用可信转换服务产生的 64 位小写十六进制伪名标识，禁止粘贴原始身份。每行关联 1 至 64 个互不重复、已启用且属于该提供方的标签。
3. 登记、写入、校验依次进行。中途失败先查看快照 ID 和已存行数，避免重复登记。只有校验通过后才能手动发布。发布会切换该提供方与命名空间的在线快照，刷新后核对“当前服务”标记。
4. 撤回前核对命名空间和密钥版本。在线状态 `denied` 表示已阻止匹配，物理删除进度单独查看。执行保留策略和清理重复版本会删除数据，操作前先核对范围。
5. 管理令牌仅保存在代理服务端。页面按需读取数据，授权由服务端执行。维护检查不可用时仍可查看已获授权的保留策略。

在 console 目录运行 `python3 scripts/run-ui-tests.py --update-dmp --output /tmp/dmp-review` 生成候选截图。审阅后再更新基线，常规回归不带更新参数。

### React 财务与账本

从侧栏进入 [SSP 应付](http://127.0.0.1:8083/ui/ledger?view=payable)、[DSP 消耗](http://127.0.0.1:8083/ui/ledger?view=spend) 或 [Outbox 投递](http://127.0.0.1:8083/ui/ledger?view=outbox)。生产版从 `/ledger.html` 跳转时保留 view 参数。所有查询通过只读 GET 请求完成。

1. 默认读取最近 50 条，可切换为 25、100 或 200 条。按事件引用、币种、分录类型或投递状态筛选。汇总包含当前筛选的全部分页，按币种独立计算，冲销按负数计入。通知金额不等于实际消耗。
2. 表格同时显示货币金额和原始微单位，例如 4200 微单位对应 0.0042 USD。若浏览器不能精确解析大整数，会提示核对服务端记录，不显示舍入后的金额。
3. 在详情中可复制完整 ID 并查询对应账本。跨页使用两侧的 `source_event_id` 与 Outbox 的 `event_id`，不使用 Outbox 的来源事件键 `source_event_key`。关联条件只在页面内存中传递。刷新浏览器后可重新输入事件引用。
4. 未找到匹配项时先扩大查询范围。如果通知仍在等待或发送中，请检查尝试次数、最近 HTTP 状态和下次尝试时间，再刷新。读取范围有限，无法仅凭此结果认定漏账。权限不足时页面清除历史数据。

在 console 目录运行 `python3 scripts/run-ui-tests.py --update-ledger --output /tmp/ledger-review` 可生成桌面及手机候选截图。人工审阅后更新基线，常规回归不带更新参数。

### React 投放效果

打开[投放效果](http://127.0.0.1:8083/ui/performance)，生产版也支持从 `/performance.html` 跳转。页面读取 `/local-performance.json`。在仓库根目录运行 `make analytics` 更新本地快照，再点击“重新读取快照”。页面不会触发同步。发行包默认不携带开发机快照。

1. 按活动、广告主和币种选择统计范围，核对快照时间及曝光日范围。顶部指标与转化质量覆盖所选范围的全部投放日。趋势图以最后一个投放日为终点，切换 7 天或 30 天仅影响图表。日期均为 UTC，缺失日期留空，观察到的零曝光显示为 0。
2. 归因窗口从点击起算，包含点击时刻，不包含第 7 天的同一时刻。成熟 CVR 只统计已经观察满 7 天的点击。近期购买与退款仍可能改变 ROAS 和 CPA。分母为零时显示“暂无可计算数据”。
3. 90 天贡献 LTV 按首购日分组。只计算已满 90 天的客户，贡献额扣除退款与成本。合成订单单列为演示选项，未导入真实订单时不会以示例补齐活动 LTV。
4. 若快照无效或重新读取失败，页面清除原指标并显示错误。快照为空时显示无活动提示。

在 console 目录执行 `python3 scripts/run-ui-tests.py --update-analytics --output /tmp/analytics-review` 生成桌面和手机候选截图。审阅后再更新基线，常规回归不带更新参数。

### React 测试投放

嵌入版入口为 [测试投放](http://127.0.0.1:8083/ui/test)，访问根路径会自动跳转至此。从 React 侧栏进入 SSP 后，广告位的测试链接会传递已选 ID、尺寸和站点来源。

1. 默认模拟响应。选择横幅、矩形或移动端尺寸，发送后查看成功、无填充或服务错误示例。模拟不向 SSP 发请求。
2. 连接 API 后，默认使用 `http://127.0.0.1:8080`。仅自动选择当前版本已发布、启用、尺寸匹配且同时允许浏览器与页面 Origin 的广告位。优先选择 demo 记录。没有候选时手工填入 32 位小写十六进制 ID。Vite 联调时还需允许实际开发端口的 Origin。
3. 核对目标主机和来源后手动发送。支持 HTTPS 以及 localhost、127.0.0.1 的 HTTP。真实请求超时为 1 秒，不自动重试。切换模式或修改配置会停止浏览器等待并移除预览，已发生的曝光无法撤回。
4. 无填充时检查广告位和 DSP 连接。真实预览只接受与 SSP 同源的素材地址。复制摘要仅包含模式、本地请求 ID、状态、耗时和阶段，不包含原始响应、素材 URL 或令牌。

更新测试页视觉基线使用 `--update-portal`，其余步骤与总览相同。候选图片须经检查后单独复制到 `tests/portal.spec.mjs-snapshots/`，再执行标准套件。

### UI-02 组件展示与开发

在 `console/ui/` 执行 `npm ci --ignore-scripts`、`npm run dev`，访问 [组件展示](http://127.0.0.1:5173/ui/design/)。若 Vite 更换端口，请使用终端显示的端口。这里的示例都在内存中运行，不需要 API 凭据。展示页使用单独的入口，`npm run build:design` 写入 `.design/`，不会覆盖生产构建的 `dist/`。Go 生产入口访问 `/ui/design/` 应返回 404。

| 模块 | 使用约定 |
|---|---|
| [主题](ui/src/style.css) | 在 `.app` 下使用颜色、字号、间距和圆角变量，浅色由 `.light` 覆盖。沿用系统字体。语义状态保留文字。 |
| [基础与交互组件](ui/src/components/ui.tsx) | Button 默认不提交表单。提交需显式设置 type。Field 包裹一个 Input 或 Select，统一关联错误信息。Dialog 和 Drawer 提供标题、说明、触发器及关闭焦点恢复。 |
| [数据与业务组件](ui/src/components/data.tsx) | TanStack Table v9 的筛选、排序和分页统一在 DataTable 注册。列定义使用 `DataColumn<T>`，行使用对象和稳定的 rowId。仅筛选已加载数据，pin 固定首列。金额传 bigint 微单位并用 `sortFn: "basic"` 排序，币种分组由调用方负责。ID 复制仅用于可公开的业务标识。 |
| 发布确认 | PublishDialog 接受资源名、版本及异步发布函数。发布失败需抛错，弹窗保留以便核对；调用方负责授权、版本校验与刷新。展示页仅模拟这些状态。 |

按钮基于 shadcn/ui New York 的源码模式，按本项目主题适配，[MIT 许可](ui/src/components/LICENSE-shadcn.txt)随源码保留。交互基础使用 Radix，表格使用 TanStack Table。组件展示页全量回归使用 `scripts/run-ui-tests.py`，生成单独候选使用 `--update-design`。审核候选后再更新 `tests/design.spec.mjs-snapshots/`，常规验收禁用基线写入。
