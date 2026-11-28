//! 推送任务分支到自托管远端（TASK-07）。
//!
//! 需求原文里有「PR / 其他 Git 服务 / 自托管仓库」。前几片解决了本地建、合、退；
//! 这一片解决**把分支送到远端**——而这正是最容易造成不可逆后果的一步：
//! 推错仓库、推错分支、force 覆盖别人的提交，都收不回来。
//!
//! 五条不变量：
//!
//! 1. **只推显式允许的远端**。默认放行 `origin` 是危险的习惯：多仓库工作区里
//!    「origin」指向哪完全取决于当初怎么 clone 的。
//! 2. **永不 force**。这条不提供开关：force 推送会让别人的提交消失。
//! 3. **推送前工作区必须干净**。脏工作区意味着「验证过的」和「推上去的」可能不是同一份。
//! 4. **推送后独立复核远端 ref**。只信 `git push` 的退出码不够——
//!    它成功返回但 ref 停在原处的情况是存在的（钩子、镜像、并发推送）。
//! 5. **拒绝推送到受保护的分支名**。main/master 由合并流程负责，任务分支不该直接落上去。

use std::path::Path;
use std::process::Command;

/// 推送被拒的原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum PushRefusal {
    /// 远端名不在允许清单里。
    RemoteNotAllowed,
    /// 分支名不安全（空、以 - 开头、或是受保护分支）。
    UnsafeBranch,
    /// 工作区有未提交改动。
    WorktreeDirty,
    /// 本地没有这个分支可推。
    UnknownBranch,
    /// git 命令失败（含非快进被拒）。
    GitFailed,
    /// 推送后复核发现远端 ref 与本地不一致。
    RemoteMismatch,
}

impl PushRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::RemoteNotAllowed => "push_remote_not_allowed",
            Self::UnsafeBranch => "push_unsafe_branch",
            Self::WorktreeDirty => "push_worktree_dirty",
            Self::UnknownBranch => "push_unknown_branch",
            Self::GitFailed => "push_git_failed",
            Self::RemoteMismatch => "push_remote_mismatch",
        }
    }
}

/// 推送成功后的事实。远端 ref 是**读回来的**，不是本地值的复制。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct PushReceipt {
    pub(crate) remote: String,
    pub(crate) branch: String,
    pub(crate) local_commit: String,
    pub(crate) remote_commit: String,
}

fn git(repo: &Path, args: &[&str]) -> Result<(bool, String, String), PushRefusal> {
    let output = Command::new("git")
        .current_dir(repo)
        .arg("-c")
        .arg("core.hooksPath=/dev/null")
        .args(args)
        .output()
        .map_err(|_| PushRefusal::GitFailed)?;
    Ok((
        output.status.success(),
        String::from_utf8_lossy(&output.stdout).into_owned(),
        String::from_utf8_lossy(&output.stderr).into_owned(),
    ))
}

/// 受保护分支：任务分支不该直接落到这些名字上。
fn protected_branch(branch: &str) -> bool {
    matches!(branch, "main" | "master" | "HEAD" | "release" | "trunk")
}

fn worktree_is_clean(repo: &Path) -> Result<bool, PushRefusal> {
    let (ok, stdout, _) = git(repo, &["status", "--porcelain=v1"])?;
    if !ok {
        return Err(PushRefusal::GitFailed);
    }
    Ok(stdout.trim().is_empty())
}

/// 把 `branch` 推到 `remote` 的同名分支，并**读回远端 ref 核对**。
///
/// 没有 force 参数。这不是遗漏：force 推送会让别人的提交消失，
/// 而这里没有「确实需要」的场景——任务分支要改写历史，就该换一个分支名。
pub(crate) fn push_branch(
    repo: &Path,
    remote: &str,
    branch: &str,
    allowed_remotes: &[&str],
) -> Result<PushReceipt, PushRefusal> {
    if !allowed_remotes.iter().any(|allowed| *allowed == remote) {
        return Err(PushRefusal::RemoteNotAllowed);
    }
    if !crate::git_names::branch_is_safe(branch) || protected_branch(branch) {
        return Err(PushRefusal::UnsafeBranch);
    }
    if !worktree_is_clean(repo)? {
        return Err(PushRefusal::WorktreeDirty);
    }
    // 本地分支必须存在；否则 git 会去推远端同名分支或报一句难懂的话。
    let (has_branch, _, _) = git(
        repo,
        &[
            "rev-parse",
            "--verify",
            "--quiet",
            &format!("refs/heads/{branch}"),
        ],
    )?;
    if !has_branch {
        return Err(PushRefusal::UnknownBranch);
    }
    let (ok, local_out, _) = git(repo, &["rev-parse", &format!("refs/heads/{branch}")])?;
    if !ok {
        return Err(PushRefusal::GitFailed);
    }
    let local_commit = local_out.trim().to_owned();

    let (pushed, _, stderr) = git(
        repo,
        &[
            "push",
            remote,
            &format!("refs/heads/{branch}:refs/heads/{branch}"),
        ],
    )?;
    if !pushed {
        // 非快进被拒会走到这里。不重试、不 force，原因原样报出去由调用方决定。
        let _ = stderr;
        return Err(PushRefusal::GitFailed);
    }

    // 独立复核：让远端自己说它的 ref 是什么，而不是相信刚推上去的值。
    let (listed, listing, _) = git(repo, &["ls-remote", "--heads", remote, branch])?;
    if !listed {
        return Err(PushRefusal::GitFailed);
    }
    let remote_commit = listing
        .lines()
        .find_map(|line| {
            let mut parts = line.split_whitespace();
            let commit = parts.next()?;
            let reference = parts.next()?;
            if reference == format!("refs/heads/{branch}") {
                Some(commit.to_owned())
            } else {
                None
            }
        })
        .ok_or(PushRefusal::RemoteMismatch)?;
    if remote_commit != local_commit {
        return Err(PushRefusal::RemoteMismatch);
    }

    Ok(PushReceipt {
        remote: remote.to_owned(),
        branch: branch.to_owned(),
        local_commit,
        remote_commit,
    })
}

/// 远端上是否已经有这条分支（只看存在，不比指向）。
///
/// 与 `push_branch` 的复核分开是有意的：那边比的是「推上去的就是本地这个提交」，
/// 这里只回答「远端有没有这条分支」——造 PR 载荷时后者才是前提。
pub(crate) fn is_branch_on_remote(
    repo: &Path,
    remote: &str,
    branch: &str,
) -> Result<bool, PushRefusal> {
    if !crate::git_names::branch_is_safe(branch) {
        return Err(PushRefusal::UnsafeBranch);
    }
    let (ok, stdout, _) = git(repo, &["ls-remote", "--heads", remote, branch])?;
    if !ok {
        return Err(PushRefusal::GitFailed);
    }
    Ok(stdout.lines().any(|line| {
        line.split_whitespace()
            .nth(1)
            .is_some_and(|reference| reference == format!("refs/heads/{branch}"))
    }))
}
#[cfg(test)]
mod push_tests {
    use super::*;
    use std::sync::atomic::{AtomicU64, Ordering};

    static PUSH_COUNTER: AtomicU64 = AtomicU64::new(0);

    struct Workspace {
        base: std::path::PathBuf,
        repo: std::path::PathBuf,
    }

    impl Workspace {
        fn new(name: &str) -> Self {
            let unique = PUSH_COUNTER.fetch_add(1, Ordering::SeqCst);
            let base = std::env::temp_dir()
                .join(format!("ai-push-{name}-{}-{unique}", std::process::id()));
            let _ = std::fs::remove_dir_all(&base);
            let repo = base.join("repo");
            std::fs::create_dir_all(&repo).expect("repo dir");
            let workspace = Self { base, repo };
            workspace.git_at(
                workspace.repo.clone(),
                &["init", "--quiet", "--initial-branch=main"],
            );
            workspace.git_at(
                workspace.base.clone(),
                &["init", "--quiet", "--bare", "remote.git"],
            );
            workspace.git(&["remote", "add", "origin", "../remote.git"]);
            workspace.commit("seed.txt", "base\n", "seed");
            workspace
        }

        fn git_at(&self, dir: std::path::PathBuf, args: &[&str]) -> String {
            let output = Command::new("git")
                .current_dir(dir)
                .args([
                    "-c",
                    "user.email=p@example.invalid",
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

        fn branch_with(&self, branch: &str, file: &str, body: &str) {
            self.git(&["checkout", "--quiet", "-b", branch]);
            self.commit(file, body, &format!("add {file}"));
            self.git(&["checkout", "--quiet", "main"]);
        }

        fn remote_branch(&self, branch: &str) -> Option<String> {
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
    }

    impl Drop for Workspace {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.base);
        }
    }

    #[test]
    fn a_task_branch_is_pushed_and_the_remote_ref_is_read_back() {
        let workspace = Workspace::new("push");
        workspace.branch_with("task-1", "a.txt", "x\n");
        let local = workspace
            .git(&["rev-parse", "refs/heads/task-1"])
            .trim()
            .to_owned();
        let receipt = push_branch(&workspace.repo, "origin", "task-1", &["origin"]).expect("push");
        assert_eq!(receipt.local_commit, local);
        assert_eq!(receipt.remote_commit, local);
        assert_eq!(
            workspace.remote_branch("task-1").as_deref(),
            Some(local.as_str())
        );
    }

    #[test]
    fn an_unlisted_remote_is_refused() {
        let workspace = Workspace::new("remote");
        workspace.branch_with("task-1", "a.txt", "x\n");
        assert_eq!(
            push_branch(&workspace.repo, "upstream", "task-1", &["origin"]),
            Err(PushRefusal::RemoteNotAllowed)
        );
        assert_eq!(
            push_branch(&workspace.repo, "origin", "task-1", &[]),
            Err(PushRefusal::RemoteNotAllowed),
            "允许清单为空时仍然推了"
        );
    }

    #[test]
    fn protected_and_unsafe_branch_names_are_refused() {
        let workspace = Workspace::new("branch");
        for bad in ["main", "master", "release", "HEAD", "", "-x", "a..b", "a b"] {
            assert!(
                matches!(
                    push_branch(&workspace.repo, "origin", bad, &["origin"]),
                    Err(PushRefusal::UnsafeBranch)
                ),
                "不该被接受的分支名：{bad:?}"
            );
        }
        assert_eq!(workspace.remote_branch("main"), None, "main 被推上去了");
    }

    #[test]
    fn a_dirty_worktree_is_refused() {
        let workspace = Workspace::new("dirty");
        workspace.branch_with("task-1", "a.txt", "x\n");
        std::fs::write(workspace.repo.join("draft.txt"), b"unsaved").expect("write");
        assert_eq!(
            push_branch(&workspace.repo, "origin", "task-1", &["origin"]),
            Err(PushRefusal::WorktreeDirty)
        );
        assert_eq!(workspace.remote_branch("task-1"), None);
    }

    #[test]
    fn a_branch_that_does_not_exist_locally_is_refused() {
        let workspace = Workspace::new("missing");
        assert_eq!(
            push_branch(&workspace.repo, "origin", "task-404", &["origin"]),
            Err(PushRefusal::UnknownBranch)
        );
    }

    #[test]
    fn a_non_fast_forward_push_is_refused_and_the_remote_keeps_already_pushed_commits() {
        // 别人已经推了更新的提交：我们的推送必须被拒，且远端保持别人的版本。
        // 「不 force」这条值钱的地方就在这里——force 会把对方那条提交抹掉。
        let workspace = Workspace::new("nonff");
        workspace.branch_with("task-1", "a.txt", "mine\n");
        push_branch(&workspace.repo, "origin", "task-1", &["origin"]).expect("first push");

        let other = workspace.base.join("other");
        workspace.git_at(
            workspace.base.clone(),
            &[
                "clone",
                "--quiet",
                "remote.git",
                other.to_str().expect("path"),
            ],
        );
        workspace.git_at(other.clone(), &["checkout", "--quiet", "task-1"]);
        std::fs::write(other.join("theirs.txt"), b"theirs\n").expect("write");
        workspace.git_at(other.clone(), &["add", "theirs.txt"]);
        workspace.git_at(other.clone(), &["commit", "--quiet", "-m", "theirs"]);
        workspace.git_at(other.clone(), &["push", "--quiet", "origin", "task-1"]);
        let theirs = workspace.remote_branch("task-1");

        // 本地改写历史（amend），于是推送必然非快进。
        workspace.git(&["checkout", "--quiet", "task-1"]);
        workspace.git(&["commit", "--quiet", "--amend", "-m", "mine rewritten"]);
        let outcome = push_branch(&workspace.repo, "origin", "task-1", &["origin"]);
        assert!(outcome.is_err(), "非快进推送被当成成功了");
        assert_eq!(workspace.remote_branch("task-1"), theirs, "远端被改写了");
    }

    #[test]
    fn a_push_that_does_not_land_on_the_remote_is_reported_as_a_mismatch() {
        // 推送退出码 0 不等于远端 ref 就更新了。真实现场：镜像/受保护分支策略/
        // 服务端钩子把刚推上去的 ref 又撤了回去。只信退出码就会报「推送成功」。
        let workspace = Workspace::new("mismatch");
        workspace.branch_with("task-1", "a.txt", "x\n");
        // 服务端钩子：收下推送之后立刻把这条 ref 删掉。
        let hooks = workspace.base.join("remote.git/hooks");
        std::fs::create_dir_all(&hooks).expect("hooks dir");
        let hook = hooks.join("post-receive");
        std::fs::write(&hook, b"#!/bin/sh\ngit update-ref -d refs/heads/task-1\n")
            .expect("write hook");
        let mut permissions = std::fs::metadata(&hook).expect("stat").permissions();
        std::os::unix::fs::PermissionsExt::set_mode(&mut permissions, 0o755);
        std::fs::set_permissions(&hook, permissions).expect("chmod");

        let outcome = push_branch(&workspace.repo, "origin", "task-1", &["origin"]);
        assert_eq!(
            outcome,
            Err(PushRefusal::RemoteMismatch),
            "推送没落到远端却报成功了"
        );
        assert_eq!(workspace.remote_branch("task-1"), None);
    }
    #[test]
    fn worktree_remote_refusal_strings_are_distinct() {
        let all = [
            PushRefusal::RemoteNotAllowed,
            PushRefusal::UnsafeBranch,
            PushRefusal::WorktreeDirty,
            PushRefusal::UnknownBranch,
            PushRefusal::GitFailed,
            PushRefusal::RemoteMismatch,
        ];
        let mut seen: Vec<&str> = all.iter().map(|refusal| refusal.as_str()).collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before, "拒绝原因有重名");
    }
}
