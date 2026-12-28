# SPEC-15 · DCO、HTML5/MRAID、视频与自动审核

状态：Draft（待实施）｜阶段 E｜基线 main @ df89189（2026-12-28 JST）

前置：[SPEC-02](02-tenant-rbac.md)、[SPEC-04](04-ivt-viewability-brand-safety.md)、[SPEC-06](06-identity-graph.md)、[SPEC-08](08-attribution.md)、[SPEC-09](09-experiments-lift.md)、[SPEC-13](13-openrtb-multi-imp-pods.md)｜用户差距维度：2,5,6｜[统一交付标准](README.md) · [Roadmap](../../plan/commercialization-roadmap.md)

## 1. 现状与目标

现有 SSP partner creative-assets/creative-registry、人工 review、版本和摘要，DSP 文件素材与 VAST 白名单；历史原生 iOS/Android SDK/聚合明确跳过。

Web 安全模板与自动预审→DCO→HTML5/VAST→视频与可选原生 SDK/MRAID、OM SDK/Apple 真机。04 Web Banner 测量契约为前置，15 才交付视频/移动测量适配及合规测试；08 Apple postback 验签/去重及匿名聚合是 15.4 前置，不重建归因 adapter。Web HTML5 与 App MRAID 分开。

## 2. FR · 需求与架构契约

- CreativeAsset/Variant/Template/Approval version：内容寻址、tenant 路径、尺寸/MIME、落地页、二维码/文本图层、版本、策略；DCO 只组合审核过的组件和模板、输出 digest/版本，品牌/广告主规则及授权的上下文，避免发送 PII/敏感画像。按 09 实验创意效果，默认静态合规 variant。
- 上传→隔离/恶意文件扫描→格式/尺寸、URL、重定向、静态/模型分类预审→人工复核→批准发布/拒绝/撤销。AI 只做风险分/理由/证据和建议，首期不自动 approve，供应商接入前评估授权、数据处理和成本。可疑内容不向外部发送；在隔离 worker 解析 HTML/VAST，限制跳转、执行、尺寸、网络与下载。创意状态或组件修改即重新 pending。
- HTML5 受管 sandbox iframe、CSP、严格 postMessage origin/schema、禁任意脚本外联/弹窗、点击引用签名；可访问性、交互、耗时与大小预算。VAST 受限 wrapper/redirect depth、cue/事件映射；Web video/移动 OM 按 04 VerificationProvider 与测量状态接入，视频适用 50%/2s 连续播放、不可测/失败单列；App 的 app-ads.txt 复用 03/04 的供应链验证，独立于曝光计费；MRAID 仅 App SDK 实现官方版本/合规测试，原生 iOS/Android adapter 栈单立阶段，生命周期/ATT/用户许可。无真机及外部网络不宣称移动端生态认证。
- Console 审核队列增加优先级、证据、双人复核/申诉、撤销热更新、4h 内部目标告警与看板。ObjectStore 适配器保留 hash/条件写/读流及契约。

所有新增接口、字段、策略名均为拟议契约；实现前先核对对应模块迁移与实际调用者，遵循统一标准的兼容、授权、错误及数据所有权约束。

## 3. 可独立交付的 PR 顺序

1. [ ] 15.1 审核与安全门禁；独立验证及记录证据。
2. [ ] 15.2 审核过的 DCO 模板；独立验证及记录证据。
3. [ ] 15.3 Web HTML5/VAST 与 Web video 可见度/OM adapter；独立验证及记录证据。
4. [ ] 15.4 可选原生、MRAID/OM/Apple 联验；独立验证及记录证据。

## 4. AC · 验收测试

- A 修改素材任一字节、落地页或模板版本均失去批准；并发撤销、坏上传/XSS/SSRF/恶意 zip/VAST 循环、过大 payload、跨租户路径及伪造审核人拒绝。
- B DCO 同输入同版本确定渲染；组合未经批准组件拒绝，fallback 静态 variant；真实浏览器多尺寸、失败、可见与点击、CSP 和一次曝光只计一次。
- C AI 影子预审独立标注集报告精确率/漏检率，合规高风险强制人工，未验证不得自动批准；审核超时和申诉记录可查询。
- D 视频 49%/50%、1999/2000ms 连续播放、暂停/后台/遮挡、不可测、OM 失败及重复回执，沿用 04 分母与去重，不改变曝光账。Web video OM SDK 测试及 App 范围的 app-ads.txt 验证归 15。原生子项两端真机验证前后台/旋转/销毁/迟到、拒绝权限、MRAID 官方测试及 OM compliance；iOS 联验复用 08 的 SKAdNetwork/AdAttributionKit adapter，验证匿名 postback 和延迟聚合，不与图谱链接。外部合作另批；无设备/认证则对应子项 blocked，Web 子项独立报告。

通用 DoD 另见 [统一交付标准](README.md)。上述新数值为提案门槛，须在开工时冻结口径与数据集；不得在结果失败后修改标准。不能完成真实依赖或外部环境测试时，标记未验收而非通过。

## 5. 上线与回退

关模板自动选择、限制为批准静态素材；撤销即时生效，不能恢复禁投素材；停外部 AI 仍可人工审。

## 6. 放行记录（待填写）

- [ ] 实施负责人确认前置、契约及故障策略；列出任何需要单独批准的决定。
- [ ] 候选 SHA、配置与迁移版本、测试命令、原始结果、失败记录、回退证据。
- [ ] 业务效果与工程验证分开，真实样本/外部合作/生产准入不足则保留阻塞。
