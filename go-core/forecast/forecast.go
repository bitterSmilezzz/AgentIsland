package forecast

import (
	"fmt"
	"math"
	"time"
)

const costCeiling = 1_000_000_000.0

type Report struct {
	ProjectedMonthEndTokens int64   `json:"projectedMonthEndTokens"`
	ProjectedMonthEndCost   float64 `json:"projectedMonthEndCost"`
	DaysRemainingInMonth    int64   `json:"daysRemainingInMonth"`
	TotalDaysInMonth        int64   `json:"totalDaysInMonth"`
	BudgetExhaustionDay     *int64  `json:"budgetExhaustionDay"`
	ForecastSummary         string  `json:"forecastSummary"`
	FormattedMonthlyTokens  string  `json:"formattedMonthlyTokens"`
	FormattedMonthlyCost    string  `json:"formattedMonthlyCost"`
}

func saturatingProduct(lhs, rhs int64) int64 {
	if product := lhs * rhs; (lhs == 0 || product/lhs == rhs) && !(lhs == -1 && rhs == math.MinInt64) {
		return product
	}
	if (lhs < 0) != (rhs < 0) {
		return math.MinInt64
	}
	return math.MaxInt64
}

func costProduct(lhs float64, days int64) float64 {
	if days <= 0 {
		return 0
	}
	daysFloat := float64(days)
	if math.IsInf(lhs, 0) {
		if lhs > 0 {
			return costCeiling
		}
		return 0
	}
	if math.IsNaN(lhs) {
		return 0
	}
	value := math.Max(lhs, 0) * daysFloat
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return costCeiling
	}
	return math.Min(value, costCeiling)
}

func compact(value int64) string {
	if value < 0 {
		value = 0
	}
	switch {
	case value >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(value)/1_000_000_000)
	case value >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(value)/1_000_000)
	case value >= 10_000:
		return fmt.Sprintf("%.1fk", float64(value)/1000)
	default:
		return fmt.Sprintf("%d", value)
	}
}

func formatCost(cost float64) string {
	if cost <= 0 {
		return ""
	}
	if cost < 0.01 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", cost)
}

func monthShape(now time.Time) (int64, int64) {
	year, month, day := now.Date()
	total := int64(30)
	switch month {
	case time.January, time.March, time.May, time.July, time.August, time.October, time.December:
		total = 31
	case time.April, time.June, time.September, time.November:
		total = 30
	case time.February:
		if year%400 == 0 || (year%4 == 0 && year%100 != 0) {
			total = 29
		} else {
			total = 28
		}
	}
	return total, int64(day)
}

// Evaluate mirrors the Rust/Swift month-end projection, including saturating
// arithmetic and the one-place cost and token formatting.
func Evaluate(tokens24h int64, cost24h float64, dailyBudget int64, now time.Time) Report {
	totalDays, currentDay := monthShape(now)
	if currentDay < 1 {
		currentDay = 1
	}
	if currentDay > totalDays {
		currentDay = totalDays
	}
	daysRemaining := totalDays - currentDay
	if daysRemaining < 0 {
		daysRemaining = 0
	}
	dailyTokens := int64(0)
	if tokens24h > 0 {
		dailyTokens = tokens24h
	}
	dailyCost := math.Max(cost24h, 0)
	projectedTokens := saturatingProduct(dailyTokens, totalDays)
	projectedCost := costProduct(dailyCost, totalDays)
	var exhaustion *int64
	var summary string
	switch {
	case dailyTokens <= 0:
		summary = "近期暂无活跃消耗，月末预估平稳"
	case dailyBudget > 0:
		monthlyBudget := saturatingProduct(dailyBudget, totalDays)
		if dailyTokens > dailyBudget {
			days := int64(1)
			if divisor := int64(1); dailyTokens > divisor {
				days = monthlyBudget / dailyTokens
			}
			if days < 1 {
				days = 1
			}
			if days < totalDays {
				exhaustion = &days
				summary = fmt.Sprintf("按当前增速，预估本月第 %d 天将耗尽月度预算配额", days)
			} else {
				summary = fmt.Sprintf("按当前增速，预计月末消耗 %s tokens", compact(projectedTokens))
			}
		} else {
			denominator := monthlyBudget
			if denominator < 1 {
				denominator = 1
			}
			ratio := int64(float64(projectedTokens) / float64(denominator) * 100)
			summary = fmt.Sprintf("预算健康，预计月末使用率约为 %d%%", ratio)
		}
	default:
		costText := formatCost(projectedCost)
		suffix := ""
		if costText != "" {
			suffix = " (" + costText + ")"
		}
		summary = fmt.Sprintf("按当前增速，预计月末总消耗 %s tokens%s", compact(projectedTokens), suffix)
	}
	formattedCost := formatCost(projectedCost)
	if formattedCost == "" {
		formattedCost = "$0.00"
	}
	return Report{
		ProjectedMonthEndTokens: projectedTokens, ProjectedMonthEndCost: projectedCost,
		DaysRemainingInMonth: daysRemaining, TotalDaysInMonth: totalDays,
		BudgetExhaustionDay: exhaustion, ForecastSummary: summary,
		FormattedMonthlyTokens: compact(projectedTokens), FormattedMonthlyCost: formattedCost,
	}
}
