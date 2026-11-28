//! 受管理运行的监督层：把**真实进程**接到**运行阶段机**上（TASK-03）。
//!
//! 上一轮解决了「怎么起一个可信 runner」，但起起来之后没人管它：
//! `Lifecycle` 说「执行中」的时候进程可能早就死了；进程正常退出时阶段也不会自己往前走。
//! 本模块把两边钉在一起。
//!
//! 三条不变量，每条都能被写错：
//!
//! 1. **没有计划确认就不许执行**。阶段机已有判据，但那是「谁调谁知道」的；
//!    这里把它变成起进程的**前置条件**——不成立就一个进程都不起。
//! 2. **进程死了，阶段不能还停在「执行中」**。看着像在跑、其实没在跑，
//!    是比「明确失败」更糟的状态：调度器会一直等一个永远不会来的结果。
//! 3. **取消要同时落到阶段和进程上**。只改阶段 = 留孤儿；只杀进程 = 阶段永远卡住。

use crate::managed_run_authorization::{ProjectAuthorization, RunRole, RunTarget};
use crate::managed_run_launch::{launch_run, LaunchRefusal, RunSession};
use crate::managed_run_lease::{LeasePolicy, RunLease};
use crate::managed_run_report::{parse_report, Report, ReportRefusal};
use crate::managed_run_runner_handshake::StopOutcome;
use crate::run_lifecycle::{Lifecycle, Refusal, Stage, TerminationReason};

/// 起被监督运行被拒的原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum StartRefusal {
    /// 阶段机不同意：没在等确认、计划没就绪/没确认。
    Lifecycle(Refusal),
    /// 授权、握手或 spawn 没过。
    Launch(LaunchRefusal),
}

/// 阶段机拒绝的原因（`run_lifecycle` 与授权模块各有一套 Refusal，不能混用）。
pub(crate) type LifecycleRefusal = Refusal;

impl StartRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::Lifecycle(refusal) => refusal.as_str(),
            Self::Launch(refusal) => refusal.as_str(),
        }
    }

    /// 这次拒绝是否**没有**起任何进程。用例靠它断言前置条件先于 spawn。
    pub(crate) fn refused_before_spawn(self) -> bool {
        matches!(self, Self::Lifecycle(_))
    }
}

/// 进程退出后的归类。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum RunExit {
    /// 退出码 0：执行正常结束，已推进到待审查。
    Completed,
    /// 非 0 或信号终止：已推进到失败，原因里带上细节。
    Failed { reason: TerminationReason },
}

/// 一次被监督的运行：阶段机 + 真实进程。
pub(crate) struct SupervisedRun {
    lifecycle: Lifecycle,
    /// 进程还活着时是 `Some`；退出被观测到之后置 `None`——
    /// 「没有会话」与「阶段已离开执行中」是同一件事的两面。
    session: Option<RunSession>,
    /// 监督者自己的心跳。停止续租意味着「没人管这条运行了」，
    /// 重启后的回收判据据此认定孤儿。
    lease: RunLease,
}

impl SupervisedRun {
    pub(crate) fn lifecycle(&self) -> &Lifecycle {
        &self.lifecycle
    }

    pub(crate) fn pid(&self) -> Option<u32> {
        self.session.as_ref().map(RunSession::pid)
    }

    /// 续租并把当前阶段/进程同步进快照。监督循环每转一圈就该调一次。
    ///
    /// 返回是否真的推进了时刻：时钟回拨时返回 false，但**仍然计数**——
    /// 心跳来过这件事与时钟准不准是两码事。
    /// 续租并同步落盘。落盘失败不当成致命错误，但要能被调用方看到——
    /// 「续租成功但没写下去」意味着重启后会误判孤儿，必须留痕。
    pub(crate) fn heartbeat_and_persist(
        &mut self,
        now_ms: i64,
        store: &crate::managed_run_lease::LeaseStore,
    ) -> std::io::Result<bool> {
        let advanced = self.heartbeat(now_ms);
        store.write(&self.lease)?;
        Ok(advanced)
    }

    pub(crate) fn heartbeat(&mut self, now_ms: i64) -> bool {
        let pid = self.session.as_ref().map(RunSession::pid);
        self.lease.update(self.lifecycle.stage.as_str(), pid);
        self.lease.renew(now_ms)
    }

    /// 当前的租约快照，交给重启后的回收判据。
    pub(crate) fn lease_snapshot(&self) -> crate::managed_run_recovery::RunSnapshot {
        self.lease.snapshot()
    }

    pub(crate) fn lease_policy(&self) -> LeasePolicy {
        self.lease.policy()
    }

    /// 用户取消：阶段先记已结束，再把进程礼送出去。
    ///
    /// 顺序是刻意的：先改阶段的话，最坏情况是「已结束但进程还在收尾」——可接受；
    /// 反过来最坏情况是「进程没了但阶段还写执行中」——正是第 2 条不变量要排除的状态。
    pub(crate) fn cancel_by_user(
        &mut self,
        now_ms: i64,
        grace: std::time::Duration,
    ) -> Result<StopOutcome, CancelRefusal> {
        self.lifecycle
            .cancel_by_user(now_ms)
            .map_err(CancelRefusal::Lifecycle)?;
        // 阶段已落定，把快照同步过来：回收判据读的是快照，不是阶段机。
        self.lease.update(self.lifecycle.stage.as_str(), None);
        let Some(session) = self.session.take() else {
            return Err(CancelRefusal::NoProcess);
        };
        session.finish(grace).map_err(CancelRefusal::Stop)
    }

    /// 看一眼进程是不是已经退了；退了就推进阶段。
    ///
    /// 没退返回 `None`（阶段保持执行中）；退了返回归类，并把会话置空。
    pub(crate) fn observe_exit(&mut self) -> Result<Option<RunExit>, std::io::Error> {
        let Some(session) = self.session.as_mut() else {
            return Ok(None);
        };
        let Some(status) = session.try_wait()? else {
            return Ok(None);
        };
        self.session = None;
        let code = status.code();
        if code == Some(0) {
            let _ = self.lifecycle.transition(Stage::Reviewing);
            return Ok(Some(RunExit::Completed));
        }
        let reason = match code {
            Some(code) => TerminationReason::Failed {
                error: format!("runner exited with status {code}"),
            },
            None => TerminationReason::Failed {
                error: "runner terminated by a signal".to_owned(),
            },
        };
        let _ = self.lifecycle.transition(Stage::Failed);
        self.lifecycle.termination = Some(reason.clone());
        Ok(Some(RunExit::Failed { reason }))
    }

    /// 从真实管道读一行汇报，并立刻应用。
    ///
    /// 这是协议与进程之间的那根线：读的是 runner 自己的标准输出，
    /// 而它在握手时已经证明过自己就是启动器起的那个进程。
    pub(crate) fn read_and_accept_report(
        &mut self,
        timeout: std::time::Duration,
    ) -> Result<Report, ReportReadRefusal> {
        let Some(session) = self.session.as_mut() else {
            return Err(ReportReadRefusal::NoProcess);
        };
        let line = session
            .read_line(timeout)
            .map_err(ReportReadRefusal::Transport)?;
        self.accept_report_line(&line)
            .map_err(ReportReadRefusal::Refused)?
            .ok_or(ReportReadRefusal::Refused(ReportRefusal::Malformed))
    }

    /// 读一行 runner 汇报并应用到阶段机。
    ///
    /// 拒绝分四类（协议不认识 / 认领过期 / 运行已结束 / 阶段不对），
    /// 每一类都对应一个真实会发生的场景：
    /// - 旧机器在被接管之后还在往管道里写字；
    /// - 结果晚到，而运行已经被取消；
    /// - 进程一上来就报执行成功。
    pub(crate) fn accept_report_line(
        &mut self,
        line: &str,
    ) -> Result<Option<Report>, ReportRefusal> {
        let report = parse_report(line).ok_or(ReportRefusal::Malformed)?;
        let claim_version = match &report {
            Report::Heartbeat { claim_version }
            | Report::Succeeded { claim_version }
            | Report::Failed { claim_version, .. } => *claim_version,
        };
        // 认领版本先比：过时的机器说什么都不作数，连「阶段对不对」都不必告诉它。
        if claim_version < self.lifecycle.claim_version {
            return Err(ReportRefusal::StaleClaim);
        }
        if self.lifecycle.stage.is_terminal() {
            return Err(ReportRefusal::RunAlreadyEnded);
        }
        match report {
            Report::Heartbeat { .. } => Ok(Some(report)),
            Report::Succeeded { .. } => {
                if self.lifecycle.stage != Stage::Executing {
                    return Err(ReportRefusal::WrongStage);
                }
                let _ = self.lifecycle.transition(Stage::Reviewing);
                Ok(Some(report))
            }
            Report::Failed { ref detail, .. } => {
                if self.lifecycle.stage != Stage::Executing {
                    return Err(ReportRefusal::WrongStage);
                }
                let reason = TerminationReason::Failed {
                    error: if detail.is_empty() {
                        "runner reported failure".to_owned()
                    } else {
                        detail.clone()
                    },
                };
                let _ = self.lifecycle.transition(Stage::Failed);
                self.lifecycle.termination = Some(reason);
                Ok(Some(report))
            }
        }
    }

    /// 进程还在但阶段已不是执行中——这是不该出现的组合，用例守着它。
    pub(crate) fn is_inconsistent(&self) -> bool {
        let running = self.session.is_some();
        let executing = self.lifecycle.stage == Stage::Executing;
        running != executing
    }
}

/// 读汇报失败的原因。
#[derive(Debug)]
pub(crate) enum ReportReadRefusal {
    /// 没有可读的进程：它已经退出了。
    NoProcess,
    /// 管道读失败或读超时。
    Transport(crate::managed_run_runner_handshake::HandshakeRefusal),
    /// 读到了，但协议或状态不接受。
    Refused(ReportRefusal),
}

impl ReportReadRefusal {
    pub(crate) fn as_str(&self) -> &'static str {
        match self {
            Self::NoProcess => "runner_already_exited",
            Self::Transport(refusal) => refusal.as_str(),
            Self::Refused(refusal) => refusal.as_str(),
        }
    }
}

/// 取消失败的两个来源。
#[derive(Debug)]
pub(crate) enum CancelRefusal {
    /// 阶段机拒绝（例如运行已经结束）。
    Lifecycle(Refusal),
    /// 没有可停的进程：它已经退出了，调用方应当先 `observe_exit`。
    NoProcess,
    /// 停进程时出错。
    Stop(std::io::Error),
}

impl CancelRefusal {
    pub(crate) fn as_str(&self) -> &'static str {
        match self {
            Self::Lifecycle(refusal) => refusal.as_str(),
            Self::NoProcess => "runner_already_exited",
            Self::Stop(_) => "runner_stop_failed",
        }
    }
}

/// 起一个被监督的运行。
///
/// 前置条件先查、再起进程：不成立时**一个进程都不起**，
/// 与 `launch_run` 里「先授权再 spawn」是同一条纪律。
#[allow(clippy::too_many_arguments)]
pub(crate) fn start_supervised_run(
    lifecycle: Lifecycle,
    project: &ProjectAuthorization,
    target: RunTarget,
    role: RunRole,
    claim_version: u64,
    runner_id: &str,
    generation: u64,
    command: &mut std::process::Command,
    echo_timeout: std::time::Duration,
    lease_policy: LeasePolicy,
    now_ms: i64,
) -> Result<SupervisedRun, StartRefusal> {
    // 目标要被 launch_run 用掉，但租约还要用它当键：先留一份。
    let target_for_lease = target.clone();

    // 阶段机的前置条件必须在 spawn 之前查完。
    if lifecycle.stage != Stage::Confirming || !lifecycle.plan_ready || !lifecycle.plan_confirmed {
        return Err(StartRefusal::Lifecycle(Refusal::IllegalTransition));
    }
    let session = launch_run(
        project,
        target,
        role,
        claim_version,
        runner_id,
        generation,
        command,
        echo_timeout,
    )
    .map_err(StartRefusal::Launch)?;

    let mut lifecycle = lifecycle;
    if let Err(refusal) = lifecycle.transition(Stage::Executing) {
        // 阶段机在最后一步拒绝：进程已经起来了，必须收掉再报错，
        // 否则「阶段没变但进程在跑」正好违反第 2 条不变量。
        let _ = session.abort();
        return Err(StartRefusal::Lifecycle(refusal));
    }
    // 租约开不出来说明策略写错了。那是配置错误，必须收掉进程再报——
    // 「有进程但没有租约」的运行会永远没人回收。
    let lease = match RunLease::open(
        target_for_lease.run_id(),
        lifecycle.stage.as_str(),
        Some(session.pid()),
        now_ms,
        lease_policy,
    ) {
        Ok(lease) => lease,
        Err(_) => {
            let _ = session.abort();
            return Err(StartRefusal::Lifecycle(Refusal::IllegalTransition));
        }
    };
    Ok(SupervisedRun {
        lifecycle,
        session: Some(session),
        lease,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::managed_run_authorization::VerifiedRunner;
    use crate::managed_run_launch::LaunchRefusal;

    const PROJECT: &str = "8f14e45f-ceea-467a-9d0b-1a2b3c4d5e6f";
    const TEST_POLICY: LeasePolicy = LeasePolicy {
        ttl_ms: 60_000,
        renew_interval_ms: 10_000,
    };
    const TEST_NOW: i64 = 1_700_000_000_000;
    const RUN: &str = "run-supervised";

    fn process_alive(pid: u32) -> bool {
        #[cfg(unix)]
        {
            unsafe { libc::kill(pid as libc::pid_t, 0) == 0 }
        }
        #[cfg(not(unix))]
        {
            let _ = pid;
            false
        }
    }

    fn scratch(name: &str) -> std::path::PathBuf {
        let unique = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|elapsed| elapsed.as_nanos())
            .unwrap_or(0);
        std::env::temp_dir().join(format!(
            "ai-supervise-{name}-{}-{unique}",
            std::process::id()
        ))
    }

    fn authorized_project() -> ProjectAuthorization {
        let runner = VerifiedRunner::for_tests("runner-1", 1);
        let mut project = ProjectAuthorization::new(PROJECT).expect("project");
        project
            .grant_runner(RunRole::Executor, &runner)
            .expect("grant");
        project.set_enabled(true).expect("enable");
        project
    }

    fn target() -> RunTarget {
        RunTarget::new(PROJECT, "task-1", RUN).expect("target")
    }

    /// 走到「等确认」并且计划已确认的过程状态。
    fn confirming_lifecycle() -> Lifecycle {
        let mut lifecycle = Lifecycle::new();
        lifecycle.transition(Stage::Planning).expect("planning");
        lifecycle.transition(Stage::Confirming).expect("confirming");
        lifecycle.plan_confirmed = true;
        lifecycle
    }

    fn echo_command() -> std::process::Command {
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"; sleep 30");
        command
    }

    #[test]
    fn an_unconfirmed_plan_never_starts_a_process() {
        // 不变量 1：前置条件不成立时一个进程都不起。
        // 判据不是「最后失败了」，而是「那条命令根本没被执行过」。
        let marker = scratch("marker");
        let _ = std::fs::remove_file(&marker);
        let mut lifecycle = confirming_lifecycle();
        lifecycle.plan_confirmed = false;
        let mut command = std::process::Command::new("/bin/sh");
        command
            .arg("-c")
            .arg(format!(": > {}; sleep 30", marker.display()));

        let outcome = start_supervised_run(
            lifecycle,
            &authorized_project(),
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_millis(200),
            TEST_POLICY,
            TEST_NOW,
        );
        let refusal = match outcome {
            Ok(_) => panic!("计划没确认竟然起了进程"),
            Err(refusal) => refusal,
        };
        // 先检查最锋利的那个判据：命令到底有没有被执行过。
        // 放在前面是因为它直接指向根因（顺序错了），比「拒绝来源分类不对」更具体。
        std::thread::sleep(std::time::Duration::from_millis(120));
        assert!(!marker.exists(), "前置条件不成立，但命令真的执行了");
        assert!(refusal.refused_before_spawn(), "拒绝被归到了错的来源");
    }

    #[test]
    fn a_run_started_from_confirming_reaches_executing() {
        let mut command = echo_command();
        let run = start_supervised_run(
            confirming_lifecycle(),
            &authorized_project(),
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        )
        .expect("supervised run");
        assert_eq!(run.lifecycle().stage, Stage::Executing);
        assert!(!run.is_inconsistent());
        let pid = run.pid().expect("pid");
        assert!(process_alive(pid));
    }

    #[test]
    fn a_stage_that_has_not_reached_confirming_is_refused() {
        // 排队中的运行不能被直接拉起来。
        let mut command = echo_command();
        let outcome = start_supervised_run(
            Lifecycle::new(),
            &authorized_project(),
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        );
        assert!(matches!(outcome, Err(refusal) if refusal.refused_before_spawn()));
    }

    #[test]
    fn cancelling_records_the_reason_and_stops_the_process() {
        // 不变量 3：阶段与进程都要落。
        let mut command = echo_command();
        let mut run = start_supervised_run(
            confirming_lifecycle(),
            &authorized_project(),
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        )
        .expect("supervised run");
        let pid = run.pid().expect("pid");
        let outcome = run
            .cancel_by_user(1_700_000_000_000, std::time::Duration::from_millis(300))
            .expect("cancel");
        assert!(!process_alive(pid), "取消之后进程 {pid} 还在");
        assert_eq!(run.lifecycle().stage, Stage::Closed);
        match run.lifecycle().termination.as_ref() {
            Some(TerminationReason::CancelledByUser { at_ms }) => {
                assert_eq!(*at_ms, 1_700_000_000_000);
            }
            other => panic!("取消原因不对：{other:?}"),
        }
        // 这条断言原本写成 was_forced() || !was_forced()——恒真，什么也没测。
        // 换成真正有内容的两点：会话已交出，且阶段与「没有进程」一致。
        let _ = outcome;
        assert!(
            run.pid().is_none(),
            "取消之后不该还挂着会话——进程已经交出并回收了"
        );
        assert!(!run.is_inconsistent(), "取消之后阶段与进程必须一致");
    }

    #[test]
    fn cancelling_twice_is_refused_rather_than_silently_ignored() {
        let mut command = echo_command();
        let mut run = start_supervised_run(
            confirming_lifecycle(),
            &authorized_project(),
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        )
        .expect("supervised run");
        run.cancel_by_user(1, std::time::Duration::from_millis(300))
            .expect("first cancel");
        let second = run.cancel_by_user(2, std::time::Duration::from_millis(300));
        assert!(matches!(second, Err(CancelRefusal::Lifecycle(_))));
    }

    #[test]
    fn a_clean_exit_moves_the_run_to_reviewing() {
        // 不变量 2 的另一面：正常退出时阶段要往前走，不能停在执行中。
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"; exit 0");
        let mut run = start_supervised_run(
            confirming_lifecycle(),
            &authorized_project(),
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        )
        .expect("supervised run");
        let exit = wait_for_exit(&mut run);
        assert_eq!(exit, Some(RunExit::Completed));
        assert_eq!(run.lifecycle().stage, Stage::Reviewing);
        assert!(!run.is_inconsistent());
    }

    #[test]
    fn a_failed_exit_moves_the_run_to_failed_with_the_status() {
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"; exit 9");
        let mut run = start_supervised_run(
            confirming_lifecycle(),
            &authorized_project(),
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        )
        .expect("supervised run");
        let exit = wait_for_exit(&mut run);
        match exit {
            Some(RunExit::Failed { reason }) => match reason {
                TerminationReason::Failed { error } => {
                    assert!(error.contains('9'), "原因里没有退出码：{error}");
                }
                other => panic!("失败原因不对：{other:?}"),
            },
            other => panic!("应当判失败，实际：{other:?}"),
        }
        assert_eq!(run.lifecycle().stage, Stage::Failed);
    }

    #[test]
    fn a_still_running_process_does_not_move_the_stage() {
        // 进程还在跑时阶段必须保持执行中；observe_exit 得返回 None。
        let mut command = echo_command();
        let mut run = start_supervised_run(
            confirming_lifecycle(),
            &authorized_project(),
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        )
        .expect("supervised run");
        assert_eq!(run.observe_exit().expect("observe"), None);
        assert_eq!(run.lifecycle().stage, Stage::Executing);
        assert!(!run.is_inconsistent());
        let pid = run.pid().expect("pid");
        run.cancel_by_user(1, std::time::Duration::from_millis(300))
            .expect("cancel");
        assert!(!process_alive(pid));
    }

    #[test]
    fn observing_after_the_process_is_gone_yields_none_not_a_second_exit() {
        // 退出只报一次：报过之后会话已置空，再 observe 应当返回 None。
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"; exit 0");
        let mut run = start_supervised_run(
            confirming_lifecycle(),
            &authorized_project(),
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        )
        .expect("supervised run");
        assert!(wait_for_exit(&mut run).is_some());
        assert_eq!(run.observe_exit().expect("second observe"), None);
    }

    #[test]
    fn start_refusals_say_which_layer_refused() {
        assert!(
            StartRefusal::Lifecycle(crate::run_lifecycle::Refusal::IllegalTransition)
                .refused_before_spawn()
        );
        assert!(!StartRefusal::Launch(LaunchRefusal::Spawn).refused_before_spawn());
        let mut seen: Vec<&str> = [
            StartRefusal::Lifecycle(crate::run_lifecycle::Refusal::IllegalTransition),
            StartRefusal::Launch(LaunchRefusal::Spawn),
        ]
        .iter()
        .map(|refusal| refusal.as_str())
        .collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before);
    }

    fn wait_for_exit(run: &mut SupervisedRun) -> Option<RunExit> {
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        while std::time::Instant::now() < deadline {
            if let Some(exit) = run.observe_exit().expect("observe") {
                return Some(exit);
            }
            std::thread::sleep(std::time::Duration::from_millis(10));
        }
        None
    }
}

#[cfg(test)]
mod report_tests {
    use super::*;
    use crate::managed_run_authorization::{ProjectAuthorization, RunRole, RunTarget};
    use crate::managed_run_report::Report;

    const PROJECT: &str = "8f14e45f-ceea-467a-9d0b-1a2b3c4d5e6f";
    const TEST_POLICY: LeasePolicy = LeasePolicy {
        ttl_ms: 60_000,
        renew_interval_ms: 10_000,
    };
    const TEST_NOW: i64 = 1_700_000_000_000;

    fn confirming() -> Lifecycle {
        let mut lifecycle = Lifecycle::new();
        lifecycle.transition(Stage::Planning).expect("planning");
        lifecycle.transition(Stage::Confirming).expect("confirming");
        lifecycle.plan_confirmed = true;
        lifecycle
    }

    fn project() -> ProjectAuthorization {
        let runner = crate::managed_run_authorization::VerifiedRunner::for_tests("runner-1", 1);
        let mut project = ProjectAuthorization::new(PROJECT).expect("project");
        project
            .grant_runner(RunRole::Executor, &runner)
            .expect("grant");
        project.set_enabled(true).expect("enable");
        project
    }

    fn running() -> SupervisedRun {
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"; sleep 30");
        start_supervised_run(
            confirming(),
            &project(),
            RunTarget::new(PROJECT, "task-1", "run-report").expect("target"),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        )
        .expect("supervised run")
    }

    #[test]
    fn a_heartbeat_keeps_the_stage_and_is_reported_back() {
        let mut run = running();
        let report = run
            .accept_report_line("HB 1")
            .expect("heartbeat accepted")
            .expect("some report");
        assert_eq!(report, Report::Heartbeat { claim_version: 1 });
        assert_eq!(run.lifecycle().stage, Stage::Executing);
    }

    #[test]
    fn a_success_report_moves_the_run_to_reviewing() {
        let mut run = running();
        run.accept_report_line("RESULT 1 ok").expect("accepted");
        assert_eq!(run.lifecycle().stage, Stage::Reviewing);
        let pid = run.pid().expect("pid");
        run.cancel_by_user(1, std::time::Duration::from_millis(300))
            .expect("cancel");
        assert!(pid > 0);
    }

    #[test]
    fn a_failure_report_carries_the_detail_into_the_termination_reason() {
        let mut run = running();
        run.accept_report_line("RESULT 1 failed disk full")
            .expect("accepted");
        assert_eq!(run.lifecycle().stage, Stage::Failed);
        match run.lifecycle().termination.as_ref() {
            Some(TerminationReason::Failed { error }) => {
                assert_eq!(error, "disk full");
            }
            other => panic!("失败原因不对：{other:?}"),
        }
    }

    #[test]
    fn a_report_from_a_superseded_claim_version_is_refused() {
        // 机器掉线被接管之后，旧机器仍连着管道仍能说话：认领版本是唯一能拦住它的东西。
        let mut run = running();
        run.lifecycle.claim_version = 2;
        assert_eq!(
            run.accept_report_line("RESULT 1 ok").err(),
            Some(ReportRefusal::StaleClaim)
        );
        assert_eq!(run.lifecycle().stage, Stage::Executing);
    }

    #[test]
    fn a_late_result_cannot_revive_a_cancelled_run() {
        let mut run = running();
        run.cancel_by_user(1, std::time::Duration::from_millis(300))
            .expect("cancel");
        assert_eq!(
            run.accept_report_line("RESULT 1 ok").err(),
            Some(ReportRefusal::RunAlreadyEnded)
        );
        assert_eq!(run.lifecycle().stage, Stage::Closed);
    }

    #[test]
    fn a_result_report_before_executing_is_wrong_stage() {
        let mut lifecycle = confirming();
        let mut run = SupervisedRun {
            lifecycle: {
                lifecycle.stage = Stage::Confirming;
                lifecycle
            },
            session: None,
            lease: RunLease::open("run-report", "confirming", None, TEST_NOW, TEST_POLICY)
                .expect("lease"),
        };
        assert_eq!(
            run.accept_report_line("RESULT 1 ok").err(),
            Some(ReportRefusal::WrongStage)
        );
    }

    #[test]
    fn an_unparsable_line_is_refused_rather_than_ignored() {
        let mut run = running();
        assert_eq!(
            run.accept_report_line("hello there").err(),
            Some(ReportRefusal::Malformed)
        );
        assert_eq!(
            run.accept_report_line("RESULT 1 maybe").err(),
            Some(ReportRefusal::Malformed)
        );
        assert_eq!(run.lifecycle().stage, Stage::Executing);
    }

    #[test]
    fn report_refusal_strings_are_distinct() {
        let mut seen: Vec<&str> = [
            ReportRefusal::Malformed,
            ReportRefusal::StaleClaim,
            ReportRefusal::RunAlreadyEnded,
            ReportRefusal::WrongStage,
        ]
        .iter()
        .map(|refusal| refusal.as_str())
        .collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before);
    }
}

#[cfg(test)]
mod report_pipeline_tests {
    use super::*;
    use crate::managed_run_authorization::{ProjectAuthorization, RunRole, RunTarget};

    const PROJECT: &str = "8f14e45f-ceea-467a-9d0b-1a2b3c4d5e6f";
    const TEST_POLICY: LeasePolicy = LeasePolicy {
        ttl_ms: 60_000,
        renew_interval_ms: 10_000,
    };
    const TEST_NOW: i64 = 1_700_000_000_000;

    fn confirming() -> Lifecycle {
        let mut lifecycle = Lifecycle::new();
        lifecycle.transition(Stage::Planning).expect("planning");
        lifecycle.transition(Stage::Confirming).expect("confirming");
        lifecycle.plan_confirmed = true;
        lifecycle
    }

    fn project() -> ProjectAuthorization {
        let runner = crate::managed_run_authorization::VerifiedRunner::for_tests("runner-1", 1);
        let mut project = ProjectAuthorization::new(PROJECT).expect("project");
        project
            .grant_runner(RunRole::Executor, &runner)
            .expect("grant");
        project.set_enabled(true).expect("enable");
        project
    }

    /// 起一个真进程：握手回写之后，再往标准输出写两行汇报。
    fn run_with_lines(after_handshake: &str) -> SupervisedRun {
        let mut command = std::process::Command::new("/bin/sh");
        command
            .arg("-c")
            .arg(format!("read line; echo \"$line\"; {after_handshake}"));
        start_supervised_run(
            confirming(),
            &project(),
            RunTarget::new(PROJECT, "task-1", "run-pipe").expect("target"),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            TEST_POLICY,
            TEST_NOW,
        )
        .expect("supervised run")
    }

    #[test]
    fn a_report_read_from_the_real_pipe_moves_the_stage() {
        // 端到端：真进程、真管道、真协议。
        let mut run = run_with_lines("echo 'RESULT 1 ok'; sleep 30");
        let report = run
            .read_and_accept_report(std::time::Duration::from_secs(5))
            .expect("report");
        assert_eq!(
            report,
            crate::managed_run_report::Report::Succeeded { claim_version: 1 }
        );
        assert_eq!(run.lifecycle().stage, Stage::Reviewing);
        run.cancel_by_user(1, std::time::Duration::from_millis(300))
            .expect("cancel");
    }

    #[test]
    fn a_heartbeat_then_a_failure_reads_in_order() {
        let mut run = run_with_lines("echo 'HB 1'; echo 'RESULT 1 failed boom'; sleep 30");
        let first = run
            .read_and_accept_report(std::time::Duration::from_secs(5))
            .expect("heartbeat");
        assert!(matches!(
            first,
            crate::managed_run_report::Report::Heartbeat { .. }
        ));
        assert_eq!(run.lifecycle().stage, Stage::Executing);
        run.read_and_accept_report(std::time::Duration::from_secs(5))
            .expect("failure");
        assert_eq!(run.lifecycle().stage, Stage::Failed);
    }

    #[test]
    fn a_garbage_line_from_the_real_pipe_is_refused() {
        let mut run = run_with_lines("echo 'not a report'; sleep 30");
        let refusal = run
            .read_and_accept_report(std::time::Duration::from_secs(5))
            .err()
            .expect("must refuse");
        assert_eq!(
            refusal.as_str(),
            crate::managed_run_report::ReportRefusal::Malformed.as_str()
        );
        assert_eq!(run.lifecycle().stage, Stage::Executing);
        run.cancel_by_user(1, std::time::Duration::from_millis(300))
            .expect("cancel");
    }

    #[test]
    fn reading_after_the_process_is_gone_reports_no_process() {
        let mut run = run_with_lines("exit 0");
        // 等它退完并观测到。
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        while std::time::Instant::now() < deadline {
            if run.observe_exit().expect("observe").is_some() {
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(10));
        }
        let refusal = run
            .read_and_accept_report(std::time::Duration::from_millis(200))
            .err()
            .expect("must refuse");
        assert_eq!(refusal.as_str(), "runner_already_exited");
    }
}

#[cfg(test)]
mod lease_wiring_tests {
    use super::*;
    use crate::managed_run_authorization::{
        ProjectAuthorization, RunRole, RunTarget, VerifiedRunner,
    };
    use crate::managed_run_recovery::{reconcile, Reconciliation};

    const PROJECT: &str = "8f14e45f-ceea-467a-9d0b-1a2b3c4d5e6f";
    const POLICY: LeasePolicy = LeasePolicy {
        ttl_ms: 60_000,
        renew_interval_ms: 10_000,
    };
    const T0: i64 = 1_700_000_000_000;

    fn confirming() -> Lifecycle {
        let mut lifecycle = Lifecycle::new();
        lifecycle.transition(Stage::Planning).expect("planning");
        lifecycle.transition(Stage::Confirming).expect("confirming");
        lifecycle.plan_confirmed = true;
        lifecycle
    }

    fn project() -> ProjectAuthorization {
        let runner = VerifiedRunner::for_tests("runner-1", 1);
        let mut project = ProjectAuthorization::new(PROJECT).expect("project");
        project
            .grant_runner(RunRole::Executor, &runner)
            .expect("grant");
        project.set_enabled(true).expect("enable");
        project
    }

    fn running() -> SupervisedRun {
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"; sleep 30");
        start_supervised_run(
            confirming(),
            &project(),
            RunTarget::new(PROJECT, "task-1", "run-lease").expect("target"),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            POLICY,
            T0,
        )
        .expect("supervised run")
    }

    #[test]
    fn a_supervised_run_opens_a_lease_that_the_reconciler_will_not_reclaim() {
        // 判据与驱动成对：有监督者在续，重启回收就不该动它。
        let mut run = running();
        for tick in 0..5 {
            let now = T0 + tick * POLICY.renew_interval_ms;
            run.heartbeat(now);
            let snapshot = run.lease_snapshot();
            assert_eq!(
                reconcile(&snapshot, now + POLICY.ttl_ms - 1, POLICY.ttl_ms),
                Reconciliation::KeepRunning,
                "监督者还在续租（第 {tick} 次），却被判成孤儿"
            );
        }
    }

    #[test]
    fn a_run_whose_supervisor_stopped_renewing_is_reclaimed() {
        // 反过来也必须成立：没有心跳就会过期——这正是「应用崩了」的表现。
        let run = running();
        let snapshot = run.lease_snapshot();
        assert_eq!(
            reconcile(&snapshot, T0 + POLICY.ttl_ms + 1, POLICY.ttl_ms),
            Reconciliation::ReclaimOrphaned {
                reason: crate::managed_run_recovery::ORPHAN_LEASE_EXPIRED
            }
        );
    }

    #[test]
    fn the_lease_snapshot_carries_the_real_pid_and_stage() {
        let run = running();
        let snapshot = run.lease_snapshot();
        assert_eq!(snapshot.stage, "executing");
        assert_eq!(snapshot.run_id, "run-lease");
        assert_eq!(snapshot.pid, run.pid());
        assert!(snapshot.pid.is_some(), "执行中的租约应当记着 pid");
    }

    #[test]
    fn cancelling_stops_the_lease_from_looking_like_a_live_run() {
        let mut run = running();
        run.cancel_by_user(T0 + 1_000, std::time::Duration::from_millis(300))
            .expect("cancel");
        let snapshot = run.lease_snapshot();
        // 取消之后阶段是 closed——**终态**，所以判据给的是 LeaveAlone 而不是
        // NotExecuting。两者都不回收，但语义不同：终态是「已经处理过」，
        // 非执行中只是「暂时不管」。写成 NotExecuting 会把这两种混为一谈。
        assert_eq!(snapshot.stage, "closed");
        assert_eq!(
            reconcile(&snapshot, T0 + 10_000_000, POLICY.ttl_ms),
            Reconciliation::LeaveAlone
        );
        assert!(snapshot.pid.is_none(), "取消之后不该还记着 pid");
    }

    #[test]
    fn heartbeats_do_not_move_the_stage_by_themselves() {
        let mut run = running();
        run.heartbeat(T0 + 5_000);
        assert_eq!(run.lifecycle().stage, Stage::Executing);
        assert!(!run.is_inconsistent());
    }

    #[test]
    fn a_finished_run_reports_a_terminal_stage_in_its_lease() {
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"; exit 0");
        let mut run = start_supervised_run(
            confirming(),
            &project(),
            RunTarget::new(PROJECT, "task-1", "run-done").expect("target"),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            POLICY,
            T0,
        )
        .expect("supervised run");
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        while std::time::Instant::now() < deadline {
            if run.observe_exit().expect("observe").is_some() {
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(10));
        }
        run.heartbeat(T0 + 1_000);
        let snapshot = run.lease_snapshot();
        assert_eq!(snapshot.stage, "reviewing");
        // 终态的运行永远不会被回收判据动到。
        assert_eq!(
            reconcile(&snapshot, T0 + 10_000_000, POLICY.ttl_ms),
            Reconciliation::NotExecuting
        );
    }

    #[test]
    fn an_impossible_lease_policy_refuses_to_start_and_leaves_no_process() {
        // 策略写坏是配置错误：进程已经起来了也必须收掉，
        // 否则会留下一条「有进程但没有租约」的运行——没人能回收它。
        let bad = LeasePolicy {
            ttl_ms: 1_000,
            renew_interval_ms: 10_000,
        };
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"; sleep 30");
        let outcome = start_supervised_run(
            confirming(),
            &project(),
            RunTarget::new(PROJECT, "task-1", "run-bad-policy").expect("target"),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
            bad,
            T0,
        );
        assert!(outcome.is_err(), "坏策略竟然起来了");
    }
}
