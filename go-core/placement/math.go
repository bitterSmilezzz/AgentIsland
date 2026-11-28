package placement

import "math"

func isNaN(value float64) bool { return math.IsNaN(value) }

func isInf(value float64, sign int) bool {
	if sign > 0 {
		return math.IsInf(value, 1)
	}
	return math.IsInf(value, -1)
}

func clampValue(value, low, high float64) float64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func minValue(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func equal(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
