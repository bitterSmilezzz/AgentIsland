//! 定时器驱动：把调度运行时接到**真实时钟与真实等待**上（TASK-08 缺口里的「真实定时器运行时」）。
//!
//! `task_schedule_runtime.rs` 只提供 `advance_to(now_ms)`——它等人来推进。
//! 这一片补上两件事：**下一次该在什么时候醒**，以及**醒着的那段循环**。
//!
//! 三条口径：
//!
//! 1. **睡到最近到点时刻**。有任务要跑时就睡到那一拍，不空转轮询。
//!    闲置（没有可触发任务）时才按 `IDLE_WAKE_MS` 醒来一次——
//!    否则「没有到点任务」会变成「睡到天荒地老」，新增的任务永远发现不了。
//! 2. **醒来用真实时刻推进**。设备睡眠会越过到点时刻，这一条由运行时的空隙语义处理
//!    （只补最近一拍，其余记错过）——这一层不重复实现那条规则。
//! 3. **时钟与等待都可注入**。核心循环不读系统时间、不真睡，
//!    所以每个用例都能用**虚拟时钟**跑完整循环，不必真等一小时。
//!
//! 生产路径用 `run_tokio_loop`（tokio 定时器 + 墙钟 + 可打断的控制通道）；
//! 测试路径用同步核心加虚拟时钟。

use crate::task_schedule::{
    OverlapPolicy, ScheduleSpec, ScheduleState, ScheduledTask, TriggerAction,
};
use crate::task_schedule_runtime::{next_occurrence, now_ms, Runtime, TickReport};

#[cfg(test)]
const MS_PER_MINUTE: i64 = 60_000;
#[cfg(test)]
const MS_PER_HOUR: i64 = 3_600_000;

/// 闲置时的醒来间隔：没有任何可触发任务时，最多这么久醒一次。
///
/// 它**不是**轮询间隔——有任务在等时我们睡到那一拍，不按这个间隔醒来。
/// 它只保证「新增/恢复的任务能被及时发现」，代价是闲置时的空转。
pub(crate) const IDLE_WAKE_MS: i64 = 60_000;

/// 驱动控制信号。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Control {
    /// 继续。
    Run,
    /// 重新算一次醒来时刻（任务集合可能变了）。
    Wake,
    /// 停止循环。
    Stop,
}

/// 驱动：持有运行时，算出下一次该醒的时刻。
pub(crate) struct SchedulerDriver {
    runtime: Runtime,
    idle_wake_ms: i64,
}

impl SchedulerDriver {
    pub(crate) fn new(start_ms: i64, tasks: Vec<ScheduledTask>) -> Self {
        Self {
            runtime: Runtime::new(start_ms, tasks),
            idle_wake_ms: IDLE_WAKE_MS,
        }
    }

    pub(crate) fn runtime(&self) -> &Runtime {
        &self.runtime
    }

    pub(crate) fn runtime_mut(&mut self) -> &mut Runtime {
        &mut self.runtime
    }

    /// 推进到 `now_ms`，返回本次要处理的到点任务。
    pub(crate) fn advance_to(&mut self, now_ms: i64) -> Vec<TickReport> {
        self.runtime.advance_to(now_ms)
    }

    /// 下一个到点时刻（所有可触发任务里最早的那个）。没有则 `None`。
    pub(crate) fn next_occurrence_ms(&self, now_ms: i64) -> Option<i64> {
        let mut earliest: Option<i64> = None;
        for task in self.runtime.tasks() {
            if !matches!(
                task.state,
                ScheduleState::Active | ScheduleState::BudgetExhausted
            ) {
                continue;
            }
            if let Some(at) = next_occurrence(&task.spec, now_ms) {
                earliest = Some(match earliest {
                    Some(current) if current <= at => current,
                    _ => at,
                });
            }
        }
        earliest
    }

    /// 下一次该醒的时刻（绝对毫秒）。
    ///
    /// 有到点任务 ⇒ 睡到那一拍；没有 ⇒ `now + idle_wake_ms`（闲置兜底）。
    pub(crate) fn next_wake_ms(&self, now_ms: i64) -> i64 {
        self.next_occurrence_ms(now_ms)
            .unwrap_or_else(|| now_ms.saturating_add(self.idle_wake_ms.max(1)))
            .max(now_ms)
    }
}

/// 同步核心循环：醒来 → 推进 → 睡到下一拍。
///
/// `clock` 与 `sleeper` 都是注入的：用例用虚拟时钟跑完整循环，不真等。
/// `should_stop` 每轮检查一次，循环因此可以随时被叫停。
pub(crate) fn run_loop(
    driver: &mut SchedulerDriver,
    clock: &dyn Fn() -> i64,
    sleeper: &dyn Fn(i64),
    should_stop: &dyn Fn(&[TickReport]) -> bool,
    on_fire: &dyn Fn(&mut SchedulerDriver, &TickReport),
) -> Vec<TickReport> {
    let mut all = Vec::new();
    let mut guard: u64 = 0;
    loop {
        // 停止判据看**已经发生了什么**（累计报告），而不是「检查了几轮」——
        // 后者会被第一轮空推进（刚建好的运行时还没到点）计掉一次，
        // 调用方因此要猜一个偏移量。
        if should_stop(&all) {
            return all;
        }
        let now = clock();
        let reports = driver.advance_to(now);
        // 报告交给调用方**立刻**处理：起跑、记账、必要时把任务标成已结束。
        // 驱动只决定「什么时候该跑」，不替调用方决定「跑多久」。
        for report in &reports {
            on_fire(driver, report);
        }
        all.extend(reports);
        let wake = driver.next_wake_ms(now);
        let delay = (wake - now).max(0);
        sleeper(delay);
        guard += 1;
        // 上限是**兜底**而不是语义：正常的循环会一直跑到 should_stop 为真。
        // 设一个极大上限是为了防止注入的时钟不前进时把测试挂死。
        if guard > 1_000_000 {
            return all;
        }
    }
}

/// 生产路径：tokio 定时器 + 墙钟 + 可打断的控制通道。
///
/// 控制通道发 `Wake` 时立刻重新算醒来时刻（任务集合变了）；
/// 发 `Stop` 时退出。不用 `tokio::select!`：它要 macros 特性，
/// 而本仓只启用了 rt/sync/time——为一个宏去改依赖不划算。
pub(crate) async fn run_tokio_loop(
    driver: &mut SchedulerDriver,
    control: &mut tokio::sync::watch::Receiver<Control>,
    on_fire: &dyn Fn(&mut SchedulerDriver, &TickReport),
) -> Vec<TickReport> {
    let mut all = Vec::new();
    loop {
        let now = now_ms();
        let reports = driver.advance_to(now);
        for report in &reports {
            on_fire(driver, report);
        }
        all.extend(reports);
        let wake = driver.next_wake_ms(now);
        let delay = u64::try_from((wake - now).max(0)).unwrap_or(0);
        let changed =
            tokio::time::timeout(std::time::Duration::from_millis(delay), control.changed()).await;
        match changed {
            Ok(Ok(())) => {
                // changed() 只报告「变了」，新值要从 watch 里读。
                if *control.borrow() == Control::Stop {
                    return all;
                }
            }
            Ok(Err(_)) => return all,
            Err(_timeout) => {}
        }
    }
}

#[cfg(test)]
mod driver_tests {
    use super::*;
    use crate::task_schedule_runtime::local_noon_fixture;

    const HOUR: i64 = MS_PER_HOUR;

    fn hourly(minute: u8) -> ScheduleSpec {
        ScheduleSpec::Hourly { minute }
    }

    fn task(id: &str, spec: ScheduleSpec) -> ScheduledTask {
        ScheduledTask::new(id, spec, OverlapPolicy::Skip)
    }

    #[test]
    fn the_next_wake_is_the_nearest_hourly_occurrence_not_the_idle_interval() {
        let start = local_noon_fixture();
        let driver = SchedulerDriver::new(start, vec![task("job", hourly(30))]);
        assert_eq!(driver.next_wake_ms(start), start + 30 * MS_PER_MINUTE);
        assert_eq!(
            driver.next_wake_ms(start + 45 * MS_PER_MINUTE),
            start + HOUR + 30 * MS_PER_MINUTE
        );
    }

    #[test]
    fn an_idle_driver_wakes_on_the_idle_interval() {
        // 没有到点任务时不能睡死：闲置兜底保证新增任务能被及时发现。
        let driver = SchedulerDriver::new(0, vec![task("job", hourly(30))]);
        let mut paused = task("paused", hourly(10));
        paused.pause();
        // 只有一个暂停任务 ⇒ 没有可触发任务 ⇒ 闲置兜底。
        let driver = SchedulerDriver::new(0, vec![paused]);
        assert_eq!(driver.next_wake_ms(0), IDLE_WAKE_MS);
    }

    #[test]
    fn a_paused_task_does_not_pull_the_wake_forward() {
        let mut paused = task("paused", hourly(30));
        paused.pause();
        let driver = SchedulerDriver::new(0, vec![paused]);
        assert_eq!(driver.next_wake_ms(0), IDLE_WAKE_MS);
    }

    #[test]
    fn the_loop_wakes_at_each_occurrence_and_stops_when_asked() {
        let mut driver = SchedulerDriver::new(0, vec![task("job", hourly(0))]);
        let clock = std::cell::RefCell::new(0i64);
        let slept = std::cell::RefCell::new(Vec::<i64>::new());
        let clock_fn = || *clock.borrow();
        let sleep_fn = |delay: i64| {
            slept.borrow_mut().push(delay);
            *clock.borrow_mut() += delay.max(1);
        };
        let stop_fn = |reports: &[TickReport]| reports.len() >= 3;
        // 一次「跑」结束就收尾：否则任务一直是 is_running，下一拍会被重叠策略跳过。
        let on_fire = |driver: &mut SchedulerDriver, report: &TickReport| {
            if let Some(task) = driver.runtime_mut().task_mut(&report.id) {
                task.on_run_finished(true);
            }
        };
        let reports = run_loop(&mut driver, &clock_fn, &sleep_fn, &stop_fn, &on_fire);
        assert_eq!(reports.len(), 3, "应触发三次");
        assert!(reports
            .iter()
            .all(|report| report.action == TriggerAction::Fire));
        assert_eq!(driver.runtime().task("job").expect("task").fire_count, 3);
        // 每次都睡到下一拍，而不是按固定间隔轮询。
        assert!(slept.borrow().iter().all(|delay| *delay > 0));
    }

    #[test]
    fn a_long_sleep_makes_the_loop_fire_once_not_many() {
        let mut driver = SchedulerDriver::new(0, vec![task("job", hourly(0))]);
        let clock = std::cell::RefCell::new(0i64);
        let clock_fn = || *clock.borrow();
        let sleep_fn = |_delay: i64| {
            // 一次「睡」跨过 5 小时。
            *clock.borrow_mut() += 5 * HOUR;
        };
        let stop_fn = |reports: &[TickReport]| !reports.is_empty();
        let on_fire = |driver: &mut SchedulerDriver, report: &TickReport| {
            if let Some(task) = driver.runtime_mut().task_mut(&report.id) {
                task.on_run_finished(true);
            }
        };
        let reports = run_loop(&mut driver, &clock_fn, &sleep_fn, &stop_fn, &on_fire);
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].due, 5, "空隙里的拍数算错了");
        assert_eq!(reports[0].missed_by_gap, 4);
        assert_eq!(driver.runtime().task("job").expect("task").fire_count, 1);
    }

    #[test]
    fn the_loop_can_be_stopped_before_any_occurrence() {
        let mut driver = SchedulerDriver::new(0, vec![task("job", hourly(0))]);
        let clock = || 0i64;
        let sleeper = |_delay: i64| {};
        let stop = |_reports: &[TickReport]| true;
        let on_fire = |_driver: &mut SchedulerDriver, _report: &TickReport| {};
        let reports = run_loop(&mut driver, &clock, &sleeper, &stop, &on_fire);
        assert!(reports.is_empty());
    }

    #[test]
    fn next_occurrence_skips_past_times_and_rejects_out_of_range_specs() {
        let start = local_noon_fixture();
        assert_eq!(next_occurrence(&hourly(0), start), Some(start + HOUR));
        assert_eq!(
            next_occurrence(&hourly(0), start + HOUR),
            Some(start + 2 * HOUR)
        );
        assert_eq!(
            next_occurrence(&ScheduleSpec::Once { target_ms: 100 }, 0),
            Some(100)
        );
        assert_eq!(
            next_occurrence(&ScheduleSpec::Once { target_ms: 100 }, 200),
            None,
            "一次性任务已过却还报下一次"
        );
        assert_eq!(
            next_occurrence(&ScheduleSpec::Hourly { minute: 60 }, 0),
            None
        );
        assert_eq!(
            next_occurrence(
                &ScheduleSpec::Daily {
                    hour: 24,
                    minute: 0
                },
                0
            ),
            None
        );
        assert_eq!(
            next_occurrence(
                &ScheduleSpec::Weekly {
                    weekday: 0,
                    hour: 9,
                    minute: 0
                },
                0
            ),
            None
        );
    }

    #[test]
    fn weekly_next_occurrence_lands_on_the_requested_weekday() {
        let spec = ScheduleSpec::Weekly {
            weekday: 1,
            hour: 9,
            minute: 0,
        };
        let at = next_occurrence(&spec, 1_768_176_000_000).expect("occurrence");
        let local = crate::localclock::local_time(at).expect("local calendar");
        assert_eq!((local.tm_wday, local.tm_hour, local.tm_min), (1, 9, 0));
    }

    #[test]
    fn a_cancelled_task_never_wakes_the_driver() {
        let mut cancelled = task("job", hourly(30));
        cancelled.cancel();
        let driver = SchedulerDriver::new(0, vec![cancelled]);
        assert_eq!(driver.next_wake_ms(0), IDLE_WAKE_MS);
        assert_eq!(
            driver.runtime().task("job").expect("task").state,
            ScheduleState::Cancelled
        );
    }
}
