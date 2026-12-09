# I10 控制台产品化 · 最终验收与复核

2026-12-09。工作分支`codex/iteration-10`，最终运行候选`074df097fdbcbb3a179207b4f0c320b617f982f3`。I10-01至I10-04开发、自动测试与复审完成；[同候选CI](https://github.com/songfei1983/open-ads/actions/runs/48300840174)七项全部成功，涵盖五模块非缓存race/vet、真实数据库集成及漏洞扫描。初次验收不包含主线合并批准；负责人随后明确授权合并、推送及清理分支，I10已合并main，过程及结果见[逐步记录](baseline-decisions.md)。生产发布仍未批准。

## 交付对应

| 任务 | 结果与证据 |
| --- | --- |
| I10-01 能力与使用文档 | 按实际HTML入口核对真实API、模拟、历史原型；Console启动、凭据与测试方式准确，见[能力矩阵](capability-matrix.md)及[Console指南](../../../console/README.md) |
| I10-02 创建、发布与错误反馈 | SSP/DMP错误节点遮蔽修正，label关联，防重复写入，认证/权限/冲突/断连保持明确反馈；SSP策略资源映射、小数CPM、首次加载与DSP离线入口修正；两个平台发布均核对本次版本，DSP列表同步实际发布状态 |
| I10-03 投放与只读账务链 | Portal真实广告位输入、来源标记、模式切换清理及晚到响应保护；Placement链接优先所属站点Origin；SSP应付、计费Outbox、DSP消耗只读查询与精确整数限制；财务凭据仅用于指定GET，不被借给配置或写操作 |
| I10-04 可重复验收 | 单命令运行隔离行为测试及真实服务E2E，完整计量、私有截图与失败留证；每次发布前可手动执行，纯逻辑/依赖审计纳入CI |

## 最终实测

| 检查 | 固定来源 | 结果 |
| --- | --- | --- |
| Node纯逻辑 | `/tmp/openads-i10-ui-final-acceptance/unit-tests.tap` | 12项通过 |
| 隔离浏览器行为 | 同目录`ui-report.json` | 30项通过，0失败/跳过/重试；使用API替身，不能计入真实服务通过数量 |
| 真实服务浏览器 | `/tmp/openads-i10-e2e-r5/browser/ui-report.json` | 3项通过，0失败/跳过/重试，业务API无替身 |
| 账务增量 | 同轮`ledger-check.json` | SSP/DSP各新增1条，分别4200微单位USD，Outbox完成投递 |
| 图像检查 | 同轮9张PNG | 已逐张检查，包含桌面/390px Portal、创建/发布、双方账务、Outbox与DMP；文字挤压和旧状态已修正 |
| Go财务代理边界 | `finance_proxy_test.go`，Console非缓存race/vet与CI | 18个子用例，含finance-only、精确路径、写操作、方法、Cookie/浏览器Authorization隔离 |
| 开发依赖 | `npm audit --audit-level=high` | 0漏洞，无生产JS运行依赖 |

两种浏览器测试所用UI源码SHA256一致：`2c486d9db7c7d1321eb50b5d32f9d5b5b9edf0162b7a896c030f1df1a6b324f2`。真实浏览器由最终提交导出的不可变发行物服务；已对照构建清单逐文件验证，未使用工作区热更新冒充固定候选。公开计数与hash见[结果摘要](acceptance-results-2026-12-09.json)，原始报告不上传。

三个真实流程分别为：

1. API准备合成素材、广告主和供给链后，在SSP界面新建728×90、no_identity广告位，确认草稿v1发布并观测实例加载。由广告位链接进入Portal，保留正确站点Origin、手动输入SSP地址并发送，真实iframe曝光，随后从双方账务及计费Outbox页面核对。按新曝光前后增量计数，未将API脚手架已经产生的2条账务计入UI结果。
2. 从DSP界面选择已有合成Advertiser，新建并显式发布Campaign，核对本资源config_version、bidder manifest与列表“已发布”；其余投放/素材/预算/隔离菜单在真实API加载后检查。新Campaign未与此次曝光的脚手架Line Item关联，不声称它参与出价。
3. API先准备namespace，从DMP界面新建Provider与Segment，核对真实列表；快照、撤回、保留等菜单正常加载。未执行本轮范围外的受众定向或为真实身份导入成员。

素材沿用现有filled-path的1×1测试PNG，iframe主体近乎空白是夹具内容；曝光与账务断言证明实际渲染链已执行，不以图片外观代替投递成功。

## 失败留证与修正

| 私有运行 | 当轮结果 | 处置 |
| --- | --- | --- |
| `ui-final-review-red` | 新增3项失败 | 修复SSP策略创建与DMP Provider/Segment异常遮蔽，24项后续通过 |
| `e2e-r1` | DMP通过；SSP表单未发送；DSP测试定位歧义 | CPM显式0.01步进；使用完整ID定位；补充首次加载保护 |
| `e2e-r2` | 未准备DMP快照却提交consent，按设计503/no-fill；菜单断言大小写错误 | 修正正向夹具为no_identity，不改变服务安全门禁；修正断言 |
| `e2e-r3` | DSP/DMP通过；SSP无广告 | 白名单排序导致首项localhost不匹配站点定向，修正链接Origin选择并加回归 |
| `e2e-r4` | 三个流程通过，图像复核有问题 | 修正模式文字宽度、账务字号与DSP列表陈旧状态，增加本资源发布正反例 |
| `e2e-r5` | 最终候选完整通过 | 所有最终真实结果取自同一轮，未拼接先前通过项 |

上述目录均以`/tmp/openads-i10-`为前缀；完整逐步记录见[基线与过程](baseline-decisions.md)。所有失败原始证据保留。沙箱只回收本轮容器及网络，已复核无遗留I10容器/网络，专属数据卷保留。

## 发布前复跑及范围

两个命令和依赖见[Console测试指南](../../../console/README.md#发布前真实服务-e2e)。先提交候选，对同一revision执行；输出必须是仓库外全新目录，失败用新标签完整重跑，退出0且passed=true才通过。不使用宿主用户浏览器、生产凭据或生产数据；固定官方Playwright镜像摘要、单worker、无自动重试。CI新增Node24纯逻辑与开发依赖审计，GitHub Action使用核实的官方setup-node v7.2.0完整SHA。

SSP/DSP/DMP/identity及部署运行代码相较I10基线未改；仅Console代理与界面、测试及文档变化。既有300 QPS验收标准保持，I9容量证据仍绑定原候选851f6a9，本轮没有重跑30分钟压测，也不把3项UI E2E作为新容量证明。未扩展为生产付款、完整对账、受众定向或跨主机/mTLS部署验收。

只读账务页面显示有限条数，事件引用筛选仅作用于当前结果；本轮隔离单曝光增量核对不能推广为全量财务审计。安全测试证明既有代理的凭据选择边界，不宣称完成独立渗透测试。

## 主线合并与清理

负责人追加授权后，393da80已合并并推送main，[合并后七项CI](https://github.com/songfei1983/open-ads/actions/runs/48324497992)全部通过。5个本地、5个远程工作分支已清理，只保留main；未合并的Dependabot提交先归档到本地/远程标签，未混入本轮代码。精确清单与恢复入口见[合并和清理记录](main-merge-2026-12-09.json)及[逐步记录](baseline-decisions.md)。验收运行代码保持074df09不变，容量证据及生产发布边界不变。
