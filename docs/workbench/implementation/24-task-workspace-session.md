# 任务工作区会话

对应 TASK-07。前四片各自只做一件事：判据（[worktree_guard](../../../app/src-tauri/src/worktree_guard.rs)）、
建删（[21](21-git-worktree-lifecycle.md)）、合退（[22](22-git-merge-and-rollback.md)）、推送（[23](23-git-push-to-remote.md)）。
它们**没有调用方**，而真实事故几乎都发生在步骤之间：清早了、合重了、崩了之后不知道从哪继续。

本模块给它们一个调用方。

## 三条纪律

| 纪律 | 写错的后果 |
| --- | --- |
| 清理不许跑在交付前面 | 分支没合进主线、也没被显式放弃就删 worktree，等于把这轮改动丢了，而 git 不会告诉你它丢过 |
| 每一步幂等 | 崩在「刚合完还没推」是常态；重跑不该产生第二个合并提交 |
| 状态从磁盘事实恢复 | 进程挂了内存就没了；`resume` 只问 git：分支在不在、合没合、远端有没有 |

第一条是「默认路径上删永远排在交付之后」——`finish` 先用 `merge-base --is-ancestor` 判交付，
没交付就返回 `NotDeliveredYet`，**工作区一个字节都不动**。

`abandon` 是显式放弃：只有调用方明说「这轮东西不要了」，才允许删没合并的工作区，
并且连里面没提交的改动一起丢（此时必须走 `force`，否则 `remove` 会以 `WorktreeDirty` 拒绝，清理永远做不掉）。

分支名由任务 id 派生（`task/<id>`）：「一个任务一条分支」是构造性的，不靠调用方记得传对名字。

## 一处变异第一次没抓住

「清理如实传 `abandon`（不 force）」这处变异第一次是**绿的**：交付成功那条路径上工作区本来就干净，
传不传 force 结果一样。补了 `abandoning_also_discards_uncommitted_edits_in_the_worktree`：
放弃时工作区里放一个未提交文件，不传 force 就会以 `WorktreeDirty` 失败。

## 变异

| 变异 | 结果 |
| --- | --- |
| 没交付也允许清理 | 「没交付的工作区被删了」 |
| 合并不幂等 | 「第二次合并又提交了一笔」 |
| resume 不看分支存在性 | 不存在的任务被恢复出来 |
| 清理不传 force（补用例后） | 放弃用例失败 |

## 验证

`cargo test --locked --manifest-path app/src-tauri/Cargo.toml worktree_session` → **9 passed / 0 failed**（全部真起 git）；
全量 1709 passed / 0 failed / 17 ignored。
