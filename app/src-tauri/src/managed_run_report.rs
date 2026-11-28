//! runner 回给启动器的**汇报行**协议（TASK-03）。
//!
//! 上一轮为止，启动器只能被动观察退出状态：进程怎么退的它看得见，进程"想说"什么它看不见。
//! 这个模块补上那一半——一个**刻意贫瘠**的行协议，只允许三种句子：
//!
//! ```text
//! HB <claim_version>
//! RESULT <claim_version> ok
//! RESULT <claim_version> failed <detail>
//! ```
//!
//! 为什么不做成 JSON：解析器越通用，攻击面越大。这里每一行要么严格匹配上表，
//! 要么整行作废——**不认识就拒绝**，绝不"尽力而为"。
//!
//! 为什么每句都带 `claim_version`：机器掉线被别的机器接管之后，
//! 旧机器仍然连着它的管道、仍然能说话。带上认领版本，旧机器的话才拦得住。

/// 单行上限。心跳行很短，结果行的 detail 给足余量。
const MAX_REPORT_BYTES: usize = 8 * 1024;

/// 一行汇报。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum Report {
    /// 还活着。不改阶段。
    Heartbeat { claim_version: u64 },
    /// 执行成功：执行阶段→待审查。
    Succeeded { claim_version: u64 },
    /// 执行失败：→失败，带原因。
    Failed { claim_version: u64, detail: String },
}

/// 解析一行。任何不符合语法的输入都返回 `None`（调用方据此**失败关闭**）。
pub(crate) fn parse_report(line: &str) -> Option<Report> {
    let trimmed = line.trim_end_matches(['\r', '\n']);
    if trimmed.is_empty() || trimmed.len() > MAX_REPORT_BYTES {
        return None;
    }
    let mut parts = trimmed.split(' ');
    match parts.next()? {
        "HB" => {
            let claim_version = parse_claim(parts.next()?)?;
            if parts.next().is_some() {
                return None;
            }
            Some(Report::Heartbeat { claim_version })
        }
        "RESULT" => {
            let claim_version = parse_claim(parts.next()?)?;
            match parts.next()? {
                "ok" => {
                    if parts.next().is_some() {
                        return None;
                    }
                    Some(Report::Succeeded { claim_version })
                }
                "failed" => {
                    // detail 可以为空：失败的原因不一定说得出，但失败本身要记下。
                    let detail = parts.collect::<Vec<_>>().join(" ");
                    Some(Report::Failed {
                        claim_version,
                        detail: detail.trim().to_owned(),
                    })
                }
                _ => None,
            }
        }
        _ => None,
    }
}

fn parse_claim(text: &str) -> Option<u64> {
    // 只收十进制数字，且不允许 +/前导零带来的歧义：0 也不是合法认领版本。
    if text.is_empty() || !text.bytes().all(|byte| byte.is_ascii_digit()) {
        return None;
    }
    // 前导零拒绝：`03` 与 `3` 是同一个数，但两种写法意味着两个发送方，
    // 说明协议被谁自作主张地格式化过——这种发散应当在入口就掐掉。
    if text.len() > 1 && text.starts_with('0') {
        return None;
    }
    let value: u64 = text.parse().ok()?;
    (value > 0).then_some(value)
}

/// 为什么这一行被拒。分成几类是为了排障时能分清"协议不对"与"机器过时"。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum ReportRefusal {
    /// 这一行不是本协议认识的句子。
    Malformed,
    /// 认领版本比当前的旧：这是被接管之前那台机器还在说话。
    StaleClaim,
    /// 运行已经结束：晚到的结果不许复活它。
    RunAlreadyEnded,
    /// 阶段不对：例如刚一开始就报执行成功。
    WrongStage,
}

impl ReportRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::Malformed => "runner_report_malformed",
            Self::StaleClaim => "runner_report_stale_claim",
            Self::RunAlreadyEnded => "runner_report_late",
            Self::WrongStage => "runner_report_wrong_stage",
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_three_declared_sentences_parse() {
        assert_eq!(
            parse_report("HB 3\n"),
            Some(Report::Heartbeat { claim_version: 3 })
        );
        assert_eq!(
            parse_report("RESULT 3 ok"),
            Some(Report::Succeeded { claim_version: 3 })
        );
        assert_eq!(
            parse_report("RESULT 3 failed disk full\n"),
            Some(Report::Failed {
                claim_version: 3,
                detail: "disk full".to_owned()
            })
        );
    }

    #[test]
    fn an_empty_detail_is_still_a_failure() {
        assert_eq!(
            parse_report("RESULT 7 failed"),
            Some(Report::Failed {
                claim_version: 7,
                detail: String::new()
            })
        );
    }

    #[test]
    fn unknown_sentences_are_refused_rather_than_guessed() {
        for line in [
            "",
            "   ",
            "hb 3",
            "HEARTBEAT 3",
            "RESULT 3 maybe",
            "RESULT 3 ok extra",
            "HB 3 extra",
            "RESULT",
            "RESULT 3",
            "RESULT 0 ok",
            "RESULT 03 ok",
            "RESULT -1 ok",
            "RESULT 3.0 ok",
            " RESULT 3 ok",
        ] {
            assert_eq!(parse_report(line), None, "不该被接受：{line:?}");
        }
    }

    #[test]
    fn an_oversized_line_is_refused_before_it_is_interpreted() {
        let huge = format!("RESULT 3 failed {}", "x".repeat(MAX_REPORT_BYTES));
        assert_eq!(parse_report(&huge), None);
    }

    #[test]
    fn claim_versions_must_be_real_positive_numbers() {
        assert_eq!(parse_claim("1"), Some(1));
        assert_eq!(parse_claim("9999"), Some(9999));
        assert_eq!(parse_claim("0"), None);
        assert_eq!(parse_claim(""), None);
        assert_eq!(parse_claim("+1"), None);
        assert_eq!(parse_claim(" 1"), None);
        assert_eq!(parse_claim("18446744073709551616"), None);
    }
}
