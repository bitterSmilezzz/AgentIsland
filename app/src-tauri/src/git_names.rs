//! Git 名字的判据，**只有这一份**（TASK-07）。
//!
//! 为什么单独拎出来：分支名要过好几道关——建 worktree / 推远端 / 造 PR 载荷 / 算改动摘要，
//! 每道关此前各写一份 `safe_branch`，规则还各不相同：
//!
//! - `worktree_remote` 允许 `+`，`worktree_pull_request` 不允许；
//! - `worktree_summary` 的 `safe_ref` 长度上限 200，别处是 128。
//!
//! 于是 `task/a+b` 这种分支能推上去、却造不出 PR 载荷——**两个模块对同一个名字给出不同结论**。
//! 这类分叉不会报错，只会让人在某个具体场景里莫名其妙地被拒。
//!
//! 这里把判据收成一份，并写清为什么要这么严：
//!
//! 1. **名字会进命令行**。以 `-` 开头的名字会被 git 当成选项（`--force` 之类），
//!    这是参数注入，不是风格问题。
//! 2. **名字会进路径**。`..` 能在目录层级上爬出去。
//! 3. **名字会进 URL 与日志**。空格、控制字符、`?` `#` `%` 会被 URL 编码/截断，
//!    让「推上去的分支」和「日志里记的分支」不是同一个。
//! 4. **whitelist 而不是 blacklist**。禁字符列不全（Unicode 里能当分隔符的东西太多），
//!    只允许 ASCII 字母数字与 git 自己常用的那几个符号。

/// 产品分支名上限，按 UTF-8 字节计；不是 Git 自身的长度上限。
const MAX_BRANCH_LEN: usize = 128;
/// 一般 ref 上限（可能是 `refs/remotes/origin/...` 这种更长的）。
const MAX_REF_LEN: usize = 200;
/// 任务 id 上限：它会成为目录名，短一些更安全。
const MAX_TASK_ID_LEN: usize = 64;

/// 分支名是否可接受。
///
/// 允许的符号：`-` `_` `.` `/` `+`。理由：`+` 在 git 分支名里合法且有人用
/// （`feature/x+y`），既然推远端允许，载荷与摘要也必须允许——**三处一个结论**。
pub(crate) fn branch_is_safe(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= MAX_BRANCH_LEN
        && !name.starts_with('-')
        && !name.starts_with('/')
        && !name.ends_with('/')
        && !name.contains("..")
        && !name.contains("//")
        && !name.ends_with('.')
        && name != "HEAD"
        && name
            .split('/')
            .all(|component| !component.starts_with('.') && !component.ends_with(".lock"))
        && name.bytes().all(|byte| {
            byte.is_ascii_alphanumeric() || matches!(byte, b'-' | b'_' | b'.' | b'/' | b'+')
        })
}

/// 一般 ref 是否可接受（可能是分支、tag、`origin/main`、或一个 commit）。
///
/// 比分支宽：允许 `~` `^` `@` `{}` 这些「rev 表达式」写法，因为摘要要能接受
/// `HEAD~3` 这种输入。但**不允许**以 `-` 开头（选项注入）与 `..`（范围歧义在 git 里是合法的，
/// 但它不是单个 ref，交给调用方用两个参数表达）。
pub(crate) fn ref_is_safe(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= MAX_REF_LEN
        && !name.starts_with('-')
        && !name.contains("..")
        && !name.chars().any(|ch| ch.is_control())
        && !name.contains(char::is_whitespace)
}

/// 任务 id 是否可接受（它会被拼成目录名与分支名的一部分）。
pub(crate) fn task_id_is_safe(id: &str) -> bool {
    !id.is_empty()
        && id.len() <= MAX_TASK_ID_LEN
        && id
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || byte == b'-' || byte == b'_')
}

#[cfg(test)]
mod git_names_tests {
    use super::*;

    #[test]
    fn git_branch_filter_matches_native_git_on_supported_name_shapes() {
        // Git is the oracle for component rules; these cases use our supported ASCII alphabet.
        for name in [
            "main",
            "feature/x+y",
            "task/a_b-c.d",
            "task/.hidden",
            ".hidden",
            "task/a.lock",
            "task/a.lock/child",
            "task/a.locked",
            "task/a.LOCK",
            "HEAD",
            "head",
            "task/HEAD",
            "task//child",
            "task/child/",
            "task/dot.",
            "-force",
            "task/../child",
        ] {
            let status = std::process::Command::new("git")
                .args(["check-ref-format", "--branch", name])
                .output()
                .expect("git must be available for the native name comparison")
                .status;
            assert_eq!(
                branch_is_safe(name),
                status.success(),
                "branch rule disagrees with Git: {name}"
            );
        }
    }

    #[test]
    fn git_ref_filter_rejects_ranges_as_single_endpoints() {
        for range in ["main..task", "HEAD...task", "..HEAD", "HEAD.."] {
            assert!(
                !ref_is_safe(range),
                "range was accepted as one endpoint: {range}"
            );
        }
        for endpoint in ["main", "feature/x+y", "HEAD~3", "HEAD^", "v0.0.438^{}"] {
            assert!(
                ref_is_safe(endpoint),
                "single endpoint was refused: {endpoint}"
            );
        }
    }

    #[test]
    fn ordinary_branch_names_are_accepted() {
        for name in [
            "main",
            "task/task-1",
            "feature/x+y",
            "release/0.0.438",
            "a_b-c.d",
        ] {
            assert!(branch_is_safe(name), "{name} 被拒了");
        }
    }

    #[test]
    fn the_four_hazards_are_all_refused() {
        // 每一类都对着一条真实风险，注释里写清原因。
        let cases: [(&str, &str); 5] = [
            ("-force", "以 - 开头会被 git 当选项（参数注入）"),
            ("a..b", ".. 能在目录层级上爬出去，也会被 git 当范围"),
            ("a b", "空格进 URL 会被编码，让日志与真实分支不是同一个"),
            ("a?b", "? 在 URL 里是查询分隔符"),
            ("a/b/", "结尾斜杠会造出空路径段"),
        ];
        for (name, why) in cases {
            assert!(!branch_is_safe(name), "应当被拒（{why}）：{name}");
        }
    }

    #[test]
    fn every_branch_that_is_safe_is_also_a_safe_ref() {
        // 这条是这份判据存在的理由：分支能过、ref 过不了，就会出现
        // 「推得上去但算不出摘要」这种莫名其妙的分叉。
        for name in ["main", "task/task-1", "feature/x+y", "release/0.0.438"] {
            assert!(branch_is_safe(name));
            assert!(ref_is_safe(name), "{name} 是合法分支却不是合法 ref");
        }
    }

    #[test]
    fn refs_are_allowed_to_look_like_revision_expressions() {
        // 摘要要接受 HEAD~3 / origin/main 这类输入，所以 ref 判据比分支宽。
        for name in ["HEAD", "HEAD~3", "origin/main", "v0.0.438^{}"] {
            assert!(ref_is_safe(name), "{name} 被拒了");
        }
        assert!(!ref_is_safe("-x"), "ref 也绝不能以 - 开头");
        assert!(!ref_is_safe("a b"), "ref 里不该有空格");
        assert!(!ref_is_safe(""), "空 ref 不该被接受");
    }

    #[test]
    fn task_ids_are_narrower_than_branch_names() {
        // 任务 id 会变成目录名，所以不允许 / 与 . 这类能改变层级的字符。
        for good in ["task-1", "task_2", "TASK3"] {
            assert!(task_id_is_safe(good), "{good} 被拒了");
            assert!(branch_is_safe(good));
        }
        for bad in ["task/1", "task.1", "../x", "", "a b"] {
            assert!(!task_id_is_safe(bad), "{bad} 被接受了");
        }
    }

    #[test]
    fn length_limits_are_enforced_per_kind() {
        assert!(branch_is_safe(&"a".repeat(MAX_BRANCH_LEN)));
        assert!(!branch_is_safe(&"a".repeat(MAX_BRANCH_LEN + 1)));
        assert!(ref_is_safe(&"a".repeat(MAX_REF_LEN)));
        assert!(!ref_is_safe(&"a".repeat(MAX_REF_LEN + 1)));
        assert!(task_id_is_safe(&"a".repeat(MAX_TASK_ID_LEN)));
        assert!(!task_id_is_safe(&"a".repeat(MAX_TASK_ID_LEN + 1)));
    }
}
