# not03.guards：运营商 SMS 发送前置判据与回执状态机（库层首片）

> 实现：`go-core/sms/guard.go`；用例：`go-core/sms/guard_test.go`（8 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/sms_guard.rs 的纯函数部分

## 号码校验（ValidateNumber）

E.164：`+` 开头、纯数字、首位非 0、最多 15 位数字。国家码由**允许名单**判定，取名单里最长且为号码前缀的那一个（`+8613800138000` 同时匹配 86 与 861 时取 861）；空名单 = 不允许任何国家码（fail closed）。拒绝理由码：`empty` / `not_e164` / `non_digit` / `too_long` / `country_not_allowed` ——**不带号码原文**。

## 幂等键

`IdempotencyKey(eventID, number)` = `eventID|number`：同一（事件，号码）稳定得到同一键；不同事件或不同号码是不同消息；键里**不含正文**。

## 发送前置（Precheck）

顺序：**先查幂等**（重放的消息不该消耗额度评估）→ 再查**限额** → 最后校验号码。

| 条件 | 结果码 |
| :--- | :--- |
| 已发过（按幂等键） | `duplicate` |
| 限额未配（`nil`） | `unconfigured` —— 不知道上限就不该发 |
| 已花 ≥ 限额 | `exhausted` |
| 号码不合规 | 号码理由码 |
| 三项都过 | 放行 |

`SendRefusal.Code()` 只返回固定码；号码与正文永不出现在拒绝里。

## 回执状态机（Fulfillment）

供应商 HTTP 200 受理 ≠ 手机收到。`Accepted(msgID, at)` 初始为 `accepted`（非终态）。
`ApplyReceipt(delivered, now)` → `delivered` 或 `undelivered`，两者都是终态；
终态后再收到任何回执（无论成败）→ `already_terminal`，**终态原样保留**（重放不能改写）。
`CheckTimeout(now, window)`：`now - acceptedAt >= window`（含边界）→ `timeout`（终态），默认窗口 72 小时（`ReceiptTimeoutMS`）；超窗后到达的回执同样被拒。

## 变异（隔离副本 10/10 被拒）

| 变异 | 被拒用例 |
| :--- | :--- |
| 国家码取最短 | `TestCountryOfRecoversTheLongestAllowedPrefix` |
| 空名单被接受 | `TestValidateNumberAcceptsE164AndNamesEachRefusal` |
| 首位 0 被接受 | 同上 |
| 16 位被接受 | 同上（15 位恰过、16 位拒） |
| 幂等放到限额之后查 | `TestPrecheckOrdersDuplicateBudgetAndNumber` |
| 未配限额放行 | 同上 |
| 耗尽边界差一 | 同上 |
| 终态后回执被接受 | `TestReceiptDeliveredIsTerminalAndRefusesReplay` 等 |
| delivered 不再被接受 | 同上 |
| 超时边界差一（`>=` 变 `>`） | `TestCheckTimeoutMarksUnconfirmedSmsAfterTheWindow` |

## 边界（诚实清单）

**没有做**：供应商 HTTP 交互、模板渲染、真实发送、运营侧送达回执的接收端、任何凭据。它们是 NOT-03 的外部验收层（需真实供应商与测试环境）；本项只移植了归档里**不依赖执行体**的纯判据。NOT-03 因此从 `planned` 变为 `partial`（不再声称「Go 主线尚未实现该需求」）。

测试号码为拼接的**合成夹具**（源码里不出现连续号码串，避免触发个人信息扫描规则），不是真实号码。
