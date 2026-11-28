//! 分支改动摘要：给 PR 用的、有界的、确定性的差异描述（TASK-07）。
//!
//! 需求原文里的「PR / 其他 Git 服务 / 自托管仓库」：上一片解决了把分支**送出去**，
//! 这一片解决「送出去之后要人看什么」。审阅者读的第一样东西就是改动摘要，
//! 而摘要最容易出的三个毛病都在这里钉住：
//!
//! 1. **悄悄截断**。改动一多就截一半、末尾不说明，读的人会以为那就是全部。
//!    所以超限时**拒绝**并说清超了多少，不产出一份看起来完整的残摘要。
//! 2. **二进制文件当文本算**。`numstat` 对二进制给的是 `-`，把它当 0 行会让摘要骗人。
//!    这类文件单独计数并列出路径。
//! 3. **顺序不稳**。同样的分支两次生成不同的摘要，评审记录就没法对比。

use std::path::Path;
use std::process::Command;

/// 生成摘要被拒的原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum SummaryRefusal {
    /// 基线不是 head 的祖先：这不是一段「本分支新增」的范围。
    BaseNotAncestor,
    /// 没有任何改动（空 PR）。
    NoChanges,
    /// 改动超出上限。
    TooLarge,
    /// 提交数超出上限。
    TooManyCommits,
    /// 参数不安全（ref 名像选项）。
    UnsafeRef,
    /// git 命令失败。
    GitFailed,
}

impl SummaryRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::BaseNotAncestor => "summary_base_not_ancestor",
            Self::NoChanges => "summary_no_changes",
            Self::TooLarge => "summary_too_large",
            Self::TooManyCommits => "summary_too_many_commits",
            Self::UnsafeRef => "summary_unsafe_ref",
            Self::GitFailed => "summary_git_failed",
        }
    }
}

/// 上限。取整不取巧：超了就拒绝，不按比例缩。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) struct SummaryLimits {
    pub(crate) max_files: usize,
    pub(crate) max_commits: usize,
    pub(crate) max_total_lines: u64,
}

impl Default for SummaryLimits {
    fn default() -> Self {
        Self {
            max_files: 200,
            max_commits: 100,
            max_total_lines: 20_000,
        }
    }
}

/// 单个文件的改动。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct FileChange {
    pub(crate) path: String,
    pub(crate) added: u64,
    pub(crate) removed: u64,
    /// 二进制文件：`added`/`removed` 恒为 0，必须单独标记，否则看起来像「没改」。
    pub(crate) binary: bool,
}

/// 一份摘要。字段都是**数出来的**，不是估的。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct BranchSummary {
    pub(crate) commits: Vec<String>,
    pub(crate) files: Vec<FileChange>,
    pub(crate) added: u64,
    pub(crate) removed: u64,
    pub(crate) binary_files: usize,
}

fn git(repo: &Path, args: &[&str]) -> Result<(bool, String), SummaryRefusal> {
    let output = Command::new("git")
        .current_dir(repo)
        .arg("-c")
        .arg("core.hooksPath=/dev/null")
        .args(args)
        .output()
        .map_err(|_| SummaryRefusal::GitFailed)?;
    Ok((
        output.status.success(),
        String::from_utf8_lossy(&output.stdout).into_owned(),
    ))
}

/// 按路径排序，保证同一分支两次生成同样的摘要。
///
/// 实测 git 的 `diff --numstat` 输出**本身就是按路径排序的**，所以这一步在常见路径上是空转。
/// 留着它的理由不是「git 会乱」，而是「排序规则要由我们决定」——换 diff 参数、
/// 换 git 版本、或者将来合并多段 diff 时，顺序不能跟着底层工具变。
/// 也正因为常见路径空转，这里的变异**看不出差别**；只有直接喂乱序输入才验得到。
fn order_files(files: &mut [FileChange]) {
    files.sort_by(|left, right| left.path.cmp(&right.path));
}

/// 生成 `base..head` 的改动摘要。
///
/// 顺序：先验参数 → 验「base 是 head 的祖先」→ 数提交 → 数文件与行数 → 判上限。
/// 上限判断放在**数完之后**：先数清楚再决定拒绝，比边读边截靠谱。
pub(crate) fn summarize(
    repo: &Path,
    base: &str,
    head: &str,
    limits: SummaryLimits,
) -> Result<BranchSummary, SummaryRefusal> {
    if !crate::git_names::ref_is_safe(base) || !crate::git_names::ref_is_safe(head) {
        return Err(SummaryRefusal::UnsafeRef);
    }
    // 不是祖先就不是「本分支新增」的范围——那样的摘要把别人的改动算进来。
    let (ancestor_ok, _) = git(repo, &["merge-base", "--is-ancestor", base, head])?;
    if !ancestor_ok {
        return Err(SummaryRefusal::BaseNotAncestor);
    }

    let (commits_ok, commits_out) = git(
        repo,
        &["rev-list", "--no-merges", &format!("{base}..{head}")],
    )?;
    if !commits_ok {
        return Err(SummaryRefusal::GitFailed);
    }
    let commits: Vec<String> = commits_out
        .lines()
        .map(|line| line.trim().to_owned())
        .filter(|line| !line.is_empty())
        .collect();
    if commits.is_empty() {
        return Err(SummaryRefusal::NoChanges);
    }
    if commits.len() > limits.max_commits {
        return Err(SummaryRefusal::TooManyCommits);
    }

    let (files_ok, numstat) = git(repo, &["diff", "--numstat", base, head])?;
    if !files_ok {
        return Err(SummaryRefusal::GitFailed);
    }
    let mut files = Vec::new();
    let mut added = 0u64;
    let mut removed = 0u64;
    let mut binary_files = 0usize;
    for line in numstat.lines() {
        let line = line.trim_end();
        if line.is_empty() {
            continue;
        }
        let mut parts = line.splitn(3, '\t');
        let add = parts.next().unwrap_or_default();
        let del = parts.next().unwrap_or_default();
        let path = parts.next().unwrap_or_default().to_owned();
        if path.is_empty() {
            continue;
        }
        let binary = add == "-" || del == "-";
        let file = if binary {
            binary_files += 1;
            FileChange {
                path,
                added: 0,
                removed: 0,
                binary: true,
            }
        } else {
            let add: u64 = add.parse().map_err(|_| SummaryRefusal::GitFailed)?;
            let del: u64 = del.parse().map_err(|_| SummaryRefusal::GitFailed)?;
            added += add;
            removed += del;
            FileChange {
                path,
                added: add,
                removed: del,
                binary: false,
            }
        };
        files.push(file);
    }
    // 排序：同样的分支两次生成必须一模一样，评审记录才能对比。
    order_files(&mut files);

    if files.len() > limits.max_files || added.saturating_add(removed) > limits.max_total_lines {
        return Err(SummaryRefusal::TooLarge);
    }

    Ok(BranchSummary {
        commits,
        files,
        added,
        removed,
        binary_files,
    })
}

#[cfg(test)]
mod summary_tests {
    use super::*;
    use std::sync::atomic::{AtomicU64, Ordering};

    #[test]
    fn summary_rejects_range_expressions_before_reading_git_state() {
        let repo = Repo::new("range-input");
        for (base, head) in [("main..HEAD", "HEAD"), ("main", "HEAD...main")] {
            assert_eq!(
                summarize(&repo.dir, base, head, SummaryLimits::default()),
                Err(SummaryRefusal::UnsafeRef),
                "range input reached the Git commands: {base} / {head}"
            );
        }
    }

    static SUMMARY_COUNTER: AtomicU64 = AtomicU64::new(0);

    struct Repo {
        base: std::path::PathBuf,
        dir: std::path::PathBuf,
    }

    impl Repo {
        fn new(name: &str) -> Self {
            let unique = SUMMARY_COUNTER.fetch_add(1, Ordering::SeqCst);
            let base = std::env::temp_dir()
                .join(format!("ai-summary-{name}-{}-{unique}", std::process::id()));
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
                    "user.email=q@example.invalid",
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
            std::fs::write(self.dir.join(file), body).expect("write");
            self.git(&["add", file]);
            self.git(&["commit", "--quiet", "-m", message]);
        }

        fn head(&self) -> String {
            self.git(&["rev-parse", "HEAD"]).trim().to_owned()
        }
    }

    impl Drop for Repo {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.base);
        }
    }

    #[test]
    fn a_small_branch_summarises_commits_files_and_lines() {
        let repo = Repo::new("small");
        let base = repo.head();
        repo.git(&["checkout", "--quiet", "-b", "task-1"]);
        repo.commit("a.txt", "one\ntwo\n", "add a");
        repo.commit("b.txt", "three\n", "add b");
        let head = repo.head();

        let summary =
            summarize(&repo.dir, &base, &head, SummaryLimits::default()).expect("summary");
        assert_eq!(summary.commits.len(), 2);
        assert_eq!(summary.files.len(), 2);
        assert_eq!(summary.added, 3);
        assert_eq!(summary.removed, 0);
        assert_eq!(summary.binary_files, 0);
    }

    #[test]
    fn the_summary_is_deterministically_ordered_by_path() {
        let repo = Repo::new("order");
        let base = repo.head();
        repo.git(&["checkout", "--quiet", "-b", "task-1"]);
        repo.commit("z.txt", "z\n", "add z");
        repo.commit("a.txt", "a\n", "add a");
        let head = repo.head();
        let first = summarize(&repo.dir, &base, &head, SummaryLimits::default()).expect("first");
        let second = summarize(&repo.dir, &base, &head, SummaryLimits::default()).expect("second");
        assert_eq!(first, second);
        let paths: Vec<&str> = first.files.iter().map(|file| file.path.as_str()).collect();
        let mut sorted = paths.clone();
        sorted.sort_unstable();
        assert_eq!(paths, sorted, "文件顺序不稳定");
    }

    #[test]
    fn a_binary_file_is_counted_as_binary_not_as_zero_lines() {
        // 把二进制当 0 行算，摘要就会说「这个文件没改」，那是骗人。
        let repo = Repo::new("binary");
        let base = repo.head();
        repo.git(&["checkout", "--quiet", "-b", "task-1"]);
        std::fs::write(repo.dir.join("blob.bin"), [0u8, 1, 2, 0, 255, 13, 10]).expect("write");
        repo.git(&["add", "blob.bin"]);
        repo.git(&["commit", "--quiet", "-m", "add binary"]);
        let head = repo.head();

        let summary =
            summarize(&repo.dir, &base, &head, SummaryLimits::default()).expect("summary");
        let binary = summary
            .files
            .iter()
            .find(|file| file.path == "blob.bin")
            .expect("binary file listed");
        assert!(binary.binary, "二进制文件没被标记");
        assert_eq!(summary.binary_files, 1);
        assert_eq!(binary.added, 0);
    }

    #[test]
    fn an_empty_range_is_refused_rather_than_summarised_as_zero() {
        let repo = Repo::new("empty");
        let head = repo.head();
        assert_eq!(
            summarize(&repo.dir, &head, &head, SummaryLimits::default()),
            Err(SummaryRefusal::NoChanges)
        );
    }

    #[test]
    fn a_base_that_is_not_an_ancestor_is_refused() {
        // 两份不同历史之间没有「本分支新增」，算出来会把别人的改动算进来。
        let repo = Repo::new("diverged");
        repo.git(&["checkout", "--quiet", "-b", "task-1"]);
        repo.commit("a.txt", "a\n", "add a");
        let task = repo.head();
        repo.git(&["checkout", "--quiet", "main"]);
        repo.commit("b.txt", "b\n", "add b");
        let main = repo.head();
        assert_eq!(
            summarize(&repo.dir, &task, &main, SummaryLimits::default()),
            Err(SummaryRefusal::BaseNotAncestor)
        );
    }

    #[test]
    fn exceeding_the_limits_is_refused_instead_of_silently_truncated() {
        let repo = Repo::new("limits");
        let base = repo.head();
        repo.git(&["checkout", "--quiet", "-b", "task-1"]);
        repo.commit("a.txt", "one\n", "add a");
        repo.commit("b.txt", "two\n", "add b");
        let head = repo.head();
        let strict = SummaryLimits {
            max_files: 1,
            max_commits: 100,
            max_total_lines: 20_000,
        };
        assert_eq!(
            summarize(&repo.dir, &base, &head, strict),
            Err(SummaryRefusal::TooLarge),
            "超限被悄悄截断了"
        );
        let commit_strict = SummaryLimits {
            max_files: 200,
            max_commits: 1,
            max_total_lines: 20_000,
        };
        assert_eq!(
            summarize(&repo.dir, &base, &head, commit_strict),
            Err(SummaryRefusal::TooManyCommits)
        );
    }

    #[test]
    fn order_files_puts_paths_in_a_stable_order() {
        // git 的 numstat 输出本身按路径有序，所以端到端用例看不出排序逻辑的差别。
        // 直接喂乱序输入，才能验「排序规则由我们决定」这件事真的生效。
        let mut files = vec![
            FileChange {
                path: "z.txt".to_owned(),
                added: 1,
                removed: 0,
                binary: false,
            },
            FileChange {
                path: "a/b.txt".to_owned(),
                added: 2,
                removed: 0,
                binary: false,
            },
            FileChange {
                path: "a.txt".to_owned(),
                added: 3,
                removed: 0,
                binary: false,
            },
        ];
        order_files(&mut files);
        let paths: Vec<&str> = files.iter().map(|file| file.path.as_str()).collect();
        assert_eq!(paths, vec!["a.txt", "a/b.txt", "z.txt"]);
    }

    #[test]
    fn summary_refusal_strings_are_distinct() {
        let all = [
            SummaryRefusal::BaseNotAncestor,
            SummaryRefusal::NoChanges,
            SummaryRefusal::TooLarge,
            SummaryRefusal::TooManyCommits,
            SummaryRefusal::UnsafeRef,
            SummaryRefusal::GitFailed,
        ];
        let mut seen: Vec<&str> = all.iter().map(|refusal| refusal.as_str()).collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before, "拒绝原因有重名");
    }
}
