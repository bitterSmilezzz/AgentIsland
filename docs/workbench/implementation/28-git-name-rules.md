# Git 名字校验

TASK-07 的分支推送、PR 草稿和工作区会话共用 `git_names::branch_is_safe`；摘要端点使用 `ref_is_safe`，目录里的任务 ID 使用 `task_id_is_safe`。不同用途保留不同边界，同一种用途只定义一次。

## 当前契约

| 入口 | 接受的输入 | 拒绝的输入 |
| --- | --- | --- |
| `branch_is_safe` | ASCII 字母数字和 `- _ . / +`，最多 128 字节 | 选项前缀、空路径段、连续点、结尾点、点开头的路径段、以 `.lock` 结尾的路径段，以及保留名称 `HEAD` |
| `ref_is_safe` | 最多 200 字节的端点，包括 `HEAD~3`、`HEAD^`、`origin/main`、`v0.0.438^{}` | 空值、选项前缀、空白、控制字符和含 `..` 的范围表达式 |
| `task_id_is_safe` | ASCII 字母数字和 `- _`，最多 64 字节 | 路径分隔符、点、空白及其他字符 |

长度是产品限制，不是 Git 自身的长度上限。ref 校验只负责输入形状；端点是否存在、是否指向合适的 Git 对象，由调用方的 Git 命令继续核实。

分支中的 `+` 在三个入口都接受。先前推送侧允许 `+`、PR 草稿侧拒绝 `+`，会导致同一分支推得出去却造不出草稿。长度不同是用途不同；不能把 task ID 与一般 ref 的长度差异当成同一种输入的冲突。

## Git 语法边界

Git 禁止任何路径段以点开头或以 `.lock` 结尾。例如 `task/.hidden`、`task/a.lock`、`task/a.lock/child` 都必须提前拒绝。这与允许普通点号名称 `task/a_b-c.d` 不冲突。

摘要的 `base` 与 `head` 分别表示一个端点。`main..task` 或 `HEAD...task` 是提交集合，不能塞进单个端点参数。范围输入返回 `UnsafeRef`，不会被误报为基线无祖先关系。

一手规则：[Git check-ref-format](https://git-scm.com/docs/git-check-ref-format)、[Git revisions](https://git-scm.com/docs/gitrevisions)。本机用 `git check-ref-format --branch` 对支持字符集内的有效和无效案例逐项对照。

## 验证与范围

- `git_names`：8 条用例，包含真实 Git 分支格式对照、范围拒绝和合法修订表达式。
- `worktree_`：70 条用例，包含带 `+` 的分支推送后生成 PR 草稿，以及摘要入口提前拒绝范围参数。
- 隔离副本中移除路径段规则或 ref 范围规则，两份变异均能编译，并分别触发对应回归失败。实验不改主工作树源码。
- TASK-07 仍为 partial：这些 Rust 能力尚未接入产品中的完整执行 Git 链，远程托管服务的 PR 创建与原生端到端验收仍未完成。
