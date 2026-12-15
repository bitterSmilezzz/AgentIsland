# task07.worktreesummary：分支改动摘要（TASK-07）

> 实现：`go-core/worktreesummary/worktreesummary.go`；用例：`go-core/worktreesummary/worktreesummary_test.go`（9 条，用真实临时 git 仓库）
> 来源：archive/rust-final-2026-11-29:app/src-tauri/src/worktree_summary.rs

「把分支送出去之后，审阅者要看的改动摘要」。三个容易做错的点被钉住：

1. **不悄悄截断**：超限时**拒绝**并说清（`summary_too_large` / `summary_too_many_commits`），而不是产出看起来完整的残摘要。
2. **二进制不当文本算**：numstat 的 `-` 单独计为 `Binary: true` 并累计 `BinaryFiles`，`Added/Removed` 置 0——它不是「没改」。
3. **顺序稳定**：`orderFiles` 按路径排序，同一分支两次摘要一致。

## 判据（`Summarize(repo, base, head, limits)`）

- 先验 ref：`gitworktree.RefIsSafe` 任一为假 → `summary_unsafe_ref`（`main..HEAD`、`HEAD...main` 不进 git）。
- `merge-base --is-ancestor base head` 失败 → `summary_base_not_ancestor`。
- `rev-list --no-merges base..head`：空 → `summary_no_changes`；超过 `MaxCommits` → `summary_too_many_commits`。
- `diff --numstat base head`：解析每行 added/removed/path；解析失败 → `summary_git_failed`。
- 数完再判上限：`len(files) > MaxFiles` 或 added+removed > `MaxTotalLines` → `summary_too_large`。
- 默认 `DefaultLimits()`：200 文件 / 100 提交 / 20000 行。

## 变异（隔离副本 11/11 被拒）

ref 检查去掉（or→and）、只查 base、祖先检查删、空范围检查删、提交上限删、二进制检测删、二进制计数不增、排序比较器置恒假、超限检查删、只查行数上限、只查文件数上限。排序删只有直接变异 `orderFiles` 才会红（git numstat 本身已按路径有序），所以用例直接喂乱序输入；行数上限断言也是补上后才杀死。

## 边界（诚实清单）

**没有做**：真正创建 PR / Git 服务 / 自托管仓库（TASK-07 的待做项，需外部服务与凭据）、把摘要接进产品 UI。本项只移植归档里读本地 git 的纯判据。
