//! 任务工作区会话：把「建 → 合 → 推 → 清」串成一条可恢复的流程（TASK-07）。
//!
//! 前四片各自只做一件事：判据（`worktree_guard`）、建删（`worktree_lifecycle`）、
//! 合退（`worktree_merge`）、推送（`worktree_remote`）。它们**没有调用方**，
//! 而真实事故几乎都发生在步骤之间：清早了、合重了、崩了之后不知道该从哪继续。
//!
//! 这一片给它们一个调用方，并定下三条纪律：
//!
//! 1. **清理不许跑在交付前面**。分支既没合进主线、也没被显式放弃，就不许删 worktree——
//!    删掉等于把这轮的改动丢了，而且 git 不会告诉你它丢过。
//! 2. **每一步都要幂等**。崩在「刚合完还没推」这种位置是常态；重跑一遍不该产生第二个合并提交。
//! 3. **状态从磁盘事实恢复，不从内存猜**。进程挂了内存就没了，所以 `resume` 只问 git：
//!    worktree 还在吗、分支合进去了吗、远端有这条分支吗。

use std::path::{Path, PathBuf};
use std::process::Command;

use crate::worktree_lifecycle::{self, Worktree};

/// 会话各阶段是否已完成。**只记录结果，不记录进度**——进度从 git 现查。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub(crate) struct Delivered {
    pub(crate) merged: bool,
    pub(crate) pushed: bool,
}

/// 一个任务工作区会话。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct Session {
    pub(crate) task_id: String,
    pub(crate) branch: String,
    pub(crate) worktree: PathBuf,
    pub(crate) base_commit: String,
}

/// 拒绝原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum SessionRefusal {
    /// 还没交付就想清理。
    NotDeliveredYet,
    /// 分支名不安全。
    UnsafeBranch,
    /// 基线 commit 解析不出来。
    UnknownBase,
    /// 建 worktree 失败（原因见 `worktree_lifecycle::WorktreeRefusal`）。
    CreateFailed,
    /// 合并失败。
    MergeFailed,
    /// 推送失败。
    PushFailed,
    /// 清理失败。
    CleanupFailed,
    /// git 命令本身失败。
    GitFailed,
}

impl SessionRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::NotDeliveredYet => "session_not_delivered_yet",
            Self::UnsafeBranch => "session_unsafe_branch",
            Self::UnknownBase => "session_unknown_base",
            Self::CreateFailed => "session_create_failed",
            Self::MergeFailed => "session_merge_failed",
            Self::PushFailed => "session_push_failed",
            Self::CleanupFailed => "session_cleanup_failed",
            Self::GitFailed => "session_git_failed",
        }
    }
}

fn git(repo: &Path, args: &[&str]) -> Result<(bool, String), SessionRefusal> {
    let output = Command::new("git")
        .current_dir(repo)
        .arg("-c")
        .arg("core.hooksPath=/dev/null")
        .args(args)
        .output()
        .map_err(|_| SessionRefusal::GitFailed)?;
    Ok((
        output.status.success(),
        String::from_utf8_lossy(&output.stdout).into_owned(),
    ))
}

/// 开一个任务工作区：建 worktree，并把任务分支指向同一个基线。
///
/// 分支名由任务 id 派生（`task/<id>`），这样「一个任务一条分支」是构造性的，
/// 不靠调用方记得传对名字。
pub(crate) fn open(
    repo: &Path,
    root: &Path,
    task_id: &str,
    base: &str,
) -> Result<Session, SessionRefusal> {
    let branch = format!("task/{task_id}");
    if !crate::git_names::branch_is_safe(&branch) {
        return Err(SessionRefusal::UnsafeBranch);
    }
    let worktree =
        worktree_lifecycle::create(repo, root, task_id, base).map_err(|refusal| match refusal {
            worktree_lifecycle::WorktreeRefusal::UnknownBase => SessionRefusal::UnknownBase,
            worktree_lifecycle::WorktreeRefusal::UnsafeTaskId => SessionRefusal::UnsafeBranch,
            _ => SessionRefusal::CreateFailed,
        })?;
    // worktree 建成之后才建分支：分支创建失败要把 worktree 收掉，不留孤儿目录。
    let (ok, _) = git(repo, &["branch", "--force", &branch, &worktree.base_commit])?;
    if !ok {
        let _ = worktree_lifecycle::remove(repo, &worktree, true);
        return Err(SessionRefusal::CreateFailed);
    }
    Ok(Session {
        task_id: task_id.to_owned(),
        branch,
        worktree: worktree.path,
        base_commit: worktree.base_commit,
    })
}

/// 分支是否已经合进当前 HEAD。用 `merge-base --is-ancestor`，不是看提交信息。
pub(crate) fn is_merged(repo: &Path, session: &Session) -> Result<bool, SessionRefusal> {
    let (ok, _) = git(
        repo,
        &["merge-base", "--is-ancestor", &session.branch, "HEAD"],
    )?;
    Ok(ok)
}

/// 远端是否已经有这条分支，且指向本地同一个提交。
pub(crate) fn is_pushed(
    repo: &Path,
    session: &Session,
    remote: &str,
) -> Result<bool, SessionRefusal> {
    let (ok, listing) = git(repo, &["ls-remote", "--heads", remote, &session.branch])?;
    if !ok {
        return Err(SessionRefusal::GitFailed);
    }
    let (local_ok, local) = git(
        repo,
        &["rev-parse", &format!("refs/heads/{}", session.branch)],
    )?;
    if !local_ok {
        return Err(SessionRefusal::GitFailed);
    }
    let local = local.trim().to_owned();
    Ok(listing.lines().any(|line| {
        let mut parts = line.split_whitespace();
        let commit = parts.next().unwrap_or_default();
        let reference = parts.next().unwrap_or_default();
        commit == local && reference == format!("refs/heads/{}", session.branch)
    }))
}

/// 把任务分支合进当前 HEAD。已经合过就直接返回 `true`（幂等）。
pub(crate) fn merge(repo: &Path, session: &Session) -> Result<bool, SessionRefusal> {
    if is_merged(repo, session)? {
        return Ok(true);
    }
    // 合并**不动** worktree。工作区是任务的现场：合并不成功时人还要回去改。
    // 删工作区的时机只有一个——交付完成或显式放弃（见 finish）。
    crate::worktree_merge::merge_branch(repo, &session.branch)
        .map_err(|_| SessionRefusal::MergeFailed)?;
    Ok(true)
}

/// 把任务分支推到远端。已经推过就直接返回 `true`（幂等）。
pub(crate) fn push(
    repo: &Path,
    session: &Session,
    remote: &str,
    allowed_remotes: &[&str],
) -> Result<bool, SessionRefusal> {
    if is_pushed(repo, session, remote)? {
        return Ok(true);
    }
    crate::worktree_remote::push_branch(repo, remote, &session.branch, allowed_remotes)
        .map_err(|_| SessionRefusal::PushFailed)?;
    Ok(true)
}

/// 收尾：交付过才允许清理。
///
/// `abandon` 是显式的放弃——**只有调用方明确说放弃，才允许删掉没合并的工作区**。
/// 这条是本模块存在的理由：默认路径上「删」永远排在「交付」之后。
pub(crate) fn finish(
    repo: &Path,
    session: &Session,
    remote: &str,
    abandon: bool,
) -> Result<Delivered, SessionRefusal> {
    let merged = is_merged(repo, session)?;
    let pushed = is_pushed(repo, session, remote)?;
    if !abandon && !merged {
        return Err(SessionRefusal::NotDeliveredYet);
    }
    if session.worktree.exists() {
        let worktree = Worktree {
            path: session.worktree.clone(),
            base_commit: session.base_commit.clone(),
        };
        worktree_lifecycle::remove(repo, &worktree, abandon)
            .map_err(|_| SessionRefusal::CleanupFailed)?;
    }
    Ok(Delivered { merged, pushed })
}

/// 从磁盘事实恢复会话：进程崩了之后只问 git，不猜内存里记过什么。
pub(crate) fn resume(
    repo: &Path,
    root: &Path,
    task_id: &str,
) -> Result<Option<Session>, SessionRefusal> {
    let branch = format!("task/{task_id}");
    let worktree = root.join(format!("wt-{task_id}"));
    let (has_branch, base) = git(
        repo,
        &[
            "rev-parse",
            "--verify",
            "--quiet",
            &format!("refs/heads/{branch}"),
        ],
    )?;
    if !has_branch {
        return Ok(None);
    }
    Ok(Some(Session {
        task_id: task_id.to_owned(),
        branch,
        worktree,
        base_commit: base.trim().to_owned(),
    }))
}

#[cfg(test)]
mod session_tests {
    use super::*;
    use std::sync::atomic::{AtomicU64, Ordering};

    static SESSION_COUNTER: AtomicU64 = AtomicU64::new(0);

    struct Space {
        base: PathBuf,
        repo: PathBuf,
        root: PathBuf,
    }

    impl Space {
        fn new(name: &str) -> Self {
            let unique = SESSION_COUNTER.fetch_add(1, Ordering::SeqCst);
            let base = std::env::temp_dir()
                .join(format!("ai-session-{name}-{}-{unique}", std::process::id()));
            let _ = std::fs::remove_dir_all(&base);
            let repo = base.join("repo");
            let root = base.join("worktrees");
            std::fs::create_dir_all(&repo).expect("repo dir");
            std::fs::create_dir_all(&root).expect("root dir");
            let space = Self { base, repo, root };
            space.git_at(
                space.repo.clone(),
                &["init", "--quiet", "--initial-branch=main"],
            );
            space.git_at(
                space.base.clone(),
                &["init", "--quiet", "--bare", "remote.git"],
            );
            space.git(&["remote", "add", "origin", "../remote.git"]);
            space.commit("seed.txt", "base\n", "seed");
            space
        }

        fn git_at(&self, dir: PathBuf, args: &[&str]) -> String {
            let output = Command::new("git")
                .current_dir(dir)
                .args([
                    "-c",
                    "user.email=s@example.invalid",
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

        fn git(&self, args: &[&str]) -> String {
            self.git_at(self.repo.clone(), args)
        }

        fn commit(&self, file: &str, body: &str, message: &str) {
            std::fs::write(self.repo.join(file), body).expect("write");
            self.git(&["add", file]);
            self.git(&["commit", "--quiet", "-m", message]);
        }

        fn head(&self) -> String {
            self.git(&["rev-parse", "HEAD"]).trim().to_owned()
        }

        fn remote_head(&self, branch: &str) -> Option<String> {
            let output = Command::new("git")
                .current_dir(&self.base)
                .args([
                    "--git-dir",
                    "remote.git",
                    "rev-parse",
                    "--verify",
                    "--quiet",
                    &format!("refs/heads/{branch}"),
                ])
                .output()
                .expect("run git");
            if !output.status.success() {
                return None;
            }
            Some(String::from_utf8_lossy(&output.stdout).trim().to_owned())
        }

        /// 在任务分支上真提交一笔（在 worktree 里做，模拟 agent 干活）。
        fn work_on(&self, session: &Session, file: &str, body: &str) {
            self.git_at(
                session.worktree.clone(),
                &["checkout", "--quiet", &session.branch],
            );
            std::fs::write(session.worktree.join(file), body).expect("write");
            self.git_at(session.worktree.clone(), &["add", file]);
            self.git_at(
                session.worktree.clone(),
                &["commit", "--quiet", "-m", &format!("add {file}")],
            );
        }
    }

    impl Drop for Space {
        fn drop(&mut self) {
            let _ = Command::new("git")
                .current_dir(&self.repo)
                .args(["worktree", "prune"])
                .output();
            let _ = std::fs::remove_dir_all(&self.base);
        }
    }

    #[test]
    fn opening_a_session_creates_the_worktree_and_the_task_branch() {
        let space = Space::new("open");
        let head = space.head();
        let session = open(&space.repo, &space.root, "task-1", &head).expect("open");
        assert_eq!(session.branch, "task/task-1");
        assert!(session.worktree.is_dir());
        assert_eq!(session.base_commit, head);
        assert_eq!(
            space.git(&["rev-parse", "refs/heads/task/task-1"]).trim(),
            head,
            "任务分支没指向基线"
        );
    }

    #[test]
    fn finishing_before_delivery_is_refused_and_the_worktree_survives() {
        // 这是本模块存在的理由：默认路径上「删」永远排在「交付」之后。
        let space = Space::new("early");
        let head = space.head();
        let session = open(&space.repo, &space.root, "task-1", &head).expect("open");
        space.work_on(&session, "a.txt", "work\n");
        assert_eq!(
            finish(&space.repo, &session, "origin", false),
            Err(SessionRefusal::NotDeliveredYet)
        );
        assert!(session.worktree.is_dir(), "没交付的工作区被删了");
        assert!(session.worktree.join("a.txt").exists(), "现场被清掉了");
    }

    #[test]
    fn a_full_cycle_merges_pushes_and_cleans_up() {
        let space = Space::new("cycle");
        let head = space.head();
        let session = open(&space.repo, &space.root, "task-1", &head).expect("open");
        space.work_on(&session, "a.txt", "work\n");

        assert!(merge(&space.repo, &session).expect("merge"));
        assert!(is_merged(&space.repo, &session).expect("is_merged"));
        assert!(!space.head().eq(&head), "合并没产生提交");

        assert!(push(&space.repo, &session, "origin", &["origin"]).expect("push"));
        assert!(is_pushed(&space.repo, &session, "origin").expect("is_pushed"));
        assert_eq!(
            space.remote_head("task/task-1"),
            Some(
                space
                    .git(&["rev-parse", "refs/heads/task/task-1"])
                    .trim()
                    .to_owned()
            )
        );

        let delivered = finish(&space.repo, &session, "origin", false).expect("finish");
        assert_eq!(
            delivered,
            Delivered {
                merged: true,
                pushed: true
            }
        );
        assert!(!session.worktree.exists(), "交付完成后工作区还在");
    }

    #[test]
    fn merging_twice_does_not_produce_a_second_merge_commit() {
        let space = Space::new("idempotent-merge");
        let head = space.head();
        let session = open(&space.repo, &space.root, "task-1", &head).expect("open");
        space.work_on(&session, "a.txt", "work\n");
        merge(&space.repo, &session).expect("first merge");
        let after_first = space.head();
        merge(&space.repo, &session).expect("second merge");
        assert_eq!(space.head(), after_first, "第二次合并又提交了一笔");
    }

    #[test]
    fn pushing_twice_does_not_error() {
        let space = Space::new("idempotent-push");
        let head = space.head();
        let session = open(&space.repo, &space.root, "task-1", &head).expect("open");
        space.work_on(&session, "a.txt", "work\n");
        merge(&space.repo, &session).expect("merge");
        push(&space.repo, &session, "origin", &["origin"]).expect("first push");
        let first = space.remote_head("task/task-1");
        push(&space.repo, &session, "origin", &["origin"]).expect("second push");
        assert_eq!(space.remote_head("task/task-1"), first, "重复推送改了远端");
    }

    #[test]
    fn an_explicit_abandon_may_clean_up_unmerged_work() {
        // 放弃是调用方**显式**说的，不是默认行为。
        let space = Space::new("abandon");
        let head = space.head();
        let session = open(&space.repo, &space.root, "task-1", &head).expect("open");
        space.work_on(&session, "a.txt", "work\n");
        let delivered = finish(&space.repo, &session, "origin", true).expect("abandon");
        assert!(!delivered.merged);
        assert!(!session.worktree.exists());
        // 分支还在——放弃工作区不等于删分支，历史仍可查。
        assert!(
            space
                .git(&["rev-parse", "--verify", "--quiet", "refs/heads/task/task-1"])
                .trim()
                .len()
                >= 7
        );
    }

    #[test]
    fn abandoning_also_discards_uncommitted_edits_in_the_worktree() {
        // 显式放弃的意思是「这轮东西不要了」，包括没提交的现场。
        // 不传 force 的话 remove 会以 WorktreeDirty 拒绝，清理就永远做不掉。
        let space = Space::new("abandon-dirty");
        let head = space.head();
        let session = open(&space.repo, &space.root, "task-1", &head).expect("open");
        space.work_on(&session, "a.txt", "committed\n");
        std::fs::write(session.worktree.join("scratch.txt"), b"unsaved").expect("write");
        let delivered = finish(&space.repo, &session, "origin", true).expect("abandon");
        assert!(!delivered.merged);
        assert!(!session.worktree.exists(), "放弃后工作区还在");
    }
    #[test]
    fn resuming_reads_the_branch_from_disk_not_from_memory() {
        let space = Space::new("resume");
        let head = space.head();
        let session = open(&space.repo, &space.root, "task-1", &head).expect("open");
        // 模拟进程崩掉：目录还在，但没有内存里的 session。
        let resumed = resume(&space.repo, &space.root, "task-1")
            .expect("resume")
            .expect("应当恢复出会话");
        assert_eq!(resumed.branch, session.branch);
        assert_eq!(resumed.worktree, session.worktree);
        assert_eq!(
            resume(&space.repo, &space.root, "task-404").expect("resume missing"),
            None,
            "不存在的任务被恢复出来了"
        );
    }

    #[test]
    fn session_refusal_strings_are_distinct() {
        let all = [
            SessionRefusal::NotDeliveredYet,
            SessionRefusal::UnsafeBranch,
            SessionRefusal::UnknownBase,
            SessionRefusal::CreateFailed,
            SessionRefusal::MergeFailed,
            SessionRefusal::PushFailed,
            SessionRefusal::CleanupFailed,
            SessionRefusal::GitFailed,
        ];
        let mut seen: Vec<&str> = all.iter().map(|refusal| refusal.as_str()).collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before, "拒绝原因有重名");
    }
}
