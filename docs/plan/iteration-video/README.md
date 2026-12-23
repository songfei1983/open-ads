# 视频广告第一期

分支为 `codex/video-instream`。首期目标为 Web In-stream 的 VAST 4.2 Inline Linear 视频广告。

## 实施与验收状态

| 阶段 | 范围 | 状态 |
| --- | --- | --- |
| V1 | 共享 VAST 响应模型与 XML 序列化 | 已完成 |
| V2 | SSP 视频广告位、OpenRTB 视频请求和响应 | 已接入 |
| V3 | DSP 视频素材匹配、时长与尺寸约束 | 已接入 |
| V4 | Web 播放器加载 VAST、播放事件与曝光 | 已完成浏览器验证 |
| V5 | Console 素材编辑、发布和测试投放 | 已统一图片与视频发布流程 |
| V6 | 真实服务 E2E、账务核对和文档验收 | 本地真实浏览器测试通过 |

## 支持范围

首期支持 Web In-stream 的 VAST 4.2 Inline Linear、直出 MP4，支持前贴、中贴和后贴配置。VAST Wrapper、CTV 和移动端 SDK 留待后续。

## 配置和投放

1. 在 DSP 的广告素材列表新建或编辑 Creative，选择视频并填写素材地址、尺寸、时长等信息。编辑界面提供预览和 VAST XML。
2. 保存草稿并发布素材，将其关联到投放单元，发布并同步至 SSP。
3. 在 SSP 创建视频广告位并发布。
4. 在测试投放选择已发布视频位，使用连接 API 模式发起请求。播放器根据 DSP 返回的 VAST 加载视频，默认静音自动播放，用户可点击开启声音。

SSP 广告位管理接口为 `/admin/v1/placements`，DSP 保留 VAST 管理接口及 XML 查询能力。通过 Console 访问管理接口时使用对应的 API 代理前缀。已有数据库需应用 DSP 视频相关迁移 000010–000012。

视频 SDK 位于 `/sdk/v1/openads-video.js`，通过 `OpenAdsVideo.mount(container, vastXml, onEvent)` 挂载。播放开始、四分位和完成事件每次挂载仅回调一次，销毁时调用 `destroy()`。

### 测量指标

本地 SSP /metrics 提供曝光报告 `open_ads_ssp_impression_reports_total`、点击 `open_ads_ssp_clicks_total` 和可见性 `open_ads_ssp_viewability_total`。可见性仅覆盖主动启用测量且已记账的 SDK 曝光。DSP 离线模型包含 CTR、CVR 评估，线上预测指标与实际点击率需要分别解读。

视频 SDK 已提供 start、firstQuartile、midpoint、thirdQuartile、complete 回调。服务端尚未汇总这些事件，暂无视频完成率或分位播放量指标。完成率需在事件入库后以完成次数除以开始次数计算。

## 真实视频端到端验收

本地 Docker Compose 的 SSP、DSP、Console 和数据库启动后，在 `console/` 执行

```bash
npx playwright test --config tests/video-live.config.mjs
```

测试通过真实 API 创建或复用 `demo E2E VAST publication` 素材和视频位。浏览器验证草稿编辑、发布、SSP 同步、静音自动播放、开启声音和曝光回传，并核对 SSP 应付、DSP 消耗及 Outbox 投递。测试会产生本地演示账务，保留可复用的演示配置。

默认使用 Playwright 对应版本的 Chromium。已有兼容浏览器时可通过 `PLAYWRIGHT_CHROMIUM_EXECUTABLE` 指定可执行文件。本次使用本机已安装的 Chromium 完成 1 项真实浏览器测试。

## 分支交付

视频功能及真实 E2E 已快进合并至 `codex/video-instream` 并推送到 origin。Go 工作区校验和通过独立提交 `9b8b173` 保存。
