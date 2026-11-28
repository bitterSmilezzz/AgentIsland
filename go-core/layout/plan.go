package layout

import (
	"errors"
	"math"
)

type Domain [2]int64

type Obstacle struct {
	Domain Domain `json:"domain"`
	Bounds Rect   `json:"bounds"`
}

type Step struct {
	Index     int  `json:"index"`
	Before    Rect `json:"before"`
	Target    Rect `json:"target"`
	Temporary bool `json:"temporary"`
}

// Matches applies the one-point readback allowance the native checks use.
func Matches(a, b Rect) bool {
	for _, delta := range []float64{a.X - b.X, a.Y - b.Y, a.Width - b.Width, a.Height - b.Height} {
		if math.IsInf(delta, 0) || math.IsNaN(delta) || math.Abs(delta) > 1 {
			return false
		}
	}
	return true
}

// Verify rechecks one selected window before any native write.
func Verify(candidate WindowCandidate, before, target Rect) error {
	if !Matches(candidate.Rect, before) {
		return errors.New("窗口位置或尺寸已变化，请重新预览")
	}
	if candidate.Restriction != nil {
		return errors.New(*candidate.Restriction)
	}
	if !candidate.Movable && (target.X != before.X || target.Y != before.Y) {
		return errors.New("窗口不能移动")
	}
	if !candidate.Resizable && (target.Width != before.Width || target.Height != before.Height) {
		return errors.New("窗口不能调整大小")
	}
	if candidate.MinimumSize != nil && (target.Width < candidate.MinimumSize[0] || target.Height < candidate.MinimumSize[1]) {
		return errors.New("目标小于窗口最小尺寸")
	}
	return nil
}

func phases(before, target Rect) [3]Rect {
	shrunk := Rect{X: before.X, Y: before.Y, Width: min(before.Width, target.Width), Height: min(before.Height, target.Height)}
	return [3]Rect{shrunk, Rect{X: target.X, Y: target.Y, Width: shrunk.Width, Height: shrunk.Height}, target}
}

func near(a, b Rect) bool {
	for _, delta := range []float64{a.X - b.X, a.Y - b.Y, a.Width - b.Width, a.Height - b.Height} {
		if math.Abs(delta) > 3 {
			return false
		}
	}
	return true
}

func insideArea(area, rect Rect) bool {
	return area.Valid() && rect.Valid() && rect.X >= area.X && rect.Y >= area.Y &&
		rect.X+rect.Width <= area.X+area.Width && rect.Y+rect.Height <= area.Y+area.Height
}

type scene struct {
	placements []Placement
	candidates []WindowCandidate
	domains    []*Domain
	displays   []DisplayArea
	obstacles  []Obstacle
}

func (s scene) same(i, j int) bool {
	return i != j && s.domains[i] != nil && *s.domains[i] == *s.domains[j]
}

func (s scene) clear(i int, target Rect, current []Rect) bool {
	path := phases(current[i], target)
	for j := range current {
		if s.same(i, j) {
			for _, rect := range path {
				if Matches(rect, current[j]) {
					return false
				}
			}
		}
	}
	for _, obstacle := range s.obstacles {
		if s.domains[i] != nil && obstacle.Domain == *s.domains[i] {
			for _, rect := range path {
				if Matches(rect, obstacle.Bounds) {
					return false
				}
			}
		}
	}
	return true
}

func (s scene) ready(i int, current []Rect, pending []int) bool {
	if !s.clear(i, s.placements[i].Target, current) {
		return false
	}
	for _, j := range pending {
		if !s.same(i, j) {
			continue
		}
		for _, rect := range phases(current[j], s.placements[j].Target) {
			if Matches(rect, s.placements[i].Target) {
				return false
			}
		}
	}
	return true
}

func (s scene) staging(i int, current []Rect, pending []int) *Rect {
	if !s.candidates[i].Movable && !s.candidates[i].Resizable {
		return nil
	}
	before := current[i]
	target := s.placements[i].Target
	width := min(before.Width, target.Width)
	height := min(before.Height, target.Height)
	sizes := [][2]float64{
		{before.Width, before.Height},
		{width, height},
		{width - 4, height},
		{width, height - 4},
		{width - 4, height - 4},
	}
	for _, size := range sizes {
		if size[0] <= 0 || size[1] <= 0 {
			continue
		}
		for _, display := range s.displays {
			a := display.Rect
			if !a.Valid() || size[0] > a.Width || size[1] > a.Height {
				continue
			}
			for _, origin := range []Rect{before, target} {
				x := clamp(origin.X, a.X, a.X+a.Width-size[0])
				y := clamp(origin.Y, a.Y, a.Y+a.Height-size[1])
				for distance := 1; distance <= 2*len(s.placements)+1; distance++ {
					d := float64(distance) * 4
					for _, offset := range [][2]float64{{0, 0}, {d, 0}, {-d, 0}, {0, d}, {0, -d}} {
						if offset[0] == 0 && offset[1] == 0 && distance > 1 {
							continue
						}
						r := Rect{X: x + offset[0], Y: y + offset[1], Width: size[0], Height: size[1]}
						if !insideArea(a, r) || near(r, before) || near(r, target) || !s.clear(i, r, current) {
							continue
						}
						blocked := false
						for _, j := range pending {
							if !s.same(i, j) {
								continue
							}
							for _, p := range phases(current[j], s.placements[j].Target) {
								if near(r, p) {
									blocked = true
								}
							}
						}
						if blocked {
							continue
						}
						for j := range current {
							if s.same(i, j) && near(r, current[j]) {
								blocked = true
							}
						}
						if blocked {
							continue
						}
						modified := make([]Rect, 0, 3)
						for _, p := range phases(before, r) {
							if p != before {
								modified = append(modified, p)
							}
						}
						for j := range current {
							if !s.same(i, j) {
								continue
							}
							for _, p := range modified {
								if near(p, current[j]) {
									blocked = true
								}
							}
						}
						if blocked {
							continue
						}
						for _, obstacle := range s.obstacles {
							if s.domains[i] == nil || obstacle.Domain != *s.domains[i] {
								continue
							}
							for _, p := range modified {
								if near(p, obstacle.Bounds) {
									blocked = true
								}
							}
						}
						if blocked {
							continue
						}
						for _, obstacle := range s.obstacles {
							if s.domains[i] == nil || obstacle.Domain != *s.domains[i] {
								continue
							}
							for _, p := range phases(r, target) {
								if Matches(p, obstacle.Bounds) {
									blocked = true
								}
							}
						}
						if blocked {
							continue
						}
						candidate := s.candidates[i]
						candidate.Rect = before
						if Verify(candidate, before, r) != nil {
							continue
						}
						staged := r
						return &staged
					}
				}
			}
		}
	}
	return nil
}

func clamp(value, low, high float64) float64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// Build produces the bounded execution order, staging one window only when
// the scene would otherwise collide.
func Build(placements []Placement, candidates []WindowCandidate, domains []*Domain, displays []DisplayArea, obstacles []Obstacle) ([]Step, error) {
	if len(placements) < 1 || len(placements) > 16 || len(candidates) != len(placements) || len(domains) != len(placements) {
		return nil, errors.New("窗口执行计划无效，请重新预览")
	}
	for _, placement := range placements {
		if !placement.Before.Valid() || !placement.Target.Valid() {
			return nil, errors.New("窗口执行计划无效，请重新预览")
		}
	}
	for index := range placements {
		if Verify(candidates[index], placements[index].Before, placements[index].Target) != nil {
			return nil, errors.New("窗口执行计划无效，请重新预览")
		}
	}
	s := scene{placements: placements, candidates: candidates, domains: domains, displays: displays, obstacles: obstacles}
	current := make([]Rect, len(candidates))
	for index, candidate := range candidates {
		current[index] = candidate.Rect
	}
	pending := make([]int, len(placements))
	for index := range pending {
		pending[index] = index
	}
	staged := make([]bool, len(placements))
	steps := make([]Step, 0)
	for len(pending) > 0 {
		position := -1
		for index, value := range pending {
			if s.ready(value, current, pending) {
				position = index
				break
			}
		}
		if position >= 0 {
			i := pending[position]
			pending = append(pending[:position], pending[position+1:]...)
			steps = append(steps, Step{Index: i, Before: current[i], Target: placements[i].Target})
			current[i] = placements[i].Target
			continue
		}
		var stagingIndex = -1
		var stagingTarget Rect
		for _, i := range pending {
			if staged[i] {
				continue
			}
			if target := s.staging(i, current, pending); target != nil {
				stagingIndex = i
				stagingTarget = *target
				break
			}
		}
		if stagingIndex < 0 {
			return nil, errors.New("当前窗口无法安全交换位置，请调整窗口或屏幕后重新预览")
		}
		staged[stagingIndex] = true
		steps = append(steps, Step{Index: stagingIndex, Before: current[stagingIndex], Target: stagingTarget, Temporary: true})
		current[stagingIndex] = stagingTarget
	}
	return steps, nil
}
