# I8-04 独立共享沙箱准入设计

用户已要求完成全部 I8 task，本项由按需任务转为实际执行。目标为同一台机器上独立网络、独立卷、多个真实应用容器的共享沙箱演练，明确区别于跨物理主机容灾或生产流量批准。实施与准出在 I8-03 通过后进行。

## 拓扑与连接边界

- SSP、DSP A/B、DMP、Console 使用独立真实进程，DSP 共用 MariaDB/Valkey。单独的 mesh 与数据网络；数据库只接数据网络，不发布宿主端口，未授权探测容器只接 mesh。
- 应用 API 之间使用原生 Go mTLS。优先在现有无外部依赖的 identity 模块放置小型共享 TLS 配置，显式注入服务 listener 与出站 transport，保留 SSRF DialContext、禁止重定向、超时和现有 bearer/tenant 校验。
- 使用新建私有 CA、独立服务叶子证书和精确 URI 身份白名单。客户端验证服务器 SAN 与根 CA，服务器验证客户端证书链、用途与 URI；不使用 InsecureSkipVerify，不以可伪造 HTTP header 代替证书身份。证书不完整时启动失败。
- 每个应用只挂载自己的叶子证书/私钥及 CA 公钥，不挂载 CA 私钥。测试凭据临时生成，报告不含私钥、token 或原始身份。Console 仅通过宿主回环向操作者开放，出站访问服务仍走 mTLS。
- 验证可信调用成功、缺客户端证书/错误 CA/同 CA 错误身份均拒绝，以及明文 HTTP 不能绕过 TLS API。数据平面网络隔离与 API mTLS 分别记录，不宣称单机私有网代表全部存储连接已加密。

## 两实例与替换

真实 A 取得出价，B 接收 A 签名的结算通知，重复通知最多一条支出。A 被停止或崩溃后以新 incarnation C 替换，B 保持服务；C 的额度必须新占 SQL risk，不能复制 A 剩余额度。采样各 owner grant 与账户关系，spent + leased ≤ limit，无 underflow；旧 notice 仍幂等。小额预算边界专门验证总授予上限，不用巨大预算掩盖重复分配。

## 独立备份与撤回增量

停止写入取得一致的 ClickHouse 逻辑基线，随后完成新撤回并把增量保存在源容器之外。源 DMP/ClickHouse 实际不可用后，在全新存储实例恢复基线与增量，再开放在线门禁。验证旧会员确实存在于撤回前备份、撤回主体恢复后被拒绝、对照主体仍能解析，以及物理清除状态。

独立保存的撤回增量必须覆盖恢复点后的所有已确认撤回；缺失或损坏时恢复流程应停止/保持隔离，不能由旧备份直接开在线服务。若需新增撤回日志，应先定义接受回执与持久化顺序、幂等重放及完整性校验，不能把一次手动导出描述为持续零丢失保证。备份与增量的存放、权限、校验和、恢复水位和拒绝样例都须归档。

本项只在真实进程、连接边界和源库不可用的恢复演练通过后标记完成；未执行的跨物理主机故障与生产容量不包含在结论中。

## 实施约束

共享 TLS 配置拟提供 Server/Client 两个入口，使用 `OPENADS_TLS_CERT_FILE`、`OPENADS_TLS_KEY_FILE`、`OPENADS_TLS_CA_FILE`，服务端另需 `OPENADS_TLS_ALLOWED_PEERS` 的精确 SPIFFE URI 白名单。三个服务 listener 启用 TLS 时只接受有可信客户端证书的连接；出站 bid、notice、Outbox、DMP resolve、DSP→SSP registry 和 Console 代理显式注入客户端 TLS，保留现有超时、私网 allowlist 和 no-redirect。配置全空保留开发 HTTP，部分配置拒绝启动。Console 操作者入口仍限定宿主回环，后台使用自己的叶子证书。

DMP 已有 authn.MTLS、Principal 与 route scopes，应复用并增加 URI 身份映射。共享模式的 resolve 也验证身份及租户，SSP 仅授予 resolve，Console 操作者授予管理能力；bearer 不能覆盖证书身份取得更高权限。原开发 profile 保留兼容，新增同 CA 错误角色、跨租户与 SSP 证书携带 operator token 仍拒绝管理操作的用例。

为保证源库丢失后仍能覆盖所有已确认撤回，拟为 DMP 增加可选的独立持久撤回日志：经校验的请求先以租户、revocation ID、原始时间和校验和写入专用私有目录并 fsync，再写 ClickHouse，只有两者及现有状态写入完成后才能回复已受理。重试相同 ID/内容复用原时间，冲突或存储故障 fail-closed；先写日志但后续失败的保守撤回意图允许重放，不能静默忽略。

启动/恢复须先验证日志并把其中撤回事实幂等恢复到 ClickHouse，再建立 deny gate；保留原收到时间，不因恢复把删除期限向后挪。日志目录位于源容器之外，恢复备份前在停写边界封存包含全部文件与 SHA-256 的清单。缺文件、坏摘要或缺清单的恢复拒绝开放流量；测试真正停止源 ClickHouse，而不是恢复时再从源库读取增量。私有目录和叶子私钥均不进入 Git 或公开报告。

撤回日志包含伪匿名标识，沿用现有 tombstone 保留边界：关联数据物理删除完成后最多再保留 90 天。到期依据第一次完成时间，不能通过重试或恢复续期；未完成删除的请求不能仅因创建时间过去 90 天而丢弃。恢复工具同时拒绝超过 90 天的备份，日志清理与幂等重放须有时钟边界和恢复测试，不引入无限期保留。

## 实施补充 · 2026-12-01

共享模式必须显式初始化独立撤回日志：停写并用当前可信 ClickHouse 执行 `dmp --initialize-revocation-journal`，一次性导入既有撤回、原始时间和首次物理完成时间。命令拒绝已有目录；普通服务启动遇到日志整个目录/文件缺失、初始化标记残留或坏校验都退出，不能补一个空日志。目录由内核 flock 约束单写入者，第二个 DMP 不能覆盖第一份库存。

日志采用原子替换、文件与目录 fsync、0600/0700 权限、校验和和 64 MiB 容量上限；该上限适用于本机共享 Sandbox，扩容前应改为外部持久日志。完成时间先记录于独立日志，再提交状态，重试保持首次完成时间。恢复 completed 条目会重新物理清除旧备份可能复活的数据；pending 的调度统一按首次 received_at 计时，不由重试 updated_at 续期。日志每小时按首次物理完成后的 90 天边界清理，pending 不按年龄丢弃。现有 ClickHouse 权威 tombstone 保留策略未改变，不把副本清理写成源库 tombstone 的 TTL。

构建 manifest 声明 shared 能力，`check-release.py --profile shared` 校验发布包与逐文件摘要并拒绝不具备 mTLS/独立日志的旧版本回滚。共享测试以实际镜像标签及运行二进制 SHA 与不可变发布包一致为前置条件。

真实双副本使用小预算验证占用与替换；容量使用独立高预算 fixture、5 秒 300 QPS 热身、20 秒 300 QPS 正式窗口，两真实 DSP 各承担一次 fan-out，仍保留 50/25 ms 等原截止时间。首次共享冷启动结果保留：6000 实发、5971 accepted、29 no-fill；不据此宣称机器上限或通过。正式要求原位复测全受理及双方账务增量一致。

安全复审后，Console 入口同样启用 mTLS，仅接受 operator URI；容器只接 mesh，不接数据网络。各工作负载只获得自身 DB/Valkey/签名密钥与必要管理凭据，Valkey 使用命令白名单并拒绝 ACL/CONFIG/FLUSH 管理操作。SSP 的实际 bid/notice/outbox transport 拒绝 HTTP，而不仅检查环境 URL。日志关闭在 mutex 内禁止继续写入，后台 GC/retention 先取消等待再释放 flock；GC 后旧 ID 由 ClickHouse 历史校验拒绝重新使用，防止把首次完成时间续期或给新增 token 错套 completed。
