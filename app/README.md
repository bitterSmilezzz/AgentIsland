# AgentIsland — 静态 Web UI

三个窗口形态（灵动岛、侧边栏、工作台）共用的界面与主题。界面本身是**纯静态资源**：不打包框架、不在构建期编译，由后端在本地 HTTP 桥接上直接提供，Rust/Tauri 版与 Go 版共用同一份代码。

主发布包是 `dist/AgentIsland.app` 和 CLI `dist/agentisland`（Rust 版，已归档到分支 `archive/rust-final-2026-11-29`）；main 现在只维护 Go 实现，见 [ADR 0046](../docs/adr/0046-go-rewrite-migration.md) 与 [ADR 0016](../docs/adr/0016-rust-only-main.md) 的归档规则。

## 运行

Go 桌面外壳把本目录内嵌进二进制并在本机 HTTP 上提供：

```sh
go -C go-desktop build -o ../dist/agentisland ./cmd/agentisland
../dist/agentisland --shell=workbench
```

启动参数：`--demo` 演示数据、`--expand` 展开灵动岛、`--boot-route=<页面>` 直达内容；`--shell=sidebar` / `--shell=workbench` 选择桌面形态。

## 前端目录

- `ui/index.html`：首次绘制前设置形态类。
- `ui/css/tokens.css`：三种形态共用的深浅主题变量。
- `ui/css/island.css`：灵动岛几何与内容。
- `ui/css/sidebar.css`：侧栏导航与布局。
- `ui/css/panels.css`：侧栏与工作台共用的档位、待办与表单控件。
- `ui/css/workbench.css`：工作台导航、概览与独立内容页的响应式布局。
- `ui/js/views.js`：页面内容及交互；`main.js`：状态、启动与采样订阅。
- `ui/js/tauri.js`：命令调用适配层；界面只认 `invoke(command, args)` 这一个入口。

## 命令接线（重要）

界面调用的每个命令都必须在后端桥接的分发表里，否则界面会**静默降级**：命令没注册时调用会被 `.catch(() => …)` 吞掉，界面少一块功能却没有任何报错。这条不变量由 `scripts/test-notify-latency-ui.mjs` 等浏览器回归守着，命令表由 `scripts/lib/go-commands.mjs` 从 Go 桥接源码里扫出来。

## 平台边界

Windows 整体应用仍有 POSIX 进程、主机名、文件权限及条件编译缺口，不能把构建工具安装说明当作可用保证。Linux 打包与真机交互尚未验证。跨屏与混合 DPI 需要各平台真实设备验收。系统钥匙串实现限 macOS，其他平台返回不支持；远程通知的锁屏与显示器睡眠在场信号尚未接入。
