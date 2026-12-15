# task03.processlauncher：真实子进程的启动、握手与停止

> 实现：`process_launcher.go` + `process_launcher_unix.go` / `process_launcher_other.go`
> 用例：`process_launcher_test.go` 8 条 + `process_launcher_stop_unix_test.go` 4 条
> testdata：`echorunner` / `sleeprunner` / `exitonerunner` / `termonerunner` / `ignorerunner`

## 停止顺序（SIGTERM → 宽限 → SIGKILL）

四条真进程用例钉住 `StopGracefully`，每条都断言**进程真的没了**（`TryWait` 已收割），
而不是只信返回值：

| 用例 | 断言 |
| :--- | :--- |
| `…LetsAWellBehavedRunnerExit` | 收到 SIGTERM 就退出的 runner：`Forced=false`、`Code=0` |
| `…EscalatesWhenTheRunnerIgnoresTerm` | 忽略 SIGTERM 的 runner：等满宽限后强杀，`Forced=true`，且实际耗时 ≥ 宽限 |
| `…AppliesTheDefaultWhenGraceIsZero` | 宽限 0 表示默认窗口而非立刻杀：合作的 runner 仍 `Forced=false` |
| `…AfterTheRunnerExitedIsNotForced` | 已退出再停不报错、不强制，退出码保留 |

`termonerunner` / `ignorerunner` 先打印 `ready` 再等信号，用例读完这一行才发停止请求：
没有这个同步点，SIGTERM 会落在 handler 安装之前，走默认动作被杀死，于是「优雅退出」的用例
会因为错误的原因通过。

## 变异（隔离副本 5/5 被拒）

| 变异 | 被拒用例 |
| :--- | :--- |
| 把 SIGTERM 请求换成直接 kill | `…LetsAWellBehavedRunnerExit` |
| 等到退出却报 `Forced=true` | `…LetsAWellBehavedRunnerExit` |
| 宽限 0 不再取默认值 | `…AppliesTheDefaultWhenGraceIsZero` |
| 强杀后报 `Forced=false` | `…EscalatesWhenTheRunnerIgnoresTerm` |
| 跳过宽限循环 | `…EscalatesWhenTheRunnerIgnoresTerm`（耗时断言） |

另有握手与 TryWait 的 4 条变异见上一版记录（`HandshakeTimeoutReclaimsTheChild` 等）。

## 边界

daemon 仍用 `NoExecutor`；待决项第四节产品拍板前不把用户命令接入 UI。
Windows 没有 `requestGracefulStop` 的等价实现（`process_launcher_other.go` 返回 nil），
停止顺序的用例带 `unix` 构建标签，Windows 上不声明该行为。
