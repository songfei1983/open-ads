# DSP 落败通知漏发复验

基线 `205904e` · [拍卖实现](../../ssp/internal/ssp/auction/engine.go) · [通知策略](../design/LLD.md#胜负通知的实际规则)

## 为什么没有释放预占

原先 SDK 和 Supply 都在成功生成渲染凭据之后才调用 `Notify`。低于底价时引擎已经收集了落败通知，但 HTTP 入口提前返回。凭据生成失败时，原胜者也无法展示，直接发送暂定结果又会误报 win。两条路径都可能让 DSP 继续占用预留额度。这里没有产生曝光，排查计费 Outbox 无法找回这类通知。

## 验证矩阵

[HTTP 测试](../../ssp/internal/ssp/adapter/http/server_test.go)使用本机模拟 DSP，底价为 1 CPM。修复前两个入口分别漏发下表前两行的回调，共四例失败。修复后六例均通过。

| 条件 | SDK | Supply | 期望回调 |
|---|---|---|---|
| 报价 0.5，低于底价 | no_fill | nbr 2 | loss 100 |
| 报价 2.5，未配置签发器 | no_fill | nbr 2 | loss 101，取消 win |
| 报价 2.5，签发正常 | filled | seatbid | win |

测试检查通知 ID 和落败 URL 的 `ref` 参数。[引擎测试](../../ssp/internal/ssp/auction/engine_test.go)另覆盖 win 与 loss 地址有无的四种组合、保留其他落败记录、重复处理和重放标志。

## 复跑

从仓库根目录执行，需允许测试进程监听本机回环地址。

```sh
(
  cd ssp || exit 1
  export GOWORK=off
  go test -count=20 -run 'TestAuctionOutcomeNotice|TestRejectWinnerPreservesOtherLosses' ./internal/ssp/adapter/http ./internal/ssp/auction &&
  go test -race -count=1 ./... &&
  go vet ./...
)
(cd dsp && GOWORK=off go test -race -count=1 ./internal/dsp/adapter/http ./internal/dsp/lease)
```

上述检查通过。验证范围为 SSP 回调发送与 DSP 处理模块。未连接真实双 DSP 数据库验证额度释放，未执行容量压测。通知仍是进程内异步任务，进程退出、网络故障或缺少合法回调地址时仍可能需要预算回收。
