//! 调度的只读探针：`--schedule-snapshot --schedule-store <path> [--now <ms>]`。
//!
//! 存在的理由很具体：`task_service` 已经能读任务表并算出下一次到点时刻，
//! 但它**只活在进程里**——没有 Tauri 命令，也就没有办法从外面看一眼它读到了什么。
//! 没有观测手段的能力不算接上了：出了问题只能靠猜。
//!
//! 三条纪律：
//!
//! 1. **只读**。这个入口不改文件、不建 WebView、不订阅 hook、不外发；
//!    `ScheduleService::open` 本身不落盘（只有 `tick` 才会写）。
//! 2. **必须显式给路径**。没有默认路径——猜一个默认值就会去读用户真实的配置，
//!    而探针绝不该碰用户真实状态。
//! 3. **读不懂就说读不懂**。store 损坏时打印错误并按非零退出，**不**就地修复、**不**当空表。

use std::path::PathBuf;

use serde_json::json;

use crate::task_schedule_runtime::now_ms as current_ms;

struct Options {
    store: PathBuf,
    now_ms: i64,
}

fn parse(args: &[String]) -> Result<Options, String> {
    let mut store: Option<PathBuf> = None;
    let mut now: Option<i64> = None;
    let mut index = 0;
    while index < args.len() {
        match args[index].as_str() {
            "--schedule-store" => {
                let value = args.get(index + 1).ok_or("--schedule-store 需要一个路径")?;
                store = Some(PathBuf::from(value));
                index += 2;
            }
            "--now" => {
                let value = args.get(index + 1).ok_or("--now 需要一个毫秒数")?;
                now = Some(value.parse::<i64>().map_err(|_| "--now 不是整数")?);
                index += 2;
            }
            _ => index += 1,
        }
    }
    let store = store.ok_or("--schedule-store 是必需的（探针没有默认路径）")?;
    Ok(Options {
        store,
        now_ms: now.unwrap_or_else(current_ms),
    })
}

/// 无头入口：不建窗口、不写文件。返回码由统一分派器使用。
pub(crate) fn cli(args: &[String]) -> Option<i32> {
    if !args.iter().any(|arg| arg == "--schedule-snapshot") {
        return None;
    }
    let options = match parse(args) {
        Ok(value) => value,
        Err(reason) => {
            eprintln!("{reason}");
            return Some(2);
        }
    };
    match crate::schedule_view::render(&options.store, options.now_ms) {
        Ok(value) => {
            println!("{value}");
            Some(0)
        }
        Err(error) => {
            // 读不懂就说读不懂：不修、不当空表、不覆盖。
            println!("{}", json!({"schema": 1, "error": error}));
            Some(2)
        }
    }
}
#[cfg(test)]
mod probe_tests {
    use super::*;
    use std::path::{Path, PathBuf};

    fn fixture(tag: &str) -> PathBuf {
        let dir =
            std::env::temp_dir().join(format!("ai-schedule-probe-{}-{tag}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).expect("fixture dir");
        dir.join("tasks.json")
    }

    fn args(items: &[&str]) -> Vec<String> {
        items.iter().map(|item| item.to_string()).collect()
    }

    fn inode(path: &Path) -> u64 {
        #[cfg(unix)]
        {
            use std::os::unix::fs::MetadataExt;
            std::fs::metadata(path).expect("metadata").ino()
        }
        #[cfg(not(unix))]
        {
            let _ = path;
            0
        }
    }

    #[test]
    fn the_probe_declines_to_handle_other_launches() {
        // 无头分派按顺序试每个入口：没看到自己的旗标就必须返回 None，
        // 否则它会把别人的模式吃掉。
        assert!(cli(&args(&["agentisland"])).is_none());
        assert!(cli(&args(&["agentisland", "--ui-smoke"])).is_none());
    }

    #[test]
    fn a_snapshot_of_a_valid_store_exits_zero() {
        let path = fixture("print");
        std::fs::write(
            &path,
            br#"{"schema":1,"tasks":[{"id":"hourly","spec":{"kind":"hourly","minute":30},"overlap":"skip"}]}"#,
        )
        .expect("fixture");
        let store = path.to_string_lossy().to_string();
        let code = cli(&args(&[
            "agentisland",
            "--schedule-snapshot",
            "--schedule-store",
            &store,
            "--now",
            "0",
        ]))
        .expect("handled");
        assert_eq!(code, 0);
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn the_probe_never_writes_to_the_store() {
        // 只读不是口号：读一轮之后 inode 与字节都不该变。
        let path = fixture("readonly");
        std::fs::write(
            &path,
            br#"{"schema":1,"tasks":[{"id":"weekly","spec":{"kind":"weekly","weekday":1,"hour":9,"minute":0},"overlap":"queue"}]}"#,
        )
        .expect("fixture");
        let before_bytes = std::fs::read(&path).expect("read");
        let before_inode = inode(&path);
        let store = path.to_string_lossy().to_string();
        assert_eq!(
            cli(&args(&[
                "agentisland",
                "--schedule-snapshot",
                "--schedule-store",
                &store,
                "--now",
                "0"
            ])),
            Some(0)
        );
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            before_bytes,
            "探针改了 store 内容"
        );
        assert_eq!(inode(&path), before_inode, "探针重写了 store");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_corrupt_store_is_reported_and_left_untouched() {
        let path = fixture("corrupt");
        std::fs::write(&path, b"{ not json").expect("fixture");
        let before = std::fs::read(&path).expect("read");
        let store = path.to_string_lossy().to_string();
        assert_eq!(
            cli(&args(&[
                "agentisland",
                "--schedule-snapshot",
                "--schedule-store",
                &store
            ])),
            Some(2),
            "坏 store 没有按非零退出"
        );
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            before,
            "坏 store 被就地修复了"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_missing_store_path_is_a_usage_error_not_a_silent_default() {
        assert_eq!(cli(&args(&["agentisland", "--schedule-snapshot"])), Some(2));
    }

    #[test]
    fn an_unparsable_now_is_refused() {
        assert_eq!(
            cli(&args(&[
                "agentisland",
                "--schedule-snapshot",
                "--schedule-store",
                "/tmp/x",
                "--now",
                "later"
            ])),
            Some(2)
        );
    }

    #[test]
    fn a_missing_store_file_reads_as_no_tasks() {
        // 文件不存在 = 「还没配过」，与「读不懂」是两件事。
        let path = fixture("absent");
        std::fs::remove_file(&path).ok();
        let store = path.to_string_lossy().to_string();
        assert_eq!(
            cli(&args(&[
                "agentisland",
                "--schedule-snapshot",
                "--schedule-store",
                &store,
                "--now",
                "0"
            ])),
            Some(0)
        );
        assert!(!path.exists(), "探针把不存在的 store 建出来了");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }
}
