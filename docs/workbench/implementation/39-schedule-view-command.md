# 调度只读视图与 Tauri 命令

`schedule_view.rs` + `schedule_snapshot` 命令。这是 TASK-08 第一次出现**产品入口**（命令），但仍只是只读观测，不是可用的产品功能。

## 为什么两边共用一份渲染

探针（给人看）与命令（给界面用）如果各写一遍 JSON，迟早会漂：字段名改一处、另一处忘了改，而两边的使用者不同，漂了不一定有人发现。
所以 `schedule_view::render` 是唯一的渲染实现

## 只读的三层含义

1. 用 `ScheduleService::open`，它**不落盘**（只有 `tick` 才会写）。
2. 命令里**不**调 tick，不启动任何定时器。
3. 读不懂时返回错误字符串：不修、不覆盖、不当空表。

## 命令不接受前端传路径

```rust
#[tauri::command]
fn schedule_snapshot() -> Result<serde_json::Value, String>
```

路径由 Rust 侧解析到 `<data_dir>/AgentIsland/schedules.json`（与设置同目录约定）。
如果让前端传路径，这条命令就等于「读任意文件」——那是把一个观测接口开成文件系统后门。

## 验证

`cargo test --locked --manifest-path app/src-tauri/Cargo.toml schedule_` → **23 passed**（探针 7 + 视图 4 + 服务 10 + 判据若干）。
变异：把坏 store 当空表 → 损坏用例当场失败。

## 诚实边界

- **命令外壳本身没有单元用例**。它只做一次路径拼接 + 一次渲染调用；真要用例覆盖它，就得读用户真实目录，那违反「探针/命令不碰用户真实状态」。已在 registry 的 source 里写明。
- **前端还没有调用这条命令**。命令注册进了 `generate_handler!`，但界面没有入口——这一条留给下一片。
- 仍缺 LaunchAgent 形态与端到端验收。
