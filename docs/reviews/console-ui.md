# Console React 迁移记录

[总体方案](../plan/console-ui-ux.md) · [启动与验证](../../console/README.md#react-总览与旧页面并行运行) · [设计原型](../prototypes/open-ads.html)

## UI-01 · 构建与双入口

- 新增独立前端工程和生产构建标签。Docker 在 Node 构建阶段生成 Vite 资源，最终容器仍由非 root 用户运行 Go。只允许 `/ui/`、`/ui/overview` 和已嵌入的静态资源。原入口、管理代理和本地快照保持原路径。
- 本地 `make build`、普通与嵌入版 Go 竞态测试、嵌入版 vet、原 Node 测试 16 项及新依赖审计通过。Docker 镜像启动和就绪检查通过。Go 与 Vite 分别读取本机快照并跳回旧测试页，浏览器无异常。
- 首次容器回归捕获 Zod 的动态执行探测触发 CSP，改用 jitless 后通过。浏览器回归保留 CSP 违规监听。
- 回退可从原路径打开现有页面，或使用普通 Go 构建。生产镜像回滚可直接切回上一版本。

## UI-02 · 导航与主题基础

- 实现可折叠移动导航、深浅主题、本机主题偏好和响应式表格。旧工作区继续使用旧样式。跨模块表单、反馈及六页主题一致性尚未验收。
- Playwright 验证 1440、1024、390、360 px 无页面级横向溢出，验证菜单 Esc 关闭、刷新后主题保留。表格可在内部横向滚动。

## UI-03 · 总览首版

- 本地快照按 UTC 截止日计算 7 天和 30 天窗口，按币种隔离，按广告主与活动组合分组。缺失日留空，不用零值代替。保留原型的趋势对比，缺少完整可比口径时不展示涨跌百分比。
- 两项 Vitest 测试覆盖跨日、币种、合成数据、同名活动、整数安全与无分母。真实本地快照核对得到 12 次曝光、3 次点击、0.0504 USD 消耗。Playwright 另用隔离样例核对周期切换与 404 空态。
- 本机 Vite 构建 gzip 计，入口 JS 约 122 kB、CSS 约 3 kB、按需加载趋势图约 170 kB。尚未进行正式性能验收。
- 页面使用现有数据字段。当前管理入口跳转现有 DSP 页面，不在总览直接创建活动。UI-04 至 UI-10 尚待实施。

## 构建与截图证据

`b627e21` 在同一台机器上通过 `deployments/scripts/build-release.py` 两次从 Git 归档构建 Linux ARM64 发布包，两个归档的 SHA-256 均为 `1db5fa55b5c289c882bf62eda8fd91ec9f7c44c072e9b76a3ceef851f21b6bd3`。未验证跨平台构建的一致性。

以下为 Docker 中的 React 页面，使用 [Playwright 隔离快照](../../console/tests/overview.spec.mjs) 展示两个周期。数字仅供布局复验。[桌面版](console-overview-desktop.png) · [手机版](console-overview-mobile.png)

## UI-04 前置验收 · 组件测试与 E2E

本地验证版本 `023c397`。浏览器容器使用仓库固定的 Playwright 镜像与 Linux ARM64 环境，模拟测试与真实服务测试单独执行。运行方法见[控制台验收说明](../../console/README.md#react-浏览器与视觉验收)。

| 检查范围 | 验收结果 |
|---|---|
| Node 旧版逻辑 | 16/16 |
| Vitest 和 React Testing Library | 4/4，含币种切换、刷新失败保留旧值、缺少快照和有效空报表 |
| Playwright 隔离浏览器 | 40/40，含 5 项 React 回归，跳过、重试后通过和失败均为零 |
| 视觉回归 | 上述 5 项中，1440 与 390 px 对比已审核的 Linux 基线，1024 与 360 px 检查整页溢出。候选生成与正式比较分两轮执行 |
| 真实服务 | 3/3，无 API 替身，包含 SSP 广告位发布与曝光结算、DSP 活动发布、DMP 数据提供方与受众创建 |
| CI 静态检查 | actionlint v1.7.9 通过，前端 npm audit 报告 0 个漏洞 |

真实服务套件从 React 总览确认发布包未携带本机快照，点击「SSP 供给」进入现有管理页。发布广告位后通过真实 API 完成曝光，SSP 应付和 DSP 消耗各新增一笔 4,200 微美元，Outbox 已投递。此结果只覆盖跨页衔接和现有业务流程，尚未验证在线生成 ClickHouse 分析快照。测试后已回收隔离容器及网络。

[Console E2E 工作流](../../.github/workflows/console-e2e.yml) 在 PR、main 推送和手动触发时运行两组检查。真实服务凭据与原始日志仅保留在临时环境。GitHub 托管运行结果需在推送后复核，未修改分支保护规则。

后续页面迁移应同时交付组件测试、可重复的模拟浏览器用例、桌面和手机截图基线。涉及写入或账务的路径还需在真实服务套件中验证业务结果。原有 100/300 QPS 性能门槛独立验收。

## UI-04 · React 测试投放验收

版本 `9200f36`，本地通过。[操作与回退](../../console/README.md#react-测试投放) · [桌面基线](../../console/tests/portal.spec.mjs-snapshots/portal-1440-linux.png) · [手机基线](../../console/tests/portal.spec.mjs-snapshots/portal-390-linux.png)

- 新增 `/ui/test`，使用 React Hook Form 管理请求参数。默认模拟，真实请求需明确提交。预选广告位校验启用状态、发布版本、尺寸及两处来源。模拟和真实模式分开保留尺寸。修改配置中止客户端等待，清除历史结果。真实请求不自动重试。
- 仅投放页配置连接与预览所需 CSP，接受 HTTPS 或本地 localhost、127.0.0.1 的 HTTP。与旧入口相比，IPv6 字面地址的明文 HTTP 不在支持范围。预览校验素材同源，iframe 使用 sandbox，复制摘要只包含白名单字段。真实接口仅显示可观测的整体请求时间。
- 普通及嵌入构建 Go 竞态测试和嵌入版 vet 通过。React 依赖 npm audit 报告 0 个漏洞。Node 16/16，Vitest 7/7。标准 Playwright 50/50，无跳过、重试或失败。含 10 项[新版测试投放用例](../../console/tests/portal.spec.mjs)，覆盖两种截图基线、超时、跨源素材、模式切换、修改配置、摘要脱敏与错误响应。
- 真实服务 Playwright 3/3，使用独立 Docker 网段和真实数据库。浏览器从总览进入 SSP，发布广告位后断言跳转新版测试页。真实请求填充并加载隔离素材，SSP 应付和 DSP 消耗各新增 1 笔 4,200 微美元，Outbox 已送达。随后验证 DSP 与 DMP 工作流，容器和网络已回收。
- 测试入口仍可从旧首页访问。直接进入旧 SSP 保留原链接。验收仅覆盖本地候选，尚未在 GitHub 托管环境执行，不替代正式发布压测。下一阶段为 UI-05 SSP 管理。
