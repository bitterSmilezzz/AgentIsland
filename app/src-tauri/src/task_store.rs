//! 调度任务的持久化（TASK-08：定时任务要能跨重启活下来）。
//!
//! 判据与运行时都在内存里；这一片把它们**存**下来，并定三条口径：
//!
//! 1. **读不懂就不写**。损坏文件、未知 schema、未知规格种类一律拒读，
//!    并且**不动原文件**——覆盖掉就等于把「有人配好的任务」整份丢掉。
//! 2. **未知规格种类不能悄悄丢**。丢一条任务的后果是它从此不再运行，
//!    而没人会注意到少了一条；宁可整份拒读，让人来处理。
//! 3. **任务 id 必须唯一**。`Runtime::task(id)` 是按键查找，
//!    两个同名任务里总有一个永远查不到——那是数据坏了，不是「后一个覆盖前一个」。
//!
//! 发布走 `atomic_replace_validated`，且校验器**重新解析**落盘字节：
//! 「写进去的字节能被自己读回来」是这里唯一有意义的一致性条件。

use std::path::Path;

use serde_json::{Map, Value};

use crate::atomicfile::atomic_replace_validated;
use crate::task_schedule::{OverlapPolicy, ScheduleSpec, ScheduleState, ScheduledTask};

/// 文件格式版本。**不认识就拒读**，不做「尽力而为」的解释。
pub(crate) const STORE_SCHEMA: u32 = 1;

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum StoreError {
    /// 文件读不懂（JSON 坏了、字段缺失、规格越界）。原文件保持不动。
    Corrupt(&'static str),
    /// schema 版本不认识。原文件保持不动。
    UnsupportedSchema(u32),
    Io(String),
}

impl std::fmt::Display for StoreError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Corrupt(why) => write!(f, "task store is corrupt: {why}"),
            Self::UnsupportedSchema(version) => {
                write!(f, "task store schema {version} is not supported")
            }
            Self::Io(error) => write!(f, "task store io error: {error}"),
        }
    }
}

fn spec_to_json(spec: &ScheduleSpec) -> Value {
    let mut object = Map::new();
    match spec {
        ScheduleSpec::Once { target_ms } => {
            object.insert("kind".into(), Value::String("once".into()));
            object.insert("target_ms".into(), Value::from(*target_ms));
        }
        ScheduleSpec::Hourly { minute } => {
            object.insert("kind".into(), Value::String("hourly".into()));
            object.insert("minute".into(), Value::from(*minute));
        }
        ScheduleSpec::Daily { hour, minute } => {
            object.insert("kind".into(), Value::String("daily".into()));
            object.insert("hour".into(), Value::from(*hour));
            object.insert("minute".into(), Value::from(*minute));
        }
        ScheduleSpec::Weekly {
            weekday,
            hour,
            minute,
        } => {
            object.insert("kind".into(), Value::String("weekly".into()));
            object.insert("weekday".into(), Value::from(*weekday));
            object.insert("hour".into(), Value::from(*hour));
            object.insert("minute".into(), Value::from(*minute));
        }
    }
    Value::Object(object)
}

fn spec_from_json(value: &Value) -> Result<ScheduleSpec, StoreError> {
    let object = value
        .as_object()
        .ok_or(StoreError::Corrupt("spec must be an object"))?;
    let kind = object
        .get("kind")
        .and_then(Value::as_str)
        .ok_or(StoreError::Corrupt("spec.kind must be a string"))?;
    let number = |field: &'static str| -> Result<u64, StoreError> {
        let raw = object
            .get(field)
            .and_then(Value::as_u64)
            .ok_or(StoreError::Corrupt(
                "spec field must be an unsigned integer",
            ))?;
        Ok(raw)
    };
    match kind {
        "once" => {
            let target_ms = object
                .get("target_ms")
                .and_then(Value::as_i64)
                .ok_or(StoreError::Corrupt("once.target_ms must be an integer"))?;
            Ok(ScheduleSpec::Once { target_ms })
        }
        "hourly" => {
            let minute = u8::try_from(number("minute")?)
                .map_err(|_| StoreError::Corrupt("hourly.minute is out of range"))?;
            if minute >= 60 {
                return Err(StoreError::Corrupt("hourly.minute is out of range"));
            }
            Ok(ScheduleSpec::Hourly { minute })
        }
        "daily" => {
            let hour = u8::try_from(number("hour")?)
                .map_err(|_| StoreError::Corrupt("daily.hour is out of range"))?;
            let minute = u8::try_from(number("minute")?)
                .map_err(|_| StoreError::Corrupt("daily.minute is out of range"))?;
            if hour >= 24 || minute >= 60 {
                return Err(StoreError::Corrupt("daily clock is out of range"));
            }
            Ok(ScheduleSpec::Daily { hour, minute })
        }
        "weekly" => {
            let weekday = u8::try_from(number("weekday")?)
                .map_err(|_| StoreError::Corrupt("weekly.weekday is out of range"))?;
            let hour = u8::try_from(number("hour")?)
                .map_err(|_| StoreError::Corrupt("weekly.hour is out of range"))?;
            let minute = u8::try_from(number("minute")?)
                .map_err(|_| StoreError::Corrupt("weekly.minute is out of range"))?;
            if !(1..=7).contains(&weekday) || hour >= 24 || minute >= 60 {
                return Err(StoreError::Corrupt("weekly clock is out of range"));
            }
            Ok(ScheduleSpec::Weekly {
                weekday,
                hour,
                minute,
            })
        }
        // 未知种类**不能悄悄丢**：丢一条任务的后果是它从此不再运行，而没人会注意到。
        _ => Err(StoreError::Corrupt("unknown spec kind")),
    }
}

fn overlap_name(policy: OverlapPolicy) -> &'static str {
    match policy {
        OverlapPolicy::Skip => "skip",
        OverlapPolicy::Queue => "queue",
        OverlapPolicy::Replace => "replace",
    }
}

fn overlap_from_json(value: &Value) -> Result<OverlapPolicy, StoreError> {
    match value.as_str() {
        Some("skip") => Ok(OverlapPolicy::Skip),
        Some("queue") => Ok(OverlapPolicy::Queue),
        Some("replace") => Ok(OverlapPolicy::Replace),
        _ => Err(StoreError::Corrupt("unknown overlap policy")),
    }
}

fn state_name(state: ScheduleState) -> &'static str {
    match state {
        ScheduleState::Active => "active",
        ScheduleState::Paused => "paused",
        ScheduleState::BudgetExhausted => "budget_exhausted",
        ScheduleState::Cancelled => "cancelled",
        ScheduleState::Finished => "finished",
    }
}

fn state_from_json(value: &Value) -> Result<ScheduleState, StoreError> {
    match value.as_str() {
        Some("active") => Ok(ScheduleState::Active),
        Some("paused") => Ok(ScheduleState::Paused),
        Some("budget_exhausted") => Ok(ScheduleState::BudgetExhausted),
        Some("cancelled") => Ok(ScheduleState::Cancelled),
        Some("finished") => Ok(ScheduleState::Finished),
        _ => Err(StoreError::Corrupt("unknown task state")),
    }
}

fn task_to_json(task: &ScheduledTask) -> Value {
    let mut object = Map::new();
    object.insert("id".into(), Value::String(task.id.clone()));
    object.insert("spec".into(), spec_to_json(&task.spec));
    object.insert(
        "overlap".into(),
        Value::String(overlap_name(task.overlap_policy).into()),
    );
    object.insert("state".into(), Value::String(state_name(task.state).into()));
    // is_running 必须持久化：runner 每一步都重新 open，不落盘就等于「永远没有在跑的一轮」，
    // 重叠策略（跳过/排队/替换）因此永远不会生效。
    object.insert("is_running".into(), Value::Bool(task.is_running));
    if let Some(run_id) = task.run_id {
        object.insert("run_id".into(), Value::String(run_id.to_string()));
    }
    object.insert("retries_left".into(), Value::from(task.retries_left));
    object.insert(
        "queued_overlaps".into(),
        Value::from(task.queued_overlaps as u64),
    );
    object.insert("missed_count".into(), Value::from(task.missed_count));
    object.insert("fire_count".into(), Value::from(task.fire_count));
    object.insert("budget_spent".into(), Value::from(task.budget_spent));
    object.insert(
        "budget_limit".into(),
        match task.budget_limit {
            Some(limit) => Value::from(limit),
            None => Value::Null,
        },
    );
    Value::Object(object)
}

fn task_from_json(value: &Value) -> Result<ScheduledTask, StoreError> {
    let object = value
        .as_object()
        .ok_or(StoreError::Corrupt("task must be an object"))?;
    let id = object
        .get("id")
        .and_then(Value::as_str)
        .ok_or(StoreError::Corrupt("task.id must be a string"))?;
    if id.is_empty() || id.len() > 128 {
        return Err(StoreError::Corrupt("task.id length is out of range"));
    }
    let spec = object
        .get("spec")
        .ok_or(StoreError::Corrupt("task.spec is missing"))?;
    let spec = spec_from_json(spec)?;
    let overlap = object
        .get("overlap")
        .ok_or(StoreError::Corrupt("task.overlap is missing"))?;
    let overlap_policy = overlap_from_json(overlap)?;
    let state = match object.get("state") {
        Some(value) => state_from_json(value)?,
        // 缺省按 Active：旧文件可能没写 state，而「没写」与「已暂停」是两件事。
        None => ScheduleState::Active,
    };
    let counter = |field: &'static str| -> Result<u64, StoreError> {
        match object.get(field) {
            Some(value) => value.as_u64().ok_or(StoreError::Corrupt(
                "task counter must be an unsigned integer",
            )),
            None => Ok(0),
        }
    };
    let mut task = ScheduledTask::new(id, spec, overlap_policy);
    task.state = state;
    task.is_running = object
        .get("is_running")
        .and_then(Value::as_bool)
        .unwrap_or(false);
    if let Some(value) = object.get("run_id") {
        task.run_id = Some(
            value
                .as_str()
                .and_then(|id| uuid::Uuid::parse_str(id).ok())
                .filter(|_| task.is_running)
                .ok_or(StoreError::Corrupt("invalid active run id"))?,
        );
    }
    if object.contains_key("retries_left") {
        task.retries_left = u8::try_from(counter("retries_left")?)
            .ok()
            .filter(|&retries| retries <= 1)
            .ok_or(StoreError::Corrupt("invalid retry count"))?;
    }
    task.queued_overlaps = usize::try_from(counter("queued_overlaps")?)
        .ok()
        .filter(|&count| count <= crate::task_schedule::MAX_QUEUED_OVERLAPS)
        .ok_or(StoreError::Corrupt(
            "queued_overlaps exceeds the queue limit",
        ))?;
    task.missed_count = counter("missed_count")?;
    task.fire_count = counter("fire_count")?;
    task.budget_spent = counter("budget_spent")?;
    task.budget_limit = match object.get("budget_limit") {
        Some(Value::Null) | None => None,
        Some(value) => Some(value.as_u64().ok_or(StoreError::Corrupt(
            "budget_limit must be an integer or null",
        ))?),
    };
    Ok(task)
}

/// 存储里记住的「上次运行时刻」。没有它，重启后的空隙就无从计算——
/// 运行器只能把基线当成「现在」，于是停机期间到点的拍全部无声消失。
fn decode_with_tick(bytes: &[u8]) -> Result<(Vec<ScheduledTask>, Option<i64>), StoreError> {
    decode_inner(bytes)
}

fn decode(bytes: &[u8]) -> Result<Vec<ScheduledTask>, StoreError> {
    decode_inner(bytes).map(|(tasks, _)| tasks)
}

fn decode_inner(bytes: &[u8]) -> Result<(Vec<ScheduledTask>, Option<i64>), StoreError> {
    let value: Value =
        serde_json::from_slice(bytes).map_err(|_| StoreError::Corrupt("not valid json"))?;
    let object = value
        .as_object()
        .ok_or(StoreError::Corrupt("root must be an object"))?;
    let schema = object
        .get("schema")
        .and_then(Value::as_u64)
        .ok_or(StoreError::Corrupt("schema must be an unsigned integer"))?;
    if schema != u64::from(STORE_SCHEMA) {
        return Err(StoreError::UnsupportedSchema(schema as u32));
    }
    let tasks = object
        .get("tasks")
        .and_then(Value::as_array)
        .ok_or(StoreError::Corrupt("tasks must be an array"))?;
    let mut decoded: Vec<ScheduledTask> = Vec::with_capacity(tasks.len());
    for value in tasks {
        let task = task_from_json(value)?;
        // id 必须唯一：Runtime 按键查找，两个同名任务里总有一个永远查不到。
        if decoded.iter().any(|existing| existing.id == task.id) {
            return Err(StoreError::Corrupt("duplicate task id"));
        }
        decoded.push(task);
    }
    let last_tick_ms = match object.get("last_tick_ms") {
        Some(Value::Null) | None => None,
        Some(value) => Some(value.as_i64().ok_or(StoreError::Corrupt(
            "last_tick_ms must be an integer or null",
        ))?),
    };
    Ok((decoded, last_tick_ms))
}

fn encode(tasks: &[ScheduledTask]) -> Result<Vec<u8>, StoreError> {
    encode_with_tick(tasks, None)
}

fn encode_with_tick(
    tasks: &[ScheduledTask],
    last_tick_ms: Option<i64>,
) -> Result<Vec<u8>, StoreError> {
    let mut root = Map::new();
    root.insert("schema".into(), Value::from(STORE_SCHEMA));
    root.insert(
        "last_tick_ms".into(),
        match last_tick_ms {
            Some(value) => Value::from(value),
            None => Value::Null,
        },
    );
    root.insert(
        "tasks".into(),
        Value::Array(tasks.iter().map(task_to_json).collect()),
    );
    let text = serde_json::to_string_pretty(&Value::Object(root))
        .map_err(|error| StoreError::Io(error.to_string()))?;
    Ok(format!("{text}\n").into_bytes())
}

/// 读取任务表与上次运行时刻。文件不存在时返回空表与 None（「没配过」不是错误）。
pub(crate) fn load_with_tick(path: &Path) -> Result<(Vec<ScheduledTask>, Option<i64>), StoreError> {
    match std::fs::read(path) {
        Ok(bytes) => decode_with_tick(&bytes),
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok((Vec::new(), None)),
        Err(error) => Err(StoreError::Io(error.to_string())),
    }
}

/// 读取任务表。文件不存在时返回空表（「没配过」不是错误）。
pub(crate) fn load(path: &Path) -> Result<Vec<ScheduledTask>, StoreError> {
    match std::fs::read(path) {
        Ok(bytes) => decode(&bytes),
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(Vec::new()),
        Err(error) => Err(StoreError::Io(error.to_string())),
    }
}

/// 任务表会被原子替换，因此锁使用独立的相邻文件。
fn open_lock(path: &Path, suffix: &str) -> std::io::Result<std::fs::File> {
    let mut lock_name = path.as_os_str().to_owned();
    lock_name.push(suffix);
    let lock_path = Path::new(&lock_name);
    if let Some(parent) = lock_path
        .parent()
        .filter(|parent| !parent.as_os_str().is_empty())
    {
        std::fs::create_dir_all(parent)?;
    }
    let mut options = std::fs::OpenOptions::new();
    options.read(true).write(true).create(true).truncate(false);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600).custom_flags(libc::O_NOFOLLOW);
    }
    #[cfg(windows)]
    {
        use std::os::windows::fs::OpenOptionsExt;
        options.custom_flags(windows_sys::Win32::Storage::FileSystem::FILE_FLAG_OPEN_REPARSE_POINT);
    }
    let lock = options.open(lock_path)?;
    if !lock.metadata()?.is_file() {
        return Err(std::io::Error::new(
            std::io::ErrorKind::InvalidData,
            "schedule lock must be a regular file",
        ));
    }
    Ok(lock)
}

pub(crate) fn lock_for_write(path: &Path) -> Result<std::fs::File, StoreError> {
    let acquire = || {
        let lock = open_lock(path, ".lock")?;
        lock.lock()?;
        Ok::<_, std::io::Error>(lock)
    };
    acquire().map_err(|error| StoreError::Io(format!("schedule write lock: {error}")))
}

/// 运行器独占权。所有者退出时由操作系统释放，任务表编辑使用另一把锁。
pub(crate) fn lock_for_runner(path: &Path) -> Result<std::fs::File, StoreError> {
    let lock = open_lock(path, ".runner.lock")
        .map_err(|error| StoreError::Io(format!("schedule runner lock: {error}")))?;
    match lock.try_lock() {
        Ok(()) => Ok(lock),
        Err(std::fs::TryLockError::WouldBlock) => Err(StoreError::Io(
            "schedule runner already owns the task store".to_string(),
        )),
        Err(error) => Err(StoreError::Io(format!("schedule runner lock: {error}"))),
    }
}

/// 原子发布任务表与上次运行时刻。落盘字节必须能被同一个解码器读回来。
pub(crate) fn save_with_tick(
    path: &Path,
    tasks: &[ScheduledTask],
    last_tick_ms: Option<i64>,
) -> Result<(), StoreError> {
    let bytes = encode_with_tick(tasks, last_tick_ms)?;
    decode(&bytes)?;
    atomic_replace_validated(path, &bytes, |staged| {
        let bytes = std::fs::read(staged)?;
        decode(&bytes).map(|_| ()).map_err(|error| {
            std::io::Error::new(std::io::ErrorKind::InvalidData, error.to_string())
        })
    })
    .map_err(|error| StoreError::Io(error.to_string()))
}

/// 原子发布任务表。落盘字节必须能被同一个解码器读回来。
pub(crate) fn save(path: &Path, tasks: &[ScheduledTask]) -> Result<(), StoreError> {
    save_with_tick(path, tasks, None)
}

#[allow(dead_code)]
fn save_legacy(path: &Path, tasks: &[ScheduledTask]) -> Result<(), StoreError> {
    let bytes = encode(tasks)?;
    // 先自己解一遍：写出一个读不回来的文件，等于下次启动时把任务全丢掉。
    decode(&bytes)?;
    atomic_replace_validated(path, &bytes, |staged| {
        let bytes = std::fs::read(staged)?;
        decode(&bytes).map(|_| ()).map_err(|error| {
            std::io::Error::new(std::io::ErrorKind::InvalidData, error.to_string())
        })
    })
    .map_err(|error| StoreError::Io(error.to_string()))
}
#[cfg(test)]
mod store_tests {
    use super::*;
    use std::path::PathBuf;

    fn fixture_dir(tag: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!("ai-task-store-{}-{tag}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).expect("fixture dir");
        dir
    }

    fn sample() -> Vec<ScheduledTask> {
        let mut once = ScheduledTask::new(
            "one",
            ScheduleSpec::Once { target_ms: 42 },
            OverlapPolicy::Skip,
        );
        once.state = ScheduleState::Finished;
        once.fire_count = 1;
        let mut weekly = ScheduledTask::new(
            "weekly",
            ScheduleSpec::Weekly {
                weekday: 3,
                hour: 9,
                minute: 15,
            },
            OverlapPolicy::Queue,
        );
        weekly.state = ScheduleState::Paused;
        weekly.missed_count = 7;
        weekly.budget_limit = Some(10);
        weekly.budget_spent = 4;
        vec![once, weekly]
    }

    #[test]
    fn a_saved_store_reads_back_with_the_same_specs_and_counters() {
        let dir = fixture_dir("roundtrip");
        let path = dir.join("tasks.json");
        save(&path, &sample()).expect("save");
        let loaded = load(&path).expect("load");
        assert_eq!(loaded.len(), 2);
        assert_eq!(loaded[0].spec, ScheduleSpec::Once { target_ms: 42 });
        assert_eq!(loaded[0].state, ScheduleState::Finished);
        assert_eq!(
            loaded[1].spec,
            ScheduleSpec::Weekly {
                weekday: 3,
                hour: 9,
                minute: 15
            }
        );
        assert_eq!(loaded[1].overlap_policy, OverlapPolicy::Queue);
        assert_eq!(loaded[1].missed_count, 7);
        assert_eq!(loaded[1].budget_limit, Some(10));
        assert_eq!(loaded[1].budget_spent, 4);
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn a_missing_store_is_empty_not_an_error() {
        let dir = fixture_dir("missing");
        let path = dir.join("absent.json");
        assert!(load(&path).expect("missing file is fine").is_empty());
        assert!(!path.exists(), "读取不得创建文件");
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn an_unknown_schema_is_refused_and_the_file_keeps_its_bytes() {
        let dir = fixture_dir("schema");
        let path = dir.join("tasks.json");
        let original = br#"{"schema": 2, "tasks": []}"#.to_vec();
        std::fs::write(&path, &original).expect("fixture write");
        match load(&path) {
            Err(StoreError::UnsupportedSchema(version)) => assert_eq!(version, 2),
            other => panic!("expected UnsupportedSchema, got {other:?}"),
        }
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            original,
            "原文件被改动了"
        );
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn corrupt_json_is_refused_and_the_file_keeps_its_bytes() {
        let dir = fixture_dir("corrupt");
        let path = dir.join("tasks.json");
        let original = b"{ this is not json".to_vec();
        std::fs::write(&path, &original).expect("fixture write");
        assert!(matches!(load(&path), Err(StoreError::Corrupt(_))));
        assert_eq!(std::fs::read(&path).expect("read back"), original);
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn an_unknown_spec_kind_is_refused_rather_than_dropped() {
        // 悄悄丢一条任务的后果是它从此不再运行，而没人会注意到少了一条。
        let dir = fixture_dir("kind");
        let path = dir.join("tasks.json");
        std::fs::write(
            &path,
            br#"{"schema":1,"tasks":[{"id":"x","spec":{"kind":"monthly"},"overlap":"skip"}]}"#,
        )
        .expect("fixture write");
        assert!(matches!(load(&path), Err(StoreError::Corrupt(_))));
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn the_schedule_store_refuses_an_overfull_queue() {
        let dir = fixture_dir("queue-limit");
        let path = dir.join("tasks.json");
        let mut tasks = sample();
        tasks[1].queued_overlaps = crate::task_schedule::MAX_QUEUED_OVERLAPS;
        save(&path, &tasks).expect("save full queue");
        let original = std::fs::read(&path).expect("read");
        tasks[1].queued_overlaps += 1;
        assert!(matches!(save(&path, &tasks), Err(StoreError::Corrupt(_))));
        assert_eq!(std::fs::read(&path).expect("read back"), original);
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn duplicate_task_ids_are_refused() {
        let dir = fixture_dir("dup");
        let path = dir.join("tasks.json");
        std::fs::write(
            &path,
            br#"{"schema":1,"tasks":[{"id":"same","spec":{"kind":"hourly","minute":0},"overlap":"skip"},{"id":"same","spec":{"kind":"hourly","minute":30},"overlap":"skip"}]}"#,
        )
        .expect("fixture write");
        assert!(matches!(load(&path), Err(StoreError::Corrupt(_))));
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn an_out_of_range_clock_is_refused_at_load() {
        let dir = fixture_dir("clock");
        let path = dir.join("tasks.json");
        for spec in [
            r#"{"kind":"hourly","minute":60}"#,
            r#"{"kind":"daily","hour":24,"minute":0}"#,
            r#"{"kind":"weekly","weekday":0,"hour":9,"minute":0}"#,
        ] {
            let body =
                format!(r#"{{"schema":1,"tasks":[{{"id":"x","spec":{spec},"overlap":"skip"}}]}}"#);
            std::fs::write(&path, body.as_bytes()).expect("fixture write");
            assert!(
                matches!(load(&path), Err(StoreError::Corrupt(_))),
                "越界规格被接受了"
            );
        }
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn saving_an_empty_store_produces_a_file_that_loads() {
        let dir = fixture_dir("empty");
        let path = dir.join("tasks.json");
        save(&path, &[]).expect("save empty");
        assert!(load(&path).expect("load").is_empty());
        let text = std::fs::read_to_string(&path).expect("read");
        assert!(text.contains("schema"));
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn a_second_save_replaces_the_first_atomically() {
        let dir = fixture_dir("replace");
        let path = dir.join("tasks.json");
        save(&path, &sample()).expect("first save");
        save(&path, &[]).expect("second save");
        let loaded = load(&path).expect("load");
        assert!(loaded.is_empty(), "旧内容没被替换");
        std::fs::remove_dir_all(&dir).ok();
    }
}
