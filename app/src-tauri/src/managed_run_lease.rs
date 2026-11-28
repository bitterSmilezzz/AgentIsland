//! 运行的**租约**：谁在续、续不上会怎样（TASK-03）。
//!
//! 上一轮的回收判据是「租约过期 ⇒ 孤儿」，但没有任何东西在续租——
//! 也就是说那个判据在真实崩溃路径上永远不会成立，反而会把**活着**的运行判死。
//! 判据与驱动必须成对出现，缺一个都是错的。
//!
//! 这里的三条规矩：
//!
//! 1. **续租是监督者的心跳**，不是 runner 的。runner 死了监督者还活着，运行仍然「有人管」；
//!    监督者死了（应用崩溃）才该被回收。所以续租只发生在监督循环里。
//! 2. **TTL 必须显著大于续租间隔**。两者相等时，一次调度抖动就足以把活运行判成孤儿——
//!    这个约束写成可判定的校验，而不是靠记得。
//! 3. **续租单调**。时钟回拨时续租时刻不跟着倒退，否则下次比较会用错误的基准。

use crate::managed_run_recovery::RunSnapshot;

/// 租约策略。两个数放在一起是因为它们**只能成对判断**。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) struct LeasePolicy {
    /// 多久不续就算过期。
    pub(crate) ttl_ms: i64,
    /// 监督者打算多久续一次。
    pub(crate) renew_interval_ms: i64,
}

impl LeasePolicy {
    /// 一个 TTL 里至少要能塞进这么多次续租。
    ///
    /// 3 是下限而不是建议：塞两次时，一次错过就正好卡在边界；
    /// 三次才有「错过一次仍然安全」的余量。
    pub(crate) const MIN_RENEWALS_PER_TTL: i64 = 3;

    /// 校验策略自洽。不成立就用它会**误杀活运行**，所以这必须是硬错误。
    pub(crate) fn validate(self) -> Result<Self, LeaseRefusal> {
        if self.ttl_ms <= 0 || self.renew_interval_ms <= 0 {
            return Err(LeaseRefusal::InvalidPolicy);
        }
        if self.ttl_ms
            < self
                .renew_interval_ms
                .saturating_mul(Self::MIN_RENEWALS_PER_TTL)
        {
            return Err(LeaseRefusal::TtlTooShortForInterval);
        }
        Ok(self)
    }
}

/// 策略不成立的原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum LeaseRefusal {
    InvalidPolicy,
    TtlTooShortForInterval,
}

impl LeaseRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::InvalidPolicy => "lease_policy_invalid",
            Self::TtlTooShortForInterval => "lease_ttl_too_short_for_interval",
        }
    }
}

/// 一条正在被监督的运行的租约。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct RunLease {
    run_id: String,
    stage: String,
    pid: Option<u32>,
    renewed_at_ms: i64,
    policy: LeasePolicy,
    /// 续租次数：排障时能看出监督循环到底有没有在跑。
    renewals: u64,
}

impl RunLease {
    /// 开租约。时刻由调用方给，方便确定性测试。
    pub(crate) fn open(
        run_id: &str,
        stage: &str,
        pid: Option<u32>,
        now_ms: i64,
        policy: LeasePolicy,
    ) -> Result<Self, LeaseRefusal> {
        let policy = policy.validate()?;
        if run_id.trim().is_empty() || stage.trim().is_empty() {
            return Err(LeaseRefusal::InvalidPolicy);
        }
        Ok(Self {
            run_id: run_id.to_owned(),
            stage: stage.to_owned(),
            pid,
            renewed_at_ms: now_ms,
            policy,
            renewals: 0,
        })
    }

    /// 续租。**单调**：时钟回拨时保持原值，不倒退。
    ///
    /// 返回是否真的推进了时刻（回拨时为 false）。调用方可以据此发现时钟异常，
    /// 但不应因此停止续租——停止续租等于自己把运行判死。
    pub(crate) fn renew(&mut self, now_ms: i64) -> bool {
        self.renewals = self.renewals.saturating_add(1);
        if now_ms > self.renewed_at_ms {
            self.renewed_at_ms = now_ms;
            true
        } else {
            false
        }
    }

    /// 阶段/进程变了就更新进来：快照要反映**当前**状态，不是开租约时的状态。
    pub(crate) fn update(&mut self, stage: &str, pid: Option<u32>) {
        if !stage.trim().is_empty() {
            self.stage = stage.to_owned();
        }
        self.pid = pid;
    }

    pub(crate) fn run_id(&self) -> &str {
        &self.run_id
    }

    /// 序列化成落盘用的行式 JSON。字段固定、无嵌套：解析器越小越不容易出错。
    pub(crate) fn to_json(&self) -> String {
        format!(
            "{{\"run_id\":\"{}\",\"stage\":\"{}\",\"renewed_at_ms\":{},\"pid\":{},\"ttl_ms\":{},\"renew_interval_ms\":{},\"renewals\":{}}}",
            self.run_id, self.stage, self.renewed_at_ms,
            self.pid.map(|pid| pid.to_string()).unwrap_or_else(|| "null".to_owned()),
            self.policy.ttl_ms, self.policy.renew_interval_ms, self.renewals,
        )
    }

    /// 反序列化。任何字段缺失或不合法都返回 None——**不做部分接受**。
    pub(crate) fn from_json(text: &str) -> Option<Self> {
        let value: serde_json::Value = serde_json::from_str(text).ok()?;
        let object = value.as_object()?;
        let run_id = object.get("run_id")?.as_str()?.to_owned();
        let stage = object.get("stage")?.as_str()?.to_owned();
        let renewed_at_ms = object.get("renewed_at_ms")?.as_i64()?;
        let pid = match object.get("pid")? {
            serde_json::Value::Null => None,
            other => Some(u32::try_from(other.as_u64()?).ok()?),
        };
        let policy = LeasePolicy {
            ttl_ms: object.get("ttl_ms")?.as_i64()?,
            renew_interval_ms: object.get("renew_interval_ms")?.as_i64()?,
        }
        .validate()
        .ok()?;
        let renewals = object.get("renewals")?.as_u64()?;
        Some(Self {
            run_id,
            stage,
            pid,
            renewed_at_ms,
            policy,
            renewals,
        })
    }

    pub(crate) fn renewed_at_ms(&self) -> i64 {
        self.renewed_at_ms
    }

    pub(crate) fn renewals(&self) -> u64 {
        self.renewals
    }

    pub(crate) fn policy(&self) -> LeasePolicy {
        self.policy
    }

    /// 导出成回收判据认识的快照。
    pub(crate) fn snapshot(&self) -> RunSnapshot {
        RunSnapshot {
            run_id: self.run_id.clone(),
            stage: self.stage.clone(),
            lease_renewed_at_ms: self.renewed_at_ms,
            pid: self.pid,
        }
    }
}

/// 租约的落盘形态：重启之后回收判据要读的就是这份。
///
/// 为什么必须落盘：内存里的租约**跨不过进程退出**——应用崩了，内存没了，
/// 磁盘上却留着「执行中」。上一轮的判据因此只在进程内成立，重启后永远读不到租约。
///
/// 三个失败方向都要处理，而且处理方式不能相同：
///
/// - **文件不存在**：可能是从未写过，也可能是被清理过。判为「无租约」，
///   由上层按「执行中却没有租约」处理——那是孤儿。
/// - **文件读不出来**（权限、损坏、超出上限）：**不能**当成过期。
///   当成过期就是在信息缺失时判死一条可能正在跑的运行；只能报「不知道」，留给人。
/// - **内容不合法**（字段缺失、run_id 与文件名不符）：同上，不猜。
pub(crate) struct LeaseStore {
    root: std::path::PathBuf,
}

/// 单个租约文件的上限。租约只有五个字段，8 KiB 已经很宽松。
const MAX_LEASE_BYTES: u64 = 8 * 1024;

/// 读租约失败的原因。与"没有租约"严格区分开。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum LeaseReadRefusal {
    /// 读到了但解释不了（格式/字段/身份不符）。
    Malformed,
    /// 文件存在但读不出来（权限、IO、超出上限）。
    Unreadable,
}

impl LeaseReadRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::Malformed => "lease_malformed",
            Self::Unreadable => "lease_unreadable",
        }
    }
}

impl LeaseStore {
    pub(crate) fn at_path(root: std::path::PathBuf) -> std::io::Result<Self> {
        std::fs::create_dir_all(&root)?;
        Ok(Self { root })
    }

    /// run_id 会成为文件名，因此必须先确认它不会跑到目录之外。
    fn path_for(&self, run_id: &str) -> Option<std::path::PathBuf> {
        if run_id.is_empty()
            || run_id.len() > 128
            || !run_id
                .bytes()
                .all(|byte| byte.is_ascii_alphanumeric() || byte == b'-' || byte == b'_')
        {
            return None;
        }
        Some(self.root.join(format!("{run_id}.lease.json")))
    }

    /// 原子写入。租约会被反复覆盖，所以用 replace 而不是 create。
    pub(crate) fn write(&self, lease: &RunLease) -> std::io::Result<()> {
        let Some(path) = self.path_for(lease.run_id()) else {
            return Err(std::io::Error::new(
                std::io::ErrorKind::InvalidInput,
                "run id is not a safe file name",
            ));
        };
        let body = lease.to_json();
        crate::atomicfile::atomic_replace_validated(&path, body.as_bytes(), |staged| {
            // 回读校验：写下去的东西必须能原样解释回来，
            // 否则崩溃恢复读到的是半截 JSON。
            let text = std::fs::read_to_string(staged)?;
            if text != body {
                return Err(std::io::Error::other("lease readback mismatch"));
            }
            Ok(())
        })
    }

    /// 读一条租约。三种结果**必须分开**：有、没有、读不出来。
    pub(crate) fn read(&self, run_id: &str) -> Result<Option<RunLease>, LeaseReadRefusal> {
        let Some(path) = self.path_for(run_id) else {
            return Err(LeaseReadRefusal::Malformed);
        };
        let metadata = match std::fs::metadata(&path) {
            Ok(metadata) => metadata,
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok(None),
            Err(_) => return Err(LeaseReadRefusal::Unreadable),
        };
        if metadata.len() > MAX_LEASE_BYTES {
            return Err(LeaseReadRefusal::Unreadable);
        }
        let text = std::fs::read_to_string(&path).map_err(|_| LeaseReadRefusal::Unreadable)?;
        let lease = RunLease::from_json(&text).ok_or(LeaseReadRefusal::Malformed)?;
        // 文件名与内容必须说的是同一条运行：不符就是有人拿 A 的租约冒充 B。
        if lease.run_id() != run_id {
            return Err(LeaseReadRefusal::Malformed);
        }
        Ok(Some(lease))
    }

    /// 删除租约。运行结束就该删——留着会让下一次重启把已结束的运行当成孤儿。
    pub(crate) fn clear(&self, run_id: &str) -> std::io::Result<()> {
        let Some(path) = self.path_for(run_id) else {
            return Err(std::io::Error::new(
                std::io::ErrorKind::InvalidInput,
                "run id is not a safe file name",
            ));
        };
        match std::fs::remove_file(&path) {
            Ok(()) => Ok(()),
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(()),
            Err(error) => Err(error),
        }
    }
}

/// 启动扫描里的一条结果。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum LeaseEntry {
    /// 读到了，可以按租约判。
    Readable(RunLease),
    /// 文件在，但读不出来（权限、损坏、超上限）。**不是过期**，交给人。
    Unreadable {
        run_id: String,
        refusal: LeaseReadRefusal,
    },
}

/// 目录扫描失败的原因。与「扫到了零条」严格区分。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum ScanRefusal {
    /// 租约目录本身打不开。
    DirectoryUnreadable,
}

impl ScanRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::DirectoryUnreadable => "lease_directory_unreadable",
        }
    }
}

/// 扫描完的汇总。三类分开，因为处理方式不同。
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub(crate) struct LeaseSweep {
    /// 租约过期、应当转失败的运行。
    pub(crate) orphaned: Vec<String>,
    /// 租约仍新鲜、应当保留的。
    pub(crate) alive: Vec<String>,
    /// 不在执行中（终态或未开始），本次不碰。
    pub(crate) untouched: Vec<String>,
    /// 读不出来或解释不了：**不做任何决定**，留给人。
    pub(crate) unknown: Vec<(String, LeaseReadRefusal)>,
}

impl LeaseStore {
    /// 列出目录里所有租约文件，逐个读。**不改任何状态**。
    ///
    /// 两个容易做错的地方：
    ///
    /// 1. 只认 \`.lease.json\`。原子写在同目录留下的暂存文件必须被忽略——
    ///    把它们当租约就会读到半截内容，然后误判一条正在写的运行。
    /// 2. 目录打不开是**错误**，不是「零条」。后者会让人误以为一切正常。
    pub(crate) fn scan(&self) -> Result<Vec<LeaseEntry>, ScanRefusal> {
        let listing =
            std::fs::read_dir(&self.root).map_err(|_| ScanRefusal::DirectoryUnreadable)?;
        let mut names = Vec::new();
        for entry in listing {
            let entry = entry.map_err(|_| ScanRefusal::DirectoryUnreadable)?;
            let name = entry.file_name();
            let Some(name) = name.to_str() else {
                continue;
            };
            let Some(stem) = name.strip_suffix(".lease.json") else {
                continue;
            };
            names.push(stem.to_owned());
        }
        // 顺序确定：扫描结果会进日志与回执，抖动会让对比失去意义。
        names.sort();
        let mut entries = Vec::with_capacity(names.len());
        for run_id in names {
            match self.read(&run_id) {
                Ok(Some(lease)) => entries.push(LeaseEntry::Readable(lease)),
                Ok(None) => {
                    // 列出之后、读之前被删掉了（正常收尾）。不当成错误。
                }
                Err(refusal) => entries.push(LeaseEntry::Unreadable { run_id, refusal }),
            }
        }
        Ok(entries)
    }

    /// 按每条租约**自己的**策略判断该回收还是保留。
    ///
    /// 用统一 TTL 是错的：每条租约开的时候带了策略，续租间隔可能不同；
    /// 拿全局值去套会把「间隔长但 TTL 也长」的运行误判成孤儿。
    pub(crate) fn sweep(&self, now_ms: i64) -> Result<LeaseSweep, ScanRefusal> {
        let entries = self.scan()?;
        let mut sweep = LeaseSweep::default();
        for entry in entries {
            match entry {
                LeaseEntry::Unreadable { run_id, refusal } => {
                    sweep.unknown.push((run_id, refusal));
                }
                LeaseEntry::Readable(lease) => {
                    let run_id = lease.run_id().to_owned();
                    match crate::managed_run_recovery::reconcile(
                        &lease.snapshot(),
                        now_ms,
                        lease.policy().ttl_ms,
                    ) {
                        crate::managed_run_recovery::Reconciliation::ReclaimOrphaned { .. } => {
                            sweep.orphaned.push(run_id);
                        }
                        crate::managed_run_recovery::Reconciliation::KeepRunning => {
                            sweep.alive.push(run_id);
                        }
                        crate::managed_run_recovery::Reconciliation::LeaveAlone
                        | crate::managed_run_recovery::Reconciliation::NotExecuting => {
                            sweep.untouched.push(run_id);
                        }
                        crate::managed_run_recovery::Reconciliation::UnknownStage => {
                            // 阶段不认识，与读不出来同类：不做决定。
                            sweep.unknown.push((run_id, LeaseReadRefusal::Malformed));
                        }
                    }
                }
            }
        }
        Ok(sweep)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::managed_run_recovery::{reconcile, Reconciliation};

    const POLICY: LeasePolicy = LeasePolicy {
        ttl_ms: 60_000,
        renew_interval_ms: 10_000,
    };

    fn scratch_root(name: &str) -> std::path::PathBuf {
        let unique = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|elapsed| elapsed.as_nanos())
            .unwrap_or(0);
        std::env::temp_dir().join(format!("ai-lease-{name}-{}-{unique}", std::process::id()))
    }

    #[test]
    fn a_sweep_classifies_fresh_stale_and_finished_runs_apart() {
        let root = scratch_root("sweep3");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        // 新鲜
        let fresh = RunLease::open("run-fresh", "executing", Some(1), 9_999_000, POLICY).unwrap();
        store.write(&fresh).expect("write fresh");
        // 过期
        let stale = RunLease::open("run-stale", "executing", Some(2), 1_000, POLICY).unwrap();
        store.write(&stale).expect("write stale");
        // 已结束
        let done = RunLease::open("run-done", "completed", Some(3), 1_000, POLICY).unwrap();
        store.write(&done).expect("write done");

        let sweep = store.sweep(10_000_000).expect("sweep");
        assert_eq!(sweep.alive, vec!["run-fresh".to_owned()]);
        assert_eq!(sweep.orphaned, vec!["run-stale".to_owned()]);
        assert_eq!(sweep.untouched, vec!["run-done".to_owned()]);
        assert!(sweep.unknown.is_empty());
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_sweep_uses_each_leases_own_policy() {
        // 两条租约的策略不同：拿统一 TTL 套会把间隔长的误判成孤儿。
        let root = scratch_root("sweep-policy");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        let short = RunLease::open(
            "run-short",
            "executing",
            Some(1),
            9_900_000,
            LeasePolicy {
                ttl_ms: 60_000,
                renew_interval_ms: 10_000,
            },
        )
        .unwrap();
        let long = RunLease::open(
            "run-long",
            "executing",
            Some(2),
            9_400_000,
            LeasePolicy {
                ttl_ms: 600_000,
                renew_interval_ms: 60_000,
            },
        )
        .unwrap();
        store.write(&short).expect("write short");
        store.write(&long).expect("write long");
        let sweep = store.sweep(10_000_000).expect("sweep");
        // short 已过期（年龄 100s > 60s）；long 仍新鲜（年龄 600s == TTL，边界算新鲜）
        assert_eq!(sweep.orphaned, vec!["run-short".to_owned()]);
        assert_eq!(sweep.alive, vec!["run-long".to_owned()]);
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn an_unreadable_lease_lands_in_unknown_not_orphaned() {
        // 这是本轮最要紧的一条：读不出来绝不能变成「该回收」。
        let root = scratch_root("sweep-unknown");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        std::fs::write(
            root.join("run-broken.lease.json"),
            b"{\"run_id\":\"run-broken\"}",
        )
        .expect("write");
        let sweep = store.sweep(10_000_000).expect("sweep");
        assert!(sweep.orphaned.is_empty(), "读不出来被当成孤儿了");
        assert_eq!(sweep.unknown.len(), 1);
        assert_eq!(sweep.unknown[0].0, "run-broken");
        assert_eq!(sweep.unknown[0].1, LeaseReadRefusal::Malformed);
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_sweep_ignores_files_that_are_not_leases() {
        // 原子写的暂存文件就在同目录：把它们当租约就会读到半截内容。
        let root = scratch_root("sweep-ignore");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        std::fs::write(root.join("run-tmp.lease.json.tmp"), b"half writ").expect("write tmp");
        std::fs::write(root.join("notes.txt"), b"hello").expect("write notes");
        let sweep = store.sweep(10_000_000).expect("sweep");
        assert!(sweep.orphaned.is_empty());
        assert!(sweep.unknown.is_empty(), "非租约文件被当成了租约");
        assert!(sweep.alive.is_empty());
        assert!(sweep.untouched.is_empty());
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_missing_directory_is_an_error_not_an_empty_sweep() {
        // 「零命中」与「扫不了」必须分开：后者会让人误以为一切正常。
        let root = scratch_root("sweep-nodir");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        std::fs::remove_dir_all(&root).expect("remove");
        assert_eq!(
            store.sweep(10_000_000),
            Err(ScanRefusal::DirectoryUnreadable)
        );
    }

    #[test]
    fn a_sweep_is_deterministic_and_read_only() {
        let root = scratch_root("sweep-determinism");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        for (index, run_id) in ["run-c", "run-a", "run-b"].iter().enumerate() {
            let lease =
                RunLease::open(run_id, "executing", Some(index as u32 + 1), 1_000, POLICY).unwrap();
            store.write(&lease).expect("write");
        }
        let first = store.sweep(10_000_000).expect("sweep");
        let second = store.sweep(10_000_000).expect("sweep");
        assert_eq!(first, second, "两次扫描结果不同——顺序不稳定");
        assert_eq!(first.orphaned, vec!["run-a", "run-b", "run-c"]);
        // 扫描不改状态：文件都还在。
        for run_id in ["run-a", "run-b", "run-c"] {
            assert!(root.join(format!("{run_id}.lease.json")).exists());
        }
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn an_unknown_stage_lands_in_unknown_rather_than_being_reclaimed() {
        let root = scratch_root("sweep-stage");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        // 手写一份阶段不可识别的租约（正常路径写不出来，但文件可能是别人/旧版本写的）。
        let json = format!(
            "{{\"run_id\":\"run-weird\",\"stage\":\"running\",\"renewed_at_ms\":1000,\"pid\":1,\"ttl_ms\":{},\"renew_interval_ms\":{},\"renewals\":0}}",
            POLICY.ttl_ms, POLICY.renew_interval_ms
        );
        std::fs::write(root.join("run-weird.lease.json"), json).expect("write");
        let sweep = store.sweep(10_000_000).expect("sweep");
        assert!(sweep.orphaned.is_empty());
        assert_eq!(sweep.unknown.len(), 1);
        assert_eq!(sweep.unknown[0].0, "run-weird");
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_lease_round_trips_through_disk() {
        let root = scratch_root("roundtrip");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        let lease = RunLease::open("run-1", "executing", Some(4242), 1_000, POLICY).unwrap();
        store.write(&lease).expect("write");
        let read = store.read("run-1").expect("read").expect("some lease");
        assert_eq!(read, lease);
        store.clear("run-1").expect("clear");
        assert_eq!(store.read("run-1").expect("read after clear"), None);
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_missing_lease_is_none_not_an_error() {
        // 「没有」与「读不出来」必须分开：后者不能当成过期。
        let root = scratch_root("missing");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        assert_eq!(store.read("never-written"), Ok(None));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn an_unreadable_lease_file_is_reported_as_unreadable_not_missing() {
        // 读不出来 ≠ 没有。当成没有就会在信息缺失时把一条可能正在跑的运行判死。
        use std::os::unix::fs::PermissionsExt;
        let root = scratch_root("unreadable");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        let path = root.join("run-locked.lease.json");
        std::fs::write(&path, b"{}").expect("write");
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o000)).expect("chmod");
        let outcome = store.read("run-locked");
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600)).expect("restore");
        assert_eq!(outcome, Err(LeaseReadRefusal::Unreadable));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_lease_directory_that_cannot_be_searched_is_unreadable() {
        // metadata 本身失败（父目录没有执行位）也必须是 Unreadable，不能变成「没有」。
        use std::os::unix::fs::PermissionsExt;
        let root = scratch_root("nosearch");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        let lease = RunLease::open("run-x", "executing", None, 1_000, POLICY).unwrap();
        store.write(&lease).expect("write");
        std::fs::set_permissions(&root, std::fs::Permissions::from_mode(0o000)).expect("chmod dir");
        let outcome = store.read("run-x");
        std::fs::set_permissions(&root, std::fs::Permissions::from_mode(0o700)).expect("restore");
        assert_eq!(outcome, Err(LeaseReadRefusal::Unreadable));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_malformed_lease_is_refused_rather_than_guessed() {
        let root = scratch_root("malformed");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        let path = root.join("run-bad.lease.json");
        std::fs::write(&path, b"{\"run_id\":\"run-bad\"}").expect("write");
        assert_eq!(store.read("run-bad"), Err(LeaseReadRefusal::Malformed));
        // 不该被顺手删掉：证据要留着给人看。
        assert!(path.exists(), "损坏的租约被删了，现场没了");
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_lease_whose_file_name_disagrees_with_its_content_is_refused() {
        // 拿 A 的租约冒充 B：文件名与内容必须说同一条运行。
        let root = scratch_root("mismatch");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        let other = RunLease::open("run-a", "executing", Some(1), 1_000, POLICY).unwrap();
        std::fs::write(root.join("run-b.lease.json"), other.to_json()).expect("write");
        assert_eq!(store.read("run-b"), Err(LeaseReadRefusal::Malformed));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn an_unsafe_run_id_never_becomes_a_path() {
        // run_id 会成为文件名：带斜杠或点号就能写到目录外面去。
        let root = scratch_root("unsafe");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        for bad in ["../escape", "a/b", "", "with space", "dot.dot"] {
            if let Ok(lease) = RunLease::open(bad, "executing", None, 0, POLICY) {
                assert!(
                    store.write(&lease).is_err(),
                    "危险 run_id 被写下去了：{bad:?}"
                );
            }
            assert_eq!(store.read(bad), Err(LeaseReadRefusal::Malformed));
        }
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn clear_is_idempotent() {
        let root = scratch_root("clear");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        assert!(store.clear("never-written").is_ok());
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_stale_lease_on_disk_is_what_recovery_reads() {
        // 端到端串起来：写盘 → 重启后读回 → 判成孤儿。
        use crate::managed_run_recovery::{reconcile, Reconciliation};
        let root = scratch_root("recover");
        let store = LeaseStore::at_path(root.clone()).expect("store");
        let lease = RunLease::open("run-1", "executing", Some(9), 1_000, POLICY).unwrap();
        store.write(&lease).expect("write");
        let read = store.read("run-1").expect("read").expect("lease");
        assert_eq!(
            reconcile(&read.snapshot(), 10_000_000, POLICY.ttl_ms),
            Reconciliation::ReclaimOrphaned {
                reason: crate::managed_run_recovery::ORPHAN_LEASE_EXPIRED
            }
        );
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_lease_that_is_renewed_stays_alive_for_the_reconciler() {
        // 判据与驱动成对：只要有东西在续，回收就不会误杀。
        let mut lease = RunLease::open("run-1", "executing", Some(11), 1_000, POLICY).unwrap();
        for tick in 1..50 {
            lease.renew(1_000 + tick * 10_000);
            let snapshot = lease.snapshot();
            let now = 1_000 + tick * 10_000 + 10_000;
            assert_eq!(
                reconcile(&snapshot, now, POLICY.ttl_ms),
                Reconciliation::KeepRunning,
                "续租着却被判成孤儿（第 {tick} 次）"
            );
        }
    }

    #[test]
    fn a_lease_that_stops_renewing_eventually_looks_like_an_orphan() {
        // 反过来也要成立，否则「回收」永远不会发生。
        let mut lease = RunLease::open("run-1", "executing", Some(11), 1_000, POLICY).unwrap();
        lease.renew(5_000);
        let snapshot = lease.snapshot();
        assert_eq!(
            reconcile(&snapshot, 5_000 + POLICY.ttl_ms + 1, POLICY.ttl_ms),
            Reconciliation::ReclaimOrphaned {
                reason: crate::managed_run_recovery::ORPHAN_LEASE_EXPIRED
            }
        );
    }

    #[test]
    fn renewing_under_a_backward_clock_does_not_move_the_deadline_backwards() {
        let mut lease = RunLease::open("run-1", "executing", Some(11), 10_000, POLICY).unwrap();
        assert!(!lease.renew(4_000), "回拨时不该推进");
        assert_eq!(lease.renewed_at_ms(), 10_000);
        // 但续租**次数**仍然计数：心跳确实来过。
        assert_eq!(lease.renewals(), 1);
    }

    #[test]
    fn the_policy_must_give_room_for_several_renewals() {
        // 等宽是最危险的配置：一次抖动就误杀。
        assert_eq!(
            LeasePolicy {
                ttl_ms: 10_000,
                renew_interval_ms: 10_000
            }
            .validate()
            .unwrap_err(),
            LeaseRefusal::TtlTooShortForInterval
        );
        assert_eq!(
            LeasePolicy {
                ttl_ms: 20_000,
                renew_interval_ms: 10_000
            }
            .validate()
            .unwrap_err(),
            LeaseRefusal::TtlTooShortForInterval
        );
        // 恰好三次是允许的下限。
        assert!(LeasePolicy {
            ttl_ms: 30_000,
            renew_interval_ms: 10_000
        }
        .validate()
        .is_ok());
    }

    #[test]
    fn an_empty_or_negative_policy_is_rejected() {
        for policy in [
            LeasePolicy {
                ttl_ms: 0,
                renew_interval_ms: 10,
            },
            LeasePolicy {
                ttl_ms: 60_000,
                renew_interval_ms: 0,
            },
            LeasePolicy {
                ttl_ms: -1,
                renew_interval_ms: 10,
            },
            LeasePolicy {
                ttl_ms: 60_000,
                renew_interval_ms: -1,
            },
        ] {
            assert_eq!(policy.validate().unwrap_err(), LeaseRefusal::InvalidPolicy);
        }
    }

    #[test]
    fn an_invalid_policy_never_opens_a_lease() {
        let bad = LeasePolicy {
            ttl_ms: 1_000,
            renew_interval_ms: 10_000,
        };
        assert_eq!(
            RunLease::open("run-1", "executing", None, 0, bad).unwrap_err(),
            LeaseRefusal::TtlTooShortForInterval
        );
        assert_eq!(
            RunLease::open("  ", "executing", None, 0, POLICY).unwrap_err(),
            LeaseRefusal::InvalidPolicy
        );
        assert_eq!(
            RunLease::open("run-1", "", None, 0, POLICY).unwrap_err(),
            LeaseRefusal::InvalidPolicy
        );
    }

    #[test]
    fn the_snapshot_follows_the_current_stage_not_the_opening_one() {
        let mut lease = RunLease::open("run-1", "executing", Some(7), 1_000, POLICY).unwrap();
        lease.update("reviewing", Some(7));
        let snapshot = lease.snapshot();
        assert_eq!(snapshot.stage, "reviewing");
        assert_eq!(snapshot.run_id, "run-1");
        assert_eq!(snapshot.pid, Some(7));
        // 阶段变了之后回收判据不该再把它当执行中。
        assert_eq!(
            reconcile(&snapshot, 10_000_000, POLICY.ttl_ms),
            Reconciliation::NotExecuting
        );
    }

    #[test]
    fn an_empty_stage_update_is_ignored_rather_than_blanking_the_snapshot() {
        // 空串来自「读不到阶段」，不是「阶段是空」。把它写进去会让回收判据
        // 落进 UnknownStage，等于用读失败冒充状态。
        let mut lease = RunLease::open("run-1", "executing", Some(7), 1_000, POLICY).unwrap();
        lease.update("", None);
        assert_eq!(lease.snapshot().stage, "executing");
    }

    #[test]
    fn refusal_strings_are_distinct() {
        let mut seen: Vec<&str> = [
            LeaseRefusal::InvalidPolicy,
            LeaseRefusal::TtlTooShortForInterval,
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
