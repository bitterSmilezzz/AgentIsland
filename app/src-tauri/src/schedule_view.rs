//! 调度任务的只读视图：探针与 Tauri 命令共用同一份渲染。
//!
//! 两处入口（`schedule_probe` 的无头探针、`schedule_snapshot` 命令）如果各写一遍 JSON，
//! 迟早会漂：字段名改一处、另一处忘了改，而两边的使用者也不同（探针给人看、命令给界面用），
//! 漂了不一定有人发现。所以渲染只留一份。
//!
//! 这一层**只读**：它靠 `ScheduleService::open`，而 open 不落盘（只有 `tick` 才会写）。

use std::path::{Path, PathBuf};

use serde_json::{json, Value};

use crate::task_service::ScheduleService;

/// 默认存储路径：`<data_dir>/AgentIsland/schedules.json`（与设置同目录约定）。
pub(crate) fn default_store_path() -> Option<PathBuf> {
    let mut dir = dirs::data_dir()?;
    dir.push("AgentIsland");
    dir.push("schedules.json");
    Some(dir)
}

/// 渲染一份只读快照；读不懂时返回错误字符串（**不修、不覆盖、不当空表**）。
pub(crate) fn render(store: &Path, now_ms: i64) -> Result<Value, String> {
    let service = ScheduleService::open(store, now_ms).map_err(|error| error.to_string())?;
    let tasks: Vec<Value> = service
        .snapshot(now_ms)
        .iter()
        .map(|view| {
            json!({
                "id": view.id,
                "spec": format!("{:?}", view.spec),
                "state": format!("{:?}", view.state),
                "fire_count": view.fire_count,
                "missed_count": view.missed_count,
                "next_occurrence_ms": view.next_occurrence_ms,
            })
        })
        .collect();
    Ok(json!({
        "schema": 1,
        "now_ms": now_ms,
        "next_wake_ms": service.next_wake_ms(now_ms),
        "tasks": tasks,
    }))
}
#[cfg(test)]
mod view_tests {
    use super::*;
    use std::path::PathBuf;

    fn fixture(tag: &str) -> PathBuf {
        let dir =
            std::env::temp_dir().join(format!("ai-schedule-view-{}-{tag}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).expect("fixture dir");
        dir.join("schedules.json")
    }

    #[test]
    fn a_valid_store_renders_tasks_and_the_next_wake() {
        let path = fixture("valid");
        std::fs::write(
            &path,
            br#"{"schema":1,"tasks":[{"id":"hourly","spec":{"kind":"hourly","minute":30},"overlap":"skip"}]}"#,
        )
        .expect("fixture");
        let start = crate::task_schedule_runtime::local_noon_fixture();
        let value = render(&path, start).expect("render");
        assert_eq!(value["schema"], 1);
        assert_eq!(value["now_ms"], start);
        assert_eq!(value["next_wake_ms"], start + 30 * 60_000);
        assert_eq!(value["tasks"][0]["id"], "hourly");
        assert_eq!(value["tasks"][0]["next_occurrence_ms"], start + 30 * 60_000);
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_corrupt_store_renders_an_error_and_leaves_the_file_alone() {
        let path = fixture("corrupt");
        std::fs::write(&path, b"{ broken").expect("fixture");
        let before = std::fs::read(&path).expect("read");
        let error = render(&path, 0).expect_err("corrupt store must be an error");
        assert!(error.contains("corrupt"), "错误信息没说明是读不懂：{error}");
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            before,
            "渲染过程改了文件"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_missing_store_renders_an_empty_list_and_creates_nothing() {
        let path = fixture("missing");
        let value = render(&path, 0).expect("render");
        assert_eq!(value["tasks"].as_array().expect("array").len(), 0);
        assert_eq!(
            value["next_wake_ms"], 60_000,
            "空表也应有闲置兜底的醒来时刻"
        );
        assert!(!path.exists(), "只读渲染把 store 建出来了");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn the_default_path_sits_beside_the_settings_file() {
        let path = default_store_path().expect("data dir");
        let components: Vec<String> = path
            .components()
            .map(|part| part.as_os_str().to_string_lossy().to_string())
            .collect();
        assert!(
            components.iter().any(|part| part == "AgentIsland"),
            "不在 AgentIsland 目录下：{path:?}"
        );
        assert_eq!(
            components.last().map(String::as_str),
            Some("schedules.json")
        );
    }
}
