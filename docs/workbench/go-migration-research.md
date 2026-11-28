# Go 迁移调研

配套：[Rust 弊端复盘](../agent/rust-stack-retrospective.md)、[ADR 0046](../adr/0046-go-rewrite-migration.md)。

## 一、已核实的事实（带来源）

| 事实 | 来源（抓取于 2026-11-19） |
| --- | --- |
| **Wails v3.0.0 已是 Stable**；v3.0.0 之后按周发布，介于其间有每日预览版 | <https://v3.wails.io/status/> |
| Wails 所有目标**要求 Go 1.26 或更高**才能开发 | 同上 |
| Android/iOS 仍属实验性，**不在稳定桌面契约内** | 同上 |
| Go 1.26 重写了 `go fix`，内置大量 modernizer，可一键把代码升级到新惯用法 | <https://go.dev/doc/go1.26> |
| GoReleaser 有官方 macOS notarize 文档（签名 + 公证流程成熟） | <https://docs.goreleaser.pages.dev/customization/sign/notarize/> |
| 本机使用 Go 1.27.4 和 Wails v3.1.0 | [安装与运行记录](go-migration-spike.md) |

## 二、候选桌面外壳对比

| 方案 | 复用现有 HTML/JS UI | macOS 原生能力 | 风险 |
| --- | --- | --- | --- |
| **Wails v3（推荐先做 spike）** | **直接复用**（前端就是静态资源，`embed` 进二进制） | 系统 WebKit；托盘/对话框/窗口有官方 API | 依赖 Go 1.26；vibrancy/置顶等需逐个核实 |
| Fyne | 需重写 UI（自绘控件） | 纯 Go，无 WebView | 现有 38 个 JS 页面全部作废，迁移量最大 |
| Gio | 需重写 UI | 纯 Go，低层 | 生态小，控件要自己搭 |
| 纯 Go 守护进程 + 保留 Tauri 外壳 | 复用 | 继续依赖 Rust | 没解决 Rust 侧成本，只迁一半 |

结论：**优先 Wails v3**。桌面外壳可保留现有 Web UI 的页面与样式，调用桥和原生窗口事件需要实测接线。

## 三、必须先核实的能力缺口（本仓真实依赖）

下表列出 AgentIsland 的桌面能力及已找到的 Wails 接入点。

| 现状（Tauri） | 用途 | Go/Wails 侧 | 状态 |
| --- | --- | --- | --- |
| `tray-icon` + `macos-private-api` | 菜单栏常驻 + 透明/毛玻璃窗口 | Wails 托盘 API 与 `MacWindow.Backdrop` | 原型窗口可见，托盘交互与视觉效果待验 |
| `global-shortcut` | 全局快捷键 | `app.GlobalShortcut` | macOS 系统注册和注销已实测，按键回调待验 |
| `deep-link` | 深链唤起 | URL Scheme 与 `ApplicationLaunchedWithUrl` 事件 | 首次启动和二次投递待验 |
| `single-instance` | 只允许一个实例 | `application.Options.SingleInstance` | 第二实例转发待验 |
| `autostart` | 开机自启 | `app.Autostart` | 登录项变更与登录后启动待验 |
| `dialog` | 选择目录等 | `app.Dialog` | 管理器已初始化，打开目录和取消待验 |
| `updater` | 应用内更新 | `app.Updater` | 发布清单、签名拒绝、替换重启与旧版升级待验 |

[原型实测](go-migration-spike.md)记录了当前证据与覆盖范围。

## 四、后端映射（这部分几乎一比一）

| Rust 现状 | Go 方案 |
| --- | --- |
| `task_schedule.rs`（纯判据） | 纯函数包 `internal/schedule`，表驱动测试 |
| `task_schedule_runtime.rs`（空隙/回拨） | 同结构；时间用 `time.Time`，DST 用 `time.LoadLocation` |
| `task_store.rs`（原子写 + 校验读回） | 读路径使用 `encoding/json`。写路径需验证平台原子替换、持久化和读回校验 |
| `task_service.rs` + 文件锁 | `gofrs/flock` 或 `syscall.Flock` |
| `schedule_daemon.rs`（常驻 + 唤醒通道） | goroutine + `chan struct{}`（比 Rust 的 `mpsc` 更直接） |
| CLI 探针（`--schedule-snapshot`） | 同一二进制子命令；`flag` 或 `cobra` |
| 静态 Web UI（38 个 JS） | `embed.FS` 打进二进制，零外部资源目录 |

[首段对拍](go-schedule-snapshot-parity.md)已验证 v1 存储读取和快照输出。写入兼容性待迁移。

## 五、「用 AI 开发得快」的具体做法（Go 侧）

1. **单模块 + 少依赖**：标准库优先（`net/http`、`encoding/json`、`time`、`os`）。每加一个第三方库都要写一句理由。
2. **强约束格式化**：`gofmt` 无配置、无争议——这直接消灭了 Rust 那类「rustfmt 递归重排 89 个文件」的问题。
3. **表驱动测试 + golden 文件**：排期计算、快照 JSON 全部用 golden 对拍，迁移时同一批 fixture 直接复用。
4. **`go vet` + `staticcheck` + `go test -race`** 为候选门禁，按已有回归场景验证覆盖与运行成本。
5. **`go fix`（1.26 重写版）** 做批量现代化，AI 改完代码可以一键对齐惯用法。
6. **单二进制 + `embed`**：嵌入静态资源后，保留启动与实际页面加载测试。
7. **接口小、包小、按功能垂直切**：AI 每次只需读一个包就能改完，不用在 118k 行的 crate 里跳。
8. **错误处理显式**：`if err != nil` 直白，避免 Rust 里 `?` 与自定义 error 转换的隐式跳跃。

## 六、发布链路（Go 版）

- 构建：`GOOS=darwin GOARCH=arm64` 与 `amd64` 各出一份，`lipo` 合成 universal；或直接只发 arm64（需用户确认）。
- 签名/公证：`codesign` + `notarytool`，GoReleaser 有现成配置。
- 更新：优先验证 Wails v3.1.0 内置 updater 能否承接现有签名与升级边界。旧版 Tauri 客户端的过渡发布需要独立验收。
- 分级门禁：把「必须真 GUI 验收」与「可标记未验」分开写进脚本，避免重现「一条 die 卡住全部发版」。

## 七、选型与验证

采用 Wails v3.1.0 作为桌面迁移候选，核心逻辑放在无 GUI 依赖的 Go 模块。当前原型在 macOS arm64 运行。发布架构以现有支持范围为基线，待签名、兼容性和更新试验提供数据后确定。

核心迭代用小包的构建和测试作快速反馈。每次提交一段可独立验证的行为，先让真实入口读取同一组合成夹具，再比较字节和退出码。桌面改动单独跑原生行为验证。[首段验证](go-schedule-snapshot-parity.md) · [桌面原型](go-migration-spike.md)
