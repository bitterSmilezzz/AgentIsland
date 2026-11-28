//! 在常驻 GUI 的后台线程推进定时任务。

use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{mpsc, Arc, Once};
use std::time::Duration;

use crate::schedule_runner::{run_loop, ScheduleEvent, ScheduleRunner};
use crate::task_schedule_runtime::now_ms;

static STARTED: Once = Once::new();

pub(crate) struct Handle {
    wake: mpsc::SyncSender<()>,
    stop: Arc<AtomicBool>,
    done: mpsc::Receiver<()>,
}

impl Handle {
    /// 信号在开始等待前也有效，连续编辑只需安排一次重新计算。
    pub(crate) fn wake(&self) {
        let _ = self.wake.try_send(());
    }

    pub(crate) fn shutdown(self, timeout: Duration) -> bool {
        self.stop.store(true, Ordering::Release);
        drop(self.wake);
        self.done.recv_timeout(timeout).is_ok()
    }
}

/// 启动进程内唯一的定时器。回调接收恢复、推进和读写错误。
pub(crate) fn start(
    store: PathBuf,
    on_event: impl Fn(ScheduleEvent<'_>) + Send + 'static,
) -> Option<Handle> {
    let mut handle = None;
    STARTED.call_once(|| {
        let (wake, events) = mpsc::sync_channel(1);
        let (finished, done) = mpsc::channel();
        let stop = Arc::new(AtomicBool::new(false));
        handle = Some(Handle {
            wake,
            stop: stop.clone(),
            done,
        });
        std::thread::spawn(move || {
            let mut runner = ScheduleRunner::new(&store);
            let sleeper = |delay| {
                if let Err(mpsc::RecvTimeoutError::Disconnected) = wait_for_wake(&events, delay) {
                    stop.store(true, Ordering::Release);
                }
            };
            let should_stop = || stop.load(Ordering::Acquire);
            let mut executor = crate::schedule_executor::NoExecutor;
            run_loop(
                &mut runner,
                &mut executor,
                &now_ms,
                &sleeper,
                &should_stop,
                &on_event,
            );
            drop(runner);
            let _ = finished.send(());
        });
    });
    handle
}

fn wait_for_wake(events: &mpsc::Receiver<()>, delay: i64) -> Result<(), mpsc::RecvTimeoutError> {
    events.recv_timeout(Duration::from_millis(delay.max(0) as u64))
}

/// 只让常驻 GUI 启动定时器。
///
/// 判据与既有常驻循环一致：合成实例（`--ui-smoke` 等）与 CLI 都不该有定时器——
/// 否则跑一次冒烟就会去改用户真实的任务表。
pub(crate) fn should_start(demo: bool) -> bool {
    !demo && !crate::isolated_instance_requested() && !crate::background_test_requested()
}
#[cfg(test)]
mod daemon_tests {
    use super::*;

    #[test]
    fn a_demo_instance_never_starts_the_daemon() {
        // 判据必须与既有常驻循环一致：合成实例跑一次冒烟不该改用户真实任务表。
        assert!(!should_start(true), "demo 实例不该启动定时器");
    }

    #[test]
    fn the_daemon_replans_after_a_write_and_releases_ownership_on_exit() {
        let dir = std::env::temp_dir().join(format!("ai-daemon-{}-wake", uuid::Uuid::new_v4()));
        let store = dir.join("schedules.json");
        let (reported, events) = mpsc::channel();
        let daemon = start(store.clone(), move |event| {
            if let ScheduleEvent::Tick(fired) = event {
                let ids = fired.iter().map(|tick| tick.id.clone()).collect::<Vec<_>>();
                let _ = reported.send(ids);
            }
        })
        .expect("start the scheduler");
        assert!(start(store.clone(), |_| {}).is_none());
        assert!(events
            .recv_timeout(Duration::from_secs(5))
            .expect("first tick")
            .is_empty());
        daemon.wake();
        assert!(events
            .recv_timeout(Duration::from_secs(2))
            .expect("wake interrupted the idle deadline")
            .is_empty());

        let now = now_ms();
        crate::schedule_actions::add(
            &store,
            now,
            "soon",
            &serde_json::json!({"kind": "once", "target_ms": now + 300}),
            None,
        )
        .expect("schedule one-shot");
        daemon.wake();
        let deadline = std::time::Instant::now() + Duration::from_secs(5);
        let fired = loop {
            match events.recv_timeout(deadline.saturating_duration_since(std::time::Instant::now()))
            {
                Ok(ids) if ids.is_empty() => continue,
                Ok(ids) => break Some(ids),
                Err(_) => break None,
            }
        };
        assert!(
            daemon.shutdown(Duration::from_secs(2)),
            "idle wait did not stop promptly"
        );
        assert!(
            crate::task_store::lock_for_runner(&store).is_ok(),
            "runner still owns the store"
        );
        assert_eq!(fired, Some(vec!["soon".to_string()]));
        std::fs::remove_dir_all(dir).expect("clean fixture");
    }

    #[test]
    fn wake_requested_before_wait_is_retained_and_coalesced() {
        let (wake, events) = mpsc::sync_channel(1);
        let (_, done) = mpsc::channel();
        let daemon = Handle {
            wake,
            stop: Arc::new(AtomicBool::new(false)),
            done,
        };
        daemon.wake();
        daemon.wake();
        assert_eq!(wait_for_wake(&events, 0), Ok(()));
        assert_eq!(
            wait_for_wake(&events, 0),
            Err(mpsc::RecvTimeoutError::Timeout)
        );
        drop(daemon);
        assert_eq!(
            wait_for_wake(&events, 0),
            Err(mpsc::RecvTimeoutError::Disconnected)
        );
    }
}
