# I8-04 共享沙箱验收

2026-12-01，候选 `d054434` 的本机共享 Sandbox 验收通过。[结构化结果](shared-acceptance-results-2026-12-01.json) 同时包含运行步骤、原始负载统计、组件指标及产物 manifest；[调查记录](shared-investigation-2026-12-01.md) 保留此前所有容量失败与修正依据。

## 正式容量与多实例

在同一 6 vCPU、3.825 GiB Linux/ARM64 Docker VM 上，SSP、DSP A/B、DMP、Console 均为独立真实容器。5 秒 300 QPS 热身后，20 秒正式窗口实际写入 6000 次 SDK 请求，6000 次曝光全部 accepted；两台 DSP 各完成 6000 次出价，SSP 总 fan-out 12000 次。双方原始账本各增加 6000 条、Outbox 排空，预算上界无违反。

| 指标 | 结果 |
| --- | --- |
| 完整 SDK/曝光操作 P95 / P99 | 5.467 / 21.693 ms |
| 未发、no-fill、传输错误 | 均为 0 |
| SSP bidder 错误、超时 | 均为 0 |
| 两 DSP 决策、预算 reserve/availability 超时、HTTP 5xx | 均为 0 |

不增加 bidder 50 ms、reserve 25 ms 等截止时间，不保留 GOMAXPROCS 调参。根据真库死锁现场及连接/分配剖面修正回收锁范围、完整读取 JSON、HTTP/2 复用和 RESP 缓冲复用，随后才达到本表结果。

实例故障另用小额预算验证：A 生成真实出价、B 接收结算，重放最多新增一条支出。SIGKILL A 后新 incarnation C 重新占用 SQL 风险，owner 数从 2 增至 3，daily/lifetime 各总授予 90,000,000 micros、账户预算 100,000,000 micros，未复制 A 旧额度。B 仍可出价，旧结算在替换后保持幂等。

## 身份与数据边界

四类服务入口使用原生 TLS 1.3。证书链、服务端 SAN、客户端精确 SPIFFE URI 均校验；每个应用仅挂载自己的叶子私钥与 CA 公钥。CA 私钥只由测试驱动保管。Console 入站仅允许 operator 证书，防止业务工作负载借管理代理提权；其后台仍以 operator 身份访问服务。

真实拒绝场景覆盖缺客户端证书、同 CA 错误角色、明文 HTTP、SSP 携 operator bearer 调 DMP 管理面、跨租户及 SSP 借 Console 发起管理写入。Go 握手测试另覆盖错误 CA、服务端 SAN、TLS 1.2、部分 TLS 配置和 shared 回退 HTTP；实际发布/持久回调 URL 由 transport 拒绝 HTTP 降级。

数据库只接独立 data 网络、无宿主发布端口；只接 mesh 的探测容器即使知道真实数据 IP 也无法连接 MariaDB、ClickHouse、Valkey。凭据按服务分发；Console 不接 data 网络。SSP Valkey 身份不能读 DSP key，也不能执行 ACL/CONFIG/FLUSH 管理命令。存储连接在隔离网络内仍使用其原协议；本次不把 API mTLS 说成数据库连接全部加密。

## 撤回增量恢复

先发布两位已知合成会员并证明都能解析；停止 DMP 写入，生成撤回前的 ClickHouse Native 基线归档。重启后受理一项新撤回、相同 ID 重试，并完成源库物理删除。独立目录的撤回日志在 ClickHouse 写入前 fsync，原收到时间和首次物理完成时间保持不变。

源 DMP 与 ClickHouse 实际停止后，另建存储卷及空 Valkey，恢复旧基线。启动前确认备份中的撤回主体仍有 1 行、恢复库无该撤回事实；独立日志完成重放和再次清除后，撤回主体分群为 0、对照主体分群为 1、撤回主体物理行数为 0，原 received_at 与源库一致。恢复所需日志不再从源库读取。

再实际破坏/移除日志文件，恢复 DMP 均非零退出。纯文件与真库测试还验证整个目录丢失、坏摘要、错误租户、公开权限/符号链接、第二个 writer、未完成请求不按年龄丢弃、首次物理完成后 90 天边界、GC 后旧 ID 拒绝复用、原删除期限不被重试刷新，以及关闭 writer 不能覆盖新 writer。

## 手动复跑与边界

以唯一目录构建，镜像从相同固定 Git 提交的干净源码构建，运行脚本会核对 OCI revision 和每个运行二进制 SHA：

```sh
python3 deployments/scripts/build-release.py --revision <提交> --arch arm64 --output /tmp/i8-release-unique
python3 deployments/scripts/check-release.py --release /tmp/i8-release-unique --profile shared
# 四服务均以仓库根为 context，显式使用 --target runtime 和 VCS_REF=<完整提交>。
python3 deployments/scripts/shared-sandbox.py --label unique-label --image-tag <镜像标签> --release /tmp/i8-release-unique --output /tmp/i8-shared-unique
```

脚本临时生成短期 CA、叶子证书、随机凭据、私有初始化文件与权限为 0700 的输出目录；占用回环 8080/8081/18081/8082/8083，结束仅停止自己拥有的容器。原始备份、日志及私钥留在私有目录，不进入 Git；长期备份须纳入 90 天清理。restore seal 核对独立日志和基线摘要，并拒绝超过 90 天的基线。`check-release.py --profile shared` 拒绝向无 mTLS/日志能力的旧产物回退；本地 HTTP 兼容回滚按 I8-03 单独验收。

日志为单 writer、最大 64 MiB 的本地共享 Sandbox 实现，运行时每小时检查到期；离线数据卷须由备份保留流程清理。既有 ClickHouse 权威 tombstone 策略不在本次变更中调整。本次只验证同物理机上的独立容器/卷、源服务离线恢复；跨物理机容灾、生产权限接入、证书自动轮换及生产容量不包含在结论中。
