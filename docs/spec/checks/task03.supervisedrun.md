# task03.supervisedrun：进程、阶段与运行租约的同步

> 实现：`go-core/managedrun/supervised.go`（2026-12-15 移植自归档分支的 `managed_run_supervise.rs`）。
> 用例：`go-core/managedrun/supervised_test.go`，24 条。
> 隔离副本变异：10/10 被具体断言拒绝。

## 这一层要守住什么

启动编排（`task03.launch`）解决的是「先授权还是先 spawn」；这一层解决的是 spawn 之后：
真实进程迟早会退出、卡住或被取消，而阶段机与租约是两个独立的内存状态，它们必须一起动。

三条不变量：

1. **没有计划确认就不许起进程。** 阶段判据是 spawn 的前置条件，不是事后检查。
2. **进程死了，阶段不能停在执行中。** 否则调度器会等一个永远不会来的结果；pid 也必须从租约里消失，
   否则重启回收会拿一个死 pid 当活运行。
3. **取消要同时落到阶段与进程。** 先记阶段和租约，再停进程：反过来的话，进程在两步之间退出，
   运行就永远停在执行中。

## 入口：四步，每一步失败都回收已起的进程

`StartSupervisedRun` 的顺序是判据的一部分：

| 步骤 | 失败时 | 已起的进程 | 归类 |
| :--- | :--- | :--- | :--- |
| 1. 阶段前置（Confirming / PlanReady / PlanConfirmed） | 返回拒绝 | 没有 | `StartRefusedByLifecycle` |
| 2. `LaunchRun`（授权→spawn→握手） | 传播 launch 拒绝 | 由 `LaunchRun` 回收 | `StartRefusedByLaunch` |
| 3. `Transition(Executing)` | `Abort` 后返回 | **有**，必须回收 | `StartRefusedByTransition` |
| 4. `OpenLease` | `Abort` 后返回 | **有**，必须回收 | `StartRefusedByLease` |

四步都过才返回可用的 `SupervisedRun`：此时阶段是 Executing、租约里的 pid 是验证过的进程 pid、
会话还在。第 3、4 步的失败都发生在进程已起之后，所以两者都不满足「spawn 之前就拒绝了」。

## 运行中：每个动作只碰自己那一半

- `ObserveExit()`：`TryWait` 说还在跑就什么都不动；已退出则清会话、**仅在非终态时** `ApplyExit`、
  再同步租约（阶段跟随、pid 清空）。重复调用返回 `SuperviseNoProcess`，不假装又观测了一次。
- `ReadAndAcceptReport(timeout)`：`ReadLine` 的错误是运输失败（`SuperviseTransport`），协议行的拒绝是
  整行拒绝（`SuperviseRefused`），两者不合并；陈旧 claim 在读阶段之前就被拒绝，终态无从掩盖它。
  接受后租约跟着阶段走。
- `Heartbeat(nowMs)`：只推进租约时刻。阶段与 pid 由**改状态的那一步**同步，心跳不负责猜。
  时钟回拨时 `Renew` 不推进时刻但计数 +1——停跳会宣布一个活运行死了。
- `CancelByUser()`：先 `ApplyCancel` 与租约置 closed，再 `Abort`，最后清会话；进程已经没了时返回
  `SuperviseNoProcess`，但阶段与租约仍然记成取消。
- `IsInconsistent()`：只有「有进程且处于 Executing」或「无进程且不处于 Executing」是一致；
  任何一半单独更新都会被这个判据看见。

## 与归档实现的两处偏离（都是修谎报）

1. **`StartRefusedByTransition` 单独成类。** 归档的 `StartRefusal` 把阶段在 spawn 后的拒绝也归到
   `Lifecycle`，而 `refused_before_spawn()` 对 `Lifecycle` 返回真——进程实际上已经被起过并回收了。
   Go 侧把这种情况分成 `Transition`，`RefusedBeforeSpawn()` 对它返回假；用例
   `TestStartSupervisedRunReclaimsTheProcessWhenTheStageRefusesToAdvance` 同时断言
   `starts=1 / stops=1` 与「不是 spawn 前拒绝」。可达路径不是伪造的：`Planner == Executor` 时前置检查全过，
   `Transition(Executing)` 返回 `SameRole`。
2. **已结束的运行保留自己记录的原因。** 归档的 `observe_exit` 无条件写 termination；如果 runner 已经用
   `RESULT ... failed <原因>` 结束了运行，晚到的退出码会把它覆盖成「exit status 1」。Go 侧只在非终态时
   `ApplyExit`，用例 `TestObserveExitKeepsTheReportedFailureReason` 钉住「disk full」不被覆盖。

## 用例分组（24 条）

- 入口（6）：计划未确认不起进程；不在 Confirming 不起进程；launch 拒绝原样传播；成功时进程/阶段/租约三件套
  一致；Transition 拒绝回收；租约策略非法回收。
- 退出观测（7）：运行中不动；干净退出→Reviewing；非零退出→Failed 且记状态码；信号死亡→Failed；
  终态保留报告原因；重复观测拒；运输失败带 cause。
- 心跳（3）：时刻与计数推进；时钟回拨仍计数；退出后租约跟随阶段。
- 取消（2）：停进程且阶段/租约/会话都清；进程已消失时仍记取消并返回 `NoProcess`。
- 一致性（1）：四种组合里两种一致、两种不一致。
- 汇报（5）：接受后阶段与租约同动；畸形行整行拒绝且阶段不动；陈旧 claim 优先于终态；运输失败带 cause；
  无进程拒读。

## 变异（隔离副本，10/10 被拒）

| 变异 | 被哪条断言拒绝 |
| :--- | :--- |
| 阶段前置挪到 spawn 之后 | `no process may be started before the plan is confirmed` |
| Transition 失败不 Abort | `the started process must be reclaimed`（starts=1 stops=0） |
| 观测退出后不同步租约 | `the lease must stop naming a pid` |
| 观测退出后不推进阶段 | `a clean exit must move the run to reviewing` |
| 取消不停进程 | `the process must be stopped exactly once` |
| Transition 拒绝归为 Lifecycle | `a stage that refuses executing must be reported as a transition refusal` |
| 汇报拒绝被吞掉 | `want a *SuperviseError` |
| 退出码覆盖报告原因 | `an exit status must not overwrite the reported reason` |
| Transition 拒绝声称发生在 spawn 前 | `a transition refusal happens after the process exists` |
| 租约打开失败不 Abort | `the started process must be reclaimed` |

## 边界

这一层证明的是**顺序与同步判据**，不是「受管理运行今天可用」。`RunnerLauncher` 仍是接口：
`Start / Ticket / Echo / PID / Stop` 加上本层新增的 `TryWait / ReadLine`。真正的 spawn、管道收发、
握手时限、`SIGTERM→宽限→SIGKILL` 与运行记录都没有实现，全仓也没有 `os.StartProcess` / `syscall.Exec`
（`exec.Command` 真实调用 5 处，见 `docs/spec/checks/automation.undonecoverage.md`）。
执行体形态定案见 `docs/spec/待决项对照.md` 第四节；定案后需要写的是这个接口的一个实现，
本层的用例与顺序不需要改。

测试侧另记一笔：`superviseCode` 辅助函数必须显式拒绝 `nil *SuperviseError`（装进 `error` 接口后不为 nil），
否则「拒绝被吞掉」的变异会让用例 panic 而不是给出具名失败——变异扫描第一次就是这样暴露的。
