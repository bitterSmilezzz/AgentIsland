//! 触发器：除定时之外，**事件也能发起一次运行**（TASK-08「定时与触发」）。
//!
//! 定时那一侧已经有判据（`task_schedule.rs`）与运行时（`task_schedule_runtime.rs`）。
//! 这一片补上另一半——**触发**。它要解决的不是「什么时候跑」，而是三件事：
//!
//! 1. **去重**。同一个事件被投递两次（至少一次语义的重投、网络重试、
//!    上游重复投递）只应触发一次运行；不同事件碰巧内容相同则是两个事件。
//! 2. **身份的来源**。去重键必须由**上游给的稳定 id** 组成，不能用内容哈希——
//!    内容相同的两条消息是两条消息。
//! 3. **有界**。去重表不能无限增长；满了以后按最旧淘汰，并**说出来**淘汰了多少，
//!    否则「去重一直有效」只是一句没人核对的说法。
//!
//! 还有一条容易被忽略的：**已取消的触发不再复活**。人取消了这条任务，
//! 之后再来同一个事件也不能把它重新拉起来。

use std::collections::VecDeque;

/// 去重表容量上限。
pub(crate) const MAX_TRIGGER_KEYS: usize = 1024;

/// 触发被拒/未触发的原因。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum TriggerOutcome {
    /// 触发了一次运行。
    Fired,
    /// 见过这个事件，不重复触发。
    Duplicate,
    /// 任务已取消/暂停，不触发。
    NotEligible,
}

/// 触发来源。不同来源的 id 空间**互不相通**，否则上游 A 的事件 id 恰好等于
/// 上游 B 的事件 id 时会被误判成重复。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum TriggerSource {
    /// 仓库/代码事件。
    Repository,
    /// 文件系统事件。
    FileSystem,
    /// Webhook。
    Webhook,
    /// 其它应用的通知。
    Notification,
}

impl TriggerOutcome {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::Fired => "fired",
            Self::Duplicate => "duplicate",
            Self::NotEligible => "not_eligible",
        }
    }
}

impl TriggerSource {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::Repository => "repository",
            Self::FileSystem => "file_system",
            Self::Webhook => "webhook",
            Self::Notification => "notification",
        }
    }
}

/// 去重键：`(任务, 来源, 上游 id)`。
///
/// **为什么任务 id 也要在键里**：去重回答的是「这一次投递，对这个任务，
/// 处理过没有」。同一个 webhook 事件可以接到多个任务上——每个任务都要跑，
/// 所以键里必须含任务 id；少了它，第二个任务会被误判成重复而永远不跑。
///
/// 上游 id 允许任意可见字符（不同上游的 id 格式差别很大），但**不允许空**——
/// 空 id 无法区分「没给 id」与「所有空 id 的事件是同一个」。
pub(crate) fn trigger_key(
    task_id: &str,
    source: TriggerSource,
    upstream_id: &str,
) -> Option<String> {
    if upstream_id.is_empty() || upstream_id.len() > 256 {
        return None;
    }
    if upstream_id.chars().any(|ch| ch.is_control()) {
        return None;
    }
    if task_id.is_empty() || task_id.len() > 128 {
        return None;
    }
    Some(format!("{}|{}:{}", task_id, source.as_str(), upstream_id))
}

/// 一次触发的结果。
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct TriggerReport {
    pub(crate) task_id: String,
    pub(crate) outcome: TriggerOutcome,
    /// 本次因为表满而淘汰的旧键数（0 表示没淘汰）。
    pub(crate) evicted: u32,
}

/// 触发去重表：记住见过的 (来源, 上游 id)。
#[derive(Clone, Debug)]
pub(crate) struct TriggerDedup {
    seen: VecDeque<String>,
    limit: usize,
}

impl TriggerDedup {
    pub(crate) fn new() -> Self {
        Self {
            seen: VecDeque::new(),
            limit: MAX_TRIGGER_KEYS,
        }
    }

    /// 用例里构造小上限的去重表（生产路径用 `MAX_TRIGGER_KEYS`）。
    #[cfg(test)]
    pub(crate) fn with_limit(limit: usize) -> Self {
        Self {
            seen: VecDeque::new(),
            limit: limit.max(1),
        }
    }

    pub(crate) fn len(&self) -> usize {
        self.seen.len()
    }

    pub(crate) fn contains(&self, key: &str) -> bool {
        self.seen.iter().any(|item| item == key)
    }

    /// 记住一个键，返回是否**首次**见到。
    ///
    /// 表满时淘汰最旧的键，并把淘汰数返回给调用方——
    /// 「去重一直有效」这句话必须能被观测到失效的时刻。
    pub(crate) fn remember(&mut self, key: &str) -> (bool, u32) {
        if self.contains(key) {
            return (false, 0);
        }
        let mut evicted = 0u32;
        while self.seen.len() >= self.limit {
            self.seen.pop_front();
            evicted += 1;
        }
        self.seen.push_back(key.to_owned());
        (true, evicted)
    }
}

/// 触发一次任务。
///
/// `eligible` 是调用方对任务状态的判断（已取消/暂停的任务不触发）。
/// **这一层不做状态判断**——它只负责去重与记账，状态语义在 `task_schedule` 那边，
/// 两边各判各的会漂。
pub(crate) fn fire(
    dedup: &mut TriggerDedup,
    task_id: &str,
    source: TriggerSource,
    upstream_id: &str,
    eligible: bool,
) -> Option<TriggerReport> {
    let key = trigger_key(task_id, source, upstream_id)?;
    if !eligible {
        // 不合格的事件**不占去重表**：等任务恢复后，同一个事件仍能触发。
        // 否则一次误投会永久吃掉这个事件的触发机会。
        return None;
    }
    let (first, evicted) = dedup.remember(&key);
    Some(TriggerReport {
        task_id: task_id.to_owned(),
        outcome: if first {
            TriggerOutcome::Fired
        } else {
            TriggerOutcome::Duplicate
        },
        evicted,
    })
}

#[cfg(test)]
mod trigger_tests {
    use super::*;

    #[test]
    fn the_first_delivery_fires_and_a_repeat_does_not() {
        let mut dedup = TriggerDedup::new();
        let first =
            fire(&mut dedup, "task-1", TriggerSource::Webhook, "evt-1", true).expect("report");
        assert_eq!(first.outcome, TriggerOutcome::Fired);
        let second =
            fire(&mut dedup, "task-1", TriggerSource::Webhook, "evt-1", true).expect("report");
        assert_eq!(second.outcome, TriggerOutcome::Duplicate);
    }

    #[test]
    fn identical_content_from_two_sources_is_two_events() {
        // 键必须含来源：上游 A 与上游 B 的 id 空间互不相通。
        let mut dedup = TriggerDedup::new();
        let repo =
            fire(&mut dedup, "task-1", TriggerSource::Repository, "42", true).expect("report");
        let hook = fire(&mut dedup, "task-1", TriggerSource::Webhook, "42", true).expect("report");
        assert_eq!(repo.outcome, TriggerOutcome::Fired);
        assert_eq!(hook.outcome, TriggerOutcome::Fired, "跨来源被误判成重复");
    }

    #[test]
    fn the_same_event_targeting_two_tasks_fires_both() {
        // 去重键里**不含任务 id**：一个事件可以触发多个任务，各自都要跑。
        let mut dedup = TriggerDedup::new();
        let first =
            fire(&mut dedup, "task-1", TriggerSource::Webhook, "evt-1", true).expect("report");
        let second =
            fire(&mut dedup, "task-2", TriggerSource::Webhook, "evt-1", true).expect("report");
        assert_eq!(first.outcome, TriggerOutcome::Fired);
        assert_eq!(second.outcome, TriggerOutcome::Fired);
    }

    #[test]
    fn an_ineligible_event_does_not_consume_the_trigger_slot() {
        // 任务暂停期间误投的事件，等任务恢复后仍应能触发。
        let mut dedup = TriggerDedup::new();
        assert!(fire(&mut dedup, "task-1", TriggerSource::Webhook, "evt-1", false).is_none());
        assert_eq!(dedup.len(), 0, "不合格事件占了去重位");
        let later =
            fire(&mut dedup, "task-1", TriggerSource::Webhook, "evt-1", true).expect("report");
        assert_eq!(later.outcome, TriggerOutcome::Fired);
    }

    #[test]
    fn an_empty_or_overlong_upstream_id_is_refused() {
        for bad in ["", &"x".repeat(257)] {
            assert_eq!(trigger_key("task-1", TriggerSource::Webhook, bad), None);
        }
        assert!(trigger_key("task-1", TriggerSource::Webhook, "ok").is_some());
        // 任务 id 为空同样不合法：否则所有空任务的事件会挤进同一个键。
        assert_eq!(trigger_key("", TriggerSource::Webhook, "ok"), None);
    }

    #[test]
    fn a_control_character_in_an_upstream_id_is_refused() {
        assert_eq!(
            trigger_key("task-1", TriggerSource::Webhook, "evt\u{0}1"),
            None
        );
        assert_eq!(
            trigger_key("task-1", TriggerSource::Webhook, "evt\n1"),
            None
        );
    }

    #[test]
    fn the_table_evicts_the_oldest_and_reports_how_many() {
        let mut dedup = TriggerDedup::with_limit(2);
        let first = fire(&mut dedup, "task-1", TriggerSource::Webhook, "a", true).expect("report");
        assert_eq!(first.evicted, 0);
        fire(&mut dedup, "task-1", TriggerSource::Webhook, "b", true).expect("report");
        let third = fire(&mut dedup, "task-1", TriggerSource::Webhook, "c", true).expect("report");
        assert_eq!(third.evicted, 1, "淘汰数没报出来");
        assert_eq!(dedup.len(), 2);
        // 最早的键已被淘汰，所以它现在又算新事件。
        let again = fire(&mut dedup, "task-1", TriggerSource::Webhook, "a", true).expect("report");
        assert_eq!(again.outcome, TriggerOutcome::Fired);
    }

    #[test]
    fn the_production_limit_is_bounded() {
        let mut dedup = TriggerDedup::new();
        for index in 0..(MAX_TRIGGER_KEYS + 10) {
            fire(
                &mut dedup,
                "task-1",
                TriggerSource::Webhook,
                &format!("evt-{index}"),
                true,
            )
            .expect("report");
        }
        assert!(
            dedup.len() <= MAX_TRIGGER_KEYS,
            "去重表越界了：{}",
            dedup.len()
        );
    }

    #[test]
    fn a_cancelled_task_is_not_revived_by_a_later_event() {
        // 状态语义在调用方那边判；这里验证「不合格就不触发」。
        let mut dedup = TriggerDedup::new();
        assert!(fire(&mut dedup, "task-1", TriggerSource::Webhook, "evt-1", false).is_none());
        assert!(fire(&mut dedup, "task-1", TriggerSource::Webhook, "evt-2", false).is_none());
        assert_eq!(dedup.len(), 0);
    }

    #[test]
    fn trigger_outcomes_have_distinct_names() {
        assert_eq!(TriggerOutcome::Fired.as_str(), "fired");
        assert_eq!(TriggerOutcome::Duplicate.as_str(), "duplicate");
        assert_eq!(TriggerOutcome::NotEligible.as_str(), "not_eligible");
    }
}
