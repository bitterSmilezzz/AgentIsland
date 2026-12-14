# task03.processlauncher：真实子进程的启动、握手与停止

> 实现：`process_launcher.go` + `process_launcher_unix.go` / `process_launcher_other.go`
> 用例：`process_launcher_test.go` 8 条；testdata：`echorunner` / `sleeprunner` / `exitonerunner`

## 变异（隔离副本 4/4 被拒）

| 变异 | 断言 |
| :--- | :--- |
| 握手超时不 Kill | `HandshakeTimeoutReclaimsTheChild` |
| TryWait 返回 exitErr | `TryWaitReturnsNonZeroExitWithoutError` |
| 空可执行路径仍接受 | `NewProcessLauncherRejectsAnEmptyExecutable` |
| stopNow 不等待回收 | 停止/超时相关用例失败 |

## 边界

daemon 仍用 `NoExecutor`；待决项第四节产品拍板前不把用户命令接入 UI。
