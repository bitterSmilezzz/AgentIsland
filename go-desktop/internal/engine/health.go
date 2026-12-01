package engine

import (
	"fmt"
	"time"
)

// IsHung mirrors the Rust three-state rule: no verdict before the observation
// window is old enough; after that, a sustained high-CPU window decides it.
func IsHung(observedSince, highSince *time.Time, now time.Time, duration time.Duration) *bool {
	if observedSince == nil {
		return nil
	}
	if now.Sub(*observedSince) < duration {
		return nil
	}
	value := false
	if highSince != nil && now.Sub(*highSince) >= duration {
		value = true
	}
	return &value
}

// EvaluateHealth scores the dimensions this build can observe, with no memory
// trend (a caller that has one must use EvaluateHealthWithGrowth).
func EvaluateHealth(running bool, isHung *bool, cpu *float64, memoryText string) Health {
	return EvaluateHealthWithGrowth(running, isHung, cpu, memoryText, MemoryGrowthEvidence{})
}

// EvaluateHealthWithGrowth folds the sustained memory-growth evidence into the
// score.
//
// Growth is a *trend* reading, not a leak: CONTEXT 的「内存增长观测」 says steady
// high RSS must not be scored, and only the two-window increase earns a
// deduction. It is deliberately a small deduction with a "look, do not restart"
// suggestion, because the evidence proves a trend and nothing more.
func EvaluateHealthWithGrowth(running bool, isHung *bool, cpu *float64, memoryText string, growth MemoryGrowthEvidence) Health {
	if !running {
		return Health{Score: 100, Grade: "healthy", GradeLabel: "健康", Summary: "未运行（待机休眠）", Issues: []string{}, Suggestion: "智能体未启动或在会话间隙休眠，无系统资源占用"}
	}
	deduction := 0
	issues := []string{}
	if isHung != nil && *isHung {
		deduction += 50
		issues = append(issues, "疑似线程死锁或主循环卡死（长时间高负荷无响应）")
	}
	if cpu != nil {
		if *cpu >= 80 {
			deduction += 25
			issues = append(issues, fmt.Sprintf("CPU 持续占用高达 %.1f%%", *cpu))
		} else if *cpu >= 50 {
			deduction += 10
			issues = append(issues, fmt.Sprintf("CPU 负荷较高 (%.1f%%)", *cpu))
		}
	}
	if growth.Growing {
		// A trend, not a diagnosis: one notch, never critical on its own.
		deduction += 10
		issues = append(issues, growth.Text)
	}
	if deduction > 100 {
		deduction = 100
	}
	score := 100 - deduction
	grade := "healthy"
	label := "健康"
	if score < 50 {
		grade, label = "critical", "危急"
	} else if score < 70 {
		grade, label = "warning", "异常"
	} else if score < 85 {
		grade, label = "attention", "需留意"
	}
	unevaluated := []string{}
	if isHung == nil {
		unevaluated = append(unevaluated, "死锁/僵卡")
	}
	if cpu == nil {
		unevaluated = append(unevaluated, "CPU 持续负荷")
	}
	unevaluatedText := ""
	for index, name := range unevaluated {
		if index > 0 {
			unevaluatedText += " 与 "
		}
		unevaluatedText += name
	}
	if len(unevaluated) > 0 && grade == "healthy" {
		grade, label = "partial", "观测不全"
	}
	summary := ""
	switch grade {
	case "healthy":
		summary = "当前未发现运行异常"
	case "partial":
		summary = fmt.Sprintf("已测维度无异常，%s本轮未评估", unevaluatedText)
	case "attention":
		summary = "资源占用略高"
	case "warning":
		summary = "负载异常，建议关注"
	default:
		summary = "严重异常，需紧急介入"
	}
	suggestion := ""
	if isHung != nil && *isHung {
		suggestion = "检测到死锁，建议点击「终止逃生舱」重置智能体进程"
	} else if cpu != nil && *cpu >= 80 {
		suggestion = "任务可能陷入重度计算或死循环，请检查终端日志"
	} else if len(unevaluated) > 0 {
		suggestion = fmt.Sprintf("%s本轮未评估，这一档分数不等于全清；持续观测请用灵动岛工作台或 `agentisland top`", unevaluatedText)
	} else if grade == "attention" {
		suggestion = "进程资源使用正常，可继续观测执行进展"
	} else {
		suggestion = "继续观察任务进展；内存绝对占用量不作为异常依据"
	}
	_ = memoryText
	return Health{Score: score, Grade: grade, GradeLabel: label, Summary: summary, Issues: issues, Suggestion: suggestion}
}
