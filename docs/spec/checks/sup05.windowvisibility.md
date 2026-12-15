# sup05.windowvisibility：窗口可见性核实（SUP-05）

> 实现：`go-core/windowvisibility/windowvisibility.go`；用例：`go-core/windowvisibility/windowvisibility_test.go`（3 条）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/window_visibility.rs

**可见性是核实保留的 AX 对象身份的佐证；标题从不参与。** 给定进程 id 与期望矩形，回答「可见窗口里哪一个才是同一个窗口」——**核实不了就拒绝，不猜**。

## 判据（`MatchID(pid, rect, axMember, sameAXGeometry, visible) (uint32, error)`）

- `axMember == false` → `ErrNotMember`（窗口已关闭或不属于当前工具）。
- `sameAXGeometry != 1` → `ErrAmbiguousAX`（重叠窗口无法唯一核实，先错开）。
- 在 `visible` 里找 `Owner == pid` 且矩形匹配（四点差 |Δ| ≤ 1.0，**NaN/Inf 不匹配**）的窗口：0 个 → `ErrNotVisible`；多于 1 个 → `ErrAmbiguousVisible`；唯一 → 返回该 id。
- 矩形容差 1 点（与 Rust `window_layout_execution::matches` 一致）。

## 变异（隔离副本 9/9 被拒）

成员检查删、AX 几何检查删、owner 忽略、容差放宽到 2、NaN 守卫删、不可见检查删、歧义检查删、hits 不计数、found 不记录。

## 边界（诚实清单）

**没有做**：真正枚举 macOS 窗口 / AX 对象、与窗口布局执行的接线。本项只移植归档的纯判据；SUP-05 仍 partial（原生 VM 验收受 BUG-020 阻塞）。
