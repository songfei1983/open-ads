# Open Ads 文档与图解

[项目首页](../README.md) · [开发指南](guides/local-development.md) · [故障排查](guides/delivery-troubleshooting.md) · [Go 质量检查](guides/code-quality.md) · [Go 周期性重构](guides/go-refactoring.md) · [历史归档](plan/README.md)

从一次广告请求开始。媒体提供广告位，SSP 组织拍卖，DSP 在预算允许时出价。DMP 只在允许使用受众时参与解析。广告在浏览器展示后，曝光凭据把供给侧应付与广告主消耗关联起来。

## 后续产品能力路线图

- [商业化演进 Roadmap](plan/commercialization-roadmap.md) · [16 个 SPEC 与统一验收标准](specs/commercialization/README.md)：覆盖竞价智能、质量、定向身份、商业财务、归因实验、规模和生态。规划草案，不代表已实现。

## 选一条阅读路径

| 我想做什么 | 第一步 | 接着看 | 怎样算完成 |
|---|---|---|---|
| 第一次演示 | [启动本地环境](guides/local-development.md#第一次投放) | [Console 模式和数据来源](../console/README.md) | demo 01 能展示，03 能解释为什么无填充 |
| 在媒体页接广告 | [SDK 与 Tag](design/API.md#22-browser-client-api) | [广告主转化回传](design/API.md#33-购买与退款) | 能区分曝光、点击、购买与退款 |
| 阅读后端代码 | [服务与数据归属](design/README.md#5-组件视图) | [调用时序](design/HLD.md) → [实现细节](design/LLD.md) | 能追踪从候选召回到结算的事务边界 |
| 排查异常 | [按现象定位](guides/delivery-troubleshooting.md) | [阶段指标](../deployments/observability/README.md#如何定位结算延迟) → [运维手册](plan/iteration-7/operations.md) | 找出首先异常的阶段并复核两侧账本 |
| 做发布前验证 | [分清压测规格](../deployments/scripts/shared-capacity.md) | [统一门禁](plan/iteration-9/release-gate.md) + [真实 E2E](../console/README.md#发布前真实服务-e2e) | 同一候选的各项证据齐全 |
| 评估 GCP 免费部署 | [GCP 免费层与 CI/CD 方案（草案）](guides/gcp-free-tier-cicd.md) | [发布门禁](plan/iteration-9/release-gate.md) · [安全扫描](guides/security-scanning.md) | 能说清免费边界、需要收缩的范围和未验证项 |

## 对外接入（当前为沙箱能力）

- **外部 SSP / 聚合**：[外部 SSP 接入手册](guides/external-supply-onboarding.md) — 单 imp OpenRTB 2.6 请求、曝光 S2S 回调、账本核对。
- **外部 DSP**：[外部 DSP 接入手册](guides/external-dsp-onboarding.md) — bidder 响应、创意白名单、nurl/lurl/burl、per-endpoint 出站签名密钥。
- **DSP 入站 Seat 鉴权**：[DSP `/openrtb2/bid` 的 Seat 鉴权](guides/dsp-inbound-seat-auth.md) — `DSP_INBOUND_SEATS`、v1 签名/防重放、源 IP 白名单与响应 seat 回显。
- **上线前必读**：[外部接入就绪度复核](reviews/external-onboarding-readiness-2026-12-25.md) — 已具备的能力、实测闭环、缺口与优先级。
- **对外 SLA 与观测（草案）**：[建议目标、指标与告警、对账/争议流程](guides/external-sla-observability.md) — 签约前参考，不是合同承诺。

## 哪些数据可以用于结算

```mermaid
flowchart TD
    A["竞价胜出"] --> B["浏览器加载素材"]
    B --> C["SSP 接受首次有效曝光"]
    C --> D["应付与计费 Outbox"]
    D --> E["DSP 消耗与预算结算"]
    C -.可选.-> V["可见性观察"]
    B -.用户操作.-> K["点击与落地页引用"]
    K -.服务端回传.-> O["购买及退款版本"]
    O --> R["效果归因与本地报表"]
    E --> R
```

实线为主流程或数据依赖，虚线为条件分支。当前沙箱按曝光结算。可见性、点击和转化帮助评估效果，不追加曝光费用。点击后的归因还需要匹配已计费曝光、广告主、租户、币种和时间窗。

## 按问题查图

| 问题 | 图解与实现 |
|---|---|
| Console 能连上，为什么广告请求失败 | [浏览器的两条连接](../console/README.md#浏览器访问哪条路径) · [Origin 与状态码](guides/delivery-troubleshooting.md#第一步区分连接失败和无填充) |
| 为什么有广告活动却没有出价 | [候选筛选](reviews/p3-delivery.md) · [决策类图](design/LLD.md#决策类图) |
| 胜出后什么时候扣款 | [预占与结算](design/LLD.md#预占与结算) · [曝光记账时序](design/HLD.md#3-曝光与结算时序) |
| 重试会不会重复扣费 | [Outbox 状态机](design/LLD.md#计费-outbox-状态机) · [账本核对](guides/delivery-troubleshooting.md#第三步已填充但看不到账务) |
| 快照和撤回同时发生怎么办 | [快照发布](design/LLD.md#快照发布) · [并发撤回时序](design/HLD.md#44-在线解析与撤回如何并发) · [DMP OpenAPI](../dmp/docs/openapi.yaml) |
| 为什么模型分数不改变报价 | [离线训练与影子推理](reviews/p4-prediction.md) · [容量对照](reviews/p46-shadow-capacity.md) |
| 哪些检查可以支持发布 | [压测判定流程](../deployments/scripts/shared-capacity.md#一轮测试如何判定) · [扫描结果判读](guides/security-scanning.md) |

## 当前使用与历史证据

- **设计与实现**　[设计总览](design/README.md)、[HLD](design/HLD.md)、[LLD](design/LLD.md)、[HTTP 接口](design/API.md)和[协议样例](../fixtures/README.md)。设计草图与旧样例有预留内容，调用时按实际路由和迁移核对。
- **能力演进**　[最初核查](reviews/ad-platform-capability-review-2026-12-14.md) → [效果计量与 Web 接入](reviews/measurement-web-tag-progress.md) → [规则与预算](reviews/p3-delivery.md) → [影子推理](reviews/p4-prediction.md) → [P6～P13 台账](reviews/p6-p13.md)。iOS、Android SDK 和广告聚合不在本次实现范围。
- **环境与容量**　[本机中间件调优](../deployments/docs/local-middleware.md)、[监控看板](../deployments/observability/README.md)、[M4 复验](reviews/m4-local-capacity.md)与[压测分档](../deployments/scripts/shared-capacity.md)。本地 100 QPS 与发布 300 QPS 分开验收，3,000 QPS 仅为原设计目标。
- **安全**　[扫描工作流](guides/security-scanning.md)、[历史告警核查](security/alert-triage-2026-12-12.md)、[镜像运行身份](security/runtime-user-2026-12-12.md)。操作前先核对目标提交与目标环境。
- **变更记录**　[迭代 0～10 目录](plan/README.md)、[早期项目审查](reviews/design-to-development-review.md)、[I7 改进建议](reviews/iteration-7-improvement-proposal.md)、[首页改版](reviews/readme-refresh-2026-12-08.md)与[视觉资源许可](assets/README.md)。

历史报告中的通过或失败只对其候选提交、负载和运行环境有效。查本轮合并范围请读 [P6～P13 合并前复核](reviews/p6-p13.md#2026-12-20-合并前复核)，查当前命令请使用各操作手册。
