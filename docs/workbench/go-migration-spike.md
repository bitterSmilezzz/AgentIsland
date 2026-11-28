# Wails v3.1.0 桌面原型

本机使用 Go 1.27.4 darwin/arm64、Wails CLI v3.1.0 和 go-task 3.54.0。Go 安装包的 SHA-256 与官方清单一致。原型在本地忽略目录运行，使用合成窗口与独立快捷键。[Go 官方下载](https://go.dev/dl/) · [Wails v3.1.0](https://github.com/wailsapp/wails/tree/v3.1.0)

| 能力 | 观测结果 |
| --- | --- |
| 窗口 | macOS arm64 启动后原生可见性接口返回 true，随后正常退出。置顶、无边框、半透明参数已传入，层级、外观和多屏行为待验。 |
| 全局快捷键 | 启动完成后注册成功，查询到注册项并成功注销。按键触发回调待验。 |
| 托盘、目录对话框 | 原型调用托盘创建接口，目录对话框管理器已初始化。菜单栏交互与实际选目录待验。 |
| 单实例、自启、深链 | 源码提供 Options.SingleInstance、App.Autostart 和 ApplicationLaunchedWithUrl。转发、登录后启动与 URL 投递待验。 |
| 应用内更新 | 原型确认 App.Updater 已初始化。上游实现支持固定公钥验签和 macOS 应用包替换。需验证签名、错签、降级以及旧版 Tauri 到新桌面包的升级。 |

[快捷键源码](https://github.com/wailsapp/wails/blob/v3.1.0/v3/pkg/application/global_shortcut_manager.go) · [更新器配置](https://github.com/wailsapp/wails/blob/v3.1.0/v3/pkg/updater/config.go)

原型二进制约 9.3 MiB。一次直接构建用时 10.57 秒，包含当次构建标签与缓存状态。同标签增量耗时和整应用资源占用需要另测。直接构建出现 macOS deployment target 不一致的链接警告，最低系统支持范围需要在正式打包与目标系统中验证。

[框架调研](go-migration-research.md) · [Go 核心第一段](go-schedule-snapshot-parity.md)
