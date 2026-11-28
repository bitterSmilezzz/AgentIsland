# 真实合并与回退

对应 TASK-07 缺口原文里的「真实合并冲突解决与回退操作」。上一轮的 [worktree 生命周期](21-git-worktree-lifecycle.md)
负责建/删，这一片负责**真去合、以及合错了能退回**。

## 四条不变量

| 不变量 | 写错的后果 |
| --- | --- |
| 冲突不能在目标工作区留痕迹 | 合到一半失败、工作区一堆冲突标记，下一个人会以为那是自己的改动 |
| 合并前目标必须干净 | 脏工作区里做合并，冲突分不清是谁的 |
| 回退目标必须由调用方显式给出 | 从 ORIG_HEAD 这类「git 顺手记下的」状态里猜，会退到意想不到的地方 |
| 回退默认拒绝脏工作区 | reset --hard 会连带丢掉没提交的东西 |

第一条的实现方式是**先试算再动手**：merge-tree --write-tree 在对象库里算出结果，
不碰工作区也不碰索引，冲突时以退出码 1 报告。比「先合再 abort」干净，
也比正则解析人读输出可靠（后者是 pipeline.py 里的做法）。

## 一处被用例纠正的语义误解

我最初写的回退复核是「工作区必须全干净」，用例立刻红：reset --hard **不删未跟踪文件**。

这不是 git 的疏漏，而是正确语义：未跟踪文件从未进过 git，「回退到某个 commit」不该决定它们的死活。
所以：

- 复核只看**已跟踪**文件（--untracked-files=no）；
- force 丢的也只是已跟踪改动；
- 文档里把这条写明，因为**很多人以为 force 会把工作区清成 commit 的样子**。

## 一处变异第一次没抓住

「abort 后不复核」这处变异第一次是**绿的**——git 正常 abort 时工作区本来就干净，
复核成了空转。补了 abort_reports_failure_when_the_worktree_is_not_clean_afterwards：
真造一次冲突，合并中途塞一个残留文件，再验 abort 必须报 NotCleanAfterwards。
那才是这条复核真正要防的场景。

为了让这条能测，abort_merge 从 merge_branch 里拎出来成了独立函数——它有两个明确的失败模式
（没摘掉合并状态、摘掉了但工作区不干净），值得单独一条用例。

## 变异

| 变异 | 结果 |
| --- | --- |
| 不试算，直接合 | 冲突用例失败（HEAD 被动了） |
| abort 什么都不做 | 「合并状态还在」 |
| abort 后不复核（补用例后） | abort_reports_failure... 失败 |
| 合并前不查目标干净 | 脏目标用例失败 |
| 回退不 force 也照做 | 脏回退用例失败 |
| 没新提交也报成功 | 「Already up to date」不再被当成功 |

## 验证

cargo test --locked --manifest-path app/src-tauri/Cargo.toml worktree_merge → **11 passed / 0 failed**（全部真起 git）；
全量 1692 passed / 0 failed / 17 ignored。
