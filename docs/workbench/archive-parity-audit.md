# 归档 Rust → Go 对拍（逐模块对照，进行中）

> 2026-12-15 起。对应 ADR 0046 提到的「需要维护一份 Rust → Go 行为对拍表」——此前没有这份表。
> 归档分支：`archive/rust-final-2026-11-29`，模块在 `app/src-tauri/src/*.rs`。

## 方法

1. 列出归档 `app/src-tauri/src` 全部非测试模块（去 `_tests`、`tests`、`testutil`、`main`）：**165 个**。
2. 粗筛：模块名（或去下划线后的连写）是否出现在 Go 源码（`go-core/**/*.go` + `go-desktop/**/*.go`）。
   - 名字命中：89 个。
   - 名字未命中：76 个。
3. 对 76 个再取各自 `pub fn|enum|struct|const` 标识符，去 Go 源码找同名标识符：
   - 完全无标识符命中的：**37 个**（`atomicfile`, `claude_hook_config`, `claude_plan_capture`, `claude_plan_receiver`,
     `claude_plan_runtime`, `gateway_auth_probe`, `gateway_usage`, `headless`, `ledger_guard`,
     `managed_run_authorization_store`, `managed_run_policy_anchor`, `managed_run_recovery`,
     `managed_run_report`, `notify_ledger`, `notify_ledger_probe`, `persistence_file`,
     `private_text`, `project_deps`, `remote_delivery_probe`, `runtime_log`（已补）, `schedule_actions`,
     `schedule_daemon`, `schedule_executor`, `schedule_probe`, `schedule_runner`, `schedule_view`,
     `skill_files`, `skills_picker`, `task_board_drag_store`, `task_schedule_runtime`,
     `task_scheduler_driver`, `task_service`, `task_store`, `window_visibility`（已补）,
     `worktree_origin`, `worktree_session`, `worktree_summary`（已补）、`worktree_origin`（已补））
4. **这个 37 不是「没移植」的结论**：改名、合并进别的包、或 Go 侧换了形状的都会漏判。逐项抽样核实。

## 抽样核实（都有 Go 对应）

| 归档模块 | Go 对应 |
| --- | --- |
| `gateway_conditions.rs` / `gateway_fallback.rs` | `go-core/gateway/conditions.go` / `fallback.go` |
| `schedule_*` | `go-core/schedule` |
| `notify_ledger` | `go-core/events` 的持久化（`persist_file_unix.go` 等） |
| `private_text.rs` | `go-core/prompts` 的 `KnownPrivate`（`skillspackage/files.go` 也在用） |
| `artifact_limits.rs` | `go-desktop/internal/uiassets` 的 64KB/256KB 预览/下载限额用例（`ui_test.go`） |
| `gateway_usage.rs` | `go-core/gateway/convert/stream_usage.go` 的 usage/reasoning 映射 |

## 本轮新确认未移植、并已补的 9 个（都是先确认 Go 无等价才动手）

| 归档模块 | 移植 | 检查项 | 提交 |
| --- | --- | --- | --- |
| `deeplink.rs` | `go-core/deeplink` | `sup05.deeplinkparse` | `2fc466b6` |
| `device_pairing.rs` | `go-core/devicepairing` | `task12.devicepairing` | `b1ae566d` |
| `review_quality.rs` | `go-core/reviewquality` | `task06.reviewquality` | `0453215f` |
| `text_guard.rs` | `go-core/textguard` | `sec01.textguard` | `f607c0af` |
| `skill_package_guard.rs` | `go-core/skillpackageguard` | `task10.skillsguard` | `59940aa6` |
| `worktree_summary.rs` | `go-core/worktreesummary` | `task07.worktreesummary` | `1ad62951` |
| `worktree_origin.rs` | `go-core/worktreeorigin` | `task07.worktreeorigin` | `227cadb4` |
| `window_visibility.rs` | `go-core/windowvisibility` | `sup05.windowvisibility` | `4151e9e8` |
| `runtime_log.rs` | `go-core/runtimelog` | `ops01.runtimelog` | `00d91327` |

## 复跑粗筛

```python
# 模块名匹配（上面第 2 步）
archive = subprocess.run(['git','ls-tree','-r','--name-only','archive/rust-final-2026-11-29'], ...)
mods = [...]
gotext = ''.join(p.read_text(errors='ignore') for p in go_files)
missing = [m for m in mods if m not in gotext and m.replace('_','') not in gotext.replace('_','')]
```

## 待办

- 37 个候选剩下的未逐项核实（本表只列了抽样已确认有对应的）
- 没有权威的逐模块 1:1 映射文档；本表是起点不是结论
