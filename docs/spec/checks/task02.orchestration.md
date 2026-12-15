# task02.orchestration：Chief 编排判据首片（拆解去重 / watch 幂等 / 失败不重派 / 预算停止 / 记忆隔离）

> 实现：`go-core/orchestration/orchestration.go`；用例：`go-core/orchestration/orchestration_test.go`（9 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/chief_orchestration.rs 的纯判据部分

## 拆解与去重

`Decompose(tasks)`：去重键 `DedupKey` = 主题 + **去掉全部空白**的标题（大小写敏感——大小写差异是不是同一件事得由人判断）；保留**首次出现**、保输入顺序；不同主题同名是两件事；空输入 → `AlreadyDone`。

## 分派

`Assign(task, worker)`：已停止 → `stopped`；预算耗尽 → `budget_exhausted`；同键子任务已分派 → `already_assigned`（重复分派会让两个工人同时干同一件事）；否则加入。

## watch 幂等

`Watch(topic, worker)`：同一 (主题, 工人) 只登记一次（重复 watch 会让同一事件被通知两遍），新组合返回 true。

## 预算与停止

`BudgetLedger{Unit: tokens|tasks|seconds, Limit, Spent}`：`Spent >= Limit` 即耗尽；`Spend` 同步旧字段 `RemainingBudget`；超支饱和不减到负。`AcceptsNewWork()`：停止或预算耗尽都不再接新活——**停止只挡新活，不打断在跑的工人**。

## 记忆隔离

`ReadMemory(topic, memories)`：只放行**同主题**记忆；出现任何跨主题条目 → `cross_topic_memory`，整次读取被拒（防止 A 主题的结论污染 B 主题上下文）。

## 失败与人工重派

`RecordFailure(task, worker, reason)` 返回 `inc-N` 故障单：**不自动重派**（失败可能是环境/指令/权限问题，重跑只会重复失败），任务仍在 `Assigned` 里防并发重派。
`ManualReassign(incidentID, newWorker)`：未知故障单 → `incident_not_found`；已重派过 → `already_reassigned`；新工人 == 原工人 → `same_worker_reassign`；停止/预算耗尽 → 拒绝；成功标记 `Reassigned` 并返回原子任务。

## 工人签到

`Checkin(worker, now)`；`IsWorkerStale(worker, now, timeout)`：从未签到的工人不报失联（尚未就绪）；`now - lastSeen >= timeout`（5 分钟，含边界）即失联；新签到清除。

## 变异（隔离副本 12/14 被拒 + 2 条等价）

被拒：空白不折叠、分派允许重复、watch 不幂等、停止后仍接新活、跨主题记忆放行、人工重派接受同工人、允许重复重派、人工重派忽略停止、失联边界变严格、从未签到被报失联、失败清掉分派、spend 不同步旧剩余。

等价（不计入）：①去重「保留最后」改写对输入等价；②去掉账本耗尽检查仍被旧字段 `RemainingBudget==0` 挡住（两者同源同步，与原归档行为相同）。

## 边界（诚实清单）

**没有做**：真正的任务派发（无工人进程、无执行体）、`task02.resourcestore` 的落盘存储、watch 的实际事件投递、记忆的真实存取。本项只移植归档里不依赖执行体的纯判据，**TASK-02 仍为 partial**——真正的任务派发取决于待决项对照第四节。
