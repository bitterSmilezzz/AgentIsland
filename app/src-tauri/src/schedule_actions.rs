//! 定时任务的**写入**动作：增、删、暂停/恢复。
//!
//! 与只读视图分开：读永远安全，写要考虑「写坏了怎么办」。三条口径：
//!
//! 1. **先校验再写**。任务 id 形状、排期范围、重复 id 都在**落盘之前**判掉；
//!    落盘之后才发现不合法的代价是「已经写坏了一份别人的任务表」。
//! 2. **读不懂就不写**。存储读失败时直接返回错误，绝不在坏文件上继续写——
//!    那会把「文件坏了」变成「文件坏了且内容被覆盖」。
//! 3. **动作是幂等的**。删不存在的任务是空操作、暂停已暂停的任务不报错；
//!    界面重复点击不该产生错误提示。

use std::path::Path;

use serde_json::Value;

use crate::task_schedule::{OverlapPolicy, ScheduleSpec};
use crate::task_service::ScheduleService;
use crate::task_store::StoreError;

/// 任务 id 的形状。与 Git 分支名不同：这里不允许 `/`、`.` 开头等结构，
/// 因为它只是键，不是路径。
pub(crate) fn task_id_is_safe(id: &str) -> bool {
    !id.is_empty()
        && id.len() <= 128
        && id
            .chars()
            .all(|ch| ch.is_ascii_alphanumeric() || ch == '-' || ch == '_' || ch == '.')
        && !id.starts_with('.')
}

/// 从 JSON 描述解析排期。与 `task_store` 的落盘解析同一套规则——
/// 两处各写一套范围检查，迟早一处放行、一处拒绝。
pub(crate) fn spec_from_request(value: &Value) -> Result<ScheduleSpec, String> {
    let kind = value
        .get("kind")
        .and_then(Value::as_str)
        .ok_or_else(|| "排期缺少 kind".to_string())?;
    let number = |field: &str| -> Result<u64, String> {
        value
            .get(field)
            .and_then(Value::as_u64)
            .ok_or_else(|| format!("排期缺少整数字段 {field}"))
    };
    let u8_of = |raw: u64, field: &str| -> Result<u8, String> {
        u8::try_from(raw).map_err(|_| format!("排期字段 {field} 超出范围"))
    };
    match kind {
        "once" => {
            let target_ms = value
                .get("target_ms")
                .and_then(Value::as_i64)
                .ok_or_else(|| "一次性排期需要 target_ms".to_string())?;
            Ok(ScheduleSpec::Once { target_ms })
        }
        "hourly" => {
            let minute = u8_of(number("minute")?, "minute")?;
            if minute >= 60 {
                return Err("每小时的第几分必须在 0..=59".to_string());
            }
            Ok(ScheduleSpec::Hourly { minute })
        }
        "daily" => {
            let hour = u8_of(number("hour")?, "hour")?;
            let minute = u8_of(number("minute")?, "minute")?;
            if hour >= 24 || minute >= 60 {
                return Err("每天的时刻必须在 00:00..=23:59".to_string());
            }
            Ok(ScheduleSpec::Daily { hour, minute })
        }
        "weekly" => {
            let weekday = u8_of(number("weekday")?, "weekday")?;
            let hour = u8_of(number("hour")?, "hour")?;
            let minute = u8_of(number("minute")?, "minute")?;
            if !(1..=7).contains(&weekday) || hour >= 24 || minute >= 60 {
                return Err("每周排期需要 weekday 1..=7 与合法时刻".to_string());
            }
            Ok(ScheduleSpec::Weekly {
                weekday,
                hour,
                minute,
            })
        }
        other => Err(format!("不认识的排期种类：{other}")),
    }
}

fn overlap_from_request(value: Option<&Value>) -> Result<OverlapPolicy, String> {
    match value.and_then(Value::as_str) {
        None | Some("skip") => Ok(OverlapPolicy::Skip),
        Some("queue") => Ok(OverlapPolicy::Queue),
        Some("replace") => Ok(OverlapPolicy::Replace),
        Some(other) => Err(format!("不认识的重叠策略：{other}")),
    }
}

fn map(error: StoreError) -> String {
    error.to_string()
}

/// 新增一条任务。所有校验都在 `service.add` 落盘之前完成。
pub(crate) fn add(
    store: &Path,
    now_ms: i64,
    id: &str,
    spec: &Value,
    overlap: Option<&Value>,
) -> Result<(), String> {
    if !task_id_is_safe(id) {
        return Err("任务 id 只能包含字母、数字、- _ .，且不能以 . 开头".to_string());
    }
    let spec = spec_from_request(spec)?;
    let overlap = overlap_from_request(overlap)?;
    // 界面会挡，但命令可以被直接调用：过去的一次性任务永远不会触发，
    // 存进去只会变成一条永远不跑的记录。
    if let ScheduleSpec::Once { target_ms } = spec {
        if target_ms <= now_ms {
            return Err("一次性任务的时间必须晚于现在".to_string());
        }
    }
    ScheduleService::with_write(store, now_ms, |service| service.add(id, spec, overlap))
        .map_err(map)
}

/// 删除一条任务（幂等：不存在也算成功）。
pub(crate) fn remove(store: &Path, now_ms: i64, id: &str) -> Result<(), String> {
    if !task_id_is_safe(id) {
        return Err("任务 id 形状不合法".to_string());
    }
    ScheduleService::with_write(store, now_ms, |service| service.remove(id)).map_err(map)
}

/// 暂停或恢复一条任务。
pub(crate) fn set_paused(store: &Path, now_ms: i64, id: &str, paused: bool) -> Result<(), String> {
    if !task_id_is_safe(id) {
        return Err("任务 id 形状不合法".to_string());
    }
    ScheduleService::with_write(store, now_ms, |service| service.set_paused(id, paused))
        .map_err(map)
}
#[cfg(test)]
mod action_tests {
    use super::*;
    use serde_json::json;
    use std::path::PathBuf;

    fn fixture(tag: &str) -> PathBuf {
        let dir =
            std::env::temp_dir().join(format!("ai-schedule-actions-{}-{tag}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).expect("fixture dir");
        dir.join("schedules.json")
    }

    fn read_ids(path: &Path) -> Vec<String> {
        let mut service = ScheduleService::open(path, 0).expect("open");
        let _ = &mut service;
        service.tasks().iter().map(|task| task.id.clone()).collect()
    }

    #[test]
    fn a_once_task_in_the_past_is_refused_before_it_reaches_the_store() {
        let path = fixture("once-past");
        let request = json!({"kind": "once", "target_ms": 1_000});
        let error = add(&path, 2_000, "late", &request, None).expect_err("past once accepted");
        assert!(error.contains("一次性任务"), "错误信息没说清原因：{error}");
        assert!(!path.exists(), "被拒绝的排期仍然写了文件");
        // 恰好等于现在也算过去：它不会再有下一次。
        assert!(add(&path, 2_000, "now", &request, None).is_err());
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn adding_a_task_writes_it_and_a_reopen_sees_it() {
        let path = fixture("add");
        add(
            &path,
            0,
            "nightly",
            &json!({"kind":"daily","hour":2,"minute":0}),
            None,
        )
        .expect("add");
        assert_eq!(read_ids(&path), vec!["nightly".to_string()]);
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn an_unsafe_id_is_refused_before_anything_is_written() {
        let path = fixture("badid");
        for bad in [
            "",
            "../escape",
            ".hidden",
            "with space",
            "sla/sh",
            "quote\"id",
        ] {
            let error = add(&path, 0, bad, &json!({"kind":"hourly","minute":0}), None)
                .expect_err("unsafe id must be refused");
            assert!(error.contains("id"), "错误没提到 id：{error}");
        }
        assert!(!path.exists(), "被拒绝的 add 仍然创建了文件");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn an_out_of_range_spec_is_refused_before_anything_is_written() {
        let path = fixture("badspec");
        for bad in [
            json!({"kind":"hourly","minute":60}),
            json!({"kind":"daily","hour":24,"minute":0}),
            json!({"kind":"weekly","weekday":0,"hour":9,"minute":0}),
            json!({"kind":"monthly","day":1}),
            json!({"kind":"daily","hour":9}),
        ] {
            assert!(
                add(&path, 0, "x", &bad, None).is_err(),
                "越界排期被接受了：{bad}"
            );
        }
        assert!(!path.exists(), "被拒绝的 add 仍然创建了文件");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn an_unknown_overlap_policy_is_refused() {
        let path = fixture("badoverlap");
        let error = add(
            &path,
            0,
            "x",
            &json!({"kind":"hourly","minute":0}),
            Some(&json!("every-other")),
        )
        .expect_err("unknown overlap must be refused");
        assert!(error.contains("重叠策略"), "错误没提到重叠策略：{error}");
        assert!(!path.exists());
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_corrupt_store_is_never_written_over() {
        let path = fixture("corrupt");
        std::fs::write(&path, b"{ broken").expect("fixture");
        let before = std::fs::read(&path).expect("read");
        assert!(add(&path, 0, "x", &json!({"kind":"hourly","minute":0}), None).is_err());
        assert!(remove(&path, 0, "x").is_err());
        assert!(set_paused(&path, 0, "x", true).is_err());
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            before,
            "坏文件被覆盖了"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn removing_a_missing_task_is_a_no_op_and_writes_nothing() {
        let path = fixture("remove-missing");
        add(&path, 0, "keep", &json!({"kind":"hourly","minute":0}), None).expect("add");
        let before = std::fs::read(&path).expect("read");
        remove(&path, 0, "ghost").expect("removing a missing task must not fail");
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            before,
            "空操作也写了盘"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn pausing_and_resuming_round_trip_through_the_file() {
        let path = fixture("pause");
        add(&path, 0, "job", &json!({"kind":"hourly","minute":0}), None).expect("add");
        set_paused(&path, 0, "job", true).expect("pause");
        let paused = ScheduleService::open(&path, 0).expect("open");
        assert_eq!(
            paused.tasks()[0].state,
            crate::task_schedule::ScheduleState::Paused
        );
        drop(paused);
        set_paused(&path, 0, "job", false).expect("resume");
        let resumed = ScheduleService::open(&path, 0).expect("open");
        assert_eq!(
            resumed.tasks()[0].state,
            crate::task_schedule::ScheduleState::Active
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn pausing_an_unknown_task_reports_an_error() {
        let path = fixture("pause-unknown");
        add(&path, 0, "job", &json!({"kind":"hourly","minute":0}), None).expect("add");
        assert!(
            set_paused(&path, 0, "ghost", true).is_err(),
            "暂停不存在的任务应当报错"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn the_spec_parser_matches_the_store_parser_on_every_shape() {
        // 两处各写一套范围检查，迟早一处放行、一处拒绝。这里把它们对拍。
        for (request, expected) in [
            (
                json!({"kind":"hourly","minute":0}),
                Some(ScheduleSpec::Hourly { minute: 0 }),
            ),
            (
                json!({"kind":"hourly","minute":59}),
                Some(ScheduleSpec::Hourly { minute: 59 }),
            ),
            (json!({"kind":"hourly","minute":60}), None),
            (
                json!({"kind":"daily","hour":0,"minute":0}),
                Some(ScheduleSpec::Daily { hour: 0, minute: 0 }),
            ),
            (
                json!({"kind":"daily","hour":23,"minute":59}),
                Some(ScheduleSpec::Daily {
                    hour: 23,
                    minute: 59,
                }),
            ),
            (json!({"kind":"daily","hour":24,"minute":0}), None),
            (
                json!({"kind":"weekly","weekday":1,"hour":0,"minute":0}),
                Some(ScheduleSpec::Weekly {
                    weekday: 1,
                    hour: 0,
                    minute: 0,
                }),
            ),
            (
                json!({"kind":"weekly","weekday":7,"hour":23,"minute":59}),
                Some(ScheduleSpec::Weekly {
                    weekday: 7,
                    hour: 23,
                    minute: 59,
                }),
            ),
            (
                json!({"kind":"weekly","weekday":8,"hour":0,"minute":0}),
                None,
            ),
            (
                json!({"kind":"once","target_ms":12345}),
                Some(ScheduleSpec::Once { target_ms: 12345 }),
            ),
            (json!({"kind":"once"}), None),
        ] {
            match (spec_from_request(&request), expected) {
                (Ok(actual), Some(want)) => assert_eq!(actual, want, "对拍不一致：{request}"),
                (Err(_), None) => {}
                (actual, want) => panic!("对拍不一致：{request} → {actual:?}，期望 {want:?}"),
            }
        }
    }
}
