# PostgreSQL B 实验驱动

只在隔离网络显式设置 OPENADS_EXPERIMENT_DB=postgres 时启用，目标固定 postgres:5432 和服务数据库。默认 MariaDB 不变。使用 pgx stdlib、UTC、参数绑定与有明确冲突键的现有 SQL 模板。实验网络内数据库连接未启用 TLS，不能用于生产。当前适配器只处理仓库内的模板，不支持任意 SQL。数据库外键与唯一键分别按 SQLSTATE 23503 和 23505 映射。PostgreSQL 同一 SET 子句引用旧值，因此租约状态必须比较本次扣减前的余额与风险额。历史取证和当前验收见 ../docs/plan/postgresql-feasibility.md。
