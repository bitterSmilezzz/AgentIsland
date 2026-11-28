//! 重启之后把「执行中但没有进程」的运行收干净（TASK-03）。
//!
//! 应用崩了或被人退掉时，磁盘上留下的是「某运行正在执行」。再启动时它要么还在跑
//! （极少见），要么早就没了（绝大多数）。不处理的话，那条运行会永远停在执行中——
//! 正是上一轮 `is_inconsistent` 想在进程内排除、但跨进程重启排除不掉的那个状态。
//!
//! **不能靠 pid 判断它还在不在**：
//!
//! - pid 会被系统复用。旧运行的 pid 恰好被别的进程拿走时，`kill(pid, 0)` 会成功，
//!   于是一个死掉的运行看起来「还活着」——这比不判断更糟，因为它会把清理也跳过。
//! - pid 在重启后可能干脆没被记录（崩溃发生在写记录之前）。
//!
//! 所以判据是**租约**：运行期间定期续租，重启时只有「租约还没过期」才认为它可能还在跑。
//! 租约过期就是过期，不管 pid 说什么。

/// 重启时看到的运行快照。字段刻意少：能从磁盘读到的、且与判断有关的就这些。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct RunSnapshot {
    pub(crate) run_id: String,
    /// 记录下来的阶段字符串。无法识别时按「未知」处理，见 `reconcile`。
    pub(crate) stage: String,
    /// 最后一次续租的时刻（毫秒，单调时钟或墙钟由调用方保证一致）。
    pub(crate) lease_renewed_at_ms: i64,
    /// 记录下来的 pid（可能为空，也可能已被复用——只作参考，不作判据）。
    pub(crate) pid: Option<u32>,
}

/// 对一条快照的处置。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum Reconciliation {
    /// 已经是终态，不动。
    LeaveAlone,
    /// 不在执行中，也不动（排队/规划/等确认/审查各有各的后续）。
    NotExecuting,
    /// 租约仍新鲜：可能真的还在跑，**保留**并等待它自己汇报。
    KeepRunning,
    /// 租约过期：判定为孤儿，转失败并写明原因。
    ReclaimOrphaned { reason: &'static str },
    /// 阶段字符串不认识：不猜，交给人工/更上层的迁移处理。
    UnknownStage,
}

/// 孤儿原因的两个来源，写进失败原因里，排障时能分清。
pub(crate) const ORPHAN_LEASE_EXPIRED: &str = "run lease expired after restart";
pub(crate) const ORPHAN_NO_PID: &str = "run recorded no runner pid";

/// 判定一条快照该怎么处理。
///
/// `now_ms` 与 `lease_ttl_ms` 都由调用方给：本函数不看真实时钟，
/// 因此可以被确定性地测——「过期」这件事不该依赖测试跑多快。
pub(crate) fn reconcile(snapshot: &RunSnapshot, now_ms: i64, lease_ttl_ms: i64) -> Reconciliation {
    let stage = snapshot.stage.trim();
    let executing = match stage {
        "completed" | "failed" | "closed" => return Reconciliation::LeaveAlone,
        "executing" => true,
        "queued" | "planning" | "confirming" | "reviewing" => false,
        _ => return Reconciliation::UnknownStage,
    };
    if !executing {
        return Reconciliation::NotExecuting;
    }
    // 先看租约：这是唯一与「真的还在跑」相关的证据。
    let age = now_ms.saturating_sub(snapshot.lease_renewed_at_ms);
    if age <= lease_ttl_ms {
        return Reconciliation::KeepRunning;
    }
    // 租约过期之后才轮到 pid，而且只用来把原因说得更准，
    // **不用来推翻结论**——pid 被复用正是这里最容易出错的地方。
    if snapshot.pid.is_none() {
        return Reconciliation::ReclaimOrphaned {
            reason: ORPHAN_NO_PID,
        };
    }
    Reconciliation::ReclaimOrphaned {
        reason: ORPHAN_LEASE_EXPIRED,
    }
}

/// 把判定落到真实的运行状态上。
///
/// 判定与执行分开：`reconcile` 是纯函数（好测），这里是它唯一被允许改动状态的地方。
/// 只处理一种转移——孤儿执行中 → 失败，并写明原因；其余情况原样返回判定。
pub(crate) fn apply_reclaim(
    lifecycle: &mut crate::run_lifecycle::Lifecycle,
    snapshot: &RunSnapshot,
    now_ms: i64,
    lease_ttl_ms: i64,
) -> Reconciliation {
    let verdict = reconcile(snapshot, now_ms, lease_ttl_ms);
    if let Reconciliation::ReclaimOrphaned { reason } = &verdict {
        // 只从执行中转失败。阶段机自己会再挡一次：终态的运行不接受转移，
        // 这里不重复实现那条判据，而是让它拒绝——两份判据迟早会分叉。
        if lifecycle.stage == crate::run_lifecycle::Stage::Executing {
            let _ = lifecycle.transition(crate::run_lifecycle::Stage::Failed);
            lifecycle.termination = Some(crate::run_lifecycle::TerminationReason::Failed {
                error: (*reason).to_owned(),
            });
        }
    }
    verdict
}

#[cfg(test)]
mod tests {
    use super::*;

    fn snapshot(stage: &str, renewed_at: i64, pid: Option<u32>) -> RunSnapshot {
        RunSnapshot {
            run_id: "run-1".to_owned(),
            stage: stage.to_owned(),
            lease_renewed_at_ms: renewed_at,
            pid,
        }
    }

    #[test]
    fn reclaiming_marks_an_executing_run_failed_with_the_reason() {
        use crate::run_lifecycle::{Lifecycle, Stage, TerminationReason};
        let mut lifecycle = Lifecycle::new();
        lifecycle.stage = Stage::Executing;
        let stale = snapshot("executing", 1_000, Some(4242));
        let verdict = apply_reclaim(&mut lifecycle, &stale, 10_000_000, 60_000);
        assert_eq!(
            verdict,
            Reconciliation::ReclaimOrphaned {
                reason: ORPHAN_LEASE_EXPIRED
            }
        );
        assert_eq!(lifecycle.stage, Stage::Failed);
        match lifecycle.termination.as_ref() {
            Some(TerminationReason::Failed { error }) => {
                assert_eq!(error, ORPHAN_LEASE_EXPIRED);
            }
            other => panic!("失败原因不对：{other:?}"),
        }
    }

    #[test]
    fn a_fresh_lease_does_not_touch_the_lifecycle() {
        use crate::run_lifecycle::{Lifecycle, Stage};
        let mut lifecycle = Lifecycle::new();
        lifecycle.stage = Stage::Executing;
        let fresh = snapshot("executing", 9_990_000, Some(11));
        let verdict = apply_reclaim(&mut lifecycle, &fresh, 10_000_000, 60_000);
        assert_eq!(verdict, Reconciliation::KeepRunning);
        assert_eq!(lifecycle.stage, Stage::Executing);
        assert!(lifecycle.termination.is_none());
    }

    #[test]
    fn reclaiming_never_moves_a_terminal_run() {
        // 阶段机自己会拒绝；这里确认我们没有绕过它。
        use crate::run_lifecycle::{Lifecycle, Stage};
        let mut lifecycle = Lifecycle::new();
        lifecycle.stage = Stage::Completed;
        let stale = snapshot("executing", 1_000, Some(4242));
        let verdict = apply_reclaim(&mut lifecycle, &stale, 10_000_000, 60_000);
        assert_eq!(
            verdict,
            Reconciliation::ReclaimOrphaned {
                reason: ORPHAN_LEASE_EXPIRED
            }
        );
        assert_eq!(lifecycle.stage, Stage::Completed, "终态被改掉了");
    }

    #[test]
    fn terminal_runs_are_left_alone() {
        for stage in ["completed", "failed", "closed"] {
            assert_eq!(
                reconcile(&snapshot(stage, 0, Some(1)), 10_000_000, 60_000),
                Reconciliation::LeaveAlone,
                "{stage} 不该被当成孤儿"
            );
        }
    }

    #[test]
    fn runs_that_are_not_executing_are_left_alone() {
        for stage in ["queued", "planning", "confirming", "reviewing"] {
            assert_eq!(
                reconcile(&snapshot(stage, 0, None), 10_000_000, 60_000),
                Reconciliation::NotExecuting,
                "{stage} 不是执行中，不该被回收"
            );
        }
    }

    #[test]
    fn an_expired_lease_is_reclaimed_even_when_the_pid_looks_alive() {
        // 这条是本模块存在的理由：pid 被复用时 kill(pid,0) 会成功，
        // 只看 pid 就会把一个死掉的运行永远留在执行中。
        let stale = snapshot("executing", 1_000, Some(4242));
        assert_eq!(
            reconcile(&stale, 10_000_000, 60_000),
            Reconciliation::ReclaimOrphaned {
                reason: ORPHAN_LEASE_EXPIRED
            }
        );
    }

    #[test]
    fn a_fresh_lease_keeps_the_run_running() {
        let fresh = snapshot("executing", 9_990_000, Some(11));
        assert_eq!(
            reconcile(&fresh, 10_000_000, 60_000),
            Reconciliation::KeepRunning
        );
    }

    #[test]
    fn the_boundary_is_inclusive_so_a_just_expired_lease_is_not_flipped_early() {
        // 恰好等于 TTL 视为仍新鲜：判据是「超过」，不是「达到」。
        let boundary = snapshot("executing", 9_940_000, Some(11));
        assert_eq!(
            reconcile(&boundary, 10_000_000, 60_000),
            Reconciliation::KeepRunning
        );
        let just_over = snapshot("executing", 9_939_999, Some(11));
        assert_eq!(
            reconcile(&just_over, 10_000_000, 60_000),
            Reconciliation::ReclaimOrphaned {
                reason: ORPHAN_LEASE_EXPIRED
            }
        );
    }

    #[test]
    fn a_missing_pid_is_reported_as_such_but_still_reclaimed() {
        let stale = snapshot("executing", 1_000, None);
        assert_eq!(
            reconcile(&stale, 10_000_000, 60_000),
            Reconciliation::ReclaimOrphaned {
                reason: ORPHAN_NO_PID
            }
        );
    }

    #[test]
    fn a_clock_that_went_backwards_keeps_the_run_rather_than_killing_it() {
        // now 比 renewed_at 还小：saturating_sub 得 0，于是判「新鲜」。
        // 这是刻意的取舍：宁可保留一条可能已死的运行等人处理，
        // 也不要因为系统时钟回拨把一条**正在跑**的运行判死。
        // 代价写在明处——回拨期间孤儿不会被自动回收。
        let backwards = snapshot("executing", 10_000_000, Some(11));
        assert_eq!(
            reconcile(&backwards, 500_000, 60_000),
            Reconciliation::KeepRunning
        );
    }

    #[test]
    fn an_unrecognised_stage_is_not_guessed_at() {
        assert_eq!(
            reconcile(&snapshot("EXECUTING", 0, Some(1)), 10_000_000, 60_000),
            Reconciliation::UnknownStage
        );
        assert_eq!(
            reconcile(&snapshot("", 0, Some(1)), 10_000_000, 60_000),
            Reconciliation::UnknownStage
        );
        assert_eq!(
            reconcile(&snapshot("running", 0, Some(1)), 10_000_000, 60_000),
            Reconciliation::UnknownStage
        );
    }

    #[test]
    fn surrounding_whitespace_does_not_change_the_verdict() {
        assert_eq!(
            reconcile(
                &snapshot("  executing  ", 1_000, Some(1)),
                10_000_000,
                60_000
            ),
            Reconciliation::ReclaimOrphaned {
                reason: ORPHAN_LEASE_EXPIRED
            }
        );
    }
}
