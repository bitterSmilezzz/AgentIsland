//! 调度运行时：把「判据」接到真实时钟上（TASK-08 缺口里的「离线恢复语义」）。
//!
//! `task_schedule.rs` 只回答「到点了该怎么处理」，它不知道**两次检查之间隔了多久**。
//! 而真实设备会睡眠、应用会被挂起：一次醒来可能已经跨过好几个拍。
//!
//! 这一片补的是那段空隙的语义，定三条口径：
//!
//! 1. **不补跑一堆**。错过 N 拍只补**最近一拍**，其余记进 `missed_count`。
//!    补跑一堆会让「凌晨睡了 8 小时，早上连开 8 个任务」——比不补更糟。
//! 2. **暂停期间不记账**。人停的事不该被算成「丢掉的运行」；恢复后从当前时刻继续，
//!    而不是把暂停期间的拍全补一遍。
//! 3. **时钟回拨不重放**。`advance_to` 收到比上次更早的时刻时什么都不做——
//!    否则系统时间被改回过去会引发一轮重复触发。
//!
//! 时钟是**传进来的参数**，模块不自己读系统时间（`now_ms()` 只是给调用方用的小工具）。
//! 这样每个用例都能用合成时钟验证，不必真等一小时。

use crate::localclock::{self, LocalTimeResolution};
use crate::task_schedule::{ScheduleSpec, ScheduleState, ScheduledTask, TriggerAction};

#[cfg(test)]
const MS_PER_MINUTE: i64 = 60_000;
#[cfg(test)]
const MS_PER_HOUR: i64 = 3_600_000;
#[cfg(test)]
const MS_PER_DAY: i64 = 86_400_000;

/// 一次 `advance_to` 最多枚举多少个到点时刻。超出即截断（`truncated` 置真）。
///
/// 有界不是因为算不起，而是因为**记数必须诚实**：截断时 missed 只是下限，
/// 报告里要能说出来，不能拿一个算不完的数字假装精确。
pub const MAX_DUE_OCCURRENCES: usize = 512;

/// 一次到点的处置结果。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct TickReport {
    pub id: String,
    /// 这段空隙里共有几拍到点（含本次要跑的那一拍）。
    pub due: usize,
    /// 因空隙而错过、记进 `missed_count` 的拍数（`due - 1`）。
    pub missed_by_gap: u64,
    /// 枚举是否被 `MAX_DUE_OCCURRENCES` 截断（为真时 `missed_by_gap` 只是下限）。
    pub truncated: bool,
    /// 判据给出的动作。
    pub action: TriggerAction,
}

/// 严格晚于当前时刻的下一拍。周期排期使用系统本地日历。
pub(crate) fn next_occurrence(spec: &ScheduleSpec, after_ms: i64) -> Option<i64> {
    if let ScheduleSpec::Once { target_ms } = *spec {
        return (target_ms > after_ms).then_some(target_ms);
    }
    let local = localclock::local_time(after_ms)?;
    let mut year = local.tm_year.checked_add(1900)?;
    let (mut hour, minute, days_ahead, step_hours, attempts) = match *spec {
        ScheduleSpec::Hourly { minute } if minute < 60 => (local.tm_hour as u8, minute, 0, 1, 48),
        ScheduleSpec::Daily { hour, minute } if hour < 24 && minute < 60 => {
            (hour, minute, 0, 24, 8)
        }
        ScheduleSpec::Weekly {
            weekday,
            hour,
            minute,
        } if (1..=7).contains(&weekday) && hour < 24 && minute < 60 => {
            // libc uses 0 = Sunday. ScheduleSpec uses 7 = Sunday.
            let days = (i32::from(weekday) - local.tm_wday).rem_euclid(7);
            (hour, minute, days, 24 * 7, 8)
        }
        _ => return None,
    };
    let mut day = local.tm_yday + days_ahead;

    // Allow for a completely skipped civil date and bound the search at the
    // edge of the calendar range supported by the OS.
    for _ in 0..attempts {
        let year_len = localclock::days_in_year(year);
        if day >= year_len {
            year = year.checked_add(1)?;
            day -= year_len;
        }
        if let LocalTimeResolution::Unique(at) =
            localclock::local_wall_time_to_utc(year, day, hour, minute)
        {
            if at > after_ms {
                return Some(at);
            }
        }
        let next_hour = hour + step_hours;
        day += i32::from(next_hour / 24);
        hour = next_hour % 24;
    }
    None
}

/// 枚举左开右闭区间内的到点时刻，最多保留 cap 拍。
pub(crate) fn due_occurrences(
    spec: &ScheduleSpec,
    from_ms: i64,
    to_ms: i64,
    cap: usize,
) -> (Vec<i64>, bool) {
    let mut out = Vec::new();
    let mut cursor = from_ms;
    while cursor < to_ms {
        let Some(at) = next_occurrence(spec, cursor).filter(|at| *at <= to_ms) else {
            break;
        };
        if out.len() == cap.max(1) {
            return (out, true);
        }
        out.push(at);
        cursor = at;
    }
    (out, false)
}

/// 调度运行时：持有若干任务，按传入的时刻推进。
pub(crate) struct Runtime {
    last_tick_ms: i64,
    cap: usize,
    tasks: Vec<ScheduledTask>,
}

impl Runtime {
    pub(crate) fn new(start_ms: i64, tasks: Vec<ScheduledTask>) -> Self {
        Self {
            last_tick_ms: start_ms,
            cap: MAX_DUE_OCCURRENCES,
            tasks,
        }
    }

    /// 按键取可变引用。
    ///
    /// 服务层用它改状态（暂停/恢复、结束一次运行），用例用它构造状态；
    /// 两者都是「按 id 定点修改」，不需要两套入口。
    pub(crate) fn task_mut(&mut self, id: &str) -> Option<&mut ScheduledTask> {
        self.tasks.iter_mut().find(|task| task.id == id)
    }

    /// 供用例构造小上限的运行时（生产路径用 `MAX_DUE_OCCURRENCES`）。
    #[cfg(test)]
    pub(crate) fn with_cap(start_ms: i64, cap: usize, tasks: Vec<ScheduledTask>) -> Self {
        Self {
            last_tick_ms: start_ms,
            cap,
            tasks,
        }
    }

    pub(crate) fn last_tick_ms(&self) -> i64 {
        self.last_tick_ms
    }

    /// 任务表本身（增删任务用）。
    ///
    /// 变更任务集合是**服务层**的事（加一条、删一条），运行时只负责推进；
    /// 暴露可变引用是为了不必为每次增删重建运行时——重建会把 `last_tick_ms` 归零，
    /// 于是「设备刚睡醒」的空隙语义就丢了。
    pub(crate) fn tasks_mut(&mut self) -> &mut Vec<ScheduledTask> {
        &mut self.tasks
    }

    pub(crate) fn tasks(&self) -> &[ScheduledTask] {
        &self.tasks
    }

    pub(crate) fn task(&self, id: &str) -> Option<&ScheduledTask> {
        self.tasks.iter().find(|task| task.id == id)
    }

    /// 推进到 `now_ms`，返回本次要处理的到点任务（按 id 升序，顺序确定）。
    ///
    /// 时钟回拨（`now_ms <= last_tick_ms`）时**什么都不做**，也不会把 `last_tick_ms` 往回挪。
    pub(crate) fn advance_to(&mut self, now_ms: i64) -> Vec<TickReport> {
        if now_ms <= self.last_tick_ms {
            return Vec::new();
        }
        let from = self.last_tick_ms;
        self.last_tick_ms = now_ms;
        let mut reports = Vec::new();
        for task in self.tasks.iter_mut() {
            // 暂停/取消/已完成：整段空隙都不记账——人停的事不是「丢掉的运行」。
            if !matches!(
                task.state,
                ScheduleState::Active | ScheduleState::BudgetExhausted
            ) {
                continue;
            }
            let (due, truncated) = due_occurrences(&task.spec, from, now_ms, self.cap);
            if due.is_empty() {
                continue;
            }
            let missed_by_gap = (due.len() as u64).saturating_sub(1);
            task.note_missed(missed_by_gap);
            // 只把**最近一拍**交给判据；其余已经在上面记成错过。
            let action = task.on_schedule_tick();
            reports.push(TickReport {
                id: task.id.clone(),
                due: due.len(),
                missed_by_gap,
                truncated,
                action,
            });
        }
        reports.sort_by(|left, right| left.id.cmp(&right.id));
        reports
    }
}

/// 当前系统时刻（毫秒）。只是给调用方的小工具，模块内部不读时钟。
pub(crate) fn now_ms() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|elapsed| elapsed.as_millis() as i64)
        .unwrap_or(0)
}

#[cfg(test)]
pub(crate) fn local_noon_fixture() -> i64 {
    match localclock::local_wall_time_to_utc(2026, 11, 12, 0) {
        LocalTimeResolution::Unique(at) => at,
        LocalTimeResolution::Nonexistent => panic!("January noon fixture must exist"),
    }
}

#[cfg(test)]
mod runtime_tests {
    use super::*;
    use crate::task_schedule::{OverlapPolicy, ScheduleSpec, ScheduleState, ScheduledTask};

    const HOUR: i64 = MS_PER_HOUR;
    const DAY: i64 = MS_PER_DAY;

    fn hourly_task(id: &str, minute: u8) -> ScheduledTask {
        ScheduledTask::new(id, ScheduleSpec::Hourly { minute }, OverlapPolicy::Skip)
    }

    #[test]
    fn runtime_fires_only_the_latest_hourly_occurrence_after_a_long_sleep() {
        let start = local_noon_fixture();
        let mut runtime = Runtime::new(start, vec![hourly_task("job", 0)]);
        // 睡了 3 小时半：3 拍到点（1h/2h/3h），只该跑最近一拍。
        let reports = runtime.advance_to(start + 3 * HOUR + 30 * MS_PER_MINUTE);
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].due, 3);
        assert_eq!(reports[0].missed_by_gap, 2);
        assert_eq!(reports[0].action, TriggerAction::Fire);
        assert!(!reports[0].truncated);
        let task = runtime.task("job").expect("task");
        assert_eq!(task.fire_count, 1, "补跑了一堆");
        assert_eq!(task.missed_count, 2);
    }

    #[test]
    fn a_backwards_clock_neither_fires_nor_moves_the_baseline() {
        let mut runtime = Runtime::new(0, vec![hourly_task("job", 0)]);
        runtime.advance_to(2 * HOUR);
        let baseline = runtime.last_tick_ms();
        let reports = runtime.advance_to(HOUR);
        assert!(reports.is_empty(), "时钟回拨触发了：{reports:?}");
        assert_eq!(runtime.last_tick_ms(), baseline, "基线被往回挪了");
        assert_eq!(runtime.task("job").expect("task").fire_count, 1);
    }

    #[test]
    fn a_paused_task_is_not_charged_for_beats_it_never_ran() {
        // 暂停是人停的，不等于「丢了运行」；恢复后从当前时刻继续。
        let mut task = hourly_task("job", 0);
        task.pause();
        let mut runtime = Runtime::new(0, vec![task]);
        let reports = runtime.advance_to(5 * HOUR);
        assert!(reports.is_empty(), "暂停中仍然报了：{reports:?}");
        assert_eq!(
            runtime.task("job").expect("task").missed_count,
            0,
            "暂停期间被记账了"
        );
        runtime.task_mut("job").expect("task").resume();
        let reports = runtime.advance_to(6 * HOUR);
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].action, TriggerAction::Fire);
    }

    #[test]
    fn a_cancelled_task_stays_silent() {
        let mut task = hourly_task("job", 0);
        task.cancel();
        let mut runtime = Runtime::new(0, vec![task]);
        assert!(runtime.advance_to(10 * HOUR).is_empty());
        assert_eq!(
            runtime.task("job").expect("task").state,
            ScheduleState::Cancelled
        );
    }

    #[test]
    fn a_once_task_fires_once_and_then_stops() {
        let task = ScheduledTask::new(
            "once",
            ScheduleSpec::Once {
                target_ms: 2 * HOUR,
            },
            OverlapPolicy::Skip,
        );
        let mut runtime = Runtime::new(0, vec![task]);
        let reports = runtime.advance_to(3 * HOUR);
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].due, 1);
        assert_eq!(reports[0].missed_by_gap, 0);
        assert_eq!(
            runtime.task("once").expect("task").state,
            ScheduleState::Finished
        );
        assert!(
            runtime.advance_to(4 * HOUR).is_empty(),
            "一次性任务又触发了"
        );
    }

    #[test]
    fn a_gap_longer_than_the_cap_is_reported_as_truncated() {
        // 截断时 missed 只是下限，报告必须说出来，不能拿它假装精确。
        let mut runtime = Runtime::with_cap(0, 3, vec![hourly_task("job", 0)]);
        let reports = runtime.advance_to(10 * HOUR);
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].due, 3);
        assert!(reports[0].truncated, "截断没有标记");
        assert_eq!(reports[0].action, TriggerAction::Fire);
    }

    fn january_time(day: i32, hour: u8, minute: u8) -> i64 {
        match localclock::local_wall_time_to_utc(2026, day - 1, hour, minute) {
            LocalTimeResolution::Unique(at) => at,
            LocalTimeResolution::Nonexistent => panic!("January fixture should exist"),
        }
    }

    #[test]
    fn due_windows_are_left_open_and_right_closed() {
        let spec = ScheduleSpec::Daily {
            hour: 12,
            minute: 0,
        };
        let from = january_time(12, 12, 0);
        let to = january_time(13, 12, 0);
        let (due, _) = due_occurrences(&spec, from, to, MAX_DUE_OCCURRENCES);
        assert_eq!(due, vec![to]);
    }

    #[test]
    fn daily_occurrences_land_on_the_requested_clock_time() {
        let spec = ScheduleSpec::Daily {
            hour: 9,
            minute: 30,
        };
        let from = january_time(12, 12, 0);
        let to = january_time(15, 12, 0);
        let (due, _) = due_occurrences(&spec, from, to, MAX_DUE_OCCURRENCES);
        assert_eq!(
            due,
            [
                january_time(13, 9, 30),
                january_time(14, 9, 30),
                january_time(15, 9, 30)
            ]
        );
    }

    #[test]
    fn weekly_occurrences_are_on_the_requested_local_weekday() {
        let spec = ScheduleSpec::Weekly {
            weekday: 1,
            hour: 9,
            minute: 0,
        };
        let from = january_time(12, 12, 0);
        let to = january_time(27, 12, 0);
        let (due, _) = due_occurrences(&spec, from, to, MAX_DUE_OCCURRENCES);
        assert_eq!(due, [january_time(19, 9, 0), january_time(26, 9, 0)]);
    }

    #[test]
    fn an_out_of_range_spec_produces_nothing_instead_of_panicking() {
        for spec in [
            ScheduleSpec::Hourly { minute: 60 },
            ScheduleSpec::Daily {
                hour: 24,
                minute: 0,
            },
            ScheduleSpec::Weekly {
                weekday: 0,
                hour: 9,
                minute: 0,
            },
        ] {
            let (due, truncated) = due_occurrences(&spec, 0, 10 * DAY, MAX_DUE_OCCURRENCES);
            assert!(due.is_empty(), "越界规格产出了到点时刻：{due:?}");
            assert!(!truncated);
        }
    }

    #[cfg(unix)]
    fn verify_in_timezones(test_name: &str, zones: &[&str]) -> Option<String> {
        const CHILD: &str = "AGENTISLAND_DST_TEST_CHILD";
        if let Ok(zone) = std::env::var(CHILD) {
            assert!(zones.contains(&zone.as_str()));
            return Some(zone);
        }
        for zone in zones {
            // The child loads libc's time zone without affecting concurrent tests.
            let result =
                std::process::Command::new(std::env::current_exe().expect("test executable"))
                    .args(["--exact", test_name, "--nocapture"])
                    .env(CHILD, zone)
                    .env("TZ", zone)
                    .output()
                    .expect("run isolated timezone fixture");
            assert!(
                result.status.success(),
                "{zone}: {}\n{}",
                String::from_utf8_lossy(&result.stdout),
                String::from_utf8_lossy(&result.stderr)
            );
            assert!(String::from_utf8_lossy(&result.stdout).contains("1 passed"));
        }
        None
    }

    #[cfg(unix)]
    #[test]
    fn wall_clock_schedules_agree_across_dst_transitions() {
        if verify_in_timezones(
            "task_schedule_runtime::runtime_tests::wall_clock_schedules_agree_across_dst_transitions",
            &["America/New_York"],
        ).is_none() {
            return;
        }

        use crate::task_service::ScheduleService;
        const BEFORE_SPRING: i64 = 1_772_866_800_000;
        const SPRING_LAST: i64 = 1_772_868_600_000;
        const SPRING_DAY: i64 = 1_772_971_200_000;
        const SPRING_NEXT: i64 = 1_773_037_800_000;
        const SPRING_NEXT_SUNDAY: i64 = 1_773_556_200_000;
        const BEFORE_FALL: i64 = 1_793_505_600_000;
        const FALL_FIRST: i64 = 1_793_511_000_000;
        const FALL_SECOND: i64 = 1_793_514_600_000;
        const FALL_NEXT: i64 = 1_793_601_000_000;

        let before = crate::localclock::local_time(BEFORE_SPRING).expect("New York local time");
        assert_eq!((before.tm_hour, before.tm_min), (2, 0));
        let root = std::env::temp_dir().join(format!("ai-dst-{}", uuid::Uuid::new_v4()));
        std::fs::create_dir(&root).expect("create isolated schedule fixture");
        let store = root.join("schedules.json");
        let mut service = ScheduleService::open(&store, BEFORE_SPRING).expect("open store");
        service
            .add(
                "daily",
                ScheduleSpec::Daily {
                    hour: 2,
                    minute: 30,
                },
                OverlapPolicy::Skip,
            )
            .expect("add daily");
        service
            .add(
                "weekly",
                ScheduleSpec::Weekly {
                    weekday: 7,
                    hour: 2,
                    minute: 30,
                },
                OverlapPolicy::Skip,
            )
            .expect("add weekly");
        assert_eq!(service.next_wake_ms(BEFORE_SPRING), SPRING_LAST);
        assert_eq!(
            service.snapshot(BEFORE_SPRING)[0].next_occurrence_ms,
            Some(SPRING_LAST)
        );
        assert_eq!(
            service.snapshot(BEFORE_SPRING)[1].next_occurrence_ms,
            Some(SPRING_NEXT_SUNDAY)
        );
        let spring = service.tick(SPRING_DAY).expect("advance past spring gap");
        assert_eq!(spring.len(), 1);
        assert_eq!(
            (
                spring[0].id.as_str(),
                spring[0].due,
                spring[0].missed_by_gap
            ),
            ("daily", 1, 0)
        );
        assert_eq!(service.next_wake_ms(SPRING_DAY), SPRING_NEXT);
        assert_eq!(
            service.snapshot(SPRING_DAY)[0].next_occurrence_ms,
            Some(SPRING_NEXT)
        );

        let spec = ScheduleSpec::Daily {
            hour: 1,
            minute: 30,
        };
        let fall = ScheduledTask::new("fall", spec.clone(), OverlapPolicy::Skip);
        let mut driver =
            crate::task_scheduler_driver::SchedulerDriver::new(BEFORE_FALL, vec![fall]);
        assert_eq!(driver.next_wake_ms(BEFORE_FALL), FALL_FIRST);
        assert_eq!(driver.advance_to(FALL_FIRST)[0].action, TriggerAction::Fire);
        assert!(driver.advance_to(FALL_SECOND).is_empty());
        assert_eq!(driver.next_wake_ms(FALL_FIRST), FALL_NEXT);
        assert_eq!(
            due_occurrences(&spec, BEFORE_FALL, FALL_SECOND, 1),
            (vec![FALL_FIRST], false)
        );
        std::fs::remove_dir_all(root).expect("remove isolated schedule fixture");
    }

    #[cfg(unix)]
    #[test]
    fn hourly_wall_clock_handles_fractional_offsets_and_dst() {
        let Some(zone) = verify_in_timezones(
            "task_schedule_runtime::runtime_tests::hourly_wall_clock_handles_fractional_offsets_and_dst",
            &["Asia/Kathmandu", "Australia/Adelaide", "America/New_York", "Australia/Lord_Howe"],
        ) else {
            return;
        };
        let (minute, start, first, second, skipped) = match zone.as_str() {
            "Asia/Kathmandu" => (
                10,
                1_768_198_500_000,
                1_768_199_100_000,
                1_768_202_700_000,
                None,
            ),
            "Australia/Adelaide" => (
                10,
                1_768_181_400_000,
                1_768_182_000_000,
                1_768_185_600_000,
                None,
            ),
            "America/New_York" => (
                30,
                1_793_507_400_000,
                1_793_511_000_000,
                1_793_518_200_000,
                Some(1_793_514_600_000),
            ),
            "Australia/Lord_Howe" => (
                15,
                1_791_035_100_000,
                1_791_038_700_000,
                1_791_044_100_000,
                None,
            ),
            _ => unreachable!("unknown timezone fixture"),
        };
        let spec = ScheduleSpec::Hourly { minute };
        let task = ScheduledTask::new("hourly", spec.clone(), OverlapPolicy::Queue);
        let mut driver = crate::task_scheduler_driver::SchedulerDriver::new(start, vec![task]);
        assert_eq!(driver.next_wake_ms(start), first);
        assert_eq!(driver.next_wake_ms(first), second);
        assert_eq!(driver.advance_to(first)[0].action, TriggerAction::Fire);
        if let Some(repeated) = skipped {
            assert!(driver.advance_to(repeated).is_empty());
            assert_eq!(driver.next_wake_ms(repeated), second);
        }
        assert_eq!(
            driver.advance_to(second)[0].action,
            TriggerAction::QueueOverlap
        );
        assert_eq!(
            due_occurrences(&spec, start, second, 2),
            (vec![first, second], false)
        );
        assert_eq!(
            due_occurrences(&spec, start, second, 1),
            (vec![first], true)
        );
    }

    #[test]
    fn reports_are_ordered_by_id_so_two_runs_compare() {
        let tasks = vec![hourly_task("zeta", 0), hourly_task("alpha", 0)];
        let mut runtime = Runtime::new(0, tasks);
        let reports = runtime.advance_to(HOUR);
        let ids: Vec<&str> = reports.iter().map(|report| report.id.as_str()).collect();
        assert_eq!(ids, vec!["alpha", "zeta"]);
    }
}
