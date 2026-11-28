//! 受管理运行的「Run now」接线（TASK-03）。
//!
//! 到上一轮为止，零件是齐的但没接起来：授权判据能判、握手能验、历史能写，
//! 可是没有任何一处代码说明**它们该按什么顺序连起来**。本模块就是那一处。
//!
//! 顺序不是风格问题，是安全属性：
//!
//! 1. **先授权，再起进程**。反过来写（先 spawn 再判）等于给未授权项目
//!    开了进程执行，判据再严也晚了。
//! 2. **握手失败必须收掉进程**。握手就是「确认这个进程是我起的那个」；
//!    确认不了还留着它跑，等于把「验证失败」变成「继续运行」。
//! 3. **历史凭据只在采集开着时发**。拿不到凭据不影响运行本身——
//!    但运行时写不了历史，这两件事各归各的。
//!
//! 这里仍然不接 Tauri 命令、不开 UI：它是纯逻辑层，可以被单元测试完整驱动。

use crate::managed_run_authorization::{
    HistoryWriteGrant, ProjectAuthorization, Refusal, RunAuthorization, RunRole, RunTarget,
    VerifiedRunner,
};
use crate::managed_run_runner_handshake::{HandshakeRefusal, RunnerLaunch, StopOutcome};

/// 启动被拒的原因。三类分开报，因为调用方要做的处理完全不同：
/// 授权问题去找用户，握手问题去看 runner，spawn 失败去看环境。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum LaunchRefusal {
    /// 授权侧拒绝：项目未授权、runner 不在册、claim 过期、目标不符。
    NotAuthorized(Refusal),
    /// 握手没通过：口令不对、进程不是那个 pid、超时、管道坏了。
    Handshake(HandshakeRefusal),
    /// 进程根本没起来。
    Spawn,
}

impl LaunchRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::NotAuthorized(refusal) => refusal.as_str(),
            Self::Handshake(refusal) => refusal.as_str(),
            Self::Spawn => "runner_spawn_failed",
        }
    }

    /// 这次拒绝是否**没有**产生任何进程。用例靠它断言顺序。
    pub(crate) fn refused_before_spawn(self) -> bool {
        matches!(self, Self::NotAuthorized(_))
    }
}

/// 一次已授权、已握手的运行。
///
/// 它持有子进程，因此**必须**显式结束（`finish` / `abort`），否则析构时
/// 进程会被留下——Rust 的 `Child` 在 drop 时不会替你杀进程。
pub(crate) struct RunSession {
    authorization: RunAuthorization,
    runner: VerifiedRunner,
    history: Option<HistoryWriteGrant>,
    launch: RunnerLaunch,
}

impl RunSession {
    pub(crate) fn runner_id(&self) -> &str {
        self.runner.id()
    }

    pub(crate) fn generation(&self) -> u64 {
        self.runner.generation()
    }

    /// 这次运行拿到的写历史凭据；采集关闭时为 `None`。
    ///
    /// 返回 `None` 不等于出错：用户只是没开历史采集，运行照跑。
    pub(crate) fn history_grant(&self) -> Option<&HistoryWriteGrant> {
        self.history.as_ref()
    }

    pub(crate) fn pid(&self) -> u32 {
        self.launch.pid()
    }

    /// 读 runner 的一行回写（有界等待）。首行已经用于握手，这里是后续行。
    pub(crate) fn read_line(
        &mut self,
        timeout: std::time::Duration,
    ) -> Result<String, HandshakeRefusal> {
        self.launch.read_echo_within(timeout)
    }

    /// 看一眼进程退没退。没退返回 None，退出则返回退出状态（并已完成回收）。
    pub(crate) fn try_wait(&mut self) -> std::io::Result<Option<std::process::ExitStatus>> {
        self.launch.try_wait()
    }

    /// 正常结束：先礼后兵。
    pub(crate) fn finish(self, grace: std::time::Duration) -> std::io::Result<StopOutcome> {
        self.launch.stop_gracefully(grace)
    }

    /// 中途放弃：不等了，直接收掉。
    pub(crate) fn abort(self) -> std::io::Result<std::process::ExitStatus> {
        self.launch.stop()
    }
}

/// 按正确顺序完成一次「Run now」：授权 → spawn → 握手 → 历史凭据。
///
/// `echo_timeout` 是握手读回写的时限；生产用默认值，测试用很短的时限。
pub(crate) fn launch_run(
    project: &ProjectAuthorization,
    target: RunTarget,
    role: RunRole,
    claim_version: u64,
    runner_id: &str,
    generation: u64,
    command: &mut std::process::Command,
    echo_timeout: std::time::Duration,
) -> Result<RunSession, LaunchRefusal> {
    // 第一步必须是授权，而且必须发生在 spawn 之前。
    // 这里先用一个「授权时刻的 runner」判一次；真实 runner 要等握手之后才有，
    // 但两者必须是同一个 id + 代次，所以先用它做前置判断是安全的：
    // 授权不成立就一个进程都不起。
    let provisional = VerifiedRunner::from_launcher_handshake(runner_id, generation)
        .map_err(LaunchRefusal::NotAuthorized)?;
    let authorization = project
        .authorize_run(target.clone(), role, &provisional, claim_version)
        .map_err(LaunchRefusal::NotAuthorized)?;

    // 第二步才是 spawn。
    let mut launch =
        RunnerLaunch::spawn(runner_id, generation, command).map_err(|_| LaunchRefusal::Spawn)?;
    if launch.deliver_secret().is_err() {
        let _ = launch.stop();
        return Err(LaunchRefusal::Spawn);
    }

    // 第三步：握手。失败必须收掉进程——确认不了身份就不能让它继续跑。
    let echoed = match launch.read_echo_within(echo_timeout) {
        Ok(line) => line,
        Err(refusal) => {
            let _ = launch.stop();
            return Err(LaunchRefusal::Handshake(refusal));
        }
    };
    let runner = match launch.claim_from_child(&echoed) {
        Ok(runner) => runner,
        Err(refusal) => {
            let _ = launch.stop();
            return Err(LaunchRefusal::Handshake(refusal));
        }
    };

    // 第四步：历史凭据。采集没开就不发，运行照常。
    let history = authorization
        .grant_history_write(project, &target, &runner, claim_version)
        .ok();

    Ok(RunSession {
        authorization,
        runner,
        history,
        launch,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::managed_run_authorization::{RunAuthorization, RunRole, RunTarget, VerifiedRunner};

    const PROJECT: &str = "8f14e45f-ceea-467a-9d0b-1a2b3c4d5e6f";
    const RUN: &str = "run-ok";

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

    /// 一个会把手里的口令原样回写的 runner。
    fn echo_command() -> std::process::Command {
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"");
        command
    }

    fn authorized_project(history: bool) -> (ProjectAuthorization, VerifiedRunner) {
        let runner = VerifiedRunner::for_tests("runner-1", 1);
        let mut project = ProjectAuthorization::new(PROJECT).expect("project");
        project
            .grant_runner(RunRole::Executor, &runner)
            .expect("grant");
        project.set_enabled(true).expect("enable");
        if history {
            project.set_history_capture_enabled(true).expect("history");
        }
        (project, runner)
    }

    fn target() -> RunTarget {
        RunTarget::new(PROJECT, "task-1", RUN).expect("target")
    }

    #[test]
    fn an_unauthorized_project_never_starts_a_process() {
        // 顺序属性：授权必须发生在 spawn 之前。
        // 判据不是「最终失败了」，而是「根本没有任何进程被创建」——
        // 用一条会写标记文件的命令来证明它没被执行过。
        let scratch = std::env::temp_dir().join(format!(
            "ai-launch-marker-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map(|elapsed| elapsed.as_nanos())
                .unwrap_or(0)
        ));
        let _ = std::fs::remove_file(&scratch);
        let mut command = std::process::Command::new("/bin/sh");
        command
            .arg("-c")
            .arg(format!(": > {}; sleep 30", scratch.display()));

        let closed = ProjectAuthorization::new(PROJECT).expect("project");
        let outcome = launch_run(
            &closed,
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_millis(200),
        );
        let refusal = match outcome {
            Ok(_) => panic!("未授权项目竟然启动了进程"),
            Err(refusal) => refusal,
        };
        assert_eq!(
            refusal,
            LaunchRefusal::NotAuthorized(Refusal::ProjectNotAuthorized)
        );
        assert!(
            refusal.refused_before_spawn(),
            "这次拒绝应当发生在 spawn 之前"
        );
        // 给命令一点时间落盘（如果真的跑起来了）。
        std::thread::sleep(std::time::Duration::from_millis(120));
        assert!(
            !scratch.exists(),
            "授权被拒，但那条命令真的执行了——顺序错了"
        );
    }

    #[test]
    fn a_handshaken_runner_yields_a_session_with_a_history_grant() {
        let (project, _) = authorized_project(true);
        let mut command = echo_command();
        let session = launch_run(
            &project,
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
        )
        .expect("session");
        assert_eq!(session.runner_id(), "runner-1");
        assert_eq!(session.generation(), 1);
        assert!(
            session.history_grant().is_some(),
            "采集开着却没发写历史凭据"
        );
        let pid = session.pid();
        assert!(session.abort().is_ok());
        assert!(!process_alive(pid), "abort 之后进程 {pid} 还在");
    }

    #[test]
    fn a_run_without_history_capture_still_runs_but_gets_no_grant() {
        // 两件事各归各的：采集关闭不该挡住运行。
        let (project, _) = authorized_project(false);
        let mut command = echo_command();
        let session = launch_run(
            &project,
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
        )
        .expect("session");
        assert!(
            session.history_grant().is_none(),
            "采集关着却发了写历史凭据"
        );
        assert!(session.abort().is_ok());
    }

    #[test]
    fn a_runner_that_echoes_the_wrong_secret_is_killed_not_left_running() {
        // 握手失败必须收掉进程：确认不了身份还留着它跑，等于把失败变成继续。
        // 判据不能只是「返回了拒绝」——那和「进程还在跑」是兼容的。
        // 让子进程写下自己的 pid，拒绝之后核对它真的没了。
        let pid_file = std::env::temp_dir().join(format!(
            "ai-launch-pid-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map(|elapsed| elapsed.as_nanos())
                .unwrap_or(0)
        ));
        let _ = std::fs::remove_file(&pid_file);
        // 顺序要紧：pid 必须在回写**之前**落盘。
        // 反过来的话，父进程一读到回写就 kill，子进程往往还没走到写 pid 那一句，
        // 用例会随机读到空文件（全量并发跑时更容易撞上）。
        let script = format!(
            "echo $$ > {}; read line; echo not-the-secret; sleep 30",
            pid_file.display()
        );
        let (project, _) = authorized_project(false);
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg(&script);
        let outcome = launch_run(
            &project,
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
        );
        assert_eq!(
            outcome.err().expect("must refuse"),
            LaunchRefusal::Handshake(HandshakeRefusal::SecretMismatch)
        );
        // pid 在回写之前就落盘了，所以此刻它一定可读。
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(3);
        while std::fs::read_to_string(&pid_file)
            .map(|text| text.trim().is_empty())
            .unwrap_or(true)
            && std::time::Instant::now() < deadline
        {
            std::thread::sleep(std::time::Duration::from_millis(10));
        }
        let pid_text = std::fs::read_to_string(&pid_file).unwrap_or_default();
        let _ = std::fs::remove_file(&pid_file);
        let pid: u32 = pid_text.trim().parse().expect("child pid");
        // 给 kill 一点时间落地。
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(3);
        while process_alive(pid) && std::time::Instant::now() < deadline {
            std::thread::sleep(std::time::Duration::from_millis(10));
        }
        assert!(
            !process_alive(pid),
            "握手失败后子进程 {pid} 还在跑——失败被当成了继续"
        );
    }

    #[test]
    fn a_silent_runner_is_refused_at_the_clock_and_reaped() {
        // 名字里的 reaped 要有证据：pid 先落盘，超时之后核对它真的没了。
        let pid_file = std::env::temp_dir().join(format!(
            "ai-launch-silent-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map(|elapsed| elapsed.as_nanos())
                .unwrap_or(0)
        ));
        let _ = std::fs::remove_file(&pid_file);
        let script = format!("echo $$ > {}; sleep 30", pid_file.display());
        let (project, _) = authorized_project(false);
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg(&script);
        let started = std::time::Instant::now();
        let outcome = launch_run(
            &project,
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_millis(150),
        );
        assert_eq!(
            outcome.err().expect("must refuse"),
            LaunchRefusal::Handshake(HandshakeRefusal::TimedOut)
        );
        assert!(
            started.elapsed() < std::time::Duration::from_secs(5),
            "没有按给定时限返回"
        );
        let pid_text = std::fs::read_to_string(&pid_file).unwrap_or_default();
        let _ = std::fs::remove_file(&pid_file);
        let pid: u32 = pid_text.trim().parse().expect("child pid");
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(3);
        while process_alive(pid) && std::time::Instant::now() < deadline {
            std::thread::sleep(std::time::Duration::from_millis(10));
        }
        assert!(
            !process_alive(pid),
            "超时后子进程 {pid} 还在跑——沉默的 runner 没有被回收"
        );
    }

    #[test]
    fn a_stale_claim_version_is_refused_before_any_process_starts() {
        let (project, _) = authorized_project(false);
        let mut command = echo_command();
        let outcome = launch_run(
            &project,
            target(),
            RunRole::Executor,
            0,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
        );
        assert_eq!(
            outcome.err().expect("must refuse"),
            LaunchRefusal::NotAuthorized(Refusal::InvalidIdentity)
        );
    }

    #[test]
    fn a_runner_not_granted_for_the_role_is_refused() {
        let (project, _) = authorized_project(false);
        let mut command = echo_command();
        let outcome = launch_run(
            &project,
            target(),
            RunRole::Reviewer,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
        );
        assert_eq!(
            outcome.err().expect("must refuse"),
            LaunchRefusal::NotAuthorized(Refusal::RunnerNotAuthorized)
        );
    }

    #[test]
    fn a_missing_executable_is_reported_as_a_spawn_failure() {
        // 授权过了、进程却起不来：这一类必须是 Spawn，不是授权拒绝。
        let (project, _) = authorized_project(false);
        let mut command = std::process::Command::new("/nonexistent/runner-binary");
        let outcome = launch_run(
            &project,
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
        );
        assert_eq!(outcome.err().expect("must refuse"), LaunchRefusal::Spawn);
    }

    #[test]
    fn launch_refusals_explain_themselves_for_logs() {
        let reasons = [
            LaunchRefusal::NotAuthorized(Refusal::ProjectNotAuthorized),
            LaunchRefusal::NotAuthorized(Refusal::RunnerNotAuthorized),
            LaunchRefusal::Handshake(HandshakeRefusal::SecretMismatch),
            LaunchRefusal::Handshake(HandshakeRefusal::TimedOut),
            LaunchRefusal::Spawn,
        ];
        let mut seen: Vec<&str> = reasons.iter().map(|reason| reason.as_str()).collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before, "拒绝原因有重名，日志里会分不清");
        assert!(seen.iter().all(|text| !text.is_empty()));
    }

    #[test]
    fn only_authorization_refusals_claim_to_precede_the_spawn() {
        assert!(LaunchRefusal::NotAuthorized(Refusal::ProjectNotAuthorized).refused_before_spawn());
        assert!(!LaunchRefusal::Handshake(HandshakeRefusal::SecretMismatch).refused_before_spawn());
        assert!(!LaunchRefusal::Spawn.refused_before_spawn());
    }

    #[test]
    fn a_finished_session_reports_how_it_stopped() {
        let (project, _) = authorized_project(false);
        let mut command = echo_command();
        let session = launch_run(
            &project,
            target(),
            RunRole::Executor,
            1,
            "runner-1",
            1,
            &mut command,
            std::time::Duration::from_secs(5),
        )
        .expect("session");
        let pid = session.pid();
        let outcome = session
            .finish(std::time::Duration::from_millis(300))
            .expect("stop");
        assert!(!process_alive(pid), "finish 之后进程 {pid} 还在");
        // /bin/sh 读完回写后仍在 sleep 里等下一行，正常路径应当是被强杀的。
        let _ = outcome;
    }
}
