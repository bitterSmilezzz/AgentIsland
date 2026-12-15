# ops01.runtimelog：常驻 GUI 的 opt-in 文件日志（OPS-01）

> 实现：`go-core/runtimelog/runtimelog.go`；用例：`go-core/runtimelog/runtimelog_test.go`（5 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/runtime_log.rs

**文件日志是常驻 GUI 的 opt-in；无头启动永不开日志。** 未越过 GUI 启动边界前没有目的地；目的地一旦设定就不能被探测返回或存活更久的 worker 改掉（第一次 `EnableGUIIn` 生效，后来者忽略）。

## 判据（`Logger`）

- **默认 logger 什么都不做**：`Write` 不建文件、不追加、不截断、不写 stderr —— 连 metadata 检查都不做（不是「建了再删」）。`Destination()` 为空。
- **`EnableGUIIn(dir, isolated, pid)`**：`isolated` 时文件名 `agentisland-test-<pid>.log`，否则 `agentisland-tauri.log`；**仅第一次调用生效**。
- **`LogCapBytes = 2 MiB`**：写之前若文件**超过**上限（`size > cap`，等于 2048*1024 不截）→ 清空并先写一行说明 `[run] 上一份日志 <size> 字节，已按 2097152 字节封顶清空`，再写新行。
- `TruncateLogIfOversized(path)` 返回之前大小（未超/缺失 → nil）。
- `isolated` 实例在自身生命周期里只写自己的文件，不碰用户的日志。
- 未启用时 worker 线程写日志也不启用（无「probe 自带抑制开关」）。

## 变异（隔离副本 8/8 被拒）

默认写改成落到相对路径文件（用例补断言 cwd 不出现该文件后拒）、enableGUI 不设目的地、第二次 enable 覆盖、isolated 名丢、cap 边界 `<=`→`<`、truncate 总返 nil、截断后不重开追加、通知行丢。

## 边界（诚实清单）

**没有做**：把 logger 接进 Go 桌面启动边界（无头分支让出后、GUI 设置加载前调用 `EnableGUI`）、macOS 原生窗口。本项只移植归档的纯日志判据。
