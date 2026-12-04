# open-ads

自研广告投放栈原型:SSP(供给)) → DSP(竞价+预算租约) → DMP(受众/隐私),配套专用数据面与控制台 UI。

## 服务与端口(本地 127.0.0.1)

| 服务 | 端口 | 说明 |
|---|---|---|
| SSP Client/API | `8080` | 广告请求、OpenRTB auction、管理 API、静态素材 renderer |
| DSP | `8081` | 决策器、发布管理 API(`/admin/v1`)、render 端点 |
| DMP | `8082` | 受众 resolve、身份撤回 |
| Console | `8083` | 独立沙箱控制台(SSP/DSP/DMP live API,带 live-reload) |
| MariaDB | `3306` | SSP(`ssp_db`)/ DSP(`dsp_db`) |
| Valkey | `6379` | 租约/发布的跨实例协调,ACL 按 `ssp:` `dsp:` `dmp:` 前缀隔离 |
| ClickHouse | `9000` / `8123` | DMP 事件面 |

凭据与卷:见 `deployments/docker-compose.yml`(沙箱明文,勿用于生产)。

## 代码布局

多模块仓库,每个服务独立 go.mod:

```
ssp/      供给平台(go run ./cmd/ssp)
dsp/      需求平台 + 决策器 + 租约(lease/)+ 内容寻址素材库(assets/)
dmp/      数据平台(ClickHouse migrations 见 dmp/migrations)
console/  沙箱控制台 UI(console/web)
deployments/  docker-compose + valkey ACL + mariadb init
.github/workflows/go.yml  CI:fmt/vet/test(-race) + compose 集成冒烟
```

## 本地开发

```sh
docker compose -f deployments/docker-compose.yml up -d   # 数据面 + 服务( dev target 带 air 热重载)
docker compose -f deployments/docker-compose.yml up -d --wait mariadb valkey clickhouse   # 仅数据面
make -C console run        # 单独起控制台(默认 :8083)
```

控制台 <http://127.0.0.1:8083>;投放冒烟:`POST /sdk/v1/ad-requests`(728x90 / `publisher.test`/`demo`)。

SSP 控制面冒烟(需要 `SSP_ADMIN_TOKEN`):`./ssp/scripts/integration.sh`。配信全链路冒烟(需要 `SSP_ADMIN_TOKEN` + `DSP_ADMIN_TOKEN`,覆盖 filled → render → impression → click):`./ssp/scripts/filled-path.sh`(compose 内运行需加 `SSP_DSP_BID_URL=http://dsp:8081/openrtb2/bid SSP_DSP_CALLBACK_HOST=dsp`)。Iteration 5 验收记录见 [docs/plan/iteration-5/baseline-decisions.md](docs/plan/iteration-5/baseline-decisions.md)，Iteration 6（唯一账务闭环、outbox 投递与冲正）见 [docs/plan/iteration-6/baseline-decisions.md](docs/plan/iteration-6/baseline-decisions.md)。账务运营接口：SSP `GET /admin/v1/billable-outbox`、`POST /admin/v1/billable-outbox/{event_id}:resolve`、`GET /admin/v1/publisher-payable`、`POST /admin/v1/publisher-payable/{entry_id}:reversal`；DSP `GET /admin/v1/spend-ledger`、`POST /admin/v1/spend-ledger/{entry_id}/reversal`；审计与导出：`GET /admin/v1/publisher-payable/audit`、`GET /admin/v1/publisher-payable/export`、`GET /admin/v1/spend-ledger/audit`。账务接口可用独立 `SSP_FINANCE_TOKEN`／`DSP_FINANCE_TOKEN` 授权（未配置时回落到 admin token）。

Go 版本:模块统一要求 1.27.4+（包含标准库安全修复 GO-2026-6809、GO-2026-6859），容器构建使用 `golang:1.27.4-alpine`。发布前执行 `make vulnerability-check`，需安装与当前 Go 兼容的官方 govulncheck，扫描包含测试代码。

## 当前迭代状态

2026-11-29，Iteration 7 已完成本机 Sandbox 验收并合并到 `main`。十二项在线场景均通过 300 QPS、20 秒、窗口内客户端写入 6,000 次的验收，五模块真库 race、vet、迁移及合并后复核通过。用户作为唯一负责人确认测试结果、产品演示及本轮合并。

验收详情见 [最终报告](docs/plan/iteration-7/budget-final-acceptance-2026-11-29.md)，过程见 [开发与验收记录](docs/plan/iteration-7/baseline-decisions.md)，每次发布前手动执行 [压测手册](docs/plan/iteration-7/release-load.md)。升级须先停止旧版出价并排空旧模式在途通知，操作要求见 [预算生命周期](docs/plan/iteration-7/budget-runtime-lifecycle-2026-11-29.md)。验收范围限定本机测试租户与合成账务，共享部署及生产环境另行验收。

2026-12-01，Iteration 8 的 I8-01 至 I8-04 已完成本机 Sandbox 验收，包含依赖安全、持续 300 QPS、可复现构建与恢复、双 DSP/mTLS/撤回增量恢复。已合并至 `main`（合并提交 `4823db4`），结果与手动复跑入口见 [本轮最终验收](docs/plan/iteration-8/final-acceptance.md)。

2026-12-04，Iteration 9 工作分支 `codex/iteration-9`。I9-01/I9-02已完成，I9-03原候选的300 QPS / 30分钟本机验收通过，I9-04六阶段证书轮换与恢复单项也已通过。随后修正DMP连接重建开销，并按负责人确认完成四次原生ARM64复验；Linux权限/证据封装及完整恢复已通过，原100ms档位被DMP组件P99阻断。负责人已确认[DMP组件200/500ms放宽档位](docs/plan/iteration-9/dmp-relaxed-acceptance-plan-2026-12-04.md)，已执行新档位复验，DMP hit P95仍超过200ms，见[本次结果](docs/plan/iteration-9/dmp-relaxed-review-2026-12-04.md)；I9整体尚未完成。详见[原生复验与修正方案](docs/plan/iteration-9/native-runner-review-2026-12-04.md)。[逐步记录](docs/plan/iteration-9/baseline-decisions.md)、[历史容量验收](docs/plan/iteration-9/local-acceptance.md)、[最终复验环境选择](docs/plan/iteration-9/native-runner-proposal.md)、[手动发布入口](docs/plan/iteration-9/release-gate.md)。
