//! 定时器运行器：让 `tick` 真的被**定时调用**（TASK-08 剩下的主体）。
//!
//! 在此之前调度能力只到「能被调用」：判据、运行时、驱动、存储、服务、界面都有了，
//! 但**没有任何东西在按点调用 `tick`**——所以任务表里的任务一条也不会真的触发。
//! 这一片补的就是那个调用者。
//!
//! 三条口径：
//!
//! 1. **按下一拍睡，不空转**。睡多久由 `next_wake_ms` 决定；没有任务时是闲置兜底间隔。
//! 2. 到点后调用执行器。未配置时记录触发结果，释放运行标记。
//! 3. **时钟与等待可注入**。核心 `step` 不读系统时间、不真睡，用例用虚拟时钟跑完整循环。

use std::path::{Path, PathBuf};

use crate::schedule_executor::{follow_up, ExecutionOutcome, Executor};
use crate::task_schedule::TriggerAction;
use crate::task_service::{RunRecovery, ScheduleService};
use crate::task_store;

/// 常驻等待的上限。它决定「本地日历变化多久后被发现」，也决定闲置时多久
/// 读一次任务表——两者共用同一个数字，所以这里写死为 15 分钟，而不是随手取整。
///
/// 每小时多读 4 次任务表是廉价的；而一次睡到下周之后才发现时区换了，
/// 代价是任务在错误的本地时刻触发。
pub(crate) const CALENDAR_RECHECK_MS: i64 = 15 * 60_000;
/// 一次「到点」的处置结果。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct FiredTick {
    pub id: String,
    /// 这段空隙里共有几拍到点。
    pub due: usize,
    /// 其中因空隙而错过的拍数。
    pub missed_by_gap: u64,
    /// 判据给的动作（`Fire` / `SkipOverlap` / …）。
    pub action: TriggerAction,
    /// 本轮调用执行器的次数，包含状态机安排的后续调用。
    pub attempts: usize,
    /// 执行器最后一次调用的结果。没有发起调用时为空。
    pub outcome: Option<ExecutionOutcome>,
}

pub(crate) enum ScheduleEvent<'a> {
    Recovered(RunRecovery),
    Tick(&'a [FiredTick]),
    Error(&'a str),
}

/// 运行器持有独占权，直到循环结束或运行器销毁。
pub(crate) struct ScheduleRunner {
    store: PathBuf,
    owner: Option<std::fs::File>,
}

impl ScheduleRunner {
    pub(crate) fn new(store: &Path) -> Self {
        Self {
            store: store.to_path_buf(),
            owner: None,
        }
    }

    pub(crate) fn store(&self) -> &Path {
        &self.store
    }

    fn prepare(&mut self, now_ms: i64) -> Result<RunRecovery, String> {
        if self.owner.is_some() {
            return Ok(RunRecovery::default());
        }
        let owner = task_store::lock_for_runner(&self.store).map_err(|error| error.to_string())?;
        let recovery =
            ScheduleService::with_write(&self.store, now_ms, ScheduleService::recover_interrupted)
                .map_err(|error| error.to_string())?;
        self.owner = Some(owner);
        Ok(recovery)
    }

    #[cfg(test)]
    fn step(&mut self, now_ms: i64, executor: &mut dyn Executor) -> Result<Vec<FiredTick>, String> {
        self.prepare(now_ms)?;
        self.advance(now_ms, executor)
    }

    /// 推进到 `now_ms`，并处理状态机安排的执行与重试。
    fn advance(
        &mut self,
        now_ms: i64,
        executor: &mut dyn Executor,
    ) -> Result<Vec<FiredTick>, String> {
        let due = ScheduleService::with_write(&self.store, now_ms, |service| {
            let reports = service.tick(now_ms)?;
            Ok(reports
                .into_iter()
                .map(|report| {
                    // 替换拍不是「记一笔就算了」：被替换的是上一轮，这一轮要真的跑。
                    let run = if matches!(
                        report.action,
                        TriggerAction::Fire | TriggerAction::ReplaceRunning
                    ) {
                        service.active_run(&report.id).map(|(id, _)| id)
                    } else {
                        None
                    };
                    (report, run)
                })
                .collect::<Vec<_>>())
        })
        .map_err(|error| error.to_string())?;

        let mut fired = Vec::with_capacity(due.len());
        for (report, mut run_id) in due {
            let mut attempts = 0;
            let mut outcome = None;
            while let Some(current_id) = run_id {
                let service = ScheduleService::open(&self.store, now_ms)
                    .map_err(|error| error.to_string())?;
                // 前一条执行期间，界面可能已删除这条排期或重建了同名任务。
                let Some((_, spec)) = service
                    .active_run(&report.id)
                    .filter(|(id, _)| *id == current_id)
                else {
                    break;
                };
                let decided = executor.execute(&report.id, &format!("{spec:?}"));
                attempts += 1;
                run_id = ScheduleService::with_write(&self.store, now_ms, |service| {
                    service.settle_run(&report.id, current_id, follow_up(&decided))
                })
                .map_err(|error| error.to_string())?;
                outcome = Some(decided);
            }
            fired.push(FiredTick {
                id: report.id,
                due: report.due,
                missed_by_gap: report.missed_by_gap,
                action: report.action,
                attempts,
                outcome,
            });
        }
        Ok(fired)
    }

    /// 下一次该醒的时刻（相对 now_ms）。
    ///
    /// 有上限：本地日历会在等待期间变化。时区切换、tzdata 更新、夏令时规则调整
    /// 都会让「每周一 09:00」的**绝对**时刻移动，而一次睡到下周意味着最多七天
    /// 不重新读日历年——用户会在错误的本地时刻被唤醒。到期重算把这段延迟
    /// 压到 CALENDAR_RECHECK_MS 以内。
    ///
    /// 它是**上限**而不是间隔：快到的拍不会被推后。
    pub(crate) fn next_wake_ms(&self, now_ms: i64) -> i64 {
        let wake = match ScheduleService::open(&self.store, now_ms) {
            Ok(service) => service.next_wake_ms(now_ms),
            // 存储读不懂时不要疯狂重试：按闲置间隔（60 秒）退避，
            // 而不是借着日历重算的 15 分钟上限把错误恢复也拖慢 15 倍。
            Err(_) => now_ms.saturating_add(60_000),
        };
        wake.min(now_ms.saturating_add(CALENDAR_RECHECK_MS))
    }
}

/// 同步核心循环：醒来 → 推进 → 睡到下一拍。
///
/// clock / sleeper / should_stop 全部注入，所以用例能跑完整循环而不真等一小时。
pub(crate) fn run_loop(
    runner: &mut ScheduleRunner,
    executor: &mut dyn Executor,
    clock: &dyn Fn() -> i64,
    sleeper: &dyn Fn(i64),
    should_stop: &dyn Fn() -> bool,
    on_event: &dyn Fn(ScheduleEvent<'_>),
) {
    while !should_stop() {
        let now = clock();
        let result = runner.prepare(now).and_then(|recovery| {
            if recovery.changed() {
                on_event(ScheduleEvent::Recovered(recovery));
            }
            runner.advance(now, executor)
        });
        match result {
            Ok(fired) => on_event(ScheduleEvent::Tick(&fired)),
            Err(error) => on_event(ScheduleEvent::Error(&error)),
        }
        if should_stop() {
            break;
        }
        let wake = if runner.owner.is_some() {
            runner.next_wake_ms(now)
        } else {
            now.saturating_add(60_000)
        };
        sleeper(wake.saturating_sub(clock()).max(0));
    }
}
#[cfg(test)]
mod runner_tests {
    use super::*;
    use crate::task_schedule::{OverlapPolicy, ScheduleSpec, ScheduleState, ScheduledTask};
    use std::path::PathBuf;

    const HOUR: i64 = 3_600_000;

    /// 声称成功、但什么都没做——用它证明「执行器说成功」与「真的成功」是同一件事。
    struct AlwaysSucceeds;
    impl Executor for AlwaysSucceeds {
        fn execute(&mut self, _id: &str, _spec: &str) -> ExecutionOutcome {
            ExecutionOutcome::Succeeded
        }
    }

    /// 记录调用次数，证明执行器**真的被调到了**。
    struct Counting {
        calls: usize,
        outcome: ExecutionOutcome,
    }
    impl Counting {
        fn new(outcome: ExecutionOutcome) -> Self {
            Self { calls: 0, outcome }
        }
    }
    impl Executor for Counting {
        fn execute(&mut self, _id: &str, _spec: &str) -> ExecutionOutcome {
            self.calls += 1;
            self.outcome.clone()
        }
    }

    fn fixture(tag: &str) -> PathBuf {
        let dir =
            std::env::temp_dir().join(format!("ai-schedule-runner-{}-{tag}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).expect("fixture dir");
        dir.join("schedules.json")
    }

    fn seed(path: &Path, id: &str, spec: ScheduleSpec) {
        let mut service = ScheduleService::open(path, 0).expect("open");
        service.add(id, spec, OverlapPolicy::Skip).expect("add");
    }

    #[test]
    fn a_step_past_an_occurrence_fires_and_records_completion() {
        let path = fixture("fire");
        seed(&path, "hourly", ScheduleSpec::Hourly { minute: 0 });
        let mut runner = ScheduleRunner::new(&path);
        let fired = runner.step(3 * HOUR, &mut AlwaysSucceeds).expect("step");
        assert_eq!(fired.len(), 1);
        assert_eq!(fired[0].id, "hourly");
        assert_eq!(fired[0].due, 3);
        assert_eq!(fired[0].missed_by_gap, 2);
        assert_eq!(fired[0].action, TriggerAction::Fire);
        // 成功结算后，下一次仍会照常触发。
        let again = runner.step(4 * HOUR, &mut AlwaysSucceeds).expect("step");
        // 只看 len 抓不住「没收尾」：重叠跳过同样会产生一条报告。
        // 必须看动作类型——`Fire` 才是真的又跑了一轮。
        assert_eq!(again.len(), 1);
        assert_eq!(
            again[0].action,
            TriggerAction::Fire,
            "上一轮没被收尾，第二拍被重叠策略跳过了"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn execution_allows_edits_and_skips_a_removed_pending_run() {
        use std::sync::mpsc;
        use std::time::Duration;

        // 暂停在到点状态已落盘、执行结果尚未结算的位置。
        struct HeldExecutor {
            entered: mpsc::Sender<()>,
            release: mpsc::Receiver<()>,
        }
        impl Executor for HeldExecutor {
            fn execute(&mut self, _id: &str, _spec: &str) -> ExecutionOutcome {
                self.entered.send(()).expect("signal executor entry");
                self.release
                    .recv_timeout(Duration::from_secs(10))
                    .expect("release executor");
                ExecutionOutcome::Succeeded
            }
        }

        let path = fixture("concurrent-add");
        seed(&path, "hourly", ScheduleSpec::Hourly { minute: 0 });
        seed(&path, "obsolete", ScheduleSpec::Hourly { minute: 0 });
        let (entered, running) = mpsc::channel();
        let (release, wait) = mpsc::channel();
        let (writing, ready) = mpsc::channel();
        let (written, result) = mpsc::channel();
        std::thread::scope(|scope| {
            let timer = scope.spawn(|| {
                ScheduleRunner::new(&path).step(
                    HOUR,
                    &mut HeldExecutor {
                        entered,
                        release: wait,
                    },
                )
            });
            running
                .recv_timeout(Duration::from_secs(3))
                .expect("executor entered");
            let mut contender = ScheduleRunner::new(&path);
            let competing_step = contender.step(HOUR, &mut AlwaysSucceeds);
            let writer = scope.spawn(|| {
                writing.send(()).expect("signal writer entry");
                let added = crate::schedule_actions::add(
                    &path,
                    HOUR,
                    "added",
                    &serde_json::json!({"kind": "hourly", "minute": 30}),
                    None,
                );
                let edited =
                    added.and_then(|()| crate::schedule_actions::remove(&path, HOUR, "obsolete"));
                written.send(edited).expect("signal write result");
            });
            ready
                .recv_timeout(Duration::from_secs(3))
                .expect("writer entered");
            let early_result = result.recv_timeout(Duration::from_secs(3));
            release.send(()).expect("release timer");
            let reports = timer.join().expect("timer thread").expect("tick");
            writer.join().expect("writer thread");
            assert!(
                competing_step.is_err(),
                "a second runner could access the live store"
            );
            early_result
                .expect("writer should finish while the executor is still running")
                .expect("concurrent add");
            assert_eq!(reports[0].outcome, Some(ExecutionOutcome::Succeeded));
            assert_eq!(reports[1].id, "obsolete");
            assert_eq!(reports[1].attempts, 0, "removed task reached the executor");
        });
        let tasks = task_store::load(&path).expect("load both changes");
        assert!(
            tasks.iter().any(|task| task.id == "added"),
            "timer overwrote the added task"
        );
        let hourly = tasks
            .iter()
            .find(|task| task.id == "hourly")
            .expect("timer task");
        assert!(!hourly.is_running);
        assert_eq!(hourly.fire_count, 1);
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_restarted_runner_releases_interrupted_runs_without_replaying_them() {
        let path = fixture("interrupted-runs");
        let hourly = ScheduleSpec::Hourly { minute: 0 };
        ScheduleService::with_write(&path, 0, |service| {
            service.add("hourly", hourly.clone(), OverlapPolicy::Queue)?;
            service.add(
                "once",
                ScheduleSpec::Once { target_ms: HOUR },
                OverlapPolicy::Skip,
            )?;
            service.tick(HOUR)?;
            let reports = service.tick(2 * HOUR)?;
            assert_eq!(reports[0].action, TriggerAction::QueueOverlap);
            Ok(())
        })
        .expect("persist interrupted work");

        let mut runner = ScheduleRunner::new(&path);
        let mut executor = Counting::new(ExecutionOutcome::Succeeded);
        let recovered = std::cell::Cell::new(None);
        let ticked = std::cell::Cell::new(false);
        run_loop(
            &mut runner,
            &mut executor,
            &|| 2 * HOUR,
            &|_| {},
            &|| ticked.get(),
            &|event| match event {
                ScheduleEvent::Recovered(report) => {
                    recovered.set(Some((report.interrupted, report.discarded_queued)));
                }
                ScheduleEvent::Tick(reports) => {
                    assert!(
                        reports.is_empty(),
                        "scheduled work replayed at the old cursor"
                    );
                    ticked.set(true);
                }
                ScheduleEvent::Error(error) => panic!("unexpected recovery error: {error}"),
            },
        );
        assert_eq!(recovered.get(), Some((2, 1)));
        assert_eq!(executor.calls, 0);
        let service = ScheduleService::open(&path, 2 * HOUR).expect("read recovered state");
        let recurring = &service.tasks()[0];
        assert!(!recurring.is_running, "interrupted run was left active");
        assert!(recurring.run_id.is_none());
        assert_eq!(recurring.fire_count, 1);
        assert_eq!(recurring.queued_overlaps, 0);
        assert_eq!(recurring.missed_count, 1);
        let once = &service.tasks()[1];
        assert!(!once.is_running);
        assert_eq!(once.state, ScheduleState::Finished);
        assert_eq!(once.missed_count, 0);

        let reports = runner.step(3 * HOUR, &mut executor).expect("next tick");
        assert_eq!(reports[0].action, TriggerAction::Fire);
        assert_eq!(executor.calls, 1);
        drop(runner);
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn the_executor_is_actually_invoked_on_a_fire() {
        // 证明执行器**真的被调到了**，而不是被绕过、直接 finish_run。
        let path = fixture("executor-called");
        seed(&path, "hourly", ScheduleSpec::Hourly { minute: 0 });
        let mut runner = ScheduleRunner::new(&path);
        let mut executor = Counting::new(ExecutionOutcome::Succeeded);
        let fired = runner.step(3 * HOUR, &mut executor).expect("step");
        assert_eq!(executor.calls, 1, "执行器没有被调用");
        assert_eq!(fired[0].outcome, Some(ExecutionOutcome::Succeeded));
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_missing_executor_does_not_count_as_success_or_failure() {
        // 默认执行器说「没有执行器」时：不记成功、不记失败、不重试。
        let path = fixture("no-executor");
        seed(&path, "hourly", ScheduleSpec::Hourly { minute: 0 });
        let mut runner = ScheduleRunner::new(&path);
        let mut executor = crate::schedule_executor::NoExecutor;
        let fired = runner.step(3 * HOUR, &mut executor).expect("step");
        assert_eq!(fired[0].outcome, Some(ExecutionOutcome::NotConfigured));
        assert_eq!(fired[0].attempts, 1);
        let reopened = ScheduleService::open(&path, 3 * HOUR).expect("open");
        let task = &reopened.tasks()[0];
        assert_eq!(task.fire_count, 1, "触发计数应当记一次（它确实到点了）");
        assert!(!task.is_running, "放弃后不该还留在「在跑」状态");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn the_runner_retries_once_then_releases_a_failed_task_for_the_next_tick() {
        let path = fixture("executor-fail");
        seed(&path, "hourly", ScheduleSpec::Hourly { minute: 0 });
        let mut runner = ScheduleRunner::new(&path);
        let mut executor = Counting::new(ExecutionOutcome::Failed("boom".into()));
        let fired = runner.step(3 * HOUR, &mut executor).expect("step");
        assert_eq!(executor.calls, 2, "首次失败后必须实际再调用一次");
        assert_eq!(fired[0].attempts, 2);
        assert_eq!(
            fired[0].outcome,
            Some(ExecutionOutcome::Failed("boom".into()))
        );
        let reopened = ScheduleService::open(&path, 3 * HOUR).expect("open");
        assert!(!reopened.tasks()[0].is_running);
        assert_eq!(reopened.tasks()[0].fire_count, 1);
        let next = runner.step(4 * HOUR, &mut executor).expect("next tick");
        assert_eq!(next[0].action, TriggerAction::Fire);
        assert_eq!(executor.calls, 4);
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_replacing_beat_actually_dispatches_the_executor() {
        // 替换策略不是「记一笔就好」：它必须真的把新的一轮交给执行器。
        let path = fixture("replace-dispatch");
        // 让上一轮停在「还在跑」：同步执行器跑完就结算，只有重试待跑这类状态
        // 才会把下一拍推到替换策略上，所以直接把这份状态写进存储。
        let mut running = ScheduledTask::new(
            "job",
            ScheduleSpec::Hourly { minute: 0 },
            OverlapPolicy::Replace,
        );
        running.is_running = true;
        let superseded = uuid::Uuid::new_v4();
        running.run_id = Some(superseded);
        crate::task_store::save_with_tick(&path, &[running], Some(0)).expect("seed running task");
        let mut runner = ScheduleRunner::new(&path);
        let mut executor = Counting::new(ExecutionOutcome::Succeeded);
        // 直接走推进（不经过启动恢复）：恢复会把「还在跑」判成上次进程留下的
        // 中断状态并清掉，而这里要验的是替换策略自己的派发。
        let fired = runner.advance(HOUR, &mut executor).expect("replacing beat");
        assert_eq!(fired[0].action, TriggerAction::ReplaceRunning);
        assert_eq!(executor.calls, 1, "替换拍没有真的调用执行器");
        assert_eq!(fired[0].attempts, 1);
        // 被替换的那次回报必须被丢弃，否则它会把替换后的运行结算掉。
        let service = ScheduleService::open(&path, HOUR).expect("reopen");
        assert!(!service.tasks()[0].is_running);
        assert_ne!(
            service.tasks()[0].run_id,
            Some(superseded),
            "替换后的运行沿用了被替换的身份"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_step_before_the_next_occurrence_fires_nothing() {
        let path = fixture("quiet");
        seed(&path, "hourly", ScheduleSpec::Hourly { minute: 30 });
        let mut runner = ScheduleRunner::new(&path);
        assert!(runner
            .step(60_000, &mut AlwaysSucceeds)
            .expect("step")
            .is_empty());
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_long_wait_rechecks_the_local_calendar_before_it_ends() {
        // 「每周一 09:00」的绝对时刻取决于当时的时区。一次睡到下周意味着
        // 最多七天不重新读日历年——换了时区或 tzdata 更新后，用户会在错误的
        // 本地时刻被唤醒。等待必须有上限，到期重算。
        let path = fixture("calendar-recheck");
        let start = crate::task_schedule_runtime::local_noon_fixture();
        ScheduleService::with_write(&path, start, |service| {
            service.add(
                "weekly",
                ScheduleSpec::Weekly {
                    weekday: 1,
                    hour: 9,
                    minute: 0,
                },
                OverlapPolicy::Skip,
            )
        })
        .expect("seed weekly schedule");
        let mut runner = ScheduleRunner::new(&path);
        // 15 分钟是这个上限的取值，不是任意数字：它把「日历变化多久后被发现」
        // 与「多久读一次任务表」钉在一起。
        assert_eq!(runner.next_wake_ms(start), start + CALENDAR_RECHECK_MS);

        // 它是**上限**而不是间隔：快到的拍必须照原样返回。
        // 两版都栽在「快到的拍」没造对：先用了周任务（本来就远，上限必然生效），
        // 又用了 hourly{minute:1}（距 soon 还有 47 分钟，同样远于上限）。
        // 一次性排期才能精确指定「60 秒后」。
        let soon = start + CALENDAR_RECHECK_MS - 60_000;
        seed(
            &path,
            "soon",
            ScheduleSpec::Once {
                target_ms: soon + 60_000,
            },
        );
        assert_eq!(
            runner.next_wake_ms(soon),
            soon + 60_000,
            "快到的拍被日历重算上限推后了"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_corrupt_store_reports_an_error_instead_of_being_rewritten() {
        let path = fixture("corrupt");
        std::fs::write(&path, b"{ broken").expect("fixture");
        let before = std::fs::read(&path).expect("read");
        let mut runner = ScheduleRunner::new(&path);
        assert!(
            runner.step(3 * HOUR, &mut AlwaysSucceeds).is_err(),
            "坏 store 没有报错"
        );
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            before,
            "坏 store 被重写了"
        );
        // 退避：读不懂时下一次醒来不早于闲置间隔。
        assert_eq!(runner.next_wake_ms(0), 60_000);
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn the_loop_runs_until_asked_to_stop_and_reports_each_tick() {
        let path = fixture("loop");
        let start = crate::task_schedule_runtime::local_noon_fixture();
        ScheduleService::with_write(&path, start, |service| {
            service.add(
                "hourly",
                ScheduleSpec::Hourly { minute: 0 },
                OverlapPolicy::Skip,
            )
        })
        .expect("seed hourly schedule");
        let mut runner = ScheduleRunner::new(&path);
        let clock = std::cell::RefCell::new(start);
        let ticks = std::cell::RefCell::new(Vec::new());
        let clock_fn = || *clock.borrow();
        let sleep_fn = |delay: i64| {
            *clock.borrow_mut() += delay.max(1);
        };
        let stop_fn = || ticks.borrow().len() >= 3;
        let on_tick = |event: ScheduleEvent<'_>| {
            if matches!(event, ScheduleEvent::Tick(fired) if !fired.is_empty()) {
                ticks.borrow_mut().push(clock_fn());
            }
            // 计时器计算剩余等待时应扣除推进和回调已经耗费的时间。
            *clock.borrow_mut() += 125;
        };
        run_loop(
            &mut runner,
            &mut AlwaysSucceeds,
            &clock_fn,
            &sleep_fn,
            &stop_fn,
            &on_tick,
        );
        assert_eq!(
            *ticks.borrow(),
            [start + HOUR, start + 2 * HOUR, start + 3 * HOUR]
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_paused_task_never_fires_in_the_loop() {
        let path = fixture("paused");
        seed(&path, "hourly", ScheduleSpec::Hourly { minute: 0 });
        let mut service = ScheduleService::open(&path, 0).expect("open");
        service.set_paused("hourly", true).expect("pause");
        drop(service);
        let mut runner = ScheduleRunner::new(&path);
        let clock = std::cell::RefCell::new(0i64);
        let clock_fn = || *clock.borrow();
        let sleep_fn = |delay: i64| {
            *clock.borrow_mut() += delay.max(1);
        };
        let rounds = std::cell::RefCell::new(0usize);
        let stop_fn = || {
            let mut slot = rounds.borrow_mut();
            *slot += 1;
            *slot > 3
        };
        let on_tick = |event: ScheduleEvent<'_>| {
            assert!(matches!(event, ScheduleEvent::Tick(fired) if fired.is_empty()));
        };
        run_loop(
            &mut runner,
            &mut AlwaysSucceeds,
            &clock_fn,
            &sleep_fn,
            &stop_fn,
            &on_tick,
        );
        let reopened = ScheduleService::open(&path, 0).expect("open");
        assert_eq!(reopened.tasks()[0].state, ScheduleState::Paused);
        assert_eq!(reopened.tasks()[0].missed_count, 0, "暂停期间被记账了");
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn a_loop_over_a_corrupt_store_reports_errors_and_keeps_the_file() {
        let path = fixture("loop-corrupt");
        std::fs::write(&path, b"{ broken").expect("fixture");
        let before = std::fs::read(&path).expect("read");
        let mut runner = ScheduleRunner::new(&path);
        let clock = std::cell::RefCell::new(0i64);
        let clock_fn = || *clock.borrow();
        let sleep_fn = |delay: i64| {
            *clock.borrow_mut() += delay.max(1);
        };
        let rounds = std::cell::RefCell::new(0usize);
        let stop_fn = || {
            let mut slot = rounds.borrow_mut();
            *slot += 1;
            *slot > 3
        };
        let errors = std::cell::RefCell::new(0usize);
        let on_tick = |event: ScheduleEvent<'_>| {
            if matches!(event, ScheduleEvent::Error(_)) {
                *errors.borrow_mut() += 1;
            }
        };
        run_loop(
            &mut runner,
            &mut AlwaysSucceeds,
            &clock_fn,
            &sleep_fn,
            &stop_fn,
            &on_tick,
        );
        assert!(*errors.borrow() > 0, "坏 store 在循环里没有报错");
        assert_eq!(
            std::fs::read(&path).expect("read back"),
            before,
            "坏 store 被重写了"
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }

    #[test]
    fn the_runner_uses_the_same_store_shape_as_the_service() {
        // 运行器不该自己造一套格式：它写出来的文件必须能被 task_store 读回。
        let path = fixture("shape");
        seed(
            &path,
            "weekly",
            ScheduleSpec::Weekly {
                weekday: 2,
                hour: 8,
                minute: 30,
            },
        );
        let mut runner = ScheduleRunner::new(&path);
        let _ = runner
            .step(8 * 24 * HOUR, &mut AlwaysSucceeds)
            .expect("step");
        let tasks = task_store::load(&path).expect("load");
        assert_eq!(tasks.len(), 1);
        assert_eq!(
            tasks[0].spec,
            ScheduleSpec::Weekly {
                weekday: 2,
                hour: 8,
                minute: 30
            }
        );
        std::fs::remove_dir_all(path.parent().expect("parent")).ok();
    }
}
