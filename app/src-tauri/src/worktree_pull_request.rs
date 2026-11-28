//! 合并请求（PR）载荷的构造（TASK-07「PR / 其他 Git 服务」的收口）。
//!
//! 前几片已能回答：分支建好没有、改动是什么、推到远端没有、远端属于哪类托管。
//! 这一片把它们拼成**一份可交给托管服务的载荷**（标题 / 正文 / base / head），
//! 但**不发网络请求**——发请求要凭据，凭据不进这个模块。
//!
//! 拒绝的时机比生成更重要。四种情况下这份载荷一定不该被造出来：
//!
//! 1. **分支还没推到远端**。PR 的 head 是远端分支；本地有、远端没有时托管服务只会回 404，
//!    而调用方多半会把 404 理解成「仓库配错了」，白查半天。
//! 2. **远端是本地路径**。裸仓库没有 PR 概念，硬造一份载荷只会让人以为推送成功了。
//! 3. **没有改动**。空 PR 是噪音。
//! 4. **正文超限**。托管服务会截断，截断后的正文看着像完整描述——与摘要那条同一个理由：拒绝，不截断。
//!
//! 标题是唯一允许截断的字段：标题栏就那点宽度，且截断不会让人误判改动范围。

use std::path::Path;

/// 造载荷被拒的原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum PullRequestRefusal {
    /// head 分支没推到远端。
    HeadNotPushed,
    /// 远端是本地路径，没有 PR 概念。
    RemoteNotHosted,
    /// 没有改动。
    NoChanges,
    /// 正文超出上限。
    BodyTooLarge,
    /// 分支名不安全（空、像选项、base 与 head 相同）。
    UnsafeArgument,
    /// 远端地址解析不了（含带凭据的地址）。
    RemoteUnparsed,
    /// git 命令失败。
    GitFailed,
}

impl PullRequestRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::HeadNotPushed => "pr_head_not_pushed",
            Self::RemoteNotHosted => "pr_remote_not_hosted",
            Self::NoChanges => "pr_no_changes",
            Self::BodyTooLarge => "pr_body_too_large",
            Self::UnsafeArgument => "pr_unsafe_argument",
            Self::RemoteUnparsed => "pr_remote_unparsed",
            Self::GitFailed => "pr_git_failed",
        }
    }
}

/// 交给托管服务的载荷。正文里只有路径与计数，没有代码内容。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct PullRequestDraft {
    pub(crate) title: String,
    pub(crate) body: String,
    pub(crate) base: String,
    pub(crate) head: String,
    /// `github` / `gitlab` / `self_hosted`。
    pub(crate) hosting: &'static str,
}

/// 正文上限（字符）。按 200 个文件 + 100 条提交估：够用，且远大于常见 PR 描述。
const MAX_BODY_CHARS: usize = 60_000;
/// 标题上限：托管服务的标题栏就那么宽。
const MAX_TITLE_CHARS: usize = 120;

/// 从提交主题取标题：一行、去空白、超限截在字符边界上。
fn title_from(subject: &str) -> String {
    let one_line: String = subject
        .lines()
        .next()
        .unwrap_or_default()
        .trim()
        .chars()
        .take(MAX_TITLE_CHARS)
        .collect();
    if one_line.is_empty() {
        "task branch".to_owned()
    } else {
        one_line
    }
}

/// 正文上限校验。截断在这里是**不允许**的：截断后的正文看着像完整描述。
///
/// 单拎出来是因为真实语料很难造到 6 万字符（要几百个文件），
/// 而「截断 vs 拒绝」这个差别必须有用例盯住——只能直接喂长字符串验。
fn check_body(body: String) -> Result<String, PullRequestRefusal> {
    if body.chars().count() > MAX_BODY_CHARS {
        return Err(PullRequestRefusal::BodyTooLarge);
    }
    Ok(body)
}

fn render_body(summary: &crate::worktree_summary::BranchSummary) -> String {
    let mut body = String::new();
    body.push_str("## 改动\n\n");
    body.push_str(&format!(
        "{} 个文件，+{} / -{}\n\n",
        summary.files.len(),
        summary.added,
        summary.removed
    ));
    if summary.binary_files > 0 {
        body.push_str(&format!(
            "其中 {} 个二进制文件不计行数。\n\n",
            summary.binary_files
        ));
    }
    body.push_str("## 提交\n\n");
    for commit in &summary.commits {
        // 摘要里存的是完整哈希；正文里给短哈希就够，长哈希会把正文撑满。
        let short: String = commit.chars().take(8).collect();
        body.push_str(&format!("- {short}\n"));
    }
    body.push_str("\n## 文件\n\n");
    for file in &summary.files {
        if file.binary {
            body.push_str(&format!("- {}（二进制）\n", file.path));
        } else {
            body.push_str(&format!(
                "- {}（+{} / -{}）\n",
                file.path, file.added, file.removed
            ));
        }
    }
    body
}

fn first_subject(repo: &Path, base: &str, head: &str) -> Result<String, PullRequestRefusal> {
    let output = std::process::Command::new("git")
        .current_dir(repo)
        .arg("-c")
        .arg("core.hooksPath=/dev/null")
        .args([
            "log",
            "--no-merges",
            "--format=%s",
            "--reverse",
            &format!("{base}..{head}"),
        ])
        .output()
        .map_err(|_| PullRequestRefusal::GitFailed)?;
    if !output.status.success() {
        return Err(PullRequestRefusal::GitFailed);
    }
    Ok(String::from_utf8_lossy(&output.stdout)
        .lines()
        .next()
        .unwrap_or_default()
        .to_owned())
}

/// 造一份载荷。
///
/// 顺序：验参数 → 解析远端（顺带把带凭据的地址挡在外面）→ 判托管类型 →
/// 判 head 已推送 → 算摘要 → 判正文上限。
///
/// 「head 已推送」放在算摘要之前：没推的话，算出来的正文也没人看得到。
pub(crate) fn draft(
    repo: &Path,
    remote: &str,
    base: &str,
    head: &str,
    limits: crate::worktree_summary::SummaryLimits,
) -> Result<PullRequestDraft, PullRequestRefusal> {
    if !crate::git_names::branch_is_safe(base)
        || !crate::git_names::branch_is_safe(head)
        || base == head
    {
        return Err(PullRequestRefusal::UnsafeArgument);
    }
    let origin = crate::worktree_origin::read(repo, remote).map_err(|refusal| match refusal {
        crate::worktree_origin::RemoteRefusal::GitFailed => PullRequestRefusal::GitFailed,
        _ => PullRequestRefusal::RemoteUnparsed,
    })?;
    if origin.hosting == crate::worktree_origin::Hosting::Local {
        return Err(PullRequestRefusal::RemoteNotHosted);
    }

    let pushed = crate::worktree_remote::is_branch_on_remote(repo, remote, head)
        .map_err(|_| PullRequestRefusal::GitFailed)?;
    if !pushed {
        return Err(PullRequestRefusal::HeadNotPushed);
    }

    let summary =
        crate::worktree_summary::summarize(repo, base, head, limits).map_err(|refusal| {
            match refusal {
                crate::worktree_summary::SummaryRefusal::NoChanges => PullRequestRefusal::NoChanges,
                _ => PullRequestRefusal::GitFailed,
            }
        })?;

    let body = check_body(render_body(&summary))?;

    // 标题取第一条提交主题：PR 要描述「这个分支做了什么」，而第一条提交是作者写的意图，
    // 比自动拼出来的字符串可信。
    let title = title_from(&first_subject(repo, base, head)?);

    Ok(PullRequestDraft {
        title,
        body,
        base: base.to_owned(),
        head: head.to_owned(),
        hosting: origin.hosting.as_str(),
    })
}

#[cfg(test)]
mod pull_request_tests {
    use super::*;
    use crate::worktree_summary::SummaryLimits;
    use std::sync::atomic::{AtomicU64, Ordering};

    static PR_COUNTER: AtomicU64 = AtomicU64::new(0);

    struct Space {
        base: std::path::PathBuf,
        repo: std::path::PathBuf,
    }

    impl Space {
        fn new(name: &str) -> Self {
            let unique = PR_COUNTER.fetch_add(1, Ordering::SeqCst);
            let base = std::env::temp_dir()
                .join(format!("ai-prreq-{name}-{}-{unique}", std::process::id()));
            let _ = std::fs::remove_dir_all(&base);
            let repo = base.join("repo");
            std::fs::create_dir_all(&repo).expect("repo dir");
            let space = Self { base, repo };
            space.git(&["init", "--quiet", "--initial-branch=main"]);
            space.commit("seed.txt", "base\n", "seed");
            space
        }

        fn git(&self, args: &[&str]) -> String {
            self.git_in(self.repo.clone(), args)
        }

        fn git_in(&self, dir: std::path::PathBuf, args: &[&str]) -> String {
            let output = std::process::Command::new("git")
                .current_dir(dir)
                .args([
                    "-c",
                    "user.email=r@example.invalid",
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
            std::fs::write(self.repo.join(file), body).expect("write");
            self.git(&["add", file]);
            self.git(&["commit", "--quiet", "-m", message]);
        }

        /// 建一个 bare 远端（地址像 https，这样托管类型不是 Local）。
        fn remote(&self) -> &'static str {
            "origin"
        }

        fn head_of(&self, branch: &str) -> String {
            self.git(&["rev-parse", branch]).trim().to_owned()
        }
    }

    impl Drop for Space {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.base);
        }
    }

    /// 造一个「远端看起来像托管服务」的工作区：地址写 https，实际指向本地裸仓库。
    fn hosted_space(name: &str) -> Space {
        let space = Space::new(name);
        space.git_in(
            space.base.clone(),
            &["init", "--quiet", "--bare", "remote.git"],
        );
        // 地址用 https 形态（hosting 判定只看地址），实际 url 走 insteadOf 指向本地裸仓库。
        // insteadOf 的键形如 url.<base>.insteadOf；写错成多个参数会报 no action specified。
        space.git(&[
            "config",
            &format!("url.file://{}/remote.git.insteadOf", space.base.display()),
            "https://git.example.com/team/repo.git",
        ]);
        space.git(&[
            "remote",
            "add",
            "origin",
            "https://git.example.com/team/repo.git",
        ]);
        space
    }

    #[test]
    fn a_pushed_branch_yields_a_draft_with_title_body_and_branches() {
        let space = hosted_space("ok");
        space.git(&["checkout", "--quiet", "-b", "task/task-1"]);
        space.commit("a.txt", "one\ntwo\n", "add a");
        space.commit("b.txt", "three\n", "add b");
        space.git(&["push", "--quiet", "origin", "task/task-1"]);

        let draft = draft(
            &space.repo,
            space.remote(),
            "main",
            "task/task-1",
            SummaryLimits::default(),
        )
        .expect("draft");
        assert_eq!(draft.base, "main");
        assert_eq!(draft.head, "task/task-1");
        assert_eq!(draft.hosting, "self_hosted");
        // 标题取第一条提交主题（--reverse 后的第一条）。
        assert_eq!(draft.title, "add a");
        assert!(
            draft.body.contains("2 个文件"),
            "正文缺文件计数：{}",
            draft.body
        );
        assert!(draft.body.contains("a.txt"), "正文缺文件路径");
        assert!(draft.body.contains("## 提交"), "正文缺提交段");
    }

    #[test]
    fn an_unpushed_branch_is_refused_before_any_summary_is_computed() {
        let space = hosted_space("unpushed");
        space.git(&["checkout", "--quiet", "-b", "task/task-1"]);
        space.commit("a.txt", "x\n", "add a");
        assert_eq!(
            draft(
                &space.repo,
                space.remote(),
                "main",
                "task/task-1",
                SummaryLimits::default()
            ),
            Err(PullRequestRefusal::HeadNotPushed)
        );
    }

    #[test]
    fn a_local_remote_has_no_pull_requests() {
        // 裸仓库没有 PR 概念；硬造载荷会让人以为推送成功了。
        let space = Space::new("local");
        space.git_in(
            space.base.clone(),
            &["init", "--quiet", "--bare", "remote.git"],
        );
        space.git(&["remote", "add", "origin", "../remote.git"]);
        space.git(&["checkout", "--quiet", "-b", "task/task-1"]);
        space.commit("a.txt", "x\n", "add a");
        space.git(&["push", "--quiet", "origin", "task/task-1"]);
        assert_eq!(
            draft(
                &space.repo,
                "origin",
                "main",
                "task/task-1",
                SummaryLimits::default()
            ),
            Err(PullRequestRefusal::RemoteNotHosted)
        );
    }

    #[test]
    fn an_empty_branch_is_refused() {
        let space = hosted_space("empty");
        space.git(&["checkout", "--quiet", "-b", "task/task-1"]);
        space.git(&["push", "--quiet", "origin", "task/task-1"]);
        assert_eq!(
            draft(
                &space.repo,
                space.remote(),
                "main",
                "task/task-1",
                SummaryLimits::default()
            ),
            Err(PullRequestRefusal::NoChanges)
        );
    }

    #[test]
    fn unsafe_arguments_are_refused() {
        let space = hosted_space("unsafe");
        for (base, head) in [
            ("main", "main"),
            ("", "task/task-1"),
            ("main", "-x"),
            ("main", "a..b"),
        ] {
            assert_eq!(
                draft(&space.repo, "origin", base, head, SummaryLimits::default()),
                Err(PullRequestRefusal::UnsafeArgument),
                "不该被接受的参数：{base:?} / {head:?}"
            );
        }
    }

    #[test]
    fn a_title_is_cut_at_the_limit_but_the_body_is_never_cut() {
        // 标题栏窄，截断不误导；正文截断会让人以为改动就这么多。
        let long: String = std::iter::repeat('x').take(400).collect();
        let title = title_from(&long);
        assert_eq!(title.chars().count(), MAX_TITLE_CHARS);
        let space = hosted_space("title");
        space.git(&["checkout", "--quiet", "-b", "task/task-1"]);
        space.commit("a.txt", "x\n", &long);
        space.git(&["push", "--quiet", "origin", "task/task-1"]);
        let draft = draft(
            &space.repo,
            space.remote(),
            "main",
            "task/task-1",
            SummaryLimits::default(),
        )
        .expect("draft");
        assert_eq!(draft.title.chars().count(), MAX_TITLE_CHARS);
    }

    #[test]
    fn the_draft_is_deterministic() {
        let space = hosted_space("determinism");
        space.git(&["checkout", "--quiet", "-b", "task/task-1"]);
        space.commit("z.txt", "z\n", "add z");
        space.commit("a.txt", "a\n", "add a");
        space.git(&["push", "--quiet", "origin", "task/task-1"]);
        let first = draft(
            &space.repo,
            space.remote(),
            "main",
            "task/task-1",
            SummaryLimits::default(),
        )
        .expect("first");
        let second = draft(
            &space.repo,
            space.remote(),
            "main",
            "task/task-1",
            SummaryLimits::default(),
        )
        .expect("second");
        assert_eq!(first, second, "两次生成的载荷不同");
    }

    #[test]
    fn an_overlong_body_is_refused_rather_than_truncated() {
        // 真实语料要几百个文件才到 6 万字符，所以直接喂长度验这条判据。
        let ok = "x".repeat(MAX_BODY_CHARS);
        assert_eq!(check_body(ok.clone()).expect("刚好到上限应当放行"), ok);
        let too_long = "x".repeat(MAX_BODY_CHARS + 1);
        assert_eq!(
            check_body(too_long),
            Err(PullRequestRefusal::BodyTooLarge),
            "超限被截断而不是拒绝"
        );
    }

    #[test]
    fn a_branch_name_with_a_plus_can_be_pushed_and_gets_a_draft() {
        // 合并前 `worktree_remote` 允许 `+`、`worktree_pull_request` 不允许：
        // 同一个分支能推上去却造不出载荷。这条用例盯的就是两处结论一致。
        let space = hosted_space("plus");
        space.git(&["checkout", "--quiet", "-b", "feature/x+y"]);
        space.commit("a.txt", "x\n", "add a");
        space.git(&["push", "--quiet", "origin", "feature/x+y"]);
        let draft = draft(
            &space.repo,
            space.remote(),
            "main",
            "feature/x+y",
            SummaryLimits::default(),
        )
        .expect("带 + 的分支应当既能推也能造载荷");
        assert_eq!(draft.head, "feature/x+y");
    }
    #[test]
    fn pull_request_refusal_strings_are_distinct() {
        let all = [
            PullRequestRefusal::HeadNotPushed,
            PullRequestRefusal::RemoteNotHosted,
            PullRequestRefusal::NoChanges,
            PullRequestRefusal::BodyTooLarge,
            PullRequestRefusal::UnsafeArgument,
            PullRequestRefusal::RemoteUnparsed,
            PullRequestRefusal::GitFailed,
        ];
        let mut seen: Vec<&str> = all.iter().map(|refusal| refusal.as_str()).collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before, "拒绝原因有重名");
    }
}
