# I10 控制台能力与数据来源

2026-12-09以ab45813入口与代码为基线核对。下表记录启动时已有行为与本轮交付范围，最终结果另见文末及[验收](acceptance-2026-12-09.md)。

当前可用页面、自动选取广告位、只读账务和效果看板见 [Console 手册](../../../console/README.md)。

| 入口/操作 | I10 启动时来源 | 当时已有行为 | I10补齐 |
| --- | --- | --- | --- |
| Portal · 模拟响应 | app.js内合成响应 | filled/no-fill/error，不请求SSP，不产生真实账务 | 持续明确标记模拟结果 |
| Portal · 连接API | 浏览器直接请求SSP `/sdk/v1/ad-requests` | CORS校验、超时、同源render URL校验，iframe显示真实素材 | 输入真实Placement ID；切换模式清理旧结果 |
| SSP配置 | ssp-live.js → `/api/ssp/admin/v1/*` | Publisher、Property、Policy、Placement、Supply、DSP endpoint CRUD/发布、配置Outbox和实例状态 | 修正错误反馈、显式版本确认与待同步结果 |
| DSP配置 | dsp-live.js → `/api/dsp/admin/v1/*` | Advertiser、Campaign、Line Item、Creative及发布，预算/租约、隔离查询与处置 | 完善操作状态、权限/版本冲突反馈 |
| DMP数据与隐私 | dmp-live.js → `/api/dmp/*` | Provider/Segment、合成成员导入/校验/发布、撤回与保留维护 | 同步失败反馈与重复提交保护，保留撤回确认 |
| SSP应付/计费Outbox、DSP消耗 | 各服务已提供账务API | 当前live导航尚无独立账本页面；配置Outbox不等于billable Outbox | 补只读查询与事件关联，不添加UI冲正/付款 |
| Console管理授权 | Console进程内ADMIN_TOKEN与反向代理 | 令牌仅在服务端注入；浏览器不访问数据库/Valkey | 保持现有路径/方法边界；单独财务凭据不得泄露或被用于扩展写权限 |
| 旧console.js | 未被当前三个HTML入口加载 | 历史内存原型 | 不作为真实操作入口或回退数据源，不借本轮清理历史实现 |

## 操作与反馈原则

创建/保存只表示草稿写入成功；发布入队不表示实例已经同步。API失败不得改写本地数据为成功，不得回退到演示数据。401/403、409、网络/上游故障各自反馈，表单保持可修正；写入等待期间阻止重复提交，结束后恢复操作。

Portal连接模式必须使用真实已发布广告位与匹配Origin、尺寸。模拟请求和真实曝光不能混入同一验收数量。账务页面只展示所查询服务返回的记录，不能凭两页总数相同就宣称完成全量对账。

## 基线验证

Console非缓存`go test -race -count=1 ./...`与`go vet ./...`通过。入口、菜单、代理与现有行为按源码交叉核对；这不是I10浏览器最终验收，后续执行真实沙箱E2E并留证。

## I10最终交付

表中补齐项均已落地：Portal输入真实Placement、区分来源和清理晚到响应；SSP/DSP显式发布并核对本次配置，创建/错误/断连反馈保持可操作；新增真实只读账务页及财务GET凭据选择边界。最终30项替身行为测试、12项逻辑及3项真实服务E2E分开计数；真实链路使用no_identity，不包含成员导入或segment targeting。使用步骤与复跑命令见[Console指南](../../../console/README.md)，不是额外生产能力承诺。
