# DSP 结算连接池专项对照

在同一台机器对照 PostgreSQL 19.0 和 PG-01 使用的 MariaDB 镜像。工具使用独立 Go 模块，由两个 `database/sql` 连接池模拟两个 DSP，每池保留 16 个连接。每秒调度 300 组请求，每组并行发起一次模拟结算和一次模拟胜出事件写入。正式专项窗口为 20 秒，两项各 6,000 次，单次期限为 300 ms。

结算在一个事务中锁定租约、更新租约、锁定预算账户、更新支出并追加一条账本。胜出事件在同一个连接池中开启独立事务并写事件表。脚本按请求 ID 核对提交与落库，核对账本、租约和账户的累计金额。提交返回错误但行已落库的情况单列为 `commit_error_but_persisted`，仍计入客户端错误。查询耗时包含数据库往返，持锁指标从租约查询返回计到提交或失败返回。连接等待次数和累计时间直接取自 Go 连接池。

| 场景 | 账户分布 | 附加负载 |
| --- | --- | --- |
| `hot` | 单账户，每个 DSP 持有独立租约 | 自然负载 |
| `spread` | 64 个账户，每个 DSP 持有独立租约 | 自然负载 |
| `hot_hold` | 单账户 | 在窗口中点用独立事务锁住首账户的两个租约，获锁后持有 400 ms |
| `spread_hold` | 64 个账户 | 同样锁住首账户的两个租约 |

自然负载用于比较简化事务的日常行为。外加锁用于验证热点行等待如何传播到共用连接池。完整应用还包括真实 DSP 存储实现、HTTP、Valkey、OpenRTB、Outbox 和长期数据增长，另按正式发布门禁验证。

从本目录执行。使用原生 ARM64 Docker、Go 1.27.5 和 Python 3。脚本按两轮相反顺序启动每种数据库，逐场景新建空库，用随机本地端口和实验凭据。只使用脚本自己创建的容器和数据卷，按次回收。

```sh
umask 077
pg_experiment=$(mktemp -d /tmp/openads-settlement.XXXXXXXX)
GOWORK=off go mod verify
GOWORK=off go build -o "$pg_experiment/settlement-contention" .
python3 run.py --binary "$pg_experiment/settlement-contention" --output "$pg_experiment/results"
```

短窗调试可加 `--rounds 1 --seconds 4`。只复测 PostgreSQL 分散组时加 `--driver pgx --case spread --case spread_hold`。报告保留每次尝试数、排队次数与总时长、分阶段延迟、按秒与阶段统计的错误及对账结果。跨机器对比先核对镜像、原生 CPU 架构和 Docker 资源。

## PG-01C 连接池隔离

在上面的构建步骤后执行以下命令。每个模拟 DSP 的业务连接上限固定为 16，依次使用共享 16、结算 12 + 通知 4、结算 8 + 通知 8。第二轮反转数据库、场景和配置顺序。建表、注入锁和对账另用一个管理连接。默认不加 `--pool-comparison` 时仍只测共享池。

```sh
python3 run.py --binary "$pg_experiment/settlement-contention" \
  --output "$pg_experiment/isolation" --pool-comparison --case hot --case hot_hold
```

`win_reserved` 为每实例通知专用连接数，0 表示共用。`pool_waits` 记录池的角色、实例、上限及等待。共享池等待次数包含两类操作，不能单独归因给通知。按 `attempts - success` 比较客户端失败，按 `success / seconds` 计算窗口内发起请求的成功速率。脚本退出成功仅说明调度和对账检查通过，业务失败需另查。

## PG-01D 热点预算对照

在构建步骤之后执行。仅加 `--tuning` 时固定每实例 12 个结算连接和 4 个通知连接。与 `--pool-comparison` 互斥。

```sh
python3 run.py --binary "$pg_experiment/settlement-contention" \
  --output "$pg_experiment/tuning" --tuning --case hot --case hot_hold --case account_hold
```

每个账户在每个实例分配 1 或 4 份租约，按实例内该账户的请求序号轮转。账户上限为窗口目标请求数乘以单价，租约上限按份数向上取整。所有方案在一个 READ COMMITTED 事务中依次更新租约、账户、账本，按照剩余额度判断是否可写，并要求影响行数为 1。默认额外先读并锁定每行，`atomic=true` 省去两次读取。锁注入有两种方式。

- `hot_hold` 同时锁每个实例的第 0 份租约。单份覆盖所有请求，四份约覆盖四分之一。
- `account_hold` 锁住所有租约共享的账户行 400 ms，仅显式指定时执行。

从 PG-01D 起，lease_query 和 account_query 包含更新及可选的锁定读取，lease_held 从租约更新返回起算，不能直接与旧版阶段耗时比较。窗口结束、记录池统计后，用负数 ID 检查空租约拒付、重复主键回滚和两笔并发交易争抢最后一笔余额。探针不计入窗口结果。失败时程序中止。程序未实现生产中的多预算范围、租约续期、过期宽限及重试应答。

## PG-01E 固定额度独立结算

```sh
python3 run.py --allocated --binary "$pg_experiment/settlement-contention" --output "$pg_experiment/allocated"
python3 run.py --allocated --binary "$pg_experiment/settlement-contention" --output "$pg_experiment/restart" --case hot --seconds 4 --rounds 1
python3 verify_allocated.py "$pg_experiment/allocated" "$pg_experiment/restart" > "$pg_experiment/verified.json"
```

单账户、双实例各四份等额租约、各 12+4 连接，单一预算周期，单价固定。每次仅更新租约并插入唯一账本，每 250 ms 从第一个结算池取连接汇总八份累计消费。停止后重复归集两次核对。仅适用于金额单调递增的实验，不能用于冲正或跨期复用。负数 ID 检查重复扣款回滚、关闭租约时的剩余额和关闭后拒付。当前脚本在每个数据库最后一个窗口之后额外以独立账户模拟已提交未归集并强制重启该实验容器，核查重启前后的金额和两次投影结果。首轮正式数据采集时重启探针尚未接入，单独使用短窗记录恢复数据。
