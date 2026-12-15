# task10.skillsguard：技能包完整性与复制安全判据（TASK-10 第二片）

> 实现：`go-core/skillpackageguard/skillpackageguard.go`；用例：`go-core/skillpackageguard/skillpackageguard_test.go`（5 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/skill_package_guard.rs

Go 的 `task10.mcp` 覆盖了 Instructions 与 Skills 包的读取/预览/应用；本项补的是归档里**跨设备复制的语义**（纯判据，不碰文件系统）：包从一个机器拷到另一个机器时哪些属性必须保持、哪些必须重新审视。

## 判据

### `ValidatePackage(p)`
- 空包 → `empty_package`；缺 `SKILL.md` → `missing_entry`（缺它就不是技能包，是散落的资源目录）。
- 节点路径越界 → `path_escapes`（见下）。
- **正文与资源不得带执行位** → `unexpected_executable`（.md/.txt/.json/.yaml/.yml，大小写不敏感）。
- 检查顺序：空包 → 缺入口 → 逐节点（按路径排序，稳定）。

### `EscapesRoot(path)`
空路径、以 `/` 开头、含 `:`、任何一段是 `..` → true（`a/../b` 归一后仍在根内也一律拒绝：归一规则跨实现不一致更危险）。

### `ValidateCopy(PackageCopy{Source, Target})`
- 源节点在目标端存在时：`Executable` 从真变假 → `executable_lost`；`Origin` 不一致 → `origin_mismatch`。
- 目标端缺节点**不**在本判据范围（`continue`），由复制流程负责。

## 变异（隔离副本 13/13 被拒）

空包检查删、缺入口删、路径越界删、意外执行位删、`/` 前缀删、`:` 删、`..` 段删、空路径不拒、执行位丢失删、来源不一致删、小写化删、.md 后缀删、缺目标节点改成拒绝。

## 边界（诚实清单）

**没有做**：文件系统读写、复制流程本身、与 Go `skillspackage` 的接线。本项仅移植归档纯判据；TASK-10 仍 partial（跨设备记忆同步是唯一真正待做项）。
