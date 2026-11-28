# 受管理运行 · 真实 git worktree 生命周期

对应 TASK-07。判据部分见 [worktree_guard.rs](../../../app/src-tauri/src/worktree_guard.rs)（纯函数：分支隔离、基线漂移、路径重叠）；
本模块补的是**真实磁盘与真实 git**那一半——此前只有 `pipeline.py` 的 Python 版，Rust 侧没有创建/清理能力。

## 五条不变量

| 不变量 | 写错的后果 |
| --- | --- |
| 不覆盖已有路径 | worktree 目录名可能撞上残留目录；覆盖等于把别人的东西冲掉 |
| task id 先过安全目录名 | id 会拼成目录名，`../` 能把 worktree 建到仓库外 |
| 源仓库脏就拒绝 | 未提交的改动不属于任何 commit，建出来的 worktree 会看起来「基线干净」 |
| 清理要**独立复核** | `git worktree remove` 成功 ≠ 目录消失，也 ≠ 注册项消失 |
| 有未提交改动的 worktree 默认不删 | 删掉就找不回来；要删必须显式 `force` |

第四条的复核分两条判据，缺一不可：

- 目录没了但注册项还在 ⇒ 下次同路径创建会被 git 拒绝；
- 注册项没了但目录还在 ⇒ 磁盘上留着没人管的残骸。

## 一处诚实的边界

「把 `remove` 里的复核调用整段去掉」这处变异，**用自然手段造不出来**：`git worktree remove` 成功时
目录与注册项通常都真没了，两条判据都成立。所以那条防线是**构造不可达的兜底**——
只有直接调用 `verify_removed` 的用例能验证它本身没写错（`the_removal_check_rejects_a_directory_that_still_exists`）。

这一点写在用例注释与 registry 里，不假称被端到端覆盖。

## 变异

| 变异 | 结果 |
| --- | --- |
| 不查已存在路径 | `an_existing_target_directory_is_never_overwritten` 失败 |
| 源仓库脏也照建 | `a_dirty_source_repository_is_refused` 失败 |
| 不查 worktree 脏就删 | `a_worktree_with_uncommitted_changes_is_not_deleted_by_default` 失败 |
| task id 不过滤 | 「危险 task id 被接受了：\"../escape\"」 |
| 去掉清理复核 | **未红**——构造不可达，见上 |

## 又一个被全库门禁抓住的同名冲突

`refusal_strings_are_distinct` 这个名字在 `managed_run_lease.rs` 里已经用过，本模块再用一次就红了：

> test function names collide, so a registration cannot name one case: refusal_strings_are_distinct -> managed_run_lease.rs, worktree_lifecycle.rs

上一轮记录过同一类问题（那次是 `an_unsafe_run_id_never_becomes_a_path`）。**这是第二次踩**，说明
「新模块里随手起一个通用测试名」是稳定复发的坑，不是偶发。已改名为 `worktree_refusal_strings_are_distinct`。

## 验证

`cargo test --locked --manifest-path app/src-tauri/Cargo.toml worktree_lifecycle` → **11 passed / 0 failed**（全部真起 git）；
全量 1681 passed / 0 failed / 17 ignored。
