# 视频广告第一期

分支为 `codex/video-instream`。首期目标为 Web In-stream 的 VAST 4.2 Inline Linear 视频广告。

## 实施顺序

| 阶段 | 范围 | 状态 |
| --- | --- | --- |
| V1 | 共享 VAST 响应模型与 XML 序列化 | 已编写，待运行测试 |
| V2 | SSP 视频广告位、OpenRTB 视频请求和响应 | 请求模型完成，接入待开发 |
| V3 | DSP 视频素材匹配、时长与尺寸约束 | 请求解析及匹配函数完成，素材链路待接入 |
| V4 | Web 播放器加载 VAST、播放事件与计费曝光 | 播放器初版完成，计费接入待开发 |
| V5 | Console 素材预览和测试投放 | XML 预览初版完成，真实投放待接入 |
| V6 | 真实服务 E2E、账务核对和文档验收 | 待开发 |

## 范围

支持单个直出视频素材，渐进式 MP4，前贴、中贴和后贴。播放开始、四分位、完成事件需分别记录，计费沿用曝光幂等账务。VAST Wrapper、CTV 和移动端 SDK 留待后续。

## V1 记录

共享模块 `identity/vast` 生成带 XML 转义的 VAST 4.2 Inline 响应。单元测试覆盖响应解析和无效时长。该模块尚未接入竞价链路。

## V2 进度

竞价请求模型支持按媒体类型输出 Banner 或 Video，视频请求包含尺寸、MP4、时长范围和 VAST 4.2 协议。已运行 SSP auction 包测试，包含两种请求字段互斥检查。

管理端广告位仍限制为 Banner。下一步接入视频广告位配置、发布和响应处理，完成前不启用视频投放。

## V3 进度

DSP HTTP 层可解析视频请求，匹配函数检查尺寸、时长、MP4 和 VAST 4.2 协议。已运行 decision 和 HTTP 包测试。匹配函数尚未接入实际素材选择，素材存储目前以图片为主。

## V4 进度

新增 `/sdk/v1/openads-video.js`，提供 `OpenAdsVideo.mount(container, vastXml, onEvent)`。播放器支持直出 MP4，播放开始、四分位和结束事件每次挂载仅回调一次。调用返回的视频元素可由页面控制，销毁时调用 `destroy()`。已检查 JavaScript 语法并运行 SSP HTTP 包测试。浏览器播放与真实账务尚未联调。

## V5 进度

测试投放页增加可展开的视频 VAST 预览，输入 XML 后加载 MP4。预览不发送账务事件。TypeScript 和 Vite 生产构建通过。素材管理与真实视频投放仍待接入。

## V6 浏览器验证

在隔离的 Playwright 1.66.1 容器中运行 `console/tests/video.config.mjs`，2 项测试通过。浏览器使用仓库内两秒 MP4 播放样本，验证开始、三个四分位和完成事件的顺序及单次回调，随后销毁播放器。另验证格式错误与 Wrapper 响应不会挂载播放器。视频地址由浏览器测试拦截提供。

本次仅覆盖 VAST 到浏览器播放事件的链路。SSP 视频广告位、DSP 实际视频出价、曝光账务和 Outbox 尚未接通，完整服务端 E2E 仍未通过验收。

在安装 console 的 npm 依赖后，可于 `console/` 执行 `npx playwright test --config tests/video.config.mjs`。需要安装对应版本的 Chromium。

## VAST 管理与测量

SSP 广告位接口支持 `media_type: "video"`。通过 Console 管理代理可用 `GET /api/ssp/admin/v1/placements` 查询，使用同一路径 POST 创建草稿。控制台的广告位编辑器支持选择视频类型。

DSP 新增 `POST /admin/v1/vast-creatives` 创建 MP4 的 VAST 元数据，`GET /admin/v1/vast-creatives` 查询列表，`GET /admin/v1/vast-creatives/{id}/vast` 获取 XML。Console 代理路径在前面加 `/api/dsp`，同时保留 `/admin/v1`。创建字段为 title、media_url、impression_url、click_url、width、height、duration_seconds。新表由 DSP 迁移 000010 创建，已有数据库需应用该迁移。

本地通过 API 创建了 demo VAST 视频位和 demo VAST 彩色视频，XML 查询返回 200。示例曝光地址使用 example.com 占位，接入时须替换为实际回调地址。素材目录与竞价素材库目前独立，视频位尚不能完成真实投放。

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
