# PG-01 对照沙箱操作

A 使用现有发布门禁，从 `postgresql-feasibility.md` 指定的完整提交导出源码并构建。B、C、D 使用独立 Compose 项目启动候选存储，再按阶段接入 Go 服务。测试一次运行一种配置。每次使用新项目名和私有结果目录，避免复用上一轮卷或覆盖报告。

## A · 当前架构

在仓库根目录、原生 ARM64 Docker 上执行以下命令。AMD64 主机改用 `--arch amd64`。脚本先验证 Docker 架构、所需回环端口和沙箱名称，再启动真实容器。短窗覆盖原有冒烟、迁移及离线恢复、12 项组件和短时双 DSP。短窗通过后，用同一提交和档位、新标签和目录追加 `--sustained`，共享阶段改为正式 30 分钟窗口。

```sh
umask 077
pg01_evidence=$(mktemp -d /tmp/openads-pg01.XXXXXXXX)
pg01_label="pg01-a-$(date -u +%m%d%H%M%S)"

docker info --format 'arch={{.Architecture}} cpu={{.NCPU}} mem_bytes={{.MemTotal}}' \
  > "$pg01_evidence/environment.txt"
docker image inspect --format '{{json .RepoTags}} {{.Id}} {{json .RepoDigests}} {{.Architecture}}' \
  mariadb:10.6 valkey/valkey:7.2-alpine clickhouse/clickhouse-server:24.3-alpine \
  >> "$pg01_evidence/environment.txt"

python3 deployments/scripts/release-gate.py \
  --revision 50d4df5abe69f9d0e625760d71d987bd50b02a42 \
  --rollback-revision d054434e4d3b1160505c335302ed1fa32611c0ed \
  --arch arm64 --label "$pg01_label" --output "$pg01_evidence/short" \
  --acceptance-profile local-dev --component-latency-profile dmp-relaxed
```

先确认三个数据镜像可从本地解析。跨轮对比前重新读取镜像身份，发现 tag 指向不同镜像时另记一组环境。对照基线按历史发布口径跑 SDK、出价、曝光和账务。PG-T07 的 DMP 混跑需要独立的负载编排与报告。[统一门禁](iteration-9/release-gate.md) · [组件夹具与发压](iteration-7/release-load.md)

## B、C、D · 候选存储入口

PostgreSQL 选用官方 `18.7-bookworm`，镜像按多架构摘要固定。它用于本轮实验，便于在 ARM64 和 AMD64 上复现。Compose 的 `b` 启动 PostgreSQL、ClickHouse 和 Valkey，`c` 启动 PostgreSQL、Valkey，`d` 只启动 PostgreSQL。服务使用项目独立内部网络和命名卷，宿主机无需公开数据库端口。通过 `docker compose exec` 检查存储。业务角色及 schema 由 PG-02/03 的迁移建立。[存储 Compose](../../deployments/postgresql-feasibility.compose.yml) · [PostgreSQL 官方镜像](https://hub.docker.com/_/postgres)

```sh
umask 077
pg01_candidate_dir=$(mktemp -d /tmp/openads-pg-candidate.XXXXXXXX)
export OPENADS_PG_BOOTSTRAP_PASSWORD_FILE="$pg01_candidate_dir/postgres.secret"
openssl rand -hex 32 > "$OPENADS_PG_BOOTSTRAP_PASSWORD_FILE"
pg01_profile=b
pg01_project="openads-pg01-$pg01_profile-$(date -u +%m%d%H%M%S)"

docker compose -f deployments/postgresql-feasibility.compose.yml \
  -p "$pg01_project" --profile "$pg01_profile" up -d --wait
docker compose -f deployments/postgresql-feasibility.compose.yml \
  -p "$pg01_project" --profile "$pg01_profile" exec -T postgres \
  psql -U postgres -d postgres -v ON_ERROR_STOP=1 -Atc 'SHOW server_version;'
docker compose -f deployments/postgresql-feasibility.compose.yml \
  -p "$pg01_project" --profile "$pg01_profile" down
```

候选启动检查的通过条件是所选存储健康、PostgreSQL 可执行真实查询和卷按项目隔离。候选数据卷由 `down` 保留，按实验记录处理。切换 profile 时选新项目名及新密码文件。对比旧组件时沿用 A 的镜像身份；完整候选跑测还需注入对应版本的应用和迁移脚本。

## PostgreSQL 19.0 版本对照

PostgreSQL 19 已于 2026-11-19 正式发布。18.7 是已有启动参考，19.0 作为同一测试矩阵的独立候选。优先验证 `pg_stat_lock`、执行计划中的 I/O、WAL 统计与业务测试的关联。需要插入或取回既有记录的场景可单独验证 `ON CONFLICT DO SELECT`，账务重放仍须核对业务键和金额。[PostgreSQL 19 发布说明](https://www.postgresql.org/docs/19/release-19.html)

使用上节生成的私有密码文件，改用新的实验项目名，将 [19.0 覆盖配置](../../deployments/postgresql19-feasibility.compose.yml) 放在原文件后面。`b`、`c`、`d` 的服务组合与上节一致，19.0 将数据库挂载在该项目的 `postgres19_data` 卷。若需要从旧主版本迁入数据，另用官方支持的导出导入等路径演练。[主版本迁移说明](https://www.postgresql.org/docs/19/release-19.html#RELEASE-19-MIGRATION)

```sh
pg19_project="openads-pg19-d-$(date -u +%m%d%H%M%S)"
docker compose -f deployments/postgresql-feasibility.compose.yml \
  -f deployments/postgresql19-feasibility.compose.yml \
  -p "$pg19_project" --profile d up -d --wait
docker compose -f deployments/postgresql-feasibility.compose.yml \
  -f deployments/postgresql19-feasibility.compose.yml \
  -p "$pg19_project" --profile d exec -T postgres \
  psql -U postgres -d postgres -v ON_ERROR_STOP=1 -Atc 'SHOW server_version_num;'
docker compose -f deployments/postgresql-feasibility.compose.yml \
  -f deployments/postgresql19-feasibility.compose.yml \
  -p "$pg19_project" --profile d down
```

预期版本号为 `190000`。继续用同一资源和合成数据对照延迟、账务及恢复。A 的现有架构持续基线另见[实测记录](postgresql-feasibility-pg01.md)。
