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
