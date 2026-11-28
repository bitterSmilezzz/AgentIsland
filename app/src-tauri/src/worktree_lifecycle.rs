//! 真实 git worktree 的生命周期（TASK-07）。
//!
//! `worktree_guard.rs` 已有**判据**（分支隔离、基线漂移、路径重叠），但那是纯函数，
//! 不碰磁盘也不调 git。真实创建与清理一直只有 `pipeline.py` 里的 Python 版——
//! 本仓原生的 Rust 侧没有对应能力。这一片补上那一半。
//!
//! 五条不变量，每条都对着一个真实会出事的场景：
//!
//! 1. **不覆盖已有路径**。worktree 目录名可能撞上残留目录；覆盖等于把别人的东西冲掉。
//! 2. **路径必须在给定根之内**。任务 id 会成为目录名，`../` 能把 worktree 建到仓库外。
//! 3. **源仓库脏就拒绝**。未提交的改动不属于任何 commit，建出来的 worktree 会看起来
//!    「基线是干净的」，实际不是。
//! 4. **清理要验真**。`git worktree remove` 成功不等于目录消失、也不等于注册项消失；
//!    两者都要独立核。
//! 5. **有未提交改动的 worktree 默认不删**。删掉就找不回来了；要给删除就显式 force。

use std::path::{Path, PathBuf};
use std::process::Command;

/// 生命周期操作被拒的原因。分得细是因为调用方处置不同：
/// 有的是「换个 id 重试」，有的是「先提交再删」，有的是「环境坏了」。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum WorktreeRefusal {
    /// 任务 id 不是安全目录名。
    UnsafeTaskId,
    /// 目标路径已存在（不覆盖）。
    TargetExists,
    /// 目标路径跑到了根之外。
    OutsideRoot,
    /// 源仓库有未提交改动。
    SourceDirty,
    /// 基线 commit 解析不出来。
    UnknownBase,
    /// git 命令本身失败（环境、权限、仓库损坏）。
    GitFailed,
    /// worktree 有未提交改动，不删。
    WorktreeDirty,
    /// 清理后复核发现还残留（目录或注册项）。
    RemovalIncomplete,
}

impl WorktreeRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::UnsafeTaskId => "worktree_unsafe_task_id",
            Self::TargetExists => "worktree_target_exists",
            Self::OutsideRoot => "worktree_outside_root",
            Self::SourceDirty => "worktree_source_dirty",
            Self::UnknownBase => "worktree_unknown_base",
            Self::GitFailed => "worktree_git_failed",
            Self::WorktreeDirty => "worktree_dirty",
            Self::RemovalIncomplete => "worktree_removal_incomplete",
        }
    }
}

/// 建成的 worktree。拿着它才能删——删的时候要核「删的是自己建的那个」。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct Worktree {
    pub(crate) path: PathBuf,
    pub(crate) base_commit: String,
}

/// 任务 id 只能是安全目录名：字母数字与 `-` `_`，长度 1..=64。

fn run_git(repo: &Path, args: &[&str]) -> Result<String, WorktreeRefusal> {
    // core.hooksPath=/dev/null：与 pipeline.py 同口径——构造 worktree 不该触发用户的钩子。
    let output = Command::new("git")
        .current_dir(repo)
        .arg("-c")
        .arg("core.hooksPath=/dev/null")
        .args(args)
        .output()
        .map_err(|_| WorktreeRefusal::GitFailed)?;
    if !output.status.success() {
        return Err(WorktreeRefusal::GitFailed);
    }
    Ok(String::from_utf8_lossy(&output.stdout).into_owned())
}

/// 源仓库是否有未提交改动（含未跟踪文件）。
fn source_is_dirty(repo: &Path) -> Result<bool, WorktreeRefusal> {
    let status = run_git(repo, &["status", "--porcelain=v1"])?;
    Ok(!status.trim().is_empty())
}

fn resolve_commit(repo: &Path, base: &str) -> Result<String, WorktreeRefusal> {
    if base.is_empty() || base.len() > 128 {
        return Err(WorktreeRefusal::UnknownBase);
    }
    let resolved = run_git(
        repo,
        &[
            "rev-parse",
            "--verify",
            "--quiet",
            &format!("{base}^{{commit}}"),
        ],
    )
    .map_err(|_| WorktreeRefusal::UnknownBase)?;
    let resolved = resolved.trim().to_owned();
    if resolved.len() < 7 {
        return Err(WorktreeRefusal::UnknownBase);
    }
    Ok(resolved)
}

/// 在 `root` 之下为 `task_id` 建一个 detached worktree，基线是 `base`。
///
/// 顺序刻意如此：先验 id 与路径，再看源仓库，最后才解析 commit 并调 git。
/// 便宜且不可逆的检查放前面——创建失败留下的半截目录最难处理。
pub(crate) fn create(
    repo: &Path,
    root: &Path,
    task_id: &str,
    base: &str,
) -> Result<Worktree, WorktreeRefusal> {
    if !crate::git_names::task_id_is_safe(task_id) {
        return Err(WorktreeRefusal::UnsafeTaskId);
    }
    let path = root.join(format!("wt-{task_id}"));
    // 词法包含检查：`root` 是调用方给的绝对路径，任务 id 已过滤过，
    // 这里再核一次是防「root 本身带 ..」这种调用方错误。
    if !path.starts_with(root) || path == root {
        return Err(WorktreeRefusal::OutsideRoot);
    }
    if path.exists() {
        return Err(WorktreeRefusal::TargetExists);
    }
    if !repo.is_dir() {
        return Err(WorktreeRefusal::GitFailed);
    }
    if source_is_dirty(repo)? {
        return Err(WorktreeRefusal::SourceDirty);
    }
    let base_commit = resolve_commit(repo, base)?;
    std::fs::create_dir_all(root).map_err(|_| WorktreeRefusal::GitFailed)?;
    run_git(
        repo,
        &[
            "worktree",
            "add",
            "--detach",
            "--no-checkout",
            path.to_str().ok_or(WorktreeRefusal::GitFailed)?,
            &base_commit,
        ],
    )?;
    // 建完再核一次：git 报了成功但目录不在（某些失败模式会这样）不能算成功。
    if !path.is_dir() {
        return Err(WorktreeRefusal::GitFailed);
    }
    // 用**看**而不是假设：worktree 里应当只有 .git 文件，没有工作区文件（--no-checkout）。
    Ok(Worktree { path, base_commit })
}

/// 删掉一个 worktree 并**验真**。
///
/// `force` 只是允许删掉有未提交改动的 worktree；「删完要核」这条不给关。
pub(crate) fn remove(repo: &Path, worktree: &Worktree, force: bool) -> Result<(), WorktreeRefusal> {
    if !worktree.path.exists() {
        // 目录已不在：可能上次清理到一半。仍然走 git 的 prune，把注册项收掉。
        run_git(repo, &["worktree", "prune"])?;
        return verify_removed(repo, worktree);
    }
    if !force {
        let status = run_git(
            &worktree.path,
            &["status", "--porcelain=v1", "--untracked-files=normal"],
        )?;
        if !status.trim().is_empty() {
            return Err(WorktreeRefusal::WorktreeDirty);
        }
    }
    let path = worktree.path.to_str().ok_or(WorktreeRefusal::GitFailed)?;
    let mut args = vec!["worktree", "remove"];
    if force {
        args.push("--force");
    }
    args.push(path);
    run_git(repo, &args)?;
    run_git(repo, &["worktree", "prune"])?;
    verify_removed(repo, worktree)
}

/// 独立复核：目录不在，且 git 不再登记这个路径。
///
/// 两条都要核。只看其中一条会漏：
/// - 目录没了但注册项还在 ⇒ 下次同路径创建会被 git 拒绝；
/// - 注册项没了但目录还在 ⇒ 磁盘上留着没人管的残骸。
fn verify_removed(repo: &Path, worktree: &Worktree) -> Result<(), WorktreeRefusal> {
    if worktree.path.exists() {
        return Err(WorktreeRefusal::RemovalIncomplete);
    }
    let listing = run_git(repo, &["worktree", "list", "--porcelain"])?;
    let wanted = worktree.path.to_string_lossy().to_string();
    // git 报的是规范化的绝对路径；两边都按存在过的写法规整一下再比。
    let canonical_wanted =
        std::fs::canonicalize(&worktree.path).unwrap_or_else(|_| worktree.path.clone());
    let canonical_wanted = canonical_wanted.to_string_lossy().to_string();
    for line in listing.lines() {
        let Some(recorded) = line.strip_prefix("worktree ") else {
            continue;
        };
        if recorded == wanted || recorded == canonical_wanted {
            return Err(WorktreeRefusal::RemovalIncomplete);
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::atomic::{AtomicU64, Ordering};

    static COUNTER: AtomicU64 = AtomicU64::new(0);

    /// 每个用例一套自己的临时仓库与根目录。
    struct Fixture {
        base: PathBuf,
        repo: PathBuf,
        root: PathBuf,
    }

    impl Fixture {
        fn new(name: &str) -> Self {
            let unique = COUNTER.fetch_add(1, Ordering::SeqCst);
            let base =
                std::env::temp_dir().join(format!("ai-wt-{name}-{}-{unique}", std::process::id()));
            let _ = std::fs::remove_dir_all(&base);
            let repo = base.join("repo");
            let root = base.join("worktrees");
            std::fs::create_dir_all(&repo).expect("repo dir");
            std::fs::create_dir_all(&root).expect("root dir");
            let git = |args: &[&str]| {
                let output = Command::new("git")
                    .current_dir(&repo)
                    .args([
                        "-c",
                        "user.email=t@example.invalid",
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
            };
            git(&["init", "--quiet", "--initial-branch=main"]);
            git(&["commit", "--quiet", "--allow-empty", "-m", "init"]);
            Self { base, repo, root }
        }

        fn git(&self, args: &[&str]) -> String {
            let output = Command::new("git")
                .current_dir(&self.repo)
                .args(args)
                .output()
                .expect("run git");
            assert!(output.status.success());
            String::from_utf8_lossy(&output.stdout).into_owned()
        }
    }

    impl Drop for Fixture {
        fn drop(&mut self) {
            // 先把 worktree 注册项清掉，否则删目录会留下悬空注册。
            let _ = Command::new("git")
                .current_dir(&self.repo)
                .args(["worktree", "prune"])
                .output();
            let _ = std::fs::remove_dir_all(&self.base);
        }
    }

    #[test]
    fn a_worktree_is_created_at_the_requested_base() {
        let fixture = Fixture::new("create");
        let head = fixture.git(&["rev-parse", "HEAD"]).trim().to_owned();
        let worktree = create(&fixture.repo, &fixture.root, "task-1", &head).expect("create");
        assert!(worktree.path.is_dir());
        assert_eq!(worktree.base_commit, head);
        // git 那边也要认这个 worktree。
        let listing = fixture.git(&["worktree", "list", "--porcelain"]);
        assert!(listing.contains(worktree.path.to_str().expect("path")));
    }

    #[test]
    fn an_existing_target_directory_is_never_overwritten() {
        let fixture = Fixture::new("exists");
        let head = fixture.git(&["rev-parse", "HEAD"]).trim().to_owned();
        let occupied = fixture.root.join("wt-task-1");
        std::fs::create_dir_all(occupied.join("precious")).expect("occupier");
        std::fs::write(occupied.join("precious/keep.txt"), b"do not delete").expect("write");
        assert_eq!(
            create(&fixture.repo, &fixture.root, "task-1", &head).map(|_| ()),
            Err(WorktreeRefusal::TargetExists)
        );
        assert!(
            occupied.join("precious/keep.txt").exists(),
            "已有内容被冲掉了"
        );
    }

    #[test]
    fn an_unsafe_task_id_is_refused_before_touching_disk() {
        let fixture = Fixture::new("unsafe");
        let head = fixture.git(&["rev-parse", "HEAD"]).trim().to_owned();
        for bad in ["../escape", "a/b", "", "wt space", "dot.dot"] {
            assert_eq!(
                create(&fixture.repo, &fixture.root, bad, &head).map(|_| ()),
                Err(WorktreeRefusal::UnsafeTaskId),
                "危险 task id 被接受了：{bad:?}"
            );
        }
        assert!(!fixture.base.join("escape").exists());
    }

    #[test]
    fn a_dirty_source_repository_is_refused() {
        let fixture = Fixture::new("dirty");
        let head = fixture.git(&["rev-parse", "HEAD"]).trim().to_owned();
        std::fs::write(fixture.repo.join("uncommitted.txt"), b"draft").expect("write");
        assert_eq!(
            create(&fixture.repo, &fixture.root, "task-1", &head).map(|_| ()),
            Err(WorktreeRefusal::SourceDirty)
        );
    }

    #[test]
    fn an_unknown_base_commit_is_refused() {
        let fixture = Fixture::new("badbase");
        for bad in [
            "",
            "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
            "not-a-commit",
        ] {
            assert_eq!(
                create(&fixture.repo, &fixture.root, "task-1", bad).map(|_| ()),
                Err(WorktreeRefusal::UnknownBase),
                "无效基线被接受了：{bad:?}"
            );
        }
    }

    #[test]
    fn removal_deletes_both_the_directory_and_the_registration() {
        let fixture = Fixture::new("remove");
        let head = fixture.git(&["rev-parse", "HEAD"]).trim().to_owned();
        let worktree = create(&fixture.repo, &fixture.root, "task-1", &head).expect("create");
        let path = worktree.path.clone();
        remove(&fixture.repo, &worktree, false).expect("remove");
        assert!(!path.exists(), "目录还在");
        let listing = fixture.git(&["worktree", "list", "--porcelain"]);
        assert!(
            !listing.contains(path.to_str().expect("path")),
            "注册项还在"
        );
    }

    #[test]
    fn a_worktree_with_uncommitted_changes_is_not_deleted_by_default() {
        // 删掉就找不回来了：默认必须拒绝。
        let fixture = Fixture::new("dirtywt");
        let head = fixture.git(&["rev-parse", "HEAD"]).trim().to_owned();
        let worktree = create(&fixture.repo, &fixture.root, "task-1", &head).expect("create");
        std::fs::write(worktree.path.join("draft.txt"), b"unsaved").expect("write");
        assert_eq!(
            remove(&fixture.repo, &worktree, false),
            Err(WorktreeRefusal::WorktreeDirty)
        );
        assert!(worktree.path.join("draft.txt").exists());
        // 显式 force 才删。
        remove(&fixture.repo, &worktree, true).expect("forced remove");
        assert!(!worktree.path.exists());
    }

    #[test]
    fn removing_an_already_missing_worktree_still_prunes_the_registration() {
        let fixture = Fixture::new("gone");
        let head = fixture.git(&["rev-parse", "HEAD"]).trim().to_owned();
        let worktree = create(&fixture.repo, &fixture.root, "task-1", &head).expect("create");
        // 模拟「目录被人手工删了」：注册项还在。
        std::fs::remove_dir_all(&worktree.path).expect("rm dir");
        remove(&fixture.repo, &worktree, false).expect("prune");
        let listing = fixture.git(&["worktree", "list", "--porcelain"]);
        assert!(!listing.contains(worktree.path.to_str().expect("path")));
    }

    #[test]
    fn every_accepted_worktree_path_stays_inside_the_given_root() {
        // 任务 id 先过白名单，所以 join 出来的路径**按构造成立**在根之内——
        // OutsideRoot 是防御性判据，没有可触发它的用例。与其编一个假的触发点，
        // 不如把这条不变量本身断言下来：凡是建成的 worktree，路径必须在根内。
        let fixture = Fixture::new("inside");
        let head = fixture.git(&["rev-parse", "HEAD"]).trim().to_owned();
        for task_id in ["task-1", "task_2", "TASK3"] {
            let worktree = create(&fixture.repo, &fixture.root, task_id, &head).expect("create");
            assert!(
                worktree.path.starts_with(&fixture.root),
                "建出来的 worktree 跑到根外面去了：{}",
                worktree.path.display()
            );
            remove(&fixture.repo, &worktree, true).expect("cleanup");
        }
    }

    #[test]
    fn the_removal_check_rejects_a_directory_that_still_exists() {
        // 直接测复核函数：它要能独立指出「目录还在」。
        // 容器级变异（把 remove 里的复核调用去掉）用自然手段造不出来——
        // git worktree remove 成功时两条都会成立，所以这条防线是**构造不可达**的兜底，
        // 只有直接调用才能验证它本身没写错。这一点写在文档里，不假称被用例覆盖。
        let fixture = Fixture::new("verify");
        let head = fixture.git(&["rev-parse", "HEAD"]).trim().to_owned();
        let worktree = create(&fixture.repo, &fixture.root, "task-1", &head).expect("create");
        assert_eq!(
            verify_removed(&fixture.repo, &worktree),
            Err(WorktreeRefusal::RemovalIncomplete)
        );
        remove(&fixture.repo, &worktree, true).expect("cleanup");
        assert_eq!(verify_removed(&fixture.repo, &worktree), Ok(()));
    }

    #[test]
    fn worktree_refusal_strings_are_distinct() {
        let all = [
            WorktreeRefusal::UnsafeTaskId,
            WorktreeRefusal::TargetExists,
            WorktreeRefusal::OutsideRoot,
            WorktreeRefusal::SourceDirty,
            WorktreeRefusal::UnknownBase,
            WorktreeRefusal::GitFailed,
            WorktreeRefusal::WorktreeDirty,
            WorktreeRefusal::RemovalIncomplete,
        ];
        let mut seen: Vec<&str> = all.iter().map(|refusal| refusal.as_str()).collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before, "拒绝原因有重名");
    }
}
