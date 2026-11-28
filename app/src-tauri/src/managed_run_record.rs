//! 运行的持久记录与启动恢复（TASK-03）。
//!
//! 到上一轮为止，回收链条还差最后一节：租约落盘了、扫描有了、判定是纯函数，
//! 但没有任何持久记录说「这条运行现在是什么阶段」。于是「判定为孤儿」之后无处落笔——
//! 重启恢复读得到租约，却没有可以改成 failed 的对象。
//!
//! 这个模块补上这一节，并把三者接起来：租约（谁在管）+ 记录（现在什么阶段）+ 时钟 → 恢复报告。
//!
//! 三条纪律：
//!
//! 1. **决定与执行分开**：plan_recovery 只算不写。
//! 2. **读不出来的记录不做决定**：与租约同样的口径——信息缺失时不动别人的状态。
//! 3. **报告分四类**：回收 / 保留 / 不动 / 不确定。混成两类就会把「不确定」当成「没事」。

use crate::managed_run_lease::{LeaseSweep, ScanRefusal};
/// 记录仍是执行中、而租约已经过期：这是重启后要回收的那一类。
pub(crate) const ORPHAN_AFTER_RESTART: &str = "run still executing after restart";

/// 单条运行的持久记录。字段刻意少：只留重启恢复需要判断的那几个。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct RunRecord {
    pub(crate) run_id: String,
    /// 阶段字符串，与阶段机的 as_str 一致。
    pub(crate) stage: String,
    /// 认领版本：被接管过的运行，旧记录的写入必须能识别出来。
    pub(crate) claim_version: u64,
    /// 终态原因（非终态为空）。
    pub(crate) termination: Option<String>,
    pub(crate) updated_at_ms: i64,
}

impl RunRecord {
    pub(crate) fn to_json(&self) -> String {
        format!(
            "{{\"run_id\":\"{}\",\"stage\":\"{}\",\"claim_version\":{},\"termination\":{},\"updated_at_ms\":{}}}",
            self.run_id,
            self.stage,
            self.claim_version,
            match &self.termination {
                Some(text) => format!("\"{}\"", text.replace('"', "'")),
                None => "null".to_owned(),
            },
            self.updated_at_ms,
        )
    }

    pub(crate) fn from_json(text: &str) -> Option<Self> {
        let value: serde_json::Value = serde_json::from_str(text).ok()?;
        let object = value.as_object()?;
        let run_id = object.get("run_id")?.as_str()?.to_owned();
        let stage = object.get("stage")?.as_str()?.to_owned();
        let claim_version = object.get("claim_version")?.as_u64()?;
        let termination = match object.get("termination")? {
            serde_json::Value::Null => None,
            other => Some(other.as_str()?.to_owned()),
        };
        let updated_at_ms = object.get("updated_at_ms")?.as_i64()?;
        if run_id.is_empty() || stage.is_empty() || claim_version == 0 {
            return None;
        }
        Some(Self {
            run_id,
            stage,
            claim_version,
            termination,
            updated_at_ms,
        })
    }
}

/// 恢复报告：四类分开，因为「不确定」与「没事」不能混。
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub(crate) struct RecoveryReport {
    /// 判定为孤儿、应当转失败的运行（附原因）。
    pub(crate) reclaimed: Vec<(String, String)>,
    /// 租约仍新鲜，保留。
    pub(crate) alive: Vec<String>,
    /// 已是终态或未在执行，本次不碰。
    pub(crate) untouched: Vec<String>,
    /// 读不出租约、读不出记录、或记录与租约对不上：**不做任何决定**。
    pub(crate) unknown: Vec<(String, &'static str)>,
}

/// 一条记录的读取结果。三种情况必须分开。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum RecordLookup {
    Found(RunRecord),
    Missing,
    Unreadable(&'static str),
}

/// 恢复计划：只算不写。
pub(crate) fn plan_recovery(
    sweep: &LeaseSweep,
    lookup: &dyn Fn(&str) -> RecordLookup,
) -> RecoveryReport {
    let mut report = RecoveryReport::default();

    for run_id in &sweep.alive {
        report.alive.push(run_id.clone());
    }
    for run_id in &sweep.untouched {
        report.untouched.push(run_id.clone());
    }
    for (run_id, refusal) in &sweep.unknown {
        report.unknown.push((run_id.clone(), refusal.as_str()));
    }

    for run_id in &sweep.orphaned {
        match lookup(run_id) {
            RecordLookup::Found(record) => {
                if record.run_id != *run_id {
                    // 文件名与记录内容不符：不猜，交给人。
                    report
                        .unknown
                        .push((run_id.clone(), "record_identity_mismatch"));
                    continue;
                }
                // 记录里只有阶段，没有续租时刻也没有 pid：这里要回答的是
                // 「这个阶段该不该被回收」，不是「租约还新不新」——后者上面那层已经判过了。
                // 所以直接按阶段分派，不复用 reconcile（复用会得出 pid 缺失之类无关的原因）。
                match record.stage.trim() {
                    "executing" => {
                        report
                            .reclaimed
                            .push((run_id.clone(), ORPHAN_AFTER_RESTART.to_owned()));
                    }
                    "completed" | "failed" | "closed" | "queued" | "planning" | "confirming"
                    | "reviewing" => {
                        // 记录说它已经不在执行中：以记录为准——阶段推进是监督者
                        // 主动写的，比残留的租约更可信。
                        report.untouched.push(run_id.clone());
                    }
                    _ => {
                        report
                            .unknown
                            .push((run_id.clone(), "record_unknown_stage"));
                    }
                }
            }
            RecordLookup::Missing => {
                // 有租约却没有记录：可能是记录被清理过。不猜，留给人。
                report.unknown.push((run_id.clone(), "record_missing"));
            }
            RecordLookup::Unreadable(reason) => {
                report.unknown.push((run_id.clone(), reason));
            }
        }
    }

    report
}

/// 运行记录的落盘目录。与租约同一套口径：原子写、回读校验、run_id 先过文件名白名单。
pub(crate) struct RecordStore {
    root: std::path::PathBuf,
}

/// 单条记录的上限。记录只有五个字段，8 KiB 很宽松。
const MAX_RECORD_BYTES: u64 = 8 * 1024;

impl RecordStore {
    pub(crate) fn at_path(root: std::path::PathBuf) -> std::io::Result<Self> {
        std::fs::create_dir_all(&root)?;
        Ok(Self { root })
    }

    fn path_for(&self, run_id: &str) -> Option<std::path::PathBuf> {
        if run_id.is_empty()
            || run_id.len() > 128
            || !run_id
                .bytes()
                .all(|byte| byte.is_ascii_alphanumeric() || byte == b'-' || byte == b'_')
        {
            return None;
        }
        Some(self.root.join(format!("{run_id}.record.json")))
    }

    /// 原子写入。记录会被监督者反复更新，因此用 replace。
    pub(crate) fn write(&self, record: &RunRecord) -> std::io::Result<()> {
        let Some(path) = self.path_for(&record.run_id) else {
            return Err(std::io::Error::new(
                std::io::ErrorKind::InvalidInput,
                "run id is not a safe file name",
            ));
        };
        let body = record.to_json();
        crate::atomicfile::atomic_replace_validated(&path, body.as_bytes(), |staged| {
            let text = std::fs::read_to_string(staged)?;
            if text != body {
                return Err(std::io::Error::other("record readback mismatch"));
            }
            Ok(())
        })
    }

    /// 读一条记录。三种结果分开——与租约完全同一口径。
    pub(crate) fn lookup(&self, run_id: &str) -> RecordLookup {
        let Some(path) = self.path_for(run_id) else {
            return RecordLookup::Unreadable("record_unsafe_run_id");
        };
        let metadata = match std::fs::metadata(&path) {
            Ok(metadata) => metadata,
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => {
                return RecordLookup::Missing;
            }
            Err(_) => return RecordLookup::Unreadable("record_unreadable"),
        };
        if metadata.len() > MAX_RECORD_BYTES {
            return RecordLookup::Unreadable("record_too_large");
        }
        let text = match std::fs::read_to_string(&path) {
            Ok(text) => text,
            Err(_) => return RecordLookup::Unreadable("record_unreadable"),
        };
        match RunRecord::from_json(&text) {
            Some(record) => RecordLookup::Found(record),
            None => RecordLookup::Unreadable("record_malformed"),
        }
    }

    /// 把恢复计划的「回收」那一类写成失败。**只写这一类**。
    ///
    /// 返回真正写下去的条数：写入失败会中断并返回错误，不静默跳过——
    /// 静默跳过意味着下次启动还会看到同一条孤儿，而人以为已经处理过了。
    pub(crate) fn apply_recovery(
        &self,
        report: &RecoveryReport,
        now_ms: i64,
    ) -> std::io::Result<Vec<String>> {
        let mut written = Vec::new();
        for (run_id, reason) in &report.reclaimed {
            let claim_version = match self.lookup(run_id) {
                RecordLookup::Found(record) => record.claim_version,
                _ => {
                    // 计划阶段已经确认它有记录；此刻读不到说明有人在我们背后改过。
                    // 停下来而不是编一个版本号——版本号被编出来，后面的写入就没人能验。
                    return Err(std::io::Error::other(
                        "record disappeared between planning and applying",
                    ));
                }
            };
            let record = RunRecord {
                run_id: run_id.clone(),
                stage: "failed".to_owned(),
                claim_version,
                termination: Some(reason.clone()),
                updated_at_ms: now_ms,
            };
            self.write(&record)?;
            written.push(run_id.clone());
        }
        Ok(written)
    }
}

/// 启动恢复的产出。四类判定各留一份，加上租约清理的结果。
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub(crate) struct RecoveryOutcome {
    /// 判定为孤儿并已写成失败的运行。
    pub(crate) reclaimed: Vec<String>,
    /// 租约仍新鲜、保留原样。
    pub(crate) alive: Vec<String>,
    /// 不在执行中、本次不改记录（但租约作为残留被清掉）。
    pub(crate) untouched: Vec<String>,
    /// 不做决定的那一类，**租约也留着**：证据不能连根拔。
    pub(crate) unknown: Vec<(String, &'static str)>,
    /// 清掉的残留租约条数。
    pub(crate) leases_cleared: u32,
    /// 清理失败的运行（自愈：下次启动还会看到，再清一次）。
    pub(crate) clear_failures: Vec<String>,
}

/// 启动恢复失败的原因。分两类是因为处置不同：
/// 前者什么都不该做（连记录都不能碰），后者已经写了一半、重跑会补齐。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum RecoveryRefusal {
    /// 租约目录都扫不了：不做任何决定。
    LeaseScan(ScanRefusal),
    /// 写失败：已经写下去的部分保留，重跑一次会补齐（幂等）。
    ApplyFailed,
}

impl RecoveryRefusal {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::LeaseScan(refusal) => refusal.as_str(),
            Self::ApplyFailed => "recovery_apply_failed",
        }
    }
}

/// 启动恢复：扫租约 → 读记录 → 规划 → 落笔 → 清残留租约。
///
/// 顺序钉死，每一步都有理由：
///
/// 1. **先扫**。目录都打不开时不做任何决定——连记录都不碰。
/// 2. **再规划**（纯函数，不写）。
/// 3. **后落笔**。只写 reclaimed 那一类。
/// 4. **最后清租约**。清理放在落笔之后：反过来的话，一次写失败就会让孤儿失去唯一线索，
///    下次启动它既不回收也不再被看见——静默消失比报错糟得多。
///
/// 只清 reclaimed 与 untouched 的租约：终态或非执行中的运行不该还挂着租约。
/// **unknown 的租约一个都不清**——那本来就是「说不清」，清了等于把证据抹掉。
pub(crate) fn recover_on_startup(
    leases: &crate::managed_run_lease::LeaseStore,
    records: &RecordStore,
    now_ms: i64,
) -> Result<RecoveryOutcome, RecoveryRefusal> {
    let sweep = leases.sweep(now_ms).map_err(RecoveryRefusal::LeaseScan)?;
    let report = plan_recovery(&sweep, &|run_id| records.lookup(run_id));

    // 落笔：只写回收那一类。失败就停——已经写下的保留，重跑会补齐。
    let reclaimed = records
        .apply_recovery(&report, now_ms)
        .map_err(|_| RecoveryRefusal::ApplyFailed)?;

    let mut outcome = RecoveryOutcome {
        reclaimed,
        alive: report.alive,
        untouched: report.untouched,
        unknown: report.unknown,
        leases_cleared: 0,
        clear_failures: Vec::new(),
    };

    for run_id in outcome.reclaimed.iter().chain(outcome.untouched.iter()) {
        match leases.clear(run_id) {
            Ok(()) => outcome.leases_cleared = outcome.leases_cleared.saturating_add(1),
            Err(_) => outcome.clear_failures.push(run_id.clone()),
        }
    }

    Ok(outcome)
}
#[cfg(test)]
mod tests {
    use super::*;
    use crate::managed_run_lease::{LeasePolicy, LeaseReadRefusal};

    const POLICY: LeasePolicy = LeasePolicy {
        ttl_ms: 60_000,
        renew_interval_ms: 10_000,
    };

    fn record(run_id: &str, stage: &str) -> RunRecord {
        RunRecord {
            run_id: run_id.to_owned(),
            stage: stage.to_owned(),
            claim_version: 1,
            termination: None,
            updated_at_ms: 1_000,
        }
    }

    fn sweep_with(orphaned: &[&str], alive: &[&str], untouched: &[&str]) -> LeaseSweep {
        LeaseSweep {
            orphaned: orphaned.iter().map(|id| (*id).to_owned()).collect(),
            alive: alive.iter().map(|id| (*id).to_owned()).collect(),
            untouched: untouched.iter().map(|id| (*id).to_owned()).collect(),
            unknown: Vec::new(),
        }
    }

    fn record_scratch_root(name: &str) -> std::path::PathBuf {
        let unique = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|elapsed| elapsed.as_nanos())
            .unwrap_or(0);
        std::env::temp_dir().join(format!("ai-record-{name}-{}-{unique}", std::process::id()))
    }

    #[test]
    fn a_record_entry_round_trips_through_the_store() {
        let root = record_scratch_root("roundtrip");
        let store = RecordStore::at_path(root.clone()).expect("store");
        let original = RunRecord {
            run_id: "run-1".to_owned(),
            stage: "executing".to_owned(),
            claim_version: 2,
            termination: None,
            updated_at_ms: 1_000,
        };
        store.write(&original).expect("write");
        assert_eq!(store.lookup("run-1"), RecordLookup::Found(original));
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_missing_record_is_missing_not_unreadable() {
        let root = record_scratch_root("missing");
        let store = RecordStore::at_path(root.clone()).expect("store");
        assert_eq!(store.lookup("never-written"), RecordLookup::Missing);
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn an_unreadable_record_is_not_reported_as_missing() {
        // 「读不出来」与「没有」必须分开：后者会让恢复计划把一条可能存在的运行
        // 当成「记录被清理过」，而前者至少会进 uncertain 留给人。
        use std::os::unix::fs::PermissionsExt;
        let root = record_scratch_root("unreadable");
        let store = RecordStore::at_path(root.clone()).expect("store");
        let path = root.join("run-locked.record.json");
        std::fs::write(&path, b"{}").expect("write");
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o000)).expect("chmod");
        let outcome = store.lookup("run-locked");
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600)).expect("restore");
        match outcome {
            RecordLookup::Unreadable(reason) => assert_eq!(reason, "record_unreadable"),
            other => panic!("应当是 unreadable，实际：{other:?}"),
        }
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_malformed_record_is_unreadable_rather_than_guessed() {
        let root = record_scratch_root("malformed");
        let store = RecordStore::at_path(root.clone()).expect("store");
        std::fs::write(root.join("run-bad.record.json"), b"{}").expect("write");
        match store.lookup("run-bad") {
            RecordLookup::Unreadable(reason) => assert_eq!(reason, "record_malformed"),
            other => panic!("应当是 unreadable，实际：{other:?}"),
        }
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_record_run_id_never_becomes_a_path() {
        let root = record_scratch_root("unsafe");
        let store = RecordStore::at_path(root.clone()).expect("store");
        for bad in ["../escape", "a/b", "", "dot.dot"] {
            let record = RunRecord {
                run_id: bad.to_owned(),
                stage: "executing".to_owned(),
                claim_version: 1,
                termination: None,
                updated_at_ms: 0,
            };
            assert!(
                store.write(&record).is_err(),
                "危险 run_id 被写下去了：{bad:?}"
            );
            assert!(matches!(store.lookup(bad), RecordLookup::Unreadable(_)));
        }
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn applying_a_plan_writes_only_the_reclaimed_runs() {
        let root = record_scratch_root("apply");
        let store = RecordStore::at_path(root.clone()).expect("store");
        for run_id in ["run-orphan", "run-done"] {
            store
                .write(&RunRecord {
                    run_id: run_id.to_owned(),
                    stage: "executing".to_owned(),
                    claim_version: 4,
                    termination: None,
                    updated_at_ms: 1_000,
                })
                .expect("seed");
        }
        let report = RecoveryReport {
            reclaimed: vec![("run-orphan".to_owned(), ORPHAN_AFTER_RESTART.to_owned())],
            alive: vec![],
            untouched: vec!["run-done".to_owned()],
            unknown: vec![],
        };
        let written = store.apply_recovery(&report, 2_000).expect("apply");
        assert_eq!(written, vec!["run-orphan".to_owned()]);
        match store.lookup("run-orphan") {
            RecordLookup::Found(record) => {
                assert_eq!(record.stage, "failed");
                assert_eq!(record.termination.as_deref(), Some(ORPHAN_AFTER_RESTART));
                assert_eq!(record.updated_at_ms, 2_000);
                // 认领版本要保住：写成新值会让「谁接管过」这段历史消失。
                assert_eq!(record.claim_version, 4);
            }
            other => panic!("回写失败：{other:?}"),
        }
        // 不在回收清单里的那条一个字节都不该变。
        match store.lookup("run-done") {
            RecordLookup::Found(record) => {
                assert_eq!(record.stage, "executing");
                assert_eq!(record.updated_at_ms, 1_000);
            }
            other => panic!("不该动它：{other:?}"),
        }
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn applying_stops_instead_of_inventing_a_claim_version() {
        // 计划阶段确认过它有记录；apply 时却读不到——说明有人在我们背后改过。
        // 编一个版本号写下去，后面就没人能验这条记录是怎么来的。
        let root = record_scratch_root("apply-vanish");
        let store = RecordStore::at_path(root.clone()).expect("store");
        let report = RecoveryReport {
            reclaimed: vec![("run-vanished".to_owned(), ORPHAN_AFTER_RESTART.to_owned())],
            alive: vec![],
            untouched: vec![],
            unknown: vec![],
        };
        assert!(store.apply_recovery(&report, 2_000).is_err());
        assert_eq!(store.lookup("run-vanished"), RecordLookup::Missing);
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn an_empty_plan_writes_nothing() {
        let root = record_scratch_root("apply-empty");
        let store = RecordStore::at_path(root.clone()).expect("store");
        let written = store
            .apply_recovery(&RecoveryReport::default(), 2_000)
            .expect("apply");
        assert!(written.is_empty());
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_full_restart_cycle_recovers_the_same_run_twice_without_damage() {
        // 端到端：种子 → 规划 → 落笔 → 再规划，第二次不该再回收它。
        use crate::managed_run_lease::LeaseSweep;
        let root = record_scratch_root("cycle");
        let store = RecordStore::at_path(root.clone()).expect("store");
        store
            .write(&RunRecord {
                run_id: "run-cycle".to_owned(),
                stage: "executing".to_owned(),
                claim_version: 1,
                termination: None,
                updated_at_ms: 1_000,
            })
            .expect("seed");
        let sweep = LeaseSweep {
            orphaned: vec!["run-cycle".to_owned()],
            alive: vec![],
            untouched: vec![],
            unknown: vec![],
        };
        let first = plan_recovery(&sweep, &|run_id| store.lookup(run_id));
        assert_eq!(first.reclaimed.len(), 1);
        store.apply_recovery(&first, 2_000).expect("apply");

        let second = plan_recovery(&sweep, &|run_id| store.lookup(run_id));
        assert!(second.reclaimed.is_empty(), "已经回收过的又被回收了一次");
        assert_eq!(second.untouched, vec!["run-cycle".to_owned()]);
        let _ = std::fs::remove_dir_all(&root);
    }

    fn seed_lease(
        root: &std::path::Path,
        run_id: &str,
        stage: &str,
        renewed_at: i64,
        pid: Option<u32>,
    ) {
        let store =
            crate::managed_run_lease::LeaseStore::at_path(root.to_path_buf()).expect("lease store");
        let lease = crate::managed_run_lease::RunLease::open(
            run_id,
            stage,
            pid,
            renewed_at,
            crate::managed_run_lease::LeasePolicy {
                ttl_ms: 60_000,
                renew_interval_ms: 10_000,
            },
        )
        .expect("lease");
        store.write(&lease).expect("write lease");
    }

    fn seed_record(store: &RecordStore, run_id: &str, stage: &str) {
        store
            .write(&RunRecord {
                run_id: run_id.to_owned(),
                stage: stage.to_owned(),
                claim_version: 2,
                termination: None,
                updated_at_ms: 1_000,
            })
            .expect("seed record");
    }

    #[test]
    fn a_startup_run_reclaims_the_orphan_and_clears_its_lease() {
        let lease_root = record_scratch_root("startup-lease");
        let record_root = record_scratch_root("startup-record");
        let leases =
            crate::managed_run_lease::LeaseStore::at_path(lease_root.clone()).expect("leases");
        let records = RecordStore::at_path(record_root.clone()).expect("records");
        seed_lease(&lease_root, "run-orphan", "executing", 1_000, Some(7));
        seed_record(&records, "run-orphan", "executing");

        let outcome = recover_on_startup(&leases, &records, 10_000_000).expect("recover");
        assert_eq!(outcome.reclaimed, vec!["run-orphan".to_owned()]);
        assert_eq!(outcome.leases_cleared, 1);
        assert!(outcome.clear_failures.is_empty());
        match records.lookup("run-orphan") {
            RecordLookup::Found(record) => assert_eq!(record.stage, "failed"),
            other => panic!("回写失败：{other:?}"),
        }
        // 租约清掉之后，第二次启动不该再看到它。
        let second = recover_on_startup(&leases, &records, 10_000_001).expect("recover twice");
        assert!(second.reclaimed.is_empty());
        assert!(second.alive.is_empty());
        let _ = std::fs::remove_dir_all(&lease_root);
        let _ = std::fs::remove_dir_all(&record_root);
    }

    #[test]
    fn a_fresh_lease_survives_startup_recovery_untouched() {
        let lease_root = record_scratch_root("startup-fresh");
        let record_root = record_scratch_root("startup-fresh-rec");
        let leases =
            crate::managed_run_lease::LeaseStore::at_path(lease_root.clone()).expect("leases");
        let records = RecordStore::at_path(record_root.clone()).expect("records");
        seed_lease(&lease_root, "run-alive", "executing", 9_999_000, Some(9));
        seed_record(&records, "run-alive", "executing");

        let outcome = recover_on_startup(&leases, &records, 10_000_000).expect("recover");
        assert_eq!(outcome.alive, vec!["run-alive".to_owned()]);
        assert!(outcome.reclaimed.is_empty());
        assert_eq!(outcome.leases_cleared, 0, "活着的运行不该被清租约");
        assert!(lease_root.join("run-alive.lease.json").exists());
        let _ = std::fs::remove_dir_all(&lease_root);
        let _ = std::fs::remove_dir_all(&record_root);
    }

    #[test]
    fn a_terminal_record_keeps_its_status_but_loses_the_stale_lease() {
        let lease_root = record_scratch_root("startup-done");
        let record_root = record_scratch_root("startup-done-rec");
        let leases =
            crate::managed_run_lease::LeaseStore::at_path(lease_root.clone()).expect("leases");
        let records = RecordStore::at_path(record_root.clone()).expect("records");
        seed_lease(&lease_root, "run-done", "completed", 1_000, Some(3));
        seed_record(&records, "run-done", "completed");

        let outcome = recover_on_startup(&leases, &records, 10_000_000).expect("recover");
        assert_eq!(outcome.untouched, vec!["run-done".to_owned()]);
        assert_eq!(outcome.leases_cleared, 1, "残留租约应当被清掉");
        match records.lookup("run-done") {
            RecordLookup::Found(record) => assert_eq!(record.stage, "completed"),
            other => panic!("不该动它：{other:?}"),
        }
        let _ = std::fs::remove_dir_all(&lease_root);
        let _ = std::fs::remove_dir_all(&record_root);
    }

    #[test]
    fn an_unknown_run_keeps_its_lease_as_evidence() {
        // 「说不清」的那一类，租约清了就等于把证据抹掉。
        let lease_root = record_scratch_root("startup-unknown");
        let record_root = record_scratch_root("startup-unknown-rec");
        let leases =
            crate::managed_run_lease::LeaseStore::at_path(lease_root.clone()).expect("leases");
        let records = RecordStore::at_path(record_root.clone()).expect("records");
        std::fs::write(lease_root.join("run-broken.lease.json"), b"{}").expect("write");

        let outcome = recover_on_startup(&leases, &records, 10_000_000).expect("recover");
        assert_eq!(outcome.unknown.len(), 1);
        assert_eq!(outcome.leases_cleared, 0);
        assert!(
            lease_root.join("run-broken.lease.json").exists(),
            "证据被清掉了"
        );
        let _ = std::fs::remove_dir_all(&lease_root);
        let _ = std::fs::remove_dir_all(&record_root);
    }

    #[test]
    fn an_unscannable_lease_directory_touches_no_record_at_all() {
        let lease_root = record_scratch_root("startup-nodir");
        let record_root = record_scratch_root("startup-nodir-rec");
        let leases =
            crate::managed_run_lease::LeaseStore::at_path(lease_root.clone()).expect("leases");
        let records = RecordStore::at_path(record_root.clone()).expect("records");
        seed_record(&records, "run-x", "executing");
        std::fs::remove_dir_all(&lease_root).expect("remove lease dir");

        assert_eq!(
            recover_on_startup(&leases, &records, 10_000_000),
            Err(RecoveryRefusal::LeaseScan(ScanRefusal::DirectoryUnreadable))
        );
        // 记录一个字节都不该变。
        match records.lookup("run-x") {
            RecordLookup::Found(record) => assert_eq!(record.stage, "executing"),
            other => panic!("记录被动了：{other:?}"),
        }
        let _ = std::fs::remove_dir_all(&record_root);
    }

    #[test]
    fn a_record_without_a_lease_is_not_looked_at_by_startup_recovery() {
        // 恢复只处理「有租约」的运行：没有租约说明没人起过监督，不在本流程范围。
        let lease_root = record_scratch_root("startup-nolease");
        let record_root = record_scratch_root("startup-nolease-rec");
        let leases =
            crate::managed_run_lease::LeaseStore::at_path(lease_root.clone()).expect("leases");
        let records = RecordStore::at_path(record_root.clone()).expect("records");
        seed_record(&records, "run-lonely", "executing");

        let outcome = recover_on_startup(&leases, &records, 10_000_000).expect("recover");
        assert!(outcome.reclaimed.is_empty());
        assert!(outcome.unknown.is_empty());
        match records.lookup("run-lonely") {
            RecordLookup::Found(record) => assert_eq!(record.stage, "executing"),
            other => panic!("不该动它：{other:?}"),
        }
        let _ = std::fs::remove_dir_all(&lease_root);
        let _ = std::fs::remove_dir_all(&record_root);
    }

    #[test]
    fn a_failed_write_keeps_the_lease_so_the_orphan_is_not_lost() {
        // 写失败时若已经把租约清掉，下次启动既不回收也不再看见这条运行——
        // 静默消失比报错糟得多。所以清理必须排在落笔之后。
        use std::os::unix::fs::PermissionsExt;
        let lease_root = record_scratch_root("startup-applyfail");
        let record_root = record_scratch_root("startup-applyfail-rec");
        let leases =
            crate::managed_run_lease::LeaseStore::at_path(lease_root.clone()).expect("leases");
        let records = RecordStore::at_path(record_root.clone()).expect("records");
        seed_lease(&lease_root, "run-stuck", "executing", 1_000, Some(5));
        seed_record(&records, "run-stuck", "executing");
        // 记录目录只读：写到一半必然失败。
        std::fs::set_permissions(&record_root, std::fs::Permissions::from_mode(0o500))
            .expect("chmod record dir");
        let outcome = recover_on_startup(&leases, &records, 10_000_000);
        std::fs::set_permissions(&record_root, std::fs::Permissions::from_mode(0o700))
            .expect("restore record dir");

        assert_eq!(outcome, Err(RecoveryRefusal::ApplyFailed));
        assert!(
            lease_root.join("run-stuck.lease.json").exists(),
            "写失败却把租约清了——孤儿会静默消失"
        );
        let _ = std::fs::remove_dir_all(&lease_root);
        let _ = std::fs::remove_dir_all(&record_root);
    }

    #[test]
    fn recovery_refusals_explain_themselves() {
        assert_eq!(
            RecoveryRefusal::LeaseScan(ScanRefusal::DirectoryUnreadable).as_str(),
            "lease_directory_unreadable"
        );
        assert_eq!(
            RecoveryRefusal::ApplyFailed.as_str(),
            "recovery_apply_failed"
        );
    }
    #[test]
    fn a_record_round_trips_through_json() {
        let original = RunRecord {
            run_id: "run-1".to_owned(),
            stage: "executing".to_owned(),
            claim_version: 3,
            termination: Some("runner exited with status 9".to_owned()),
            updated_at_ms: 1_700_000_000_000,
        };
        let parsed = RunRecord::from_json(&original.to_json()).expect("parse");
        assert_eq!(parsed, original);
    }

    #[test]
    fn a_record_missing_a_field_is_refused_rather_than_partially_accepted() {
        for text in [
            "{}",
            "{\"run_id\":\"run-1\"}",
            "{\"run_id\":\"\",\"stage\":\"executing\",\"claim_version\":1,\"termination\":null,\"updated_at_ms\":1}",
            "{\"run_id\":\"run-1\",\"stage\":\"executing\",\"claim_version\":0,\"termination\":null,\"updated_at_ms\":1}",
            "not json",
        ] {
            assert_eq!(RunRecord::from_json(text), None, "不该被接受：{text}");
        }
    }

    #[test]
    fn a_terminal_record_is_left_alone_even_when_the_lease_expired() {
        // 记录比残留租约可信：阶段推进是监督者主动写的。
        let sweep = sweep_with(&["run-done"], &[], &[]);
        let report = plan_recovery(&sweep, &|_| {
            RecordLookup::Found(record("run-done", "completed"))
        });
        assert!(report.reclaimed.is_empty(), "终态被回收了");
        assert_eq!(report.untouched, vec!["run-done".to_owned()]);
    }

    #[test]
    fn an_executing_record_with_an_expired_lease_is_reclaimed() {
        let sweep = sweep_with(&["run-orphan"], &[], &[]);
        let report = plan_recovery(&sweep, &|_| {
            RecordLookup::Found(record("run-orphan", "executing"))
        });
        assert_eq!(report.reclaimed.len(), 1);
        assert_eq!(report.reclaimed[0].0, "run-orphan");
        // 原因用的是记录这一侧的说法：租约那一侧已经判过「过期」，
        // 这里要表达的是「记录说它还在跑，但没人管了」。
        assert_eq!(report.reclaimed[0].1, ORPHAN_AFTER_RESTART);
    }

    #[test]
    fn a_missing_record_lands_in_unknown_rather_than_being_reclaimed() {
        // 有租约没有记录：可能是记录被清理过。信息不足就不动状态。
        let sweep = sweep_with(&["run-ghost"], &[], &[]);
        let report = plan_recovery(&sweep, &|_| RecordLookup::Missing);
        assert!(report.reclaimed.is_empty(), "记录缺失时仍然回收了");
        assert_eq!(
            report.unknown,
            vec![("run-ghost".to_owned(), "record_missing")]
        );
    }

    #[test]
    fn an_unreadable_record_lands_in_unknown_with_its_reason() {
        let sweep = sweep_with(&["run-bad"], &[], &[]);
        let report = plan_recovery(&sweep, &|_| RecordLookup::Unreadable("record_unreadable"));
        assert!(report.reclaimed.is_empty());
        assert_eq!(
            report.unknown,
            vec![("run-bad".to_owned(), "record_unreadable")]
        );
    }

    #[test]
    fn a_record_bound_to_another_run_is_refused() {
        // 文件名与记录内容不符：拿 A 的记录放到 B 的位置。
        let sweep = sweep_with(&["run-b"], &[], &[]);
        let report = plan_recovery(&sweep, &|_| {
            RecordLookup::Found(record("run-a", "executing"))
        });
        assert!(report.reclaimed.is_empty());
        assert_eq!(
            report.unknown,
            vec![("run-b".to_owned(), "record_identity_mismatch")]
        );
    }

    #[test]
    fn an_unknown_stage_in_the_record_is_not_guessed_at() {
        let sweep = sweep_with(&["run-weird"], &[], &[]);
        let report = plan_recovery(&sweep, &|_| {
            RecordLookup::Found(record("run-weird", "running"))
        });
        assert!(report.reclaimed.is_empty());
        assert_eq!(
            report.unknown,
            vec![("run-weird".to_owned(), "record_unknown_stage")]
        );
    }

    #[test]
    fn alive_and_untouched_pass_through_without_looking_at_records() {
        // 保留与不动两类不该触发记录读取——读了也只是浪费，还可能误判。
        let sweep = sweep_with(&[], &["run-alive"], &["run-done"]);
        let report = plan_recovery(&sweep, &|_| panic!("不该读记录"));
        assert_eq!(report.alive, vec!["run-alive".to_owned()]);
        assert_eq!(report.untouched, vec!["run-done".to_owned()]);
        assert!(report.reclaimed.is_empty());
        assert!(report.unknown.is_empty());
    }

    #[test]
    fn lease_unknowns_are_carried_into_the_report_verbatim() {
        let mut sweep = sweep_with(&[], &[], &[]);
        sweep
            .unknown
            .push(("run-broken".to_owned(), LeaseReadRefusal::Malformed));
        let report = plan_recovery(&sweep, &|_| panic!("不该读记录"));
        assert_eq!(
            report.unknown,
            vec![("run-broken".to_owned(), "lease_malformed")]
        );
    }

    #[test]
    fn the_plan_is_pure_so_calling_it_twice_gives_the_same_answer() {
        let sweep = sweep_with(&["run-orphan"], &["run-alive"], &[]);
        let first = plan_recovery(&sweep, &|_| {
            RecordLookup::Found(record("run-orphan", "executing"))
        });
        let second = plan_recovery(&sweep, &|_| {
            RecordLookup::Found(record("run-orphan", "executing"))
        });
        assert_eq!(first, second);
    }
}
