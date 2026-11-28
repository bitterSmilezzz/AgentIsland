//! 智能体健康度评估 + 卡死/僵卡的三态判定。
//!
//! CPU 与疑似卡死沿用既有口径；内存由持续观测趋势提供证据。
//! 绝对 RSS 大小只作展示，不作为异常或内存泄漏判据。

use crate::models::AgentSnapshot;
use serde::Serialize;

/// 熔断 / 卡死判定的两个阈值。**全仓只在这一处定义**：
/// Swift 侧在 `Models.swift` 的 `EngineConfig` 里（`runawayCpuThreshold = 70.0`、
/// `runawayDurationThreshold = 300`）；Rust 此前把这两个数写成 `engine.rs` 里的
/// `70.0` 与 `300_000` 字面量，判定与告警各写一遍——改一处就会让「告警会响」与
/// 「健康度说卡死」对不上。
/// 唯一保留的常量：它只是**出厂值**。实际取值来自 `settings.runaway_cpu_threshold`，
/// 引擎在攒 `high_cpu_since` 时用它——所以模块里不该再有第二处硬编码。
pub const RUNAWAY_CPU_THRESHOLD: f64 = 70.0;
pub const RUNAWAY_DURATION_MS: i64 = 300_000;

/// RSS only gates trend analysis; absolute size is not evidence of a fault.
pub const MEMORY_OBSERVATION_FLOOR_BYTES: u64 = 2 * 1024 * 1024 * 1024;

#[derive(Debug, Clone, Copy)]
pub struct MemoryGrowth {
    pub increase_bytes: u64,
    pub elapsed_ms: i64,
}

/// 健康等级。`serde` 出的是给界面做类名/图标用的 ASCII 码，
/// 中文等级在 [`Report::grade_label`] 里（与 Swift `HealthGrade.rawValue` 逐字相同）。
///
/// Swift 的 `HealthGrade.icon` 给的是五个 SF Symbol 名（`checkmark.shield.fill` 等），
/// 网页渲染不了，所以 Rust 侧**刻意不搬**那份映射：要么去猜等义码位（猜错没人发现），
/// 要么留一段永不被调用的代码。界面用分数 + 等级文案表达同一件事。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub enum Grade {
    Healthy,
    Partial,
    Attention,
    Warning,
    Critical,
}

impl Grade {
    /// 与 Swift `HealthGrade.rawValue` 逐字相同
    pub fn label(self) -> &'static str {
        match self {
            Grade::Healthy => "健康",
            Grade::Partial => "观测不全",
            Grade::Attention => "需留意",
            Grade::Warning => "异常",
            Grade::Critical => "危急",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Report {
    pub score: i32,
    pub grade: Grade,
    pub grade_label: String,
    pub summary: String,
    pub issues: Vec<String>,
    pub suggestion: String,
}

impl Report {
    fn make(
        score: i32,
        grade: Grade,
        summary: String,
        issues: Vec<String>,
        suggestion: String,
    ) -> Report {
        Report {
            // Swift 在初始化器里钳制；照搬，免得上游改了扣分表就漏出 0..100
            score: score.clamp(0, 100),
            grade,
            grade_label: grade.label().to_string(),
            summary,
            issues,
            suggestion,
        }
    }

    /// 未运行（待机休眠）时的报告。`evaluate` 的第一条分支就用它，
    /// 测试要造快照时也用它——不必为了填字段去跑一遍评估。
    pub fn not_running() -> Report {
        Report::make(
            100,
            Grade::Healthy,
            "未运行（待机休眠）".into(),
            Vec::new(),
            "智能体未启动或在会话间隙休眠，无系统资源占用".into(),
        )
    }
}

/// 死锁 / 僵卡是**时间性**判定：CPU 连续超阈值达 [`RUNAWAY_DURATION_MS`] 才算数，
/// 而它的前提是这段窗口**确实被观测过**——一次性 CLI 进程活不到 5 分钟，
/// 它的每一拍都凑不出窗口。此时 `false` 的含义是「没测」而不是「没有」，
/// 所以返回 `None`。
///
/// 资格由 `observed_running_since` 给出，**不靠调用方自报**：Swift 侧上一版让调用方传
/// `sustainedObservation`，漏传一处的症状是静默谎报（v0.0.119 的异常扫描就是这个坑）。
/// `runaway_duration_ms` **必须**与告警侧用的是同一个数。
///
/// 这不是洁癖：把持续时长做成可配之后，如果这里仍读模块常量，
/// 用户把时长调成 60 秒就会看到「告警响了、健康度却还说不卡死」——
/// 同一个事实由两处各自判定，且**都不会报错**。该常量已从本函数移除。
/// 连续观测窗口的起点：**首次观测就记在当下**。
///
/// 这一句是「单次采样不得冒充连续观测」的落点。窗口若从进程启动时间、或从 0 起算，
/// 第一拍就已经「观测了很久」，那么一次高 CPU 读数足以直接得出「卡死」结论——
/// 而那一拍我们其实**只看到一个瞬间**。起点必须由本引擎自己给出，不能借外部时间。
pub fn observation_window_start(current: Option<i64>, now_ms: i64) -> i64 {
    current.unwrap_or(now_ms)
}

pub fn is_hung(
    observed_running_since: Option<i64>,
    high_cpu_since: Option<i64>,
    now_ms: i64,
    runaway_duration_ms: i64,
) -> Option<bool> {
    let since = observed_running_since?;
    if now_ms - since < runaway_duration_ms {
        return None;
    }
    Some(
        high_cpu_since
            .map(|high| now_ms - high >= runaway_duration_ms)
            .unwrap_or(false),
    )
}

/// 100 分制纯函数，零副作用（与 Swift 同名函数同口径）。
pub fn evaluate(snapshot: &AgentSnapshot) -> Report {
    evaluate_with_memory_growth(snapshot, None)
}

pub fn evaluate_with_memory_growth(
    snapshot: &AgentSnapshot,
    growth: Option<MemoryGrowth>,
) -> Report {
    if !snapshot.process_running {
        return Report::not_running();
    }

    let mut deduction = 0;
    let mut issues: Vec<String> = Vec::new();

    // 1. 卡死 / 死锁（最严重）。三态里只有 `Some(true)` 扣分：
    //    `None` 是「本轮判不出」——给它扣分等于凭空造一个病症，给它满分又等于宣布清白。
    //    所以扣 0，但在下面作废「健康」（降级为「观测不全」）。
    if snapshot.is_hung == Some(true) {
        deduction += 50;
        issues.push("疑似线程死锁或主循环卡死（长时间高负荷无响应）".into());
    }

    // 2. CPU 激增与死循环倾向。`None` = 本拍没有差分窗口，不扣分、也不许当成「CPU 不高」
    if let Some(cpu) = snapshot.cpu_percent {
        if cpu >= 80.0 {
            deduction += 25;
            issues.push(format!("CPU 持续占用高达 {cpu:.1}%"));
        } else if cpu >= 50.0 {
            deduction += 10;
            issues.push(format!("CPU 负荷较高 ({cpu:.1}%)"));
        }
    }

    // Stable resident memory (including large Electron process trees) is normal.
    // Only the guard's continuously observed growth can affect this dimension.
    if let Some(growth) = growth {
        deduction += 30;
        issues.push(format!(
            "内存连续增长：{} 分钟增加 {}（当前 {}）",
            growth.elapsed_ms / 60_000,
            crate::procmon::memory_text(growth.increase_bytes),
            snapshot.memory_text
        ));
    }

    let score = (100 - deduction).max(0);
    let mut grade = if score >= 85 {
        Grade::Healthy
    } else if score >= 70 {
        Grade::Attention
    } else if score >= 50 {
        Grade::Warning
    } else {
        Grade::Critical
    };

    // 本轮判不出的维度。扣分只针对测到的东西，但「健康」是一条全清结论——
    // 有维度没测就不许宣布全清。只在其余维度都干净时降级：内存/CPU 已经扣分时
    // 那两级正在喊话，换成「观测不全」反而盖掉了真实的严重度。
    let mut unevaluated: Vec<&str> = Vec::new();
    if snapshot.is_hung.is_none() {
        unevaluated.push("死锁/僵卡");
    }
    if snapshot.cpu_percent.is_none() {
        unevaluated.push("CPU 持续负荷");
    }
    if !unevaluated.is_empty() && grade == Grade::Healthy {
        grade = Grade::Partial;
    }
    let unevaluated_text = unevaluated.join(" 与 ");

    let summary = match grade {
        Grade::Healthy => "当前未发现运行异常".to_string(),
        Grade::Partial => format!("已测维度无异常，{unevaluated_text}本轮未评估"),
        Grade::Attention => "资源占用略高".to_string(),
        Grade::Warning => "负载异常，建议关注".to_string(),
        Grade::Critical => "严重异常，需紧急介入".to_string(),
    };

    let suggestion = if snapshot.is_hung == Some(true) {
        "检测到死锁，建议点击「终止逃生舱」重置智能体进程".to_string()
    } else if growth.is_some() {
        "内存连续增长，请结合任务进展和系统内存压力检查；增长本身不等于泄漏".to_string()
    } else if snapshot.cpu_percent.is_some_and(|cpu| cpu >= 80.0) {
        "任务可能陷入重度计算或死循环，请检查终端日志".to_string()
    } else if !unevaluated.is_empty() {
        // 措辞刻意不带阈值数字：那段时长只有一个来源（Swift `AgentCleaner.hungNotEvaluatedNote`
        // 从配置读），这里再写一遍就是同一结论两份措辞，漂移只是时间问题
        format!(
            "{unevaluated_text}本轮未评估，这一档分数不等于全清；\
             持续观测请用灵动岛工作台或 `agentisland top`"
        )
    } else if grade == Grade::Attention {
        "进程资源使用正常，可继续观测执行进展".to_string()
    } else {
        "继续观察任务进展；内存绝对占用量不作为异常依据".to_string()
    };

    Report::make(score, grade, summary, issues, suggestion)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn snapshot(
        running: bool,
        is_hung: Option<bool>,
        cpu: Option<f64>,
        memory_text: &str,
    ) -> AgentSnapshot {
        snapshot_with_memory(running, is_hung, cpu, 0, memory_text)
    }

    fn snapshot_with_memory(
        running: bool,
        is_hung: Option<bool>,
        cpu: Option<f64>,
        memory_bytes: u64,
        memory_text: &str,
    ) -> AgentSnapshot {
        AgentSnapshot {
            id: "fixture".into(),
            name: "Fixture".into(),
            glyph: String::new(),
            emoji: String::new(),
            level: crate::models::ActivityLevel::Idle,
            level_label: "空闲".into(),
            observability: crate::observability::Verdict {
                code: crate::observability::Code::Observed,
                summary: "",
                evidence: Vec::new(),
            },
            process_running: running,
            installed: None,
            work_stats: crate::duration::Stats::empty(),
            provenance: None,
            provenance_suffix: String::new(),
            is_hung,
            health: Report::not_running(),
            cpu_percent: cpu,
            memory_bytes,
            memory_text: memory_text.into(),
            last_activity_text: "—".into(),
            token_usage: None,
            pid: None,
            current_action: None,
            subagent_count: 0,
            session_probe_health: None,
            background_tasks: vec![],
            subagents: vec![],
            token_breakdown: None,
        }
    }

    #[test]
    fn stable_high_memory_is_not_an_abnormality() {
        let report = evaluate(&snapshot_with_memory(
            true,
            Some(false),
            Some(5.0),
            4 * 1024 * 1024 * 1024,
            "4 GB",
        ));
        assert_eq!(report.score, 100);
        assert_eq!(report.grade, Grade::Healthy);
        assert!(report.issues.is_empty());
        assert!(!report.suggestion.contains("泄露"));
    }

    #[test]
    fn a_stopped_agent_is_healthy_by_definition_not_by_measurement() {
        // 没跑就谈不上资源占用：这一档不打分，也不去列表里找「没测的维度」
        let report = evaluate(&snapshot(false, None, None, "—"));
        assert_eq!(report.score, 100);
        assert_eq!(report.grade, Grade::Healthy);
        assert!(report.issues.is_empty());
        assert_eq!(report.summary, "未运行（待机休眠）");
    }

    #[test]
    fn hung_is_the_heaviest_deduction_and_drives_the_suggestion() {
        let report = evaluate(&snapshot(true, Some(true), Some(10.0), "120 MB"));
        assert_eq!(report.score, 50, "卡死扣 50");
        assert_eq!(report.grade, Grade::Warning, "50 分落「异常」");
        assert!(report.issues[0].contains("死锁"));
        assert!(report.suggestion.contains("终止逃生舱"));
    }

    #[test]
    fn unevaluated_dimensions_block_a_clean_bill_but_never_mask_real_trouble() {
        // 判不出卡死 + CPU 干净 → 不许宣布「健康」，降级为「观测不全」
        let clean_but_blind = evaluate(&snapshot(true, None, Some(12.0), "180 MB"));
        assert_eq!(clean_but_blind.score, 100, "没测的维度不扣分");
        assert_eq!(clean_but_blind.grade, Grade::Partial);
        assert_eq!(
            clean_but_blind.summary,
            "已测维度无异常，死锁/僵卡本轮未评估"
        );
        assert!(clean_but_blind.suggestion.contains("不等于全清"));

        // Observed CPU trouble must not be masked by missing hung observation.
        let troubled_and_blind = evaluate(&snapshot_with_memory(
            true,
            None,
            Some(80.0),
            2 * 1024 * 1024 * 1024,
            "2.1 GB",
        ));
        assert_eq!(
            troubled_and_blind.grade,
            Grade::Attention,
            "已有 CPU 异常不是「观测不全」"
        );
        assert_eq!(troubled_and_blind.summary, "资源占用略高");
    }

    #[test]
    fn cpu_thresholds_remain_independent_of_absolute_memory() {
        assert_eq!(
            evaluate(&snapshot(true, Some(false), Some(80.0), "1.0 GB")).score,
            75
        );
        assert_eq!(
            evaluate(&snapshot(true, Some(false), Some(79.9), "1.0 GB")).score,
            90
        );
        assert_eq!(
            evaluate(&snapshot(true, Some(false), Some(50.0), "1.0 GB")).score,
            90
        );
        assert_eq!(
            evaluate(&snapshot(true, Some(false), Some(49.9), "1.0 GB")).score,
            100
        );
    }

    #[test]
    fn confirmed_growth_affects_health_and_is_not_called_a_leak() {
        let snap =
            snapshot_with_memory(true, Some(false), Some(0.0), 4 * 1024 * 1024 * 1024, "4 GB");
        let growth = MemoryGrowth {
            increase_bytes: 2 * 1024 * 1024 * 1024,
            elapsed_ms: 600_000,
        };
        let report = evaluate_with_memory_growth(&snap, Some(growth));
        assert_eq!((report.score, report.grade), (70, Grade::Attention));
        assert!(report.issues[0].contains("连续增长"));
        assert!(report.suggestion.contains("增长本身不等于泄漏"));
        assert!(!report.suggestion.contains("重新开始"));
        assert_eq!(
            evaluate(&snap).score,
            100,
            "No observation window means no invented memory fault"
        );
    }

    #[test]
    fn grade_boundaries_follow_the_same_ladder_as_swift() {
        let warning = evaluate(&snapshot(true, Some(true), Some(0.0), "1.0 GB"));
        assert_eq!((warning.score, warning.grade), (50, Grade::Warning));
        let critical = evaluate(&snapshot(true, Some(true), Some(50.0), "1.0 GB"));
        assert_eq!((critical.score, critical.grade), (40, Grade::Critical));
    }

    #[test]
    fn score_is_clamped_to_the_hundred_point_scale() {
        let worst = evaluate_with_memory_growth(
            &snapshot_with_memory(
                true,
                Some(true),
                Some(95.0),
                3 * 1024 * 1024 * 1024,
                "3.0 GB",
            ),
            Some(MemoryGrowth {
                increase_bytes: 1024 * 1024 * 1024,
                elapsed_ms: 600_000,
            }),
        );
        assert_eq!(worst.score, 0);
        assert_eq!(worst.grade, Grade::Critical);
        assert_eq!(Report::not_running().score, 100);
    }

    /// 卡死判定与告警**必须用同一个持续时长**。
    ///
    /// 防的症状：把持续时长做成可配之后，如果 `is_hung` 仍读模块常量，
    /// 用户把时长调成 60 秒就会看到「告警响了、健康度却还说不卡死」——
    /// 同一个事实由两处各自判定，且**两边都不会报错**。
    #[test]
    fn the_hung_verdict_honours_the_configured_duration_not_a_baked_in_one() {
        let now = 10_000_000i64;
        // 观测与高 CPU 都只有 90 秒：按出厂 300s 不够，按调小的 60s 已经够了
        let ninety = now - 90_000;
        assert_eq!(is_hung(Some(ninety), Some(ninety), now, 300_000), None);
        assert_eq!(is_hung(Some(ninety), Some(ninety), now, 60_000), Some(true));
    }

    /// 单次采样不得冒充连续观测。
    ///
    /// 反例写在最后一条断言里：起点若被写成 0（或进程启动时间），第一拍就满足
    /// 「已连续观测够久」，一次 90% CPU 的瞬时读数会直接输出「卡死」——
    /// 那正是本仓反复强调的「单次读数不能冒充持续结论」。
    #[test]
    fn a_single_sample_can_never_masquerade_as_a_sustained_observation() {
        let now = 9_000_000i64;
        let start = observation_window_start(None, now);
        assert_eq!(
            start, now,
            "首次观测的起点必须是当下，而不是进程启动时间或 0"
        );
        // 就这一拍：哪怕 CPU 已经很高，也只能说「没测」
        assert_eq!(
            is_hung(Some(start), Some(now), now, RUNAWAY_DURATION_MS),
            None
        );
        // 紧接着的下一拍仍然不够窗口
        assert_eq!(
            is_hung(Some(start), Some(start), now + 1_000, RUNAWAY_DURATION_MS),
            None
        );
        // 已被观测过的连接要沿用原起点（续窗，不重置）
        assert_eq!(observation_window_start(Some(start), now + 5_000), start);
        // 反例：起点取 0 时，一拍就「观测够久」——这条断言证明上面几条确实在挡东西
        assert_eq!(
            is_hung(Some(0), Some(0), now, RUNAWAY_DURATION_MS),
            Some(true)
        );
    }

    #[test]
    fn is_hung_needs_a_sustained_observation_window_not_just_high_cpu() {
        let now = 10_000_000i64;
        // 观测窗口还没凑够：哪怕 CPU 一直高，也只能说「没测」
        assert_eq!(
            is_hung(
                Some(now - 60_000),
                Some(now - 60_000),
                now,
                RUNAWAY_DURATION_MS
            ),
            None
        );
        // 观测够久了，但高 CPU 是刚起来的 → 明确 false（不是 None）
        assert_eq!(
            is_hung(
                Some(now - RUNAWAY_DURATION_MS),
                Some(now - 1_000),
                now,
                RUNAWAY_DURATION_MS
            ),
            Some(false)
        );
        // 两个窗口都够 → true
        assert_eq!(
            is_hung(
                Some(now - RUNAWAY_DURATION_MS),
                Some(now - RUNAWAY_DURATION_MS),
                now,
                RUNAWAY_DURATION_MS,
            ),
            Some(true)
        );
        // 观测够久但从来没高过 CPU → false
        assert_eq!(
            is_hung(
                Some(now - RUNAWAY_DURATION_MS),
                None,
                now,
                RUNAWAY_DURATION_MS
            ),
            Some(false)
        );
        // 从来没观测过 → None（不是 false）
        assert_eq!(
            is_hung(
                None,
                Some(now - RUNAWAY_DURATION_MS),
                now,
                RUNAWAY_DURATION_MS
            ),
            None
        );
        // 边界取等号：恰好 5 分钟算「够」
        assert_eq!(
            is_hung(
                Some(now - RUNAWAY_DURATION_MS + 1),
                None,
                now,
                RUNAWAY_DURATION_MS
            ),
            None,
            "差 1ms 不算够"
        );
    }
}
