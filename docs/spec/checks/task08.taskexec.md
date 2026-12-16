# task08.taskexec：定时任务的通用进程执行体（TASK-08，待决项第四节选 B）

> 实现：`go-core/taskexec/`（contract + process + store + executor）；用例：`go-core/taskexec/taskexec_test.go`（15 条）
> 接线：`go-core/cmd/agentisland-core/daemon.go` 的 `--schedule-daemon --task-commands <path>`；不传该参数仍是 `schedule.NoExecutor`。
> 决定：2026-12-16 用户明确授权全权处理，按推荐**选 B（通用进程执行体）**。

## 为什么是 B

待决项对照第四节：定时运行时已完整移植，但执行体是 `schedule.NoExecutor{}`（到期任务记 `NotConfigured` 并 `Abandon`）。B 只需「任务配置里写一条命令 + 超时 + 输出上限」，不依赖任何 agent CLI 参数取证。代价是本机任意代码执行面，因此四件必须齐：**显式授权入口、逐次留痕、默认关闭、超时与输出上限**。

## 判据（`go-core/taskexec`）

- **`ParseCommand(argv, limits)`**：空/空白 argv[0] → `command_empty`；含 NUL → `command_contains_nul`；总长 > 4096 → `command_too_long`；超时 <100ms 或 >24h → `timeout_out_of_range`；输出上限 <0 或 >1MiB → `output_cap_out_of_range`；缺省填 `DefaultTimeoutMS=60s` / `DefaultOutputCapBytes=16KiB`。**不用 shell**：argv 直接执行，shell 元字符是字面量。
- **`ClassifyOutcome(startErr, timedOut, exitCode)`** → `succeeded` / `failed` / `timed_out` / `start_failed`；`Failed()` 为真的只有 `failed`、`timed_out`、`start_failed`（`not_configured` 不是失败）。
- **`TruncateOutput(raw, cap)`**：硬上限，不切 UTF-8 字符（4 字节切「中文字」→「中」），返回是否截断。
- **`Run(ctx, cmd)`**：真实子进程 + 超时；**超时先礼后兵：SIGTERM → 等 `GraceMS`（默认 5s）→ 仍活着就 SIGKILL**（`ctx` 取消同此路径）；超时 → `timed_out`；非零退出 → `failed` 带 exit code；启动失败 → `start_failed` 带 `StartErr`；stdout/stderr 合并捕获并**按字节封顶**。
- **命令表** `task-commands.json`（`LoadConfig`/`SaveConfig`，原子写）：**缺失 = 空表**（无任务跑）；**损坏或未知版本 = 报错**（不静默当空表）。
- **`Executor.Execute(taskID, spec)`**（实现 `schedule.Executor`）：无条目 → `NotConfigured`（不写审计）；配置损坏 → `Failed` + 审计 `start_error`；命令无效 → `Failed` + 审计；成功 → `Succeeded`；其余 → `Failed`；**每次尝试写一行 JSON 到 `task-exec-audit.jsonl`**（含 task_id/outcome/exit_code/timed_out/start_error/duration_ms/truncated/output/command）。
- **默认关闭**：daemon 只有传 `--task-commands <path>` 才用 `taskexec.NewExecutor`；否则仍是 `schedule.NoExecutor`。

## 变异（隔离副本 15/15 非等价被拒，1 等价）

空 argv 接受、NUL 接受、超时范围不查、缺省超时丢、输出上限不查、超时判成成功、失败不计失败、截断不截、截断切字符、进程结果恒成功（可编译变体）、启动错误静默成功、未配置任务仍跑、损坏配置静默 NotConfigured、成功报 Failed、缺文件当有表。**等价**：只删「写入器封顶」或只删「最终 TruncateOutput」任一处都不红——两处是纵深防御；**两处都删**后 `TestRunCapsOutputAtTheByteLimit` 红（实测 200000 字节 > 64）。审计不写（可编译变体 return）也被拒。

## 边界（诚实清单）

本片是**执行体契约与运行时**首片，按 B 的形态落地（含先礼后兵停止）。**尚未**接：运行记录入 `managedrun` 账本、用量入账、UI 中编辑命令表的入口（命令行参数 `--task-commands` 为当前唯一入口）。TASK-08 仍 partial。
