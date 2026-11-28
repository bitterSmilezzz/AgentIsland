//! 远端地址的解析与脱敏（TASK-07 的「其他 Git 服务 / 自托管仓库」）。
//!
//! 前几片只认「允许清单里的远端名」，但真实工作区里远端地址本身就带信息、也带风险：
//!
//! 1. **URL 里可能嵌着凭据**。把口令或令牌写进地址的 userinfo 段，一旦进了日志、
//!    报错信息或提交说明，凭据就跟着流出去了。所以解析结果**永远不含**用户信息段，
//!    需要展示时只能拿到脱敏后的地址。
//! 2. **自托管与公共托管要分开**。同一个 `https://host/owner/repo` 在 github/gitlab 上是
//!    「公共托管」的语义，在自建实例上是「自己运维」的语义——清理、备份、合规责任都在自己这边。
//!    把它们当同一类处理，出问题时会找不到责任人。
//! 3. **地址形态不止一种**。`git@host:owner/repo.git`、`ssh://git@host:2222/owner/repo.git`、
//!    `https://host/owner/repo`、本地路径，都得认；认不出来就说认不出来，不猜。

use std::path::Path;
use std::process::Command;

/// 托管类型。判不出来就是判不出来，不默认成公共托管。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Hosting {
    /// github.com
    GitHub,
    /// gitlab.com
    GitLab,
    /// 自己运维的实例（自建 GitLab/Gitea/裸 git）。
    SelfHosted,
    /// 本地路径（`file://` 或文件系统路径）。
    Local,
}

impl Hosting {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::GitHub => "github",
            Self::GitLab => "gitlab",
            Self::SelfHosted => "self_hosted",
            Self::Local => "local",
        }
    }
}

/// 解析后的远端地址。**注意没有 username/password 字段**——不是漏了，是不该有。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct RemoteUrl {
    pub(crate) hosting: Hosting,
    /// 脱敏后的地址，可以直接进日志。
    pub(crate) redacted: String,
    /// 主机名（本地路径为空串）。
    pub(crate) host: String,
    /// `owner/repo`（本地路径为最后两段，可能为空）。
    pub(crate) slug: String,
}

/// 解析被拒的原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum RemoteRefusal {
    /// 认不出的地址形态。
    Unrecognized,
    /// 地址里带了凭据（解析能成，但不允许用于推送/展示）。
    EmbeddedCredentials,
    /// git 命令失败。
    GitFailed,
}

impl RemoteRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::Unrecognized => "remote_unrecognized",
            Self::EmbeddedCredentials => "remote_embedded_credentials",
            Self::GitFailed => "remote_git_failed",
        }
    }
}

/// 地址里是否带凭据。
///
/// 判据按 scheme 分，因为「user@host」在两种情景里含义完全不同：
///
/// - ssh://git@host/... 里的 git 是**登录名**，不是凭据。SSH 的凭据在密钥里，不在 URL 里。
///   scp 风格 git@host:path 同理。把它当凭据拒绝，会让最标准的一套 ssh 地址全用不了。
/// - http(s) 里把口令或令牌写进 userinfo：这是**真的把凭据写进了地址**，一旦进日志就流出去。
///   https 下没有冒号的 userinfo 几乎只会是令牌（GitHub PAT 的常见写法）。
fn has_credentials(raw: &str) -> bool {
    let Some(scheme_end) = raw.find("://") else {
        // scp 风格没有 scheme，user@host:path 里的 user 是登录名。
        return false;
    };
    let scheme = &raw[..scheme_end];
    let rest = &raw[scheme_end + 3..];
    let authority_end = rest.find('/').unwrap_or(rest.len());
    let authority = &rest[..authority_end];
    let Some(at) = authority.rfind('@') else {
        return false;
    };
    let userinfo = &authority[..at];
    if userinfo.is_empty() {
        return false;
    }
    // ssh/git 协议下 userinfo 是登录名；只有明确带密码（冒号）才算凭据。
    if scheme == "ssh" || scheme == "git" {
        return userinfo.contains(':');
    }
    // http(s)：任何 userinfo 都按凭据处理——宁严不宽。
    true
}

fn strip_credentials(raw: &str) -> String {
    let Some(scheme_end) = raw.find("://") else {
        return raw.to_owned();
    };
    let head = &raw[..scheme_end + 3];
    let rest = &raw[scheme_end + 3..];
    let authority_end = rest.find('/').unwrap_or(rest.len());
    let authority = &rest[..authority_end];
    let tail = &rest[authority_end..];
    match authority.rfind('@') {
        Some(at) => format!("{head}{}{tail}", &authority[at + 1..]),
        None => raw.to_owned(),
    }
}

fn classify(host: &str, is_local: bool) -> Hosting {
    if is_local {
        return Hosting::Local;
    }
    let lower = host.to_ascii_lowercase();
    if lower == "github.com" || lower.ends_with(".github.com") {
        return Hosting::GitHub;
    }
    if lower == "gitlab.com" || lower.ends_with(".gitlab.com") {
        return Hosting::GitLab;
    }
    Hosting::SelfHosted
}

fn trim_git_suffix(text: &str) -> &str {
    text.strip_suffix(".git").unwrap_or(text)
}

/// 解析一个远端地址。带凭据的地址**能解析**，但要调用方显式说明用途——
/// 这里直接拒绝，因为「解析成功」很容易被当成「可以拿去用」。
pub(crate) fn parse(raw: &str) -> Result<RemoteUrl, RemoteRefusal> {
    let raw = raw.trim();
    if raw.is_empty() || raw.len() > 2048 {
        return Err(RemoteRefusal::Unrecognized);
    }
    if has_credentials(raw) {
        return Err(RemoteRefusal::EmbeddedCredentials);
    }

    // scheme://[user@]host[:port]/path
    if let Some(rest) = raw
        .strip_prefix("https://")
        .or_else(|| raw.strip_prefix("http://"))
        .or_else(|| raw.strip_prefix("ssh://"))
        .or_else(|| raw.strip_prefix("git://"))
    {
        let (authority, path) = match rest.find('/') {
            Some(index) => (&rest[..index], &rest[index + 1..]),
            None => (rest, ""),
        };
        let (_, host_port) = match authority.rfind('@') {
            Some(at) => (&authority[..at], &authority[at + 1..]),
            None => ("", authority),
        };
        let host = host_port.split(':').next().unwrap_or_default().to_owned();
        if host.is_empty() && !raw.starts_with("file://") {
            return Err(RemoteRefusal::Unrecognized);
        }
        let slug = trim_git_suffix(path).trim_matches('/').to_owned();
        let hosting = classify(&host, host.is_empty());
        return Ok(RemoteUrl {
            hosting,
            redacted: strip_credentials(raw),
            host,
            slug,
        });
    }

    if let Some(path) = raw.strip_prefix("file://") {
        return Ok(RemoteUrl {
            hosting: Hosting::Local,
            redacted: raw.to_owned(),
            host: String::new(),
            slug: path.trim_matches('/').to_owned(),
        });
    }

    // scp 风格 user@host:path
    if let Some((authority, path)) = raw.split_once(':') {
        if let Some((user, host)) = authority.split_once('@') {
            if user.is_empty() || host.is_empty() || path.is_empty() {
                return Err(RemoteRefusal::Unrecognized);
            }
            let slug = trim_git_suffix(path).trim_matches('/').to_owned();
            return Ok(RemoteUrl {
                hosting: classify(host, false),
                redacted: raw.to_owned(),
                host: host.to_owned(),
                slug,
            });
        }
    }

    // 裸本地路径：绝对路径或 ./ ../ 开头。这里**不**把任意字符串当路径，避免把打错的远端名当路径。
    if raw.starts_with('/') || raw.starts_with("./") || raw.starts_with("../") {
        return Ok(RemoteUrl {
            hosting: Hosting::Local,
            redacted: raw.to_owned(),
            host: String::new(),
            slug: raw.trim_matches('/').to_owned(),
        });
    }

    Err(RemoteRefusal::Unrecognized)
}

/// 读一个已配置远端的地址并解析。
pub(crate) fn read(repo: &Path, remote: &str) -> Result<RemoteUrl, RemoteRefusal> {
    if remote.is_empty() || remote.starts_with('-') {
        return Err(RemoteRefusal::Unrecognized);
    }
    let output = Command::new("git")
        .current_dir(repo)
        // 用 config --get 而不是 remote get-url：后者会应用 url.<base>.insteadOf 重写，
        // 把「配置里的托管地址」换成镜像/本地路径，托管类型就判错了（实测确实如此）。
        .args(["config", "--get", &format!("remote.{remote}.url")])
        .output()
        .map_err(|_| RemoteRefusal::GitFailed)?;
    if !output.status.success() {
        return Err(RemoteRefusal::GitFailed);
    }
    parse(String::from_utf8_lossy(&output.stdout).trim())
}

#[cfg(test)]
mod origin_tests {
    use super::*;

    #[test]
    fn common_remote_forms_are_recognised() {
        let cases = [
            (
                "https://github.com/owner/repo.git",
                Hosting::GitHub,
                "github.com",
                "owner/repo",
            ),
            (
                "https://gitlab.com/group/sub/repo",
                Hosting::GitLab,
                "gitlab.com",
                "group/sub/repo",
            ),
            (
                "git@github.com:owner/repo.git", // nosec: 夹具里的假地址，只验证地址形态识别，不含真凭据
                Hosting::GitHub,
                "github.com",
                "owner/repo",
            ),
            (
                "ssh://git@git.example.com:2222/team/repo.git", // nosec: 夹具里的假地址（example.com 保留域名），不是真主机
                Hosting::SelfHosted,
                "git.example.com",
                "team/repo",
            ),
            (
                "https://git.example.com/team/repo.git",
                Hosting::SelfHosted,
                "git.example.com",
                "team/repo",
            ),
        ];
        for (raw, hosting, host, slug) in cases {
            let parsed = parse(raw).unwrap_or_else(|error| panic!("{raw} 解析失败：{error:?}"));
            assert_eq!(parsed.hosting, hosting, "{raw} 托管类型判错");
            assert_eq!(parsed.host, host, "{raw} 主机名判错");
            assert_eq!(parsed.slug, slug, "{raw} slug 判错");
        }
    }

    #[test]
    fn a_url_with_embedded_credentials_is_refused_outright() {
        // 解析成功很容易被当成「可以拿去用」，所以带凭据的地址直接拒。
        for raw in [
            "https://user:absolutely-not-a-real-value@github.com/owner/repo.git", // nosec: 夹具里的假口令，用来证明「带凭据的地址会被拒」，不是真凭据
            "https://ghp-placeholder-token@github.com/owner/repo.git", // nosec: 夹具里的占位令牌，用来证明「带凭据的地址会被拒」
            "ssh://someone:pq9fakxu@git.example.com/team/repo.git", // nosec: 夹具里的假口令，不是真凭据
        ] {
            assert_eq!(
                parse(raw),
                Err(RemoteRefusal::EmbeddedCredentials),
                "{raw} 带凭据却解析成功了"
            );
        }
    }

    #[test]
    fn the_redacted_form_never_contains_userinfo() {
        // 即便将来放宽到允许解析，展示用的地址也不能有用户信息。
        let parsed = parse("https://git.example.com/team/repo.git").expect("parse");
        assert!(!parsed.redacted.contains('@'), "脱敏地址里还有 @");
        let stripped = strip_credentials("https://user:secret@host.example/team/repo.git"); // nosec: 夹具里的假口令，用来验证脱敏会剥掉用户信息，不是真凭据
        assert_eq!(stripped, "https://host.example/team/repo.git");
        assert!(!stripped.contains("secret"));
    }

    #[test]
    fn a_local_path_is_local_and_never_self_hosted() {
        for raw in [
            "/tmp/bare-remote.git",
            "./relative/remote.git",
            "file:///tmp/bare.git",
        ] {
            let parsed = parse(raw).unwrap_or_else(|error| panic!("{raw} 解析失败：{error:?}"));
            assert_eq!(parsed.hosting, Hosting::Local, "{raw} 被判成远端");
        }
    }

    #[test]
    fn an_unrecognised_form_is_refused_rather_than_guessed() {
        // 打错的远端名不该被当成路径或主机。
        for raw in ["", "origin", "not a url at all", "-x"] {
            assert_eq!(
                parse(raw),
                Err(RemoteRefusal::Unrecognized),
                "{raw} 被猜出来了"
            );
        }
    }

    #[test]
    fn a_read_remote_is_parsed_from_the_real_repository() {
        let base = std::env::temp_dir().join(format!(
            "ai-origin-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map(|d| d.as_nanos())
                .unwrap_or(0)
        ));
        std::fs::create_dir_all(&base).expect("dir");
        let run = |args: &[&str]| {
            let output = Command::new("git")
                .current_dir(&base)
                .args(["-c", "user.email=o@example.invalid", "-c", "user.name=Test"])
                .args(args)
                .output()
                .expect("run git");
            assert!(output.status.success(), "git {args:?} failed");
        };
        run(&["init", "--quiet"]);
        run(&[
            "remote",
            "add",
            "origin",
            "git@git.example.com:team/repo.git", // nosec: 夹具里的假地址（example.com 保留域名），不是真主机
        ]);
        let parsed = read(&base, "origin").expect("read");
        assert_eq!(parsed.hosting, Hosting::SelfHosted);
        assert_eq!(parsed.slug, "team/repo");
        assert_eq!(
            read(&base, "upstream"),
            Err(RemoteRefusal::GitFailed),
            "不存在的远端被读出来了"
        );
        let _ = std::fs::remove_dir_all(&base);
    }

    #[test]
    fn remote_refusal_strings_are_distinct() {
        let all = [
            RemoteRefusal::Unrecognized,
            RemoteRefusal::EmbeddedCredentials,
            RemoteRefusal::GitFailed,
        ];
        let mut seen: Vec<&str> = all.iter().map(|refusal| refusal.as_str()).collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before, "拒绝原因有重名");
    }
}
