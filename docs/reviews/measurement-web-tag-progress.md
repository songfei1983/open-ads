# 效果计量与 Web 接入实施记录

2026-12-14 · 基线 [能力核查](ad-platform-capability-review-2026-12-14.md) · 分支 `codex/measurement-web-tag`

## P1.1 点击

SSP 发放带随机 128 位引用与展示位序号的加密点击令牌。GET 通过校验后按租户和曝光事件键写入 ssp_click，允许先点击后曝光。重复请求取第一次引用，回传到落地页的 oa_click 参数。HEAD 与旧令牌只跳转。存储预算 50 ms，失败时继续跳转并增加 open_ads_ssp_click_failures_total。统计只关联同租户有效曝光，点击本身不写任何财务表。此处统计有效令牌的去重 GET，尚未做机器人或预抓取识别。

已有开发库先应用 SSP 000005 正向迁移。新卷使用 Compose 自动初始化。回退先切旧程序，保留事实表，勿在有数据时执行 down。外部落地页若使用完整 URL 签名，接入前须验证增加参数的兼容性。

实测通过 `make migration-check`、SSP 模块 `go test -race ./...`（设置 SSP_MARIADB_TEST_DSN）。覆盖点击重放、同曝光不同引用、点击先到、非计费、写入失败及 HEAD。测试租户随机创建并清理。

## P2.1 媒体 Tag

在 SSP 广告位页为已发布的站点广告位选择「获取 Tag」，设置浏览器可访问的 SSP 来源，复制代码。媒体页的实际域名必须匹配 DSP 定向，来源须在 SSP 允许列表。默认匿名，未提供身份或同意凭据。媒体页面需允许从该来源加载脚本、发起请求并嵌入 iframe。若禁用内联样式，将占位尺寸移至站点样式表。线上使用 HTTPS，不应将开发机地址放入线上页面。

公共 ES 模块支持跨域加载，竞价接口继续按广告位检查来源。每个容器只发起一次请求，距视口 200 px 开始加载，移除节点时取消请求并销毁 iframe。SPA 更换广告位时替换整个容器。无填充保留预占空间，读取 data-openads-status 判断结果。rendered 不代表可见曝光。

本地已有 make demo 数据时运行 `cd console && node tests/demo-tag.mjs`。会产生两笔合成曝光，在临时 Chromium 中模拟 publisher.test 页面并仅为该来源授予本地网络访问权限，不跟随外部落地页。实测首屏与滚动各一次请求，两笔曝光成功，重复点击同一引用，移除节点后 iframe 释放。MariaDB 查询确认点击关联 SSP 曝光及 DSP billable 事件。页面性能预算需在固定环境另行对照测量。
