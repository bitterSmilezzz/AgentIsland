# 零生产引用审计（2026-12-13）

> 一次性审计的结论，供接手者参考。**这不是门禁**——它误报率高，不适合做成自动检查。

## 为什么要做

本项目反复遇到同一形态：**判据写好了、测试覆盖了，但没有接进生产路径**。已修的有：

- 模态矩阵（BUG-129）：三个导出函数在生产代码零调用，`CheckTarget` 只查能力不查内容；
- 重试等待的取消分支（`waitBeforeRetry`）：注释说会中断，但两条用例都注入了替身；
- 清单 arch 可为空（BUG-136）：一个谁都无法选中的条目照样通过校验。

这些都不是「没实现」，而是「实现了但没接上」。零引用扫描是用来找这类问题的。

## 方法

统计 `go-core` 下所有非测试 Go 文件里的导出函数（718 个），检查其函数名在**同样范围**的非测试代码中出现次数是否 ≤ 声明处数量。

## 结果：38 个候选，但**绝大多数是误报**

逐个人工核对后，分三类：

1. **在 go-desktop 里调用**（扫描范围只到 go-core）。例：`ResolveRule`（`uiassets/layout_page.go:143`）、`RuleSelection`（同文件 :189）、`Accepts`（`layoutnative/probe_darwin.go:333`）、`BuildStatus`（`uiassets/remote_status.go:27`）、`Escalations`（`uiassets/ui.go:1398`）、`layout/service.go` 的两个。
2. **接口方法实现**，调用方在接口一侧。例：`CollisionDomain`/`Resize`/`MoveTo`（`layout.Driver` 与 `layout.Handle`）、`gatewaylock` 的 `Release`。
3. **便利构造函数或取值器**，供调用方按需使用。例：`NoneAuth`/`BearerAuth`/`HeaderAuth`、`NewQueue`/`NewSlotRegistry`/`NewTracker`。

## 真实的一处：QueryEntries

`go-core/gateway/ledger/QueryEntries`（`gw14.query`）是纯函数、**生产代码零调用**。

这**不是隐藏缺口**——`gw14.query` 的 source 明写「本项只交付筛选本体。保留期、访问控制与是否经 HTTP 暴露是策略，不在本项内发明」，需求层的表述也一致。

它仍是值得记住的一例：**判据本体可以先于接线交付**，但登记必须写明「未接线」，否则读者会以为已经能用。

## 为什么不做成门禁

- 扫描范围要同时覆盖 go-core 与 go-desktop，否则 38 个候选里大半是误报；
- 接口实现与反射调用无法靠文本匹配区分；
- Python/JS 侧（`scripts/`、`app/ui/`）要用另一套规则。

结论：**零引用是线索，不是判据。** 每次要查「某判据有没有接上」时，直接 grep 那个具体的函数名，比跑一个宽泛的扫描更可靠。
