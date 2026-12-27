# 本地开发指南

[返回项目首页](../../README.md) · [设计总览](../design/README.md) · [发布门禁](../plan/iteration-9/release-gate.md)

本指南面向隔离 Sandbox。Compose 使用示例凭据与测试租户；业务事实、合成账务和身份数据应与生产环境隔离。服务配置与卷挂载以 [docker-compose.yml](../../deployments/docker-compose.yml) 为准。

## 启动方式

准备 Docker 与 Docker Compose，在仓库根目录执行：

```sh
OPENADS_SNAPSHOT_GID=$(id -g) docker compose -f deployments/docker-compose.yml up -d --build
```

控制台地址为 <http://127.0.0.1:8083>。Compose 中 SSP、DSP、DMP 使用带 Air 热重载的开发镜像；Console 提供独立的界面热重载。

只启动数据服务：

```sh
docker compose -f deployments/docker-compose.yml up -d --wait mariadb valkey clickhouse
```

本机运行单个服务需要 Go 1.27.5+，并按相应服务配置数据库、Valkey、管理令牌等环境变量：

```sh
make run-ssp
make run-dsp
make run-dmp
make -C console run
```

单独运行 Console 时，真实管理 API 代理需要配置对应的 `SSP_ADMIN_URL` / `SSP_ADMIN_TOKEN`、`DSP_ADMIN_URL` / `DSP_ADMIN_TOKEN`、`DMP_ADMIN_URL` / `DMP_ADMIN_TOKEN`。Compose 已提供沙箱服务间配置，管理令牌由 Console 服务端注入，不发送给浏览器。

## 第一次投放

```mermaid
flowchart TD
    A["启动开发 Compose"] --> B{"是否为空白开发库？"}
    B -->|是| C["make demo 安装并验证样例"]
    B -->|否| D["保留数据，检查迁移与发布版本"]
    C --> E["Portal 选择连接 API"]
    D --> E
    E --> F["选择已发布广告位，发送一次请求"]
    F --> G["核对曝光、应付和 DSP 消耗"]
```

1. 空库用户先执行 `make demo`。需要 Python 3 和 curl。安装会产生三笔演示曝光及重放，后续比较时以安装完成后的账本为基线。
2. 打开 [连接 API](http://127.0.0.1:8083/?mode=live)，先试 demo 01，再试 demo 03。前者应展示 728×90 横幅，后者因底价返回 `no_fill`。遇到错误按[排查指南](delivery-troubleshooting.md)检查。
   视频示例为 demo 06，尺寸 640×360。选择后发送请求，DSP 通过关联的投放单元参与真实竞价，SSP 返回 VAST 4.2。播放器默认静音自动播放，点击“开启声音”可取消静音。开始播放后记录曝光并产生本地测试账务。浏览器若限制自动播放，可使用播放控件手动启动。可展开“查看实际 VAST XML”。DSP 的 `GET /admin/v1/vast-creatives` 和 `GET /admin/v1/vast-creatives/{id}/vast` 提供素材与 XML。在 DSP 广告素材页编辑视频时可预览并查看草稿 XML。保存草稿后点击发布，再使用“同步至 SSP”选择目标连接。视频草稿修改不会影响已发布版本。创建素材时通过 `line_item_id` 关联投放单元。
3. 打开 [只读账务](http://127.0.0.1:8083/ledger.html?view=payable)。`make demo-report` 读取当前聚合；[效果看板](http://127.0.0.1:8083/performance.html) 的快照由 `batch` 服务在启动时及之后每 5 分钟自动刷新，也可用 `make analytics` 立即刷新。`batch` 依赖 MariaDB、ClickHouse、Valkey，用容器内 cron 调度并通过 Valkey 锁避免重复执行；用 `docker compose -f deployments/docker-compose.yml logs -f batch` 查看结果。快照仅向属主及同组开放文件读取，在浏览器中对控制台访问者可见。

**已有数据卷**　开发 Compose 只在新建卷时执行[初始化清单](../../deployments/mariadb-init/02-apply-migrations.sql)。先核实备份与已执行版本。基于 SSP 000004、DSP 000007 的旧库分别按序补齐 [SSP 000005 和 000006](../../ssp/migrations/) 以及 [DSP 000008 和 000009](../../dsp/migrations/)。更早的库需要先补齐前置版本。创建存储过程与运行账号授权见[升级说明](../../deployments/scripts/shared-capacity.md#dsp-双预算结算与观测)。不要在已有业务数据的库里重复导入演示种子。

### DMP 幂等记录保留期升级

新建 ClickHouse 卷会按序执行 [000007 建表](../../dmp/migrations/000007_dmp_idempotency.up.sql)和 [000008 保留期迁移](../../dmp/migrations/000008_dmp_idempotency_retention.up.sql)。已有卷重启不会补跑迁移。确认连接的是隔离沙箱、已备份并已应用 000007 后，在仓库根目录执行以下命令。

```sh
docker compose -f deployments/docker-compose.yml exec -T clickhouse clickhouse-client \
  < dmp/migrations/000008_dmp_idempotency_retention.up.sql
docker compose -f deployments/docker-compose.yml exec -T clickhouse clickhouse-client \
  --query 'SHOW CREATE TABLE dmp.dmp_idempotency FORMAT TSVRaw'
```

核对 TTL 包含 `toIntervalSecond(604801)`。ClickHouse 按整秒计算过期时间，多保留一秒可覆盖毫秒截断，确保从 `recorded_at` 起至少保留 7 天。迁移会重算已有数据的过期时间，运行前预留合并空间与时间。已被旧规则清理的记录无法恢复。过期数据由后台异步清除。

应用回退时保留新的 TTL。仅在完成备份、履行已有的 7 天重放承诺并确认允许缩短保留期后，才可执行 [000008 下行迁移](../../dmp/migrations/000008_dmp_idempotency_retention.down.sql)恢复 24 小时。000007 下行脚本会删除整张表。

## 服务与端口

以下端口默认仅绑定本机 `127.0.0.1`。

| 服务 | 端口 | 用途 |
| --- | --- | --- |
| SSP | `8080` | SDK 广告请求、OpenRTB auction、管理 API、素材渲染 |
| DSP | `8081` | 出价决策、管理 API、素材与通知端点 |
| DMP | `8082` | 受众解析、快照管理与身份撤回 |
| Console | `8083` | SSP / DSP / DMP 管理界面及测试门户 |
| MariaDB | `3306` | 独立的 `ssp_db` 与 `dsp_db` |
| Valkey | `6379` | 热状态与跨实例协调；`ssp:` / `dsp:` / `dmp:` / `batch:` ACL 隔离 |
| ClickHouse | `9000` / `8123` | DMP 原生协议 / HTTP 接口 |
| Batch | — | Alpine cron 定时任务：投放快照刷新（启动时一次，之后每 5 分钟） |

## 投放与集成冒烟

SDK 广告请求入口为 `POST /sdk/v1/ad-requests`。先准备并发布对应广告位、素材、DSP 配置及预算，再运行测试。既有演示场景使用 `728 × 90` banner 与 `publisher.test` 站点。

SSP 控制面冒烟需要 `SSP_ADMIN_TOKEN`：

```sh
./ssp/scripts/integration.sh
```

完整投放冒烟需要 `SSP_ADMIN_TOKEN` 与 `DSP_ADMIN_TOKEN`，覆盖 filled → render → impression → click：

```sh
./ssp/scripts/filled-path.sh
```

当脚本在 Compose 网络中执行时，DSP 地址及回调主机使用：

```sh
SSP_DSP_BID_URL=http://dsp:8081/openrtb2/bid \
SSP_DSP_CALLBACK_HOST=dsp \
./ssp/scripts/filled-path.sh
```

外部脚本执行位置、服务可达性及令牌来源应与当前沙箱一致。测试会建立合成配置与账务；不要指向生产服务。

## 账务运营入口

SSP 应付与 DSP 消耗分别属于各自服务，查询和冲正不得跨库处理。

| 服务 | 操作 | 接口 |
| --- | --- | --- |
| SSP | 查询 Outbox | `GET /admin/v1/billable-outbox` |
| SSP | 处置 Outbox 事件 | `POST /admin/v1/billable-outbox/{event_id}:resolve` |
| SSP | 查询应付账本 | `GET /admin/v1/publisher-payable` |
| SSP | 冲正应付记录 | `POST /admin/v1/publisher-payable/{entry_id}:reversal` |
| SSP | 审计 / 导出应付账本 | `GET /admin/v1/publisher-payable/audit` · `GET /admin/v1/publisher-payable/export` |
| DSP | 查询消耗账本 | `GET /admin/v1/spend-ledger` |
| DSP | 冲正消耗记录 | `POST /admin/v1/spend-ledger/{entry_id}/reversal` |
| DSP | 审计消耗账本 | `GET /admin/v1/spend-ledger/audit` |

账务接口支持独立的 `SSP_FINANCE_TOKEN` / `DSP_FINANCE_TOKEN`；未配置时回落到对应 admin token。操作前参阅 [运维手册](../plan/iteration-7/operations.md)。旧预算模式升级需要先停止旧版出价、排空在途通知与 Outbox，完整步骤见 [预算生命周期](../plan/iteration-7/budget-runtime-lifecycle-2026-11-29.md)。

## 质量检查

五个模块为 `identity`、`ssp`、`dsp`、`dmp`、`console`，各自维护 `go.mod`。模块要求 Go 1.27.5+，开发容器基于 `golang:1.27.5-alpine`。

```sh
make build
make test
make migration-check
make vulnerability-check
```

`make test` 执行五模块 race 测试；需要真实数据库的测试仍须设置相应测试环境。`make vulnerability-check` 先校验模块，再扫描包含测试代码的依赖，需要安装与当前 Go 兼容的官方 `govulncheck`。发布前完整校验由 [统一门禁](../plan/iteration-9/release-gate.md) 组织执行。

## 发布前手动验证

先提交要验证的代码，再按手册使用固定候选、全新标签与仓库外的私有输出目录执行：

- [统一发布门禁](../plan/iteration-9/release-gate.md)：可复现产物、镜像身份、升级回退、组件容量、持续窗口、证书轮换与独立恢复。
- [组件压测手册](../plan/iteration-7/release-load.md)：每个逻辑场景的负载构成、实发量与正确性检查。
- [I9 最终验收](../plan/iteration-9/docker-resized-acceptance-2026-12-08.md)：本机 `local-dev` / `dmp-relaxed` 的实际结果、环境与范围。

日常共享回归用 100 QPS × 10 分钟，本地验收用 100 QPS × 30 分钟。正式发布需执行 300 QPS × 30 分钟、恢复演练和[真实服务 E2E](../../console/README.md#发布前真实服务-e2e)。既有验收只对应其固定候选与环境，不替代新版本验证。
