//! 执行器契约（TASK-08 的最后一块：从「触发」到「真的跑」）。
//!
//! 在此之前，运行器触发后**立刻**记为成功——那是谎报：什么都没跑，
//! 而 `fire_count` 与「已跑成功」在界面上长得一样。
//!
//! 这一片只定**契约**，不发明「任务到底跑什么」：
//!
//! - 产品上还没有「一个定时任务执行什么」的决定（跑一条命令？起一次受管理运行？）；
//!   替用户猜一个，比不做更糟。
//! - 所以默认执行器是 `NotConfigured`：**明确说没有执行器**，
//!   而不是假装成功，也不是记成失败去无限重试。
//!
//! 三种结果的处理各不相同，这正是它们必须分开的原因：
//!
//! | 结果 | 含义 | 计数器 |
//! | --- | --- | --- |
//! | `Succeeded` | 执行成功 | 结算当前运行 ID |
//! | `Failed` | 执行失败 | 结算当前运行 ID，最多重试一次 |
//! | `NotConfigured` | 未配置执行器 | 清除当前运行标记 |

/// 一次执行的结果。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum ExecutionOutcome {
    /// 真的跑了并成功。
    Succeeded,
    /// 真的跑了但失败（原因给人看）。
    Failed(String),
    /// 没有执行器。**不是失败**：重试它一万次也不会有执行器出现。
    NotConfigured,
}

/// 执行器：把一个到点的任务真的跑起来。
///
/// 实现者要保证：返回 `Succeeded` 就意味着**真的做了那件事**。
/// 做不到就说 `NotConfigured`，不要为了「看起来在工作」返回成功。
/// 执行期间调度器释放任务表写锁，执行结果会绑定到本次尝试的运行 ID。
pub(crate) trait Executor {
    fn execute(&mut self, task_id: &str, spec: &str) -> ExecutionOutcome;
}

/// 默认执行器：明确报告「还没有执行器」。
///
/// 它存在的意义是把「我们还没接执行器」这件事**变成可观测的状态**，
/// 而不是让它伪装成一次次成功。
pub(crate) struct NoExecutor;

impl Executor for NoExecutor {
    fn execute(&mut self, _task_id: &str, _spec: &str) -> ExecutionOutcome {
        ExecutionOutcome::NotConfigured
    }
}

/// 把执行结果翻译成「该对任务做什么」。
///
/// 抽成函数是为了让三种分支各有一条用例——写在内联 match 里的话，
/// 少写一条分支不会有任何东西报警。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum FollowUp {
    /// 记为成功收尾。
    Finish,
    /// 记为失败收尾（可能触发一次自动重试）。
    Fail,
    /// 放弃这一轮：清在跑标记，不重试、不计成功。
    Abandon,
}

pub(crate) fn follow_up(outcome: &ExecutionOutcome) -> FollowUp {
    match outcome {
        ExecutionOutcome::Succeeded => FollowUp::Finish,
        ExecutionOutcome::Failed(_) => FollowUp::Fail,
        ExecutionOutcome::NotConfigured => FollowUp::Abandon,
    }
}
#[cfg(test)]
mod executor_tests {
    use super::*;

    #[test]
    fn the_default_executor_reports_not_configured() {
        // 默认执行器必须**明确说没有执行器**，而不是假装成功。
        let mut executor = NoExecutor;
        assert_eq!(
            executor.execute("job", "Hourly { minute: 0 }"),
            ExecutionOutcome::NotConfigured
        );
    }

    #[test]
    fn not_configured_is_abandoned_not_failed() {
        // 这是本轮最重要的一条：「没有执行器」不是失败。
        // 记成失败会消耗重试次数、把任务推进重试状态，而重试一万次也不会有执行器出现。
        assert_eq!(
            follow_up(&ExecutionOutcome::NotConfigured),
            FollowUp::Abandon
        );
        assert_ne!(follow_up(&ExecutionOutcome::NotConfigured), FollowUp::Fail);
        assert_ne!(
            follow_up(&ExecutionOutcome::NotConfigured),
            FollowUp::Finish
        );
    }

    #[test]
    fn success_and_failure_map_to_distinct_follow_ups() {
        assert_eq!(follow_up(&ExecutionOutcome::Succeeded), FollowUp::Finish);
        assert_eq!(
            follow_up(&ExecutionOutcome::Failed("boom".into())),
            FollowUp::Fail
        );
    }

    #[test]
    fn the_three_outcomes_are_all_distinct() {
        // 三种结果的处置互不相同，正是它们必须分开的原因。
        let outcomes = [
            ExecutionOutcome::Succeeded,
            ExecutionOutcome::Failed("x".into()),
            ExecutionOutcome::NotConfigured,
        ];
        for (index, left) in outcomes.iter().enumerate() {
            for right in outcomes.iter().skip(index + 1) {
                assert_ne!(
                    follow_up(left),
                    follow_up(right),
                    "{left:?} 与 {right:?} 处置相同"
                );
            }
        }
    }
}
