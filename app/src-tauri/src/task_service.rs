//! 调度服务：把「判据 + 运行时 + 持久化」接到一起（TASK-08 的装配层）。
//!
//! 前面几片各自独立：判据（`task_schedule`）不知道时间，运行时（`task_schedule_runtime`）
//! 不知道任务从哪来，驱动（`task_scheduler_driver`）不知道任务存在哪，存储（`task_store`）
//! 不知道谁在用它。这一层把四者装成一个**能被调用**的东西：
//!
//! - `open` 从存储读任务（读不懂就**拒绝启动写入**，不在坏文件上继续写）；
//! - `tick(now)` 推进驱动，把触发报告交回调用方，并在**有变化时**才落盘；
//! - `add/remove/set_paused` 改任务表并立即落盘；
//! - `snapshot()` 给界面用的只读视图。
//!
//! 两条口径值得单独说：
//!
//! 1. **没变化就不写盘**。定时器每次醒来都重写一遍文件，等于把磁盘当日志用；
//!    这里用 `dirty` 记账，只有任务表或计数真的变了才落盘。
//! 2. **读不懂就不启动**。存储读失败时 `open` 返回错误，调用方必须显式处理——
//!    绝不允许「读失败 → 当成空表 → 下次保存把原文件覆盖掉」这条路径。

use std::path::{Path, PathBuf};

use crate::schedule_executor::FollowUp;
use crate::task_schedule::{
    OverlapPolicy, ScheduleSpec, ScheduleState, ScheduledTask, TriggerAction,
};
use crate::task_schedule_runtime::TickReport;
use crate::task_scheduler_driver::SchedulerDriver;
use crate::task_store::{self, StoreError};

/// 界面用的任务视图（只读）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct TaskView {
    pub id: String,
    pub spec: ScheduleSpec,
    pub state: ScheduleState,
    pub fire_count: u64,
    pub missed_count: u64,
    pub next_occurrence_ms: Option<i64>,
}

#[derive(Default)]
pub(crate) struct RunRecovery {
    pub interrupted: usize,
    pub discarded_queued: u64,
}

impl RunRecovery {
    pub(crate) fn changed(&self) -> bool {
        self.interrupted > 0 || self.discarded_queued > 0
    }
}

/// 调度服务。
pub(crate) struct ScheduleService {
    path: PathBuf,
    driver: SchedulerDriver,
    dirty: bool,
    /// 上次推进到的时刻。**必须持久化**：没有它，重启后基线被当成「现在」，
    /// 停机期间到点的拍会无声消失——而那正是「离线恢复」要处理的东西。
    last_tick_ms: Option<i64>,
}

impl ScheduleService {
    /// 持有相邻锁文件，覆盖读取、修改和原子发布的整个过程。
    pub(crate) fn with_write<T>(
        path: &Path,
        now_ms: i64,
        operation: impl FnOnce(&mut Self) -> Result<T, StoreError>,
    ) -> Result<T, StoreError> {
        let _lock = task_store::lock_for_write(path)?;
        operation(&mut Self::open(path, now_ms)?)
    }

    /// 打开（或初始化）一个任务存储。
    ///
    /// 文件不存在视为「还没配过」，从空表开始；文件存在但读不懂则**返回错误**，
    /// 调用方必须自己决定怎么处理——这里不替它猜。
    pub(crate) fn open(path: &Path, now_ms: i64) -> Result<Self, StoreError> {
        let (tasks, last_tick_ms) = task_store::load_with_tick(path)?;
        // 有基线就用它，让 `advance_to` 看得见停机那段空隙；没有才从「现在」开始。
        let start = last_tick_ms.unwrap_or(now_ms);
        Ok(Self {
            path: path.to_path_buf(),
            driver: SchedulerDriver::new(start, tasks),
            // 对缺少基线的旧文件，第一次写入时一并保存当前基线。
            dirty: last_tick_ms.is_none(),
            last_tick_ms: Some(start),
        })
    }

    pub(crate) fn path(&self) -> &Path {
        &self.path
    }

    pub(crate) fn tasks(&self) -> &[ScheduledTask] {
        self.driver.runtime().tasks()
    }

    /// 取得运行器独占权后调用。旧尝试的执行结果未知，保留排期和触发次数。
    pub(crate) fn recover_interrupted(&mut self) -> Result<RunRecovery, StoreError> {
        let mut report = RunRecovery::default();
        for task in self.driver.runtime_mut().tasks_mut() {
            if task.is_running {
                report.interrupted += 1;
                task.abandon_run();
                task.run_id = None;
                task.retries_left = 0;
            }
            let discarded = std::mem::take(&mut task.queued_overlaps) as u64;
            task.note_missed(discarded);
            report.discarded_queued = report.discarded_queued.saturating_add(discarded);
        }
        if report.changed() {
            self.dirty = true;
            self.flush()?;
        }
        Ok(report)
    }

    /// 推进到 `now_ms`，返回本次到点的报告；有变化才落盘。
    pub(crate) fn tick(&mut self, now_ms: i64) -> Result<Vec<TickReport>, StoreError> {
        let reports = self.driver.advance_to(now_ms);
        for report in &reports {
            // 替换拍同样要开一次新运行：它取消的是**上一次**尝试，不是这一拍。
            if matches!(
                report.action,
                TriggerAction::Fire | TriggerAction::ReplaceRunning
            ) {
                let task = self
                    .driver
                    .runtime_mut()
                    .task_mut(&report.id)
                    .ok_or(StoreError::Corrupt("trigger report has no task"))?;
                task.run_id = Some(uuid::Uuid::new_v4());
            }
        }
        // 基线在内存里总是前进，但**只在真的发生了什么时才落盘**。
        //
        // 两件事在拉扯：离线恢复需要基线（否则重启后空隙被抹掉），
        // 而「每次醒来都重写文件」等于把磁盘当日志用。取舍是——
        // 落盘的是「最后一次**有事情发生**的时刻」，重启后从它算空隙：
        // 空闲期间没有内容变化，多算出来的空隙也只是「没跑过的那几拍」，
        // 那本来就该记成错过，不会凭空多跑。
        self.last_tick_ms = Some(self.driver.runtime().last_tick_ms());
        if !reports.is_empty() {
            self.dirty = true;
        }
        self.flush()?;
        Ok(reports)
    }

    /// 下一次该醒的时刻（给定时器用）。
    pub(crate) fn next_wake_ms(&self, now_ms: i64) -> i64 {
        self.driver.next_wake_ms(now_ms)
    }

    pub(crate) fn active_run(&self, task_id: &str) -> Option<(uuid::Uuid, &ScheduleSpec)> {
        let task = self
            .driver
            .runtime()
            .task(task_id)
            .filter(|task| task.is_running)?;
        Some((task.run_id?, &task.spec))
    }

    /// 结算当前尝试。如果有重试或排队工作，为下一次尝试分配新身份。
    pub(crate) fn settle_run(
        &mut self,
        task_id: &str,
        run_id: uuid::Uuid,
        follow_up: FollowUp,
    ) -> Result<Option<uuid::Uuid>, StoreError> {
        let Some(task) = self
            .driver
            .runtime_mut()
            .task_mut(task_id)
            .filter(|task| task.is_running && task.run_id == Some(run_id))
        else {
            return Ok(None);
        };
        let restarted = match follow_up {
            FollowUp::Finish => task.on_run_finished(true),
            FollowUp::Fail => task.on_run_finished(false),
            FollowUp::Abandon => {
                task.abandon_run();
                false
            }
        };
        let next = restarted.then(uuid::Uuid::new_v4);
        task.run_id = next;
        self.dirty = true;
        self.flush()?;
        Ok(next)
    }

    /// 加一条任务；id 已存在则拒绝（同名任务里总有一个永远查不到）。
    pub(crate) fn add(
        &mut self,
        id: &str,
        spec: ScheduleSpec,
        overlap: OverlapPolicy,
    ) -> Result<(), StoreError> {
        if self.tasks().iter().any(|task| task.id == id) {
            return Err(StoreError::Corrupt("duplicate task id"));
        }
        self.driver
            .runtime_mut()
            .tasks_mut()
            .push(ScheduledTask::new(id, spec, overlap));
        self.dirty = true;
        self.flush()
    }

    /// 删一条任务；不存在时什么都不做（幂等）。
    pub(crate) fn remove(&mut self, id: &str) -> Result<(), StoreError> {
        let before = self.tasks().len();
        self.driver
            .runtime_mut()
            .tasks_mut()
            .retain(|task| task.id != id);
        if self.tasks().len() != before {
            self.dirty = true;
        }
        self.flush()
    }

    /// 暂停/恢复一条任务（人手动的那一类）。
    pub(crate) fn set_paused(&mut self, id: &str, paused: bool) -> Result<(), StoreError> {
        let Some(task) = self.driver.runtime_mut().task_mut(id) else {
            return Err(StoreError::Corrupt("unknown task id"));
        };
        if paused {
            task.pause();
        } else {
            task.resume();
        }
        self.dirty = true;
        self.flush()
    }

    /// 界面的只读视图。
    pub(crate) fn snapshot(&self, now_ms: i64) -> Vec<TaskView> {
        self.tasks()
            .iter()
            .map(|task| TaskView {
                id: task.id.clone(),
                spec: task.spec.clone(),
                state: task.state,
                fire_count: task.fire_count,
                missed_count: task.missed_count,
                next_occurrence_ms: crate::task_schedule_runtime::next_occurrence(
                    &task.spec, now_ms,
                ),
            })
            .collect()
    }

    fn flush(&mut self) -> Result<(), StoreError> {
        if !self.dirty {
            return Ok(());
        }
        task_store::save_with_tick(&self.path, self.tasks(), self.last_tick_ms)?;
        self.dirty = false;
        Ok(())
    }
}
#[cfg(test)]
mod service_tests {
    use super::*;
    use std::path::PathBuf;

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

    fn fixture_path(tag: &str) -> PathBuf {
        let dir =
            std::env::temp_dir().join(format!("ai-task-service-{}-{tag}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).expect("fixture dir");
        dir.join("tasks.json")
    }

    #[test]
    fn adding_a_task_persists_it_and_a_reopen_sees_it() {
        let path = fixture_path("add");
        {
            let mut service = ScheduleService::open(&path, 0).expect("open");
            service
                .add(
                    "nightly",
                    ScheduleSpec::Hourly { minute: 0 },
                    OverlapPolicy::Skip,
                )
                .expect("add");
        }
        let reopened = ScheduleService::open(&path, 0).expect("reopen");
        assert_eq!(reopened.tasks().len(), 1);
        assert_eq!(reopened.tasks()[0].id, "nightly");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_duplicate_id_is_refused_and_the_file_is_untouched() {
        let path = fixture_path("dup");
        let mut service = ScheduleService::open(&path, 0).expect("open");
        service
            .add(
                "only",
                ScheduleSpec::Once { target_ms: 10 },
                OverlapPolicy::Skip,
            )
            .expect("first add");
        let before = std::fs::read(&path).expect("read");
        assert!(matches!(
            service.add(
                "only",
                ScheduleSpec::Once { target_ms: 20 },
                OverlapPolicy::Skip
            ),
            Err(StoreError::Corrupt(_))
        ));
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            before,
            "被拒绝的 add 仍改了文件"
        );
        // 内存里的任务表也不能留下那条被拒绝的记录：只靠存储层拒绝会把「拒绝但已加进去」
        // 变成一段看不见的分歧——下次保存时才暴露。
        assert_eq!(service.tasks().len(), 1, "被拒绝的 add 留在了内存表里");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_tick_that_fires_persists_the_counters() {
        let path = fixture_path("tick");
        let mut service = ScheduleService::open(&path, 0).expect("open");
        service
            .add(
                "hourly",
                ScheduleSpec::Hourly { minute: 0 },
                OverlapPolicy::Skip,
            )
            .expect("add");
        let reports = service.tick(3 * 3_600_000).expect("tick");
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].due, 3, "空隙里的三拍应当都被数到");
        assert_eq!(reports[0].missed_by_gap, 2);
        let reopened = ScheduleService::open(&path, 0).expect("reopen");
        assert_eq!(reopened.tasks()[0].fire_count, 1);
        assert_eq!(reopened.tasks()[0].missed_count, 2);
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_tick_with_nothing_due_does_not_rewrite_the_file() {
        // 定时器每次醒来都重写文件，等于把磁盘当日志用。
        let path = fixture_path("quiet");
        let mut service = ScheduleService::open(&path, 0).expect("open");
        service
            .add(
                "hourly",
                ScheduleSpec::Hourly { minute: 0 },
                OverlapPolicy::Skip,
            )
            .expect("add");
        let before = std::fs::read(&path).expect("read");
        // 只比字节看不出「重写了同样内容」：原子发布换的是新 inode，所以看 inode。
        let before_inode = inode(&path);
        let reports = service.tick(60_000).expect("tick");
        assert!(reports.is_empty());
        assert_eq!(std::fs::read(&path).expect("read back"), before);
        assert_eq!(inode(&path), before_inode, "没有变化也重写了文件");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_paused_task_does_not_fire_but_still_persists_its_state() {
        let path = fixture_path("pause");
        let mut service = ScheduleService::open(&path, 0).expect("open");
        service
            .add(
                "hourly",
                ScheduleSpec::Hourly { minute: 0 },
                OverlapPolicy::Skip,
            )
            .expect("add");
        service.set_paused("hourly", true).expect("pause");
        let reports = service.tick(5 * 3_600_000).expect("tick");
        assert!(reports.is_empty(), "暂停中仍然报了");
        let reopened = ScheduleService::open(&path, 0).expect("reopen");
        assert_eq!(reopened.tasks()[0].state, ScheduleState::Paused);
        assert_eq!(reopened.tasks()[0].missed_count, 0, "暂停期间被记账了");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn removing_a_task_persists_the_removal() {
        let path = fixture_path("remove");
        let mut service = ScheduleService::open(&path, 0).expect("open");
        service
            .add("a", ScheduleSpec::Hourly { minute: 0 }, OverlapPolicy::Skip)
            .expect("add a");
        service.remove("a").expect("remove");
        let reopened = ScheduleService::open(&path, 0).expect("reopen");
        assert!(reopened.tasks().is_empty());
        // 幂等：删不存在的任务是空操作，不报错也不写盘。
        let mut again = ScheduleService::open(&path, 0).expect("reopen");
        again.remove("a").expect("idempotent remove");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_corrupt_store_refuses_to_open_instead_of_starting_empty() {
        // 「读失败 → 当成空表 → 下次保存覆盖原文件」这条路径必须不存在。
        let path = fixture_path("corrupt");
        std::fs::write(&path, b"{ broken").expect("fixture");
        let before = std::fs::read(&path).expect("read");
        assert!(
            ScheduleService::open(&path, 0).is_err(),
            "坏文件被当成空表打开了"
        );
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            before,
            "打开失败却改了文件"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_snapshot_reports_the_next_occurrence_for_each_task() {
        let path = fixture_path("snapshot");
        let start = crate::task_schedule_runtime::local_noon_fixture();
        let mut service = ScheduleService::open(&path, start).expect("open");
        service
            .add(
                "hourly",
                ScheduleSpec::Hourly { minute: 30 },
                OverlapPolicy::Skip,
            )
            .expect("add");
        let snapshot = service.snapshot(start);
        assert_eq!(snapshot.len(), 1);
        assert_eq!(snapshot[0].next_occurrence_ms, Some(start + 30 * 60_000));
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn finishing_a_run_clears_the_running_flag_so_the_next_beat_fires() {
        let path = fixture_path("finish");
        let mut service = ScheduleService::open(&path, 0).expect("open");
        service
            .add(
                "hourly",
                ScheduleSpec::Hourly { minute: 0 },
                OverlapPolicy::Skip,
            )
            .expect("add");
        assert_eq!(service.tick(3_600_000).expect("tick").len(), 1);
        let (run_id, _) = service.active_run("hourly").expect("active run");
        assert!(service
            .settle_run("hourly", run_id, FollowUp::Finish)
            .expect("finish")
            .is_none());
        let reports = service.tick(2 * 3_600_000).expect("tick");
        assert_eq!(reports.len(), 1, "上一轮结束后下一拍应当照常触发");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_replacing_beat_supersedes_the_running_attempt() {
        const HOUR: i64 = 3_600_000;
        let path = fixture_path("replace-run");
        let mut service = ScheduleService::open(&path, 0).expect("open");
        service
            .add(
                "job",
                ScheduleSpec::Hourly { minute: 0 },
                OverlapPolicy::Replace,
            )
            .expect("add");
        assert_eq!(
            service.tick(HOUR).expect("first beat")[0].action,
            TriggerAction::Fire
        );
        let superseded = service.active_run("job").expect("first run").0;
        // 第二拍落在「上一轮还在跑」上，策略是替换：新的一轮必须换一个身份，
        // 否则被替换的那次回报会把替换后的运行结算掉。
        let reports = service.tick(2 * HOUR).expect("replacing beat");
        assert_eq!(reports[0].action, TriggerAction::ReplaceRunning);
        let replacement = service.active_run("job").expect("replacement run").0;
        assert_ne!(replacement, superseded, "替换后的运行沿用了被替换的身份");
        assert!(
            service
                .settle_run("job", superseded, FollowUp::Finish)
                .expect("settle superseded")
                .is_none(),
            "被替换的那次回报结算了新的一轮"
        );
        let service_now = ScheduleService::open(&path, 2 * HOUR).expect("reopen");
        assert_eq!(
            service_now
                .active_run("job")
                .expect("replacement still live")
                .0,
            replacement
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_late_completion_cannot_settle_a_recreated_task_with_the_same_name() {
        const HOUR: i64 = 3_600_000;
        let path = fixture_path("recreated-run");
        let spec = serde_json::json!({"kind": "hourly", "minute": 0});
        let add = |now| crate::schedule_actions::add(&path, now, "job", &spec, None).expect("add");
        let start = |now| {
            ScheduleService::with_write(&path, now, |service| {
                let reports = service.tick(now)?;
                assert_eq!(reports[0].action, TriggerAction::Fire);
                assert_eq!(service.tasks()[0].fire_count, 1);
                Ok(service.active_run("job").expect("run assigned").0)
            })
            .expect("start run")
        };

        add(0);
        let obsolete = start(HOUR);
        crate::schedule_actions::remove(&path, HOUR, "job").expect("remove old task");
        add(HOUR);
        let current = start(2 * HOUR);
        assert_ne!(obsolete, current);
        let before = std::fs::read(&path).expect("read before settlement");
        let next = ScheduleService::with_write(&path, 2 * HOUR, |service| {
            service.settle_run("job", obsolete, FollowUp::Fail)
        })
        .expect("settle obsolete execution");
        assert!(next.is_none());
        assert_eq!(std::fs::read(&path).expect("read after settlement"), before);
        let service = ScheduleService::open(&path, 2 * HOUR).expect("reopen");
        assert_eq!(
            service.active_run("job").expect("new run still active").0,
            current
        );
        assert_eq!(service.tasks()[0].retries_left, 1);
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_retry_keeps_its_identity_and_budget_across_reopens() {
        const HOUR: i64 = 3_600_000;
        let path = fixture_path("retry-identity");
        let initial = ScheduleService::with_write(&path, 0, |service| {
            service.add(
                "job",
                ScheduleSpec::Hourly { minute: 0 },
                OverlapPolicy::Skip,
            )?;
            service.tick(HOUR)?;
            Ok(service.active_run("job").expect("initial run").0)
        })
        .expect("start run");
        let settle = |id| {
            ScheduleService::with_write(&path, HOUR, |service| {
                service.settle_run("job", id, FollowUp::Fail)
            })
            .expect("settle failure")
        };
        let retry = settle(initial).expect("one retry");
        assert_ne!(initial, retry);
        assert!(
            settle(initial).is_none(),
            "the first completion is obsolete"
        );
        let service = ScheduleService::open(&path, HOUR).expect("reopen retry");
        assert_eq!(
            service.active_run("job").expect("retry remains active").0,
            retry
        );
        assert_eq!(service.tasks()[0].retries_left, 0);
        assert!(settle(retry).is_none(), "the retry used the last attempt");
        let service = ScheduleService::open(&path, HOUR).expect("reopen after retry");
        assert!(!service.tasks()[0].is_running);
        assert!(service.active_run("job").is_none());
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn setting_pause_on_an_unknown_task_is_refused() {
        let path = fixture_path("unknown");
        let mut service = ScheduleService::open(&path, 0).expect("open");
        assert!(matches!(
            service.set_paused("ghost", true),
            Err(StoreError::Corrupt("unknown task id"))
        ));
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }
}
