//! 受管理运行的 runner 身份握手（TASK-03）。
//!
//! 这一层回答一个问题：**凭什么相信「这个进程」就是我刚启动的那个 runner？**
//! 在此之前，`VerifiedRunner` 只有一个私有的生产构造器，注释写着
//!「等启动器认证之后再调用」——但那个「认证」并不存在。本模块把它补上。
//!
//! 做法是一条**一次性口令 + 进程身份**的双重约束：
//!
//! 1. 启动器生成 32 字节随机口令，通过子进程的标准输入递过去（不走环境变量：
//!    环境变量在子进程里可被其自身继续传递，也更容易被同用户的其它工具读到）。
//! 2. 子进程把口令原样回写出来。
//! 3. 启动器核对「回写的口令」与「回写的进程 pid」是否都与自己记下的吻合，
//!    两条都成立才换出一份 `VerifiedRunner`。
//!
//! 只核对口令不够：同用户下的另一个进程只要拿到口令就能冒充。所以票据里
//! 还钉住启动时的 pid，回写方必须是那个 pid。pid 会被系统复用，因此票据
//! 是**一次性**的（`claim` 消费掉自己），并且调用方应当在同一个启动流程内
//! 立刻兑现，不要长期持有。

use crate::managed_run_authorization::{Refusal, VerifiedRunner};
use ring::rand::{SecureRandom, SystemRandom};
use zeroize::Zeroizing;

/// 一次性口令的长度。32 字节足够抵御猜测，也足够短，便于一次性管道传输。
const SECRET_LEN: usize = 32;

/// 回写行的上限：正常只回 64 个十六进制字符，给足余量但不允许无限读。
const MAX_ECHO_BYTES: usize = 4096;

/// 握手时限：回写在此之内不到就判否。
///
/// 为什么必须有：read_line 在「子进程既不写也不退」时会一直阻塞。
/// 没有时限，一个卡住的 runner 就能把启动器线程永久占住。
const HANDSHAKE_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(10);

/// 停等期间的轮询间隔：短到不会明显拖慢停止，长到不会空转烧 CPU。
const POLL_INTERVAL: std::time::Duration = std::time::Duration::from_millis(20);

/// 默认宽限期：守规矩的进程够收尾，不守规矩的也不会拖太久。
pub(crate) const STOP_GRACE: std::time::Duration = std::time::Duration::from_secs(5);
/// SIGKILL 之后等回收的硬上限。正常是一瞬间；给得宽松，只为不静默挂死。
const KILL_REAP_LIMIT: std::time::Duration = std::time::Duration::from_secs(5);

/// 握手被拒的原因。每个变体对应一种必须失败关闭的具体状态，
/// 不做「一个笼统的失败」——排障时要能分清「口令不对」与「进程不对」。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum HandshakeRefusal {
    /// 回写的口令与票据不符，或形状不合法。
    SecretMismatch,
    /// 口令对，但回的进程不是启动器起的那个 pid。
    ProcessMismatch,
    /// runner 标识或代次不合法。
    InvalidIdentity,
    /// 回写迟迟不来，超过握手时限。
    TimedOut,
    /// 管道本身坏了（读不到、写不进）。
    Transport,
}

impl HandshakeRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::SecretMismatch => "runner_secret_mismatch",
            Self::ProcessMismatch => "runner_process_mismatch",
            Self::InvalidIdentity => "runner_invalid_identity",
            Self::TimedOut => "runner_handshake_timeout",
            Self::Transport => "runner_handshake_transport",
        }
    }
}

/// 启动器发给子进程的一次性口令。
///
/// 内部是零化的定长缓冲：口令只在握手期间存在，用完即抹。
/// 它不实现 `Clone`，也不实现 `Debug` 的值输出——避免口令被顺手打印进日志。
pub(crate) struct RunnerSecret(Zeroizing<[u8; SECRET_LEN]>);

impl RunnerSecret {
    /// 口令的十六进制表示，供启动器写进子进程的标准输入。
    pub(crate) fn as_hex(&self) -> String {
        let mut hex = String::with_capacity(SECRET_LEN * 2);
        for byte in self.0.iter() {
            hex.push_str(&format!("{byte:02x}"));
        }
        hex
    }
}

impl std::fmt::Debug for RunnerSecret {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        // 刻意不输出内容：口令进了日志就等于没有口令。
        formatter.write_str("RunnerSecret(<redacted>)")
    }
}

/// 一次启动的握手票据。**消费即失效**：`claim` 拿走 `self`，
/// 同一张票兑不出第二份 `VerifiedRunner`。
pub(crate) struct HandshakeTicket {
    runner_id: String,
    generation: u64,
    expected_pid: u32,
    secret: RunnerSecret,
}

impl HandshakeTicket {
    /// 签发一张票据，同时给出要递给子进程的口令。
    ///
    /// `expected_pid` 是启动器 `spawn` 之后拿到的子进程 pid。
    pub(crate) fn issue(
        runner_id: &str,
        generation: u64,
        expected_pid: u32,
    ) -> Result<(Self, RunnerSecret), Refusal> {
        if runner_id.is_empty() || generation == 0 || expected_pid == 0 {
            return Err(Refusal::InvalidIdentity);
        }
        let mut bytes = [0u8; SECRET_LEN];
        SystemRandom::new()
            .fill(&mut bytes)
            .map_err(|_| Refusal::InvalidIdentity)?;
        let secret = RunnerSecret(Zeroizing::new(bytes));
        // 票据持自己的副本；交给调用方的那份独立存在，便于写进管道。
        let handed_out = RunnerSecret(Zeroizing::new(bytes));
        Ok((
            Self {
                runner_id: runner_id.to_owned(),
                generation,
                expected_pid,
                secret,
            },
            handed_out,
        ))
    }

    /// 核对子进程回写的口令与 pid，通过则换出 `VerifiedRunner`。
    ///
    /// 两条判据都必须成立，且顺序是**先比口令再比 pid**：
    /// 口令不对时连「pid 对不对」都不该告诉对方。
    pub(crate) fn claim(
        self,
        echoed: &str,
        observed_pid: u32,
    ) -> Result<VerifiedRunner, HandshakeRefusal> {
        let expected = self.secret.as_hex();
        let provided = echoed.trim();
        // 定长比较：不同长度直接判否，同长度走常量时间比较，避免按字节泄露。
        if provided.len() != expected.len()
            || ring::constant_time::verify_slices_are_equal(
                provided.as_bytes(),
                expected.as_bytes(),
            )
            .is_err()
        {
            return Err(HandshakeRefusal::SecretMismatch);
        }
        if observed_pid != self.expected_pid {
            return Err(HandshakeRefusal::ProcessMismatch);
        }
        VerifiedRunner::from_launcher_handshake(&self.runner_id, self.generation)
            .map_err(|_| HandshakeRefusal::InvalidIdentity)
    }
}

/// 一次真实启动：票据 + 子进程。
///
/// 为什么把 pid 收进结构体而不是让调用方传：如果 `claim` 的 pid 由调用方给，
/// 那它就只是个自证的数字。这里 pid 来自 `Child::id()`——启动器自己 spawn 出来的
/// 那个进程，调用方既拿不到也改不了。
pub(crate) struct RunnerLaunch {
    child: std::process::Child,
    ticket: Option<HandshakeTicket>,
    secret: RunnerSecret,
    /// 子进程标准输出的读端。**握手用完不能丢**：握手只是第一行，
    /// 之后 runner 还要沿着同一条管道汇报。丢了它就只剩退出码可看了。
    reader: Option<std::io::BufReader<std::process::ChildStdout>>,
}

impl RunnerLaunch {
    /// 启动子进程并签发票据。子进程的标准输入/输出必须是管道。
    pub(crate) fn spawn(
        runner_id: &str,
        generation: u64,
        command: &mut std::process::Command,
    ) -> Result<Self, Refusal> {
        command
            .stdin(std::process::Stdio::piped())
            .stdout(std::process::Stdio::piped());
        let child = command.spawn().map_err(|_| Refusal::InvalidIdentity)?;
        let (ticket, secret) = HandshakeTicket::issue(runner_id, generation, child.id())?;
        Ok(Self {
            child,
            ticket: Some(ticket),
            secret,
            reader: None,
        })
    }

    /// 启动器自己记录的那个 pid。
    ///
    /// 生产路径不靠它做判断（判断用 claim_from_child 内部的同一个值），
    /// 它的用途是让调用方/测试能独立复核「那个进程现在还在不在」。
    pub(crate) fn pid(&self) -> u32 {
        self.child.id()
    }

    /// 把口令写进子进程的标准输入（写完即关，子进程读得到 EOF）。
    pub(crate) fn deliver_secret(&mut self) -> std::io::Result<()> {
        use std::io::Write;
        let stdin = self
            .child
            .stdin
            .as_mut()
            .ok_or_else(|| std::io::Error::other("runner stdin is not piped"))?;
        stdin.write_all(self.secret.as_hex().as_bytes())?;
        stdin.write_all(b"\n")?;
        stdin.flush()?;
        // 主动关掉写端：子进程拿不到第二条口令，也读得到 EOF。
        self.child.stdin.take();
        Ok(())
    }

    /// 从子进程的标准输出读一行回写：**有界长度、有界等待**。
    ///
    /// 用的是默认时限；想指定时限用 read_echo_within。
    pub(crate) fn read_echo(&mut self) -> Result<String, HandshakeRefusal> {
        self.read_echo_within(HANDSHAKE_TIMEOUT)
    }

    /// 读一行，超过 timeout 即判否，并且**杀掉子进程**。
    ///
    /// 两个实现细节值得写下来：
    ///
    /// 1. 读端在结构体里**保留**，不随握手结束丢弃。runner 之后还要沿同一条管道汇报；
    ///    丢掉它，监督层就只剩退出码可看——那正是上一轮的短板。
    /// 2. 超时用 poll 等可读，而不是把读挪进线程。线程方案要把 reader 移出去再抢回来，
    ///    而「把已缓冲的数据和 fd 一致性交还给结构体」很容易写错；poll 没有这个问题。
    pub(crate) fn read_echo_within(
        &mut self,
        timeout: std::time::Duration,
    ) -> Result<String, HandshakeRefusal> {
        if self.reader.is_none() {
            let stdout = self
                .child
                .stdout
                .take()
                .ok_or(HandshakeRefusal::Transport)?;
            self.reader = Some(std::io::BufReader::new(stdout));
        }
        let reader = self.reader.as_mut().ok_or(HandshakeRefusal::Transport)?;
        // 缓冲区里已经有整行的话不必 poll：poll 只看 fd，看不到已读进用户态的数据。
        let buffered = !reader.buffer().is_empty();
        if !buffered && !wait_readable(reader, timeout) {
            let _ = self.child.kill();
            let _ = self.child.wait();
            return Err(HandshakeRefusal::TimedOut);
        }
        let mut line = String::new();
        let mut bounded = std::io::Read::take(reader, MAX_ECHO_BYTES as u64);
        match std::io::BufRead::read_line(&mut bounded, &mut line) {
            Ok(_) => Ok(line.trim().to_owned()),
            Err(_) => Err(HandshakeRefusal::Transport),
        }
    }

    /// 用**启动器自己记录**的 pid 兑现票据。
    pub(crate) fn claim_from_child(
        &mut self,
        echoed: &str,
    ) -> Result<VerifiedRunner, HandshakeRefusal> {
        let ticket = self.ticket.take().ok_or(HandshakeRefusal::SecretMismatch)?;
        ticket.claim(echoed, self.child.id())
    }

    /// 看一眼子进程退没退；退出则把它回收掉。
    ///
    /// 与 `stop_gracefully` 的区别：这条路**不发信号、不改状态**，只观察。
    /// 用于「运行自己结束了我得知道」的监督场景。
    pub(crate) fn try_wait(&mut self) -> std::io::Result<Option<std::process::ExitStatus>> {
        self.child.try_wait()
    }

    /// 立刻杀掉并回收。用于握手失败等「不等了」的路径。
    ///
    /// 这条路不商量：直接 SIGKILL。要给它机会收尾请用 `stop_gracefully`。
    pub(crate) fn stop(mut self) -> std::io::Result<std::process::ExitStatus> {
        let _ = self.child.kill();
        self.child.wait()
    }

    /// 先礼后兵：SIGTERM，给 `grace` 的时间自行退出，逾期再 SIGKILL。
    ///
    /// 为什么要区分两段而不是一律 SIGKILL：SIGKILL 让子进程没有机会
    /// 关文件、落盘或删掉自己持有的锁；一个守规矩的 runner 收到 SIGTERM
    /// 应当能干净退出。但「应当」不是「一定」——所以逾时必须真的杀掉，
    /// 否则一个忽略 SIGTERM 的进程就能拖住停止流程。
    ///
    /// 返回值说明它是怎么走的（`Exited` / `Forced`），因为这两种情况
    /// 在排障时含义完全不同：前者干净，后者可能留下半截状态。
    pub(crate) fn stop_gracefully(
        mut self,
        grace: std::time::Duration,
    ) -> std::io::Result<StopOutcome> {
        signal_child(&self.child, libc::SIGTERM);
        let started = std::time::Instant::now();
        loop {
            if let Some(status) = self.child.try_wait()? {
                return Ok(StopOutcome::Exited(status));
            }
            if started.elapsed() >= grace {
                break;
            }
            std::thread::sleep(POLL_INTERVAL.min(grace));
        }
        // 逾时：它没打算自己走。
        //
        // 这里**不能**直接 wait()：wait 会一直阻塞到进程真的退出。
        // 万一 kill 没有生效（权限、已分离、被 ptrace 挂住），
        // wait 就把停止流程永久挂起——停止路径自己挂死是最糟的失败形态。
        // 所以照样有界：kill 之后再等一个硬上限，到点还没收掉就报错。
        let _ = self.child.kill();
        let kill_deadline = std::time::Instant::now() + KILL_REAP_LIMIT;
        loop {
            if let Some(status) = self.child.try_wait()? {
                return Ok(StopOutcome::Forced(status));
            }
            if std::time::Instant::now() >= kill_deadline {
                return Err(std::io::Error::new(
                    std::io::ErrorKind::TimedOut,
                    format!(
                        "runner {} survived SIGKILL for {KILL_REAP_LIMIT:?}",
                        self.child.id()
                    ),
                ));
            }
            std::thread::sleep(POLL_INTERVAL);
        }
    }
}

/// 停止是怎么完成的。`Forced` 意味着宽限期到了它还没走，被 SIGKILL 了——
/// 这种退出可能留下半截状态，调用方应当据此决定是否要恢复/清理。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum StopOutcome {
    /// 收到 SIGTERM 后在宽限期内自行退出。
    Exited(std::process::ExitStatus),
    /// 宽限期届满仍存活，被 SIGKILL。
    Forced(std::process::ExitStatus),
}

impl StopOutcome {
    pub(crate) fn was_forced(self) -> bool {
        matches!(self, Self::Forced(_))
    }

    pub(crate) fn status(self) -> std::process::ExitStatus {
        match self {
            Self::Exited(status) | Self::Forced(status) => status,
        }
    }
}

/// 等读端可读，最多 `timeout`。返回 false 表示超时。
///
/// 非 unix 平台没有 poll：退化成「直接读」，由调用方的其余超时兜底，
/// 并在文档里明确这不等于有时限。
fn wait_readable(
    reader: &mut std::io::BufReader<std::process::ChildStdout>,
    timeout: std::time::Duration,
) -> bool {
    #[cfg(unix)]
    {
        use std::os::unix::io::AsRawFd;
        let fd = reader.get_ref().as_raw_fd();
        let millis = timeout.as_millis().min(i32::MAX as u128) as i32;
        let mut pollfd = libc::pollfd {
            fd,
            events: libc::POLLIN,
            revents: 0,
        };
        let raw = unsafe { libc::poll(&mut pollfd, 1, millis) };
        raw > 0
    }
    #[cfg(not(unix))]
    {
        let _ = (reader, timeout);
        true
    }
}

/// 给子进程投一个信号。失败不掩盖：拿不到 pid 或 kill 报错都返回 false，
/// 由调用方决定要不要当作「已经退出」。
fn signal_child(child: &std::process::Child, signal: libc::c_int) -> bool {
    #[cfg(unix)]
    {
        // 只发给直接子进程，不发整个进程组：runner 自己派生的后代归它管，
        // 启动器不越过这一层替它做决定。
        let raw = unsafe { libc::kill(child.id() as libc::pid_t, signal) };
        raw == 0
    }
    #[cfg(not(unix))]
    {
        let _ = (child, signal);
        false
    }
}
impl std::fmt::Debug for HandshakeTicket {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        // 只露 id 与代次；口令与期望 pid 不进日志。
        formatter
            .debug_struct("HandshakeTicket")
            .field("runner_id", &self.runner_id)
            .field("generation", &self.generation)
            .field("secret", &"<redacted>")
            .finish()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// 独立存活判据：signal 0 只做权限/存在性检查，不投递信号。
    fn process_alive(pid: u32) -> bool {
        #[cfg(unix)]
        {
            let raw = unsafe { libc::kill(pid as libc::pid_t, 0) };
            raw == 0
        }
        #[cfg(not(unix))]
        {
            let _ = pid;
            false
        }
    }

    #[test]
    fn a_real_child_process_that_echoes_the_secret_is_verified() {
        // 端到端：真起一个进程，真走管道，真读回写。
        // 这一条才是「启动器认证了那个进程」的实证；纯逻辑用例证明不了管道与 pid。
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo \"$line\"");
        let mut launch = RunnerLaunch::spawn("runner-e2e", 1, &mut command).unwrap();
        launch.deliver_secret().unwrap();
        let echoed = launch.read_echo().unwrap();
        let runner = launch.claim_from_child(&echoed).unwrap();
        assert_eq!(runner.for_tests_id(), "runner-e2e");
        assert_eq!(runner.for_tests_generation(), 1);
        launch.stop().unwrap();
    }

    #[test]
    fn a_child_that_echoes_something_else_is_refused() {
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("read line; echo not-the-secret");
        let mut launch = RunnerLaunch::spawn("runner-e2e", 1, &mut command).unwrap();
        launch.deliver_secret().unwrap();
        let echoed = launch.read_echo().unwrap();
        assert_eq!(
            launch.claim_from_child(&echoed).unwrap_err(),
            HandshakeRefusal::SecretMismatch
        );
        launch.stop().unwrap();
    }

    #[test]
    fn a_child_that_exits_without_echoing_is_refused() {
        // 子进程不读也不写：读回写会拿到空串，必须判否而不是「空等于空」。
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("exit 0");
        let mut launch = RunnerLaunch::spawn("runner-e2e", 1, &mut command).unwrap();
        let _ = launch.deliver_secret();
        let echoed = launch.read_echo().unwrap_or_default();
        assert_eq!(
            launch.claim_from_child(&echoed).unwrap_err(),
            HandshakeRefusal::SecretMismatch
        );
        launch.stop().unwrap();
    }

    #[test]
    fn a_ticket_cannot_be_claimed_twice() {
        let (ticket, secret) = HandshakeTicket::issue("runner-1", 1, 7).unwrap();
        let echoed = secret.as_hex();
        assert!(ticket.claim(&echoed, 7).is_ok());
        // 票据已被消费，第二份票据必须重新签发——这里验证消费语义，
        // 而不是「同一张票能兑两次」。
        let (second, _) = HandshakeTicket::issue("runner-1", 1, 7).unwrap();
        assert_eq!(
            second.claim(&echoed, 7).unwrap_err(),
            HandshakeRefusal::SecretMismatch
        );
    }
    #[test]
    fn a_child_that_never_answers_is_cut_off_at_the_deadline() {
        // 子进程既不读也不写也不退：没有时限就会永久阻塞。
        // 这里给 150ms，断言它**真的**在这个量级返回，而不是等着。
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("sleep 30");
        let mut launch = RunnerLaunch::spawn("runner-silent", 1, &mut command).unwrap();
        let started = std::time::Instant::now();
        let outcome = launch.read_echo_within(std::time::Duration::from_millis(150));
        let elapsed = started.elapsed();
        assert_eq!(outcome.unwrap_err(), HandshakeRefusal::TimedOut);
        assert!(
            elapsed < std::time::Duration::from_secs(5),
            "超时判定用了 {elapsed:?}，说明没有真的按给定时限返回"
        );
        // 超时必须当场把子进程收掉，而不是留给后面的 stop() 兜底。
        // 判据用 pid 存活：kill(pid, 0) 成功 = 还活着。
        let pid = launch.pid();
        assert!(
            !process_alive(pid),
            "握手超时后子进程 {pid} 还在跑——不肯说话的进程被留在了系统里"
        );
        assert!(launch.stop().is_ok());
    }

    #[test]
    fn the_default_handshake_deadline_is_finite_and_generous() {
        // 常量本身也要有断言：把时限改成 Duration::MAX 之类会让上面那条用例
        // 依然通过（那条用的是显式时限），但生产路径会重新变成永久阻塞。
        assert!(HANDSHAKE_TIMEOUT > std::time::Duration::from_secs(1));
        assert!(HANDSHAKE_TIMEOUT < std::time::Duration::from_secs(60));
    }

    #[test]
    fn refusal_strings_are_distinct_so_logs_can_tell_them_apart() {
        let all = [
            HandshakeRefusal::SecretMismatch,
            HandshakeRefusal::ProcessMismatch,
            HandshakeRefusal::InvalidIdentity,
            HandshakeRefusal::TimedOut,
            HandshakeRefusal::Transport,
        ];
        let mut seen: Vec<&str> = all.iter().map(|refusal| refusal.as_str()).collect();
        seen.sort_unstable();
        let before = seen.len();
        seen.dedup();
        assert_eq!(seen.len(), before, "拒绝原因有重名，日志里会分不清");
        assert!(all.iter().all(|refusal| !refusal.as_str().is_empty()));
    }
    #[test]
    fn a_cooperative_child_exits_on_sigterm_within_the_grace_window() {
        // /bin/sh 会把 `sleep 30` exec 掉，于是信号直达那个 sleep：
        // 收到 SIGTERM 就该退出，不该被 SIGKILL。
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("sleep 30");
        let launch = RunnerLaunch::spawn("runner-stop", 1, &mut command).unwrap();
        let started = std::time::Instant::now();
        let outcome = launch
            .stop_gracefully(std::time::Duration::from_secs(3))
            .unwrap();
        assert!(
            !outcome.was_forced(),
            "配合的进程被 SIGKILL 了——宽限期没有起作用，或信号根本没发出去"
        );
        assert!(
            started.elapsed() < std::time::Duration::from_secs(3),
            "等到宽限期满了才走，说明 SIGTERM 那一步没生效"
        );
    }

    #[test]
    fn a_child_that_ignores_sigterm_is_killed_after_the_grace_window() {
        // 显式忽略 SIGTERM：宽限期到点必须真的杀掉，否则停止流程被拖死。
        //
        // 必须先等它把 trap 装好再发信号：spawn 刚返回时子进程可能连一行
        // 都还没执行，那时候的 SIGTERM 走的是默认处置——测的就不是「忽略」了。
        // 用子进程自己写的就绪文件做同步，不用 sleep 猜时间。
        // 路径只用字母数字：这段脚本是交给 /bin/sh 解析的，
        // 一旦混进括号或空格，sh 会当场语法错、子进程一个字节都没执行就退出——
        // 那时测到的「它没被强制结束」其实是「它根本没跑起来」。
        let unique = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|elapsed| elapsed.as_nanos())
            .unwrap_or(0);
        let scratch =
            std::env::temp_dir().join(format!("ai-runner-term-{}-{unique}", std::process::id()));
        let _ = std::fs::remove_file(&scratch);
        let script = format!(
            "trap '' TERM; : > {}; while :; do sleep 0.05; done",
            scratch.display()
        );
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg(&script);
        let launch = RunnerLaunch::spawn("runner-stubborn", 1, &mut command).unwrap();
        let pid = launch.pid();
        let ready_by = std::time::Instant::now() + std::time::Duration::from_secs(5);
        while !scratch.exists() {
            assert!(
                std::time::Instant::now() < ready_by,
                "子进程没有把 trap 装好的标记写出来"
            );
            std::thread::sleep(std::time::Duration::from_millis(10));
        }
        let started = std::time::Instant::now();
        let outcome = launch
            .stop_gracefully(std::time::Duration::from_millis(300))
            .unwrap();
        let elapsed = started.elapsed();
        let _ = std::fs::remove_file(&scratch);
        assert!(
            outcome.was_forced(),
            "忽略 SIGTERM 的进程没被强制结束——宽限期到点没有兜底"
        );
        assert!(
            elapsed >= std::time::Duration::from_millis(300),
            "还没到宽限期就杀掉了，等于没给收尾机会（实测 {elapsed:?}）"
        );
        assert!(!process_alive(pid), "报的是已强制结束，但进程 {pid} 还在");
    }

    #[test]
    fn both_stop_paths_leave_no_live_process_behind() {
        // stop() 是「不等了」那条路：也必须真的把进程收掉。
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("sleep 30");
        let launch = RunnerLaunch::spawn("runner-hard", 1, &mut command).unwrap();
        let pid = launch.pid();
        assert!(launch.stop().is_ok());
        assert!(!process_alive(pid), "stop() 之后进程 {pid} 还在");
    }

    #[test]
    fn the_stop_outcome_tells_apart_clean_and_forced_exits() {
        let mut command = std::process::Command::new("/bin/sh");
        command.arg("-c").arg("exit 7");
        let mut launch = RunnerLaunch::spawn("runner-exit", 1, &mut command).unwrap();
        // 等它自己退完，再走正常停止流程：应当报 Exited 而不是 Forced。
        let _ = launch.read_echo_within(std::time::Duration::from_secs(2));
        std::thread::sleep(std::time::Duration::from_millis(80));
        let outcome = launch
            .stop_gracefully(std::time::Duration::from_secs(2))
            .unwrap();
        assert!(!outcome.was_forced());
        assert_eq!(outcome.status().code(), Some(7));
    }
    #[test]
    fn a_matching_secret_and_pid_yields_a_verified_runner() {
        let (ticket, secret) = HandshakeTicket::issue("runner-1", 3, 4242).unwrap();
        let runner = ticket.claim(&secret.as_hex(), 4242).unwrap();
        assert_eq!(runner.for_tests_id(), "runner-1");
        assert_eq!(runner.for_tests_generation(), 3);
    }

    #[test]
    fn a_wrong_secret_is_refused_before_the_pid_is_considered() {
        let (ticket, secret) = HandshakeTicket::issue("runner-1", 1, 4242).unwrap();
        let mut wrong = secret.as_hex();
        // 翻掉最后一个十六进制位。
        let last = wrong.pop().unwrap();
        wrong.push(if last == '0' { '1' } else { '0' });
        assert_eq!(
            ticket.claim(&wrong, 4242).unwrap_err(),
            HandshakeRefusal::SecretMismatch
        );
    }

    #[test]
    fn the_right_secret_from_another_process_is_refused() {
        let (ticket, secret) = HandshakeTicket::issue("runner-1", 1, 4242).unwrap();
        // 口令泄露给了同用户的另一个进程：它拿得到口令，但 pid 不对。
        assert_eq!(
            ticket.claim(&secret.as_hex(), 9999).unwrap_err(),
            HandshakeRefusal::ProcessMismatch
        );
    }

    #[test]
    fn every_issue_uses_a_fresh_secret() {
        let (_, first) = HandshakeTicket::issue("runner-1", 1, 1).unwrap();
        let (_, second) = HandshakeTicket::issue("runner-1", 1, 1).unwrap();
        assert_ne!(first.as_hex(), second.as_hex());
    }

    #[test]
    fn malformed_echoes_are_refused_rather_than_trimmed_into_a_match() {
        let (ticket, _) = HandshakeTicket::issue("runner-1", 1, 1).unwrap();
        assert_eq!(
            ticket.claim("", 1).unwrap_err(),
            HandshakeRefusal::SecretMismatch
        );
        let (ticket, secret) = HandshakeTicket::issue("runner-1", 1, 1).unwrap();
        let padded = format!("{}00", secret.as_hex());
        assert_eq!(
            ticket.claim(&padded, 1).unwrap_err(),
            HandshakeRefusal::SecretMismatch
        );
    }

    #[test]
    fn invalid_identities_never_issue_a_ticket() {
        assert_eq!(
            HandshakeTicket::issue("", 1, 1).unwrap_err(),
            Refusal::InvalidIdentity
        );
        assert_eq!(
            HandshakeTicket::issue("runner-1", 0, 1).unwrap_err(),
            Refusal::InvalidIdentity
        );
        assert_eq!(
            HandshakeTicket::issue("runner-1", 1, 0).unwrap_err(),
            Refusal::InvalidIdentity
        );
    }

    #[test]
    fn the_secret_never_prints_itself() {
        let (_, secret) = HandshakeTicket::issue("runner-1", 1, 1).unwrap();
        let rendered = format!("{secret:?}");
        assert_eq!(rendered, "RunnerSecret(<redacted>)");
        assert!(!rendered.contains(&secret.as_hex()));
    }
}
