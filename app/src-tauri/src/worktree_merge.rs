//! 真实 git 合并与回退（TASK-07）。
//!
//! `worktree_guard.rs` 有「该不该合」的判据（基线漂移、路径重叠），`worktree_lifecycle.rs`
//! 有建/删 worktree 的能力。缺的是**真去合、以及合错了能退回**——TASK-07 的缺口原文里
//! 就写着「真实合并冲突解决与回退操作」。
//!
//! 四条不变量：
//!
//! 1. **冲突不能在目标工作区留下痕迹**。合到一半失败、工作区里一堆冲突标记，
//!    下一个操作的人会以为那是自己的改动。所以冲突一律 abort 并**独立复核**干净。
//! 2. **合并前目标必须是干净的**。脏工作区里做合并，冲突就分不清是谁的。
//! 3. **回退必须先记录再动手**。要退回的那个 commit 必须是调用方显式给的，
//!    不能从 `ORIG_HEAD` 之类「git 顺手记下的」状态里猜。
//! 4. **回退会丢东西，所以默认拒绝有未提交改动的工作区**。要丢得显式 force。

use std::path::Path;
use std::process::Command;

/// 合并/回退被拒的原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum MergeRefusal {
    /// 目标工作区有未提交改动。
    TargetDirty,
    /// 这次合并会产生冲突（已在动手之前判定，见 `preview`）。
    WouldConflict,
    /// 合并过程中出现冲突，已 abort。
    ConflictAborted,
    /// 要回退到的 commit 解析不出来。
    UnknownTarget,
    /// git 命令本身失败。
    GitFailed,
    /// 复核时发现工作区不干净（abort 没做干净，或本来就脏）。
    NotCleanAfterwards,
}

impl MergeRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::TargetDirty => "merge_target_dirty",
            Self::WouldConflict => "merge_would_conflict",
            Self::ConflictAborted => "merge_conflict_aborted",
            Self::UnknownTarget => "merge_unknown_target",
            Self::GitFailed => "merge_git_failed",
            Self::NotCleanAfterwards => "merge_not_clean_afterwards",
        }
    }
}

/// 一次合并的结果。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct MergeOutcome {
    /// 合并之前的 HEAD——回退就是退到这里。
    pub(crate) previous_head: String,
    /// 合并之后的 HEAD。
    pub(crate) merged_head: String,
}

fn git(repo: &Path, args: &[&str]) -> Result<String, MergeRefusal> {
    let output = Command::new("git")
        .current_dir(repo)
        .arg("-c")
        .arg("core.hooksPath=/dev/null")
        .args(args)
        .output()
        .map_err(|_| MergeRefusal::GitFailed)?;
    if !output.status.success() {
        return Err(MergeRefusal::GitFailed);
    }
    Ok(String::from_utf8_lossy(&output.stdout).into_owned())
}

fn git_allowing_failure(repo: &Path, args: &[&str]) -> Result<(bool, String), MergeRefusal> {
    let output = Command::new("git")
        .current_dir(repo)
        .arg("-c")
        .arg("core.hooksPath=/dev/null")
        .args(args)
        .output()
        .map_err(|_| MergeRefusal::GitFailed)?;
    Ok((
        output.status.success(),
        String::from_utf8_lossy(&output.stdout).into_owned(),
    ))
}

/// 中止一次半途的合并，并**独立复核**已跟踪文件全部回到干净状态。
///
/// 单拎出来是因为它的失败模式很具体：git 会「成功返回但冲突标记还在」。
/// 只信退出码的人会在下一次操作时把这些标记当成自己的改动。
pub(crate) fn abort_merge(repo: &Path) -> Result<(), MergeRefusal> {
    let _ = git_allowing_failure(repo, &["merge", "--abort"]);
    if !is_clean(repo)? {
        return Err(MergeRefusal::NotCleanAfterwards);
    }
    Ok(())
}

fn is_clean(repo: &Path) -> Result<bool, MergeRefusal> {
    let status = git(repo, &["status", "--porcelain=v1"])?;
    Ok(status.trim().is_empty())
}

/// 只看**已跟踪**文件的改动。reset --hard 会把它们还原，但**不碰未跟踪文件**——
/// 这是 git 的行为，也是这里必须分开核的原因：拿「全干净」当复核判据会永远失败。
fn has_tracked_changes(repo: &Path) -> Result<bool, MergeRefusal> {
    let status = git(repo, &["status", "--porcelain=v1", "--untracked-files=no"])?;
    Ok(!status.trim().is_empty())
}

/// 合之前先问一句：这次会不会冲突？**不动工作区**。
///
/// 用 `merge-tree --write-tree` 在对象库里试算：它不碰工作区也不碰索引，
/// 冲突时以退出码 1 报告。比「先合再 abort」干净，也比正则解析人读输出可靠。
pub(crate) fn preview(repo: &Path, branch: &str) -> Result<bool, MergeRefusal> {
    if branch.trim().is_empty() || branch.starts_with('-') {
        return Err(MergeRefusal::UnknownTarget);
    }
    let (ok, _) = git_allowing_failure(repo, &["merge-tree", "--write-tree", "HEAD", branch])?;
    Ok(ok)
}

/// 把 `branch` 合进当前 HEAD。
///
/// 冲突时 abort 并**独立复核**工作区干净——只信 `merge --abort` 的退出码不够：
/// 它在某些状态下会「成功返回但冲突标记还在」。
pub(crate) fn merge_branch(repo: &Path, branch: &str) -> Result<MergeOutcome, MergeRefusal> {
    if branch.trim().is_empty() || branch.starts_with('-') {
        return Err(MergeRefusal::UnknownTarget);
    }
    if !is_clean(repo)? {
        return Err(MergeRefusal::TargetDirty);
    }
    let previous_head = git(repo, &["rev-parse", "HEAD"])?.trim().to_owned();
    if previous_head.is_empty() {
        return Err(MergeRefusal::GitFailed);
    }
    // 先试算：真要冲突就根本不动手。
    if !preview(repo, branch)? {
        return Err(MergeRefusal::WouldConflict);
    }
    let (ok, _) = git_allowing_failure(
        repo,
        &[
            "merge",
            "--no-ff",
            "--no-edit",
            "-m",
            &format!("merge {branch}"),
            branch,
        ],
    )?;
    if !ok {
        // 试算说不会冲突却还是失败了：可能被钩子/权限挡住。
        // 无论原因，先 abort 再复核，绝不留半合并状态。
        abort_merge(repo)?;
        return Err(MergeRefusal::ConflictAborted);
    }
    let merged_head = git(repo, &["rev-parse", "HEAD"])?.trim().to_owned();
    if merged_head == previous_head {
        // 没有新提交说明这次合并什么也没做——不能报成功。
        return Err(MergeRefusal::GitFailed);
    }
    Ok(MergeOutcome {
        previous_head,
        merged_head,
    })
}

/// 回退到 `target`。**只信调用方给的 commit**，不去猜 `ORIG_HEAD`。
///
/// 默认拒绝有未提交改动的工作区。
///
/// **force 丢的是什么**：只丢已跟踪文件的改动。未跟踪文件**不会**被删——
/// reset --hard 不碰它们，而这恰恰是对的：未跟踪文件从未进过 git，
/// 「回退到某个 commit」在语义上不该决定它们的死活。要连它们一起清是另一个显式动作。
/// 这一条写清楚是因为它违反直觉：很多人以为 force 会把工作区清成 commit 的样子。
pub(crate) fn rollback(repo: &Path, target: &str, force: bool) -> Result<String, MergeRefusal> {
    if target.trim().is_empty() || target.starts_with('-') {
        return Err(MergeRefusal::UnknownTarget);
    }
    let resolved = git(
        repo,
        &[
            "rev-parse",
            "--verify",
            "--quiet",
            &format!("{target}^{{commit}}"),
        ],
    )
    .map_err(|_| MergeRefusal::UnknownTarget)?;
    let resolved = resolved.trim().to_owned();
    if resolved.len() < 7 {
        return Err(MergeRefusal::UnknownTarget);
    }
    if !force && !is_clean(repo)? {
        return Err(MergeRefusal::TargetDirty);
    }
    git(repo, &["reset", "--hard", &resolved])?;
    // 复核：HEAD 真的到了那里，且工作区干净。
    let current = git(repo, &["rev-parse", "HEAD"])?.trim().to_owned();
    if current != resolved {
        return Err(MergeRefusal::GitFailed);
    }
    // 复核：已跟踪文件必须一条改动都不剩。未跟踪文件允许留着（见函数文档）。
    if has_tracked_changes(repo)? {
        return Err(MergeRefusal::NotCleanAfterwards);
    }
    Ok(resolved)
}

#[cfg(test)]
mod merge_tests {
    use super::*;
    use std::sync::atomic::{AtomicU64, Ordering};

    static MERGE_COUNTER: AtomicU64 = AtomicU64::new(0);

    struct Repo {
        base: std::path::PathBuf,
        dir: std::path::PathBuf,
    }

    impl Repo {
        fn new(name: &str) -> Self {
            let unique = MERGE_COUNTER.fetch_add(1, Ordering::SeqCst);
            let base = std::env::temp_dir()
                .join(format!("ai-merge-{name}-{}-{unique}", std::process::id()));
            let _ = std::fs::remove_dir_all(&base);
            let dir = base.join("repo");
            std::fs::create_dir_all(&dir).expect("repo dir");
            let repo = Self { base, dir };
            repo.git(&["init", "--quiet", "--initial-branch=main"]);
            repo.commit("seed.txt", "base\n", "seed");
            repo
        }

        fn git(&self, args: &[&str]) -> String {
            let output = Command::new("git")
                .current_dir(&self.dir)
                .args([
                    "-c",
                    "user.email=m@example.invalid",
                    "-c",
                    "user.name=Test",
                    "-c",
                    "core.hooksPath=/dev/null",
                ])
                .args(args)
                .output()
                .expect("run git");
            assert!(
                output.status.success(),
                "git {args:?} failed: {}",
                String::from_utf8_lossy(&output.stderr)
            );
            String::from_utf8_lossy(&output.stdout).into_owned()
        }

        fn commit(&self, file: &str, body: &str, message: &str) {
            std::fs::write(self.dir.join(file), body).expect("write file");
            self.git(&["add", file]);
            self.git(&["commit", "--quiet", "-m", message]);
        }

        fn head(&self) -> String {
            self.git(&["rev-parse", "HEAD"]).trim().to_owned()
        }

        /// 建一条分支并在上面提交一个文件。
        fn branch_with(&self, branch: &str, file: &str, body: &str) {
            self.git(&["checkout", "--quiet", "-b", branch]);
            self.commit(file, body, &format!("add {file}"));
            self.git(&["checkout", "--quiet", "main"]);
        }

        fn dirty(&self) {
            std::fs::write(self.dir.join("scratch.txt"), b"unsaved").expect("write");
        }
    }

    impl Drop for Repo {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.base);
        }
    }

    #[test]
    fn a_clean_branch_merges_and_reports_both_heads() {
        let repo = Repo::new("clean");
        repo.branch_with("task-1", "a.txt", "from task\n");
        let before = repo.head();
        let outcome = merge_branch(&repo.dir, "task-1").expect("merge");
        assert_eq!(outcome.previous_head, before);
        assert_ne!(outcome.merged_head, before);
        assert_eq!(repo.head(), outcome.merged_head);
        assert!(repo.dir.join("a.txt").exists(), "合并后的文件不在");
    }

    #[test]
    fn a_conflicting_branch_is_refused_before_anything_is_touched() {
        // 试算必须先挡住：目标工作区一个字节都不该动。
        let repo = Repo::new("conflict");
        repo.branch_with("task-1", "seed.txt", "task version\n");
        repo.commit("seed.txt", "main version\n", "main changes seed");
        let before = repo.head();
        assert_eq!(
            merge_branch(&repo.dir, "task-1"),
            Err(MergeRefusal::WouldConflict)
        );
        assert_eq!(repo.head(), before, "HEAD 被动了");
        assert_eq!(
            std::fs::read_to_string(repo.dir.join("seed.txt")).expect("read"),
            "main version\n",
            "文件内容被改了"
        );
        let status = repo.git(&["status", "--porcelain=v1"]);
        assert!(status.trim().is_empty(), "工作区不干净：{status}");
        assert!(
            !repo.dir.join(".git/MERGE_HEAD").exists(),
            "留下了半合并状态"
        );
    }

    #[test]
    fn a_dirty_target_repository_is_refused() {
        let repo = Repo::new("dirty");
        repo.branch_with("task-1", "a.txt", "x\n");
        repo.dirty();
        assert_eq!(
            merge_branch(&repo.dir, "task-1"),
            Err(MergeRefusal::TargetDirty)
        );
    }

    #[test]
    fn merging_a_branch_that_changes_nothing_is_not_reported_as_success() {
        // 已经合过的分支再合一次：没有新提交就不该报成功。
        let repo = Repo::new("noop");
        repo.git(&["checkout", "--quiet", "-b", "task-1"]);
        repo.git(&["checkout", "--quiet", "main"]);
        assert_eq!(
            merge_branch(&repo.dir, "task-1"),
            Err(MergeRefusal::GitFailed)
        );
    }

    #[test]
    fn a_preview_never_touches_the_worktree() {
        let repo = Repo::new("preview");
        repo.branch_with("task-1", "a.txt", "x\n");
        let before = repo.head();
        assert!(preview(&repo.dir, "task-1").expect("preview"));
        assert_eq!(repo.head(), before);
        assert!(!repo.dir.join("a.txt").exists());
        let status = repo.git(&["status", "--porcelain=v1"]);
        assert!(status.trim().is_empty());
    }

    #[test]
    fn rolling_back_returns_to_the_recorded_head() {
        let repo = Repo::new("rollback");
        repo.branch_with("task-1", "a.txt", "x\n");
        let outcome = merge_branch(&repo.dir, "task-1").expect("merge");
        let restored = rollback(&repo.dir, &outcome.previous_head, false).expect("rollback");
        assert_eq!(restored, outcome.previous_head);
        assert_eq!(repo.head(), outcome.previous_head);
        assert!(!repo.dir.join("a.txt").exists(), "回退后文件还在");
        let status = repo.git(&["status", "--porcelain=v1"]);
        assert!(status.trim().is_empty());
    }

    #[test]
    fn rollback_refuses_to_discard_uncommitted_work_unless_forced() {
        let repo = Repo::new("rollback-dirty");
        let before = repo.head();
        repo.dirty();
        assert_eq!(
            rollback(&repo.dir, &before, false),
            Err(MergeRefusal::TargetDirty)
        );
        assert!(repo.dir.join("scratch.txt").exists());
        let forced = rollback(&repo.dir, &before, true).expect("forced rollback");
        assert_eq!(forced, before);
        // 未跟踪文件不进 git，reset --hard 不碰它——这是刻意的语义，不是漏做。
        assert!(
            repo.dir.join("scratch.txt").exists(),
            "未跟踪文件被删了：reset --hard 不该决定它的死活"
        );
        let tracked = repo.git(&["status", "--porcelain=v1", "--untracked-files=no"]);
        assert!(tracked.trim().is_empty(), "已跟踪文件还有改动：{tracked}");
    }

    #[test]
    fn an_unknown_rollback_target_is_refused() {
        let repo = Repo::new("rollback-unknown");
        for bad in ["", "deadbeefdeadbeef", "--hard", "not-a-ref"] {
            assert_eq!(
                rollback(&repo.dir, bad, true),
                Err(MergeRefusal::UnknownTarget),
                "无效目标被接受了：{bad:?}"
            );
        }
    }

    #[test]
    fn aborting_a_real_conflict_leaves_no_merge_state_behind() {
        // 直接构造一次真冲突（绕过 preview），再验 abort 的复核真的看得到结果。
        let repo = Repo::new("abort");
        repo.branch_with("task-1", "seed.txt", "task version\n");
        repo.commit("seed.txt", "main version\n", "main changes seed");
        // 不走 merge_branch（它会被 preview 挡住），直接让 git 进入冲突状态。
        let output = Command::new("git")
            .current_dir(&repo.dir)
            .args(["-c", "user.email=m@example.invalid", "-c", "user.name=Test"])
            .args(["merge", "--no-ff", "--no-edit", "task-1"])
            .output()
            .expect("run git merge");
        assert!(!output.status.success(), "这次合并本该冲突");
        assert!(
            repo.dir.join(".git/MERGE_HEAD").exists(),
            "没有进入合并状态"
        );

        abort_merge(&repo.dir).expect("abort");
        assert!(!repo.dir.join(".git/MERGE_HEAD").exists(), "合并状态还在");
        let status = repo.git(&["status", "--porcelain=v1"]);
        assert!(status.trim().is_empty(), "abort 之后工作区不干净：{status}");
        assert_eq!(
            std::fs::read_to_string(repo.dir.join("seed.txt")).expect("read"),
            "main version\n",
            "abort 没有还原文件内容"
        );
    }

    #[test]
    fn abort_reports_failure_when_the_worktree_is_not_clean_afterwards() {
        // abort 返回成功 ≠ 工作区干净。真实现场：合并中途生成了构建产物/草稿文件，
        // git 照样能把合并状态摘掉，但工作区里还剩一条未跟踪文件。
        // 只信退出码的人会以为「已经清干净了」。
        let repo = Repo::new("abort-dirty");
        repo.branch_with("task-1", "seed.txt", "task version\n");
        repo.commit("seed.txt", "main version\n", "main changes seed");
        let output = Command::new("git")
            .current_dir(&repo.dir)
            .args(["-c", "user.email=m@example.invalid", "-c", "user.name=Test"])
            .args(["merge", "--no-ff", "--no-edit", "task-1"])
            .output()
            .expect("run git merge");
        assert!(!output.status.success(), "这次合并本该冲突");
        std::fs::write(repo.dir.join("leftover.log"), b"build artifact").expect("write leftover");

        assert_eq!(
            abort_merge(&repo.dir),
            Err(MergeRefusal::NotCleanAfterwards)
        );
        // 合并状态确实摘掉了——失败原因是残留文件，不是合并没中止。
        assert!(!repo.dir.join(".git/MERGE_HEAD").exists(), "合并状态还在");
        assert!(
            repo.dir.join("leftover.log").exists(),
            "abort 不该删未跟踪文件"
        );
    }

    #[test]
    fn merge_refusal_strings_are_distinct() {
        let all = [
            MergeRefusal::TargetDirty,
            MergeRefusal::WouldConflict,
            MergeRefusal::ConflictAborted,
            MergeRefusal::UnknownTarget,
            MergeRefusal::GitFailed,
            MergeRefusal::NotCleanAfterwards,
        ];
        let mut seen: Vec<&str> = all.iter().map(|refusal| refusal.as_str()).collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before, "拒绝原因有重名");
    }
}
