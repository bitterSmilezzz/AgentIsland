# sup05.deeplinkparse：agentisland:// 深链解析（Go 移植）

> 实现：`go-core/deeplink/deeplink.go`；用例：`go-core/deeplink/deeplink_test.go`（10 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/deeplink.rs 的纯解析部分

**只解析、不执行**：动作（开窗、切页）属界面层。此前 JS 侧已有 `sup05.deeplink` 等三检查覆盖界面行为，但 Go 的 `agentisland://` 解析器没有移植（Go 桌面壳也没声明 URL scheme）——本项补的是纯解析判据。

## 判据

- **动作表**：`toggle` / `expand` / `collapse` / `analytics` / `toolbox` / `workbench` / `workbench-hide` / `clean` / `export` / `agent?id=` / `settings[?tab=]` / `notify?agent=&type=`；**认不出的动词返回 false，不猜**（如 `toggles`、别的协议）。
- **协议名大小写不敏感**，但 `?id=` 等查询值**保持原样**；host 段小写化；`agentisland:///toggle` 双斜杠也接受。
- **`agent` 必须带非空 id**（空、纯空白都拒）。
- **`notify` 的 agent 必须解析到已知档案**（`ResolveNotify`；大小写不敏感匹配并返回存储的规范 id）；`..%2Fwhatever`、空 agent、缺少 agent 一律拒绝。`type` 缺省为 `attention`，`settings` 的 `tab` 缺省为 `general`。
- **百分号解码在解析层做**：`a%26b` → `a&b`；**认不出的转义保留原样**（`100%`、`%zz`、`%2` 不得被吞掉）。
- `RevealsWindow()`：settings / notify / workbench-hide 不叫窗，其余要。

## 变异（隔离副本 11/11 被拒）

协议大小写敏感、host 不小写、id 不 trim、未知动词猜成 toggle、值不 percent 解码、非法转义被吞、未知 agent 放行、settings 也叫窗、settings 默认 tab 丢、notify 默认 type 丢、双斜杠不容忍。其中 `notify 默认 type` 首轮存活（用例未断言缺省），补断言后拒。

## 边界（诚实清单）

**没有做**：`agentisland://` URL scheme 的 macOS 注册（Info.plist / CFBundleURLTypes）、动作的实际执行（开窗/切页）。本项仅移植纯解析判据；Go 桌面壳的 scheme 声明仍是缺口（归档 Info.plist 有 CFBundleURLTypes）。
