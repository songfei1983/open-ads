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
