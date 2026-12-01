# I8-03 构建与恢复验收

2026-12-01，本机 Sandbox 通过。机器为 Linux/ARM64 Docker；AMD64 编译完成，未执行异架构运行测试。[结构化证据](release-recovery-results-2026-12-01.json)。

## 产物

候选 `3d64839`，旧程序 `dc9257c`。选择已修补漏洞的旧检查点，保留 I7 schema/managed lease 协议，避免重新运行已知脆弱依赖。本轮没有新 SQL；不模拟不存在的迁移，也不批准向旧 unmanaged 协议回退。

`build-release.py` 从 Git revision 导出源码，以 Go 1.27.4、GOWORK=off、静态 Linux 构建、trimpath、固定 build ID 编译，附 commit/tree/toolchain/target/逐文件 SHA-256。tar/gzip 排序、权限和时间固定。两次独立构建 ARM64 归档 SHA-256 都为 `1689f1ea59053df1f36b9c62c4c5a7138b91fd3d27f2f42bd6d9d4455c94cc4e`；归档单测另验证本地 mtime 不影响结果及拒绝覆盖。

四个运行镜像实际构建、启动，健康接口 200，镜像二进制 SHA 与归档一致；身份及镜像 ID 在 JSON。修正 DSP 仅编译 main.go 导致 undefined superviseBudgetLeases、DMP replace 下载顺序、硬编码 amd64 和生产构建 Air@latest。固定 Go/Alpine 镜像摘要，Alpine 3.24.4 的支持状态已核对[官方发行列表](https://alpinelinux.org/releases/)。不声称镜像层归档已达到逐位可复现。

## 升级与恢复

真实旧程序创建 SDK/Supply 各一条原始分录，双方各追加 100 micros 冲正，DMP 生命周期脚本创建并撤回主体。停入口、排空 Outbox、停止应用，在停写边界保存 MariaDB dump、13 张 ClickHouse Native 表和素材。

新版本读取原数据摘要不变，完整 filled-path 再创建两条双边分录。旧程序兼容回滚后双方各 5 条账本记录及冲正审计摘要不变。原 MariaDB/Valkey/ClickHouse 全部停止；另一个 Compose 项目建立独立卷和网络，恢复备份。全部账本/审计与 ClickHouse 全表排序摘要匹配备份点，冷缓存统一更换 settlement epoch，新程序启动后再跑 filled-path，通过投放、素材校验、曝光去重、结算和预算上界。

托管租约协议相同的程序回退保留已占 SQL 风险；向旧 unmanaged 模式回退仍须按 I7 手册等待风险与在途排空。备份后的新写入不属于该恢复点；I8-04 单独验证撤回增量。

## 手动复跑

在项目根目录分别构建两个固定版本，然后运行：

```sh
python3 deployments/scripts/build-release.py --revision <旧提交> --arch arm64 --output /tmp/release-old
python3 deployments/scripts/build-release.py --revision <新提交> --arch arm64 --output /tmp/release-new
python3 deployments/scripts/release-recovery.py --old /tmp/release-old --new /tmp/release-new --label unique-label --output /tmp/recovery-unique
```

脚本占用回环 8080–8082，使用专属容器和新卷，结束只停止自己的容器。输出目录 0700、文件 0600，含合成伪匿名数据及凭据的原始备份不得提交。复跑会拒绝已有输出目录。失败 r1–r4 原日志保留在 `/tmp/openads-i8-release-recovery-r*.log`，正式通过为 r5；没有掩盖首次失败。长期保留前应将原始数据备份归档为受 `dmp/scripts/backup-expiry.sh` 管理的 `.backup`/`.tar.gz` 并按原创建时间执行 90 天清理；临时 Sandbox 数据不进入正式备份库。


## 最终业务候选复核

全部 I8-04 修正完成后，再用 `d054434` 重跑完整升级/兼容回滚/源库离线新卷恢复，通过。[最终恢复证据](release-recovery-final-results-2026-12-01.json)。本次确认应用退出后再备份，包含原始分录、冲正、审计及 13 张 ClickHouse 表；恢复后再次完整投放成功，预算上界无违反。

最终 ARM64 两份独立归档 SHA-256 均为 `ac67355e2f212c1fa0a32341a7134c9f2d5c585c5a7fce10283dd969d8aebef6`，AMD64 归档为 `1664d39c4f3bbc8f30c19e22105576355edbdfd9accde284e46f17842c95f5e2`。四个最终运行镜像与二进制 manifest 对应，Go 五模块含测试的源码扫描、四个 Linux/AMD64 二进制扫描均无已知漏洞。AMD64 仅构建与扫描，实际运行验收为 ARM64。
