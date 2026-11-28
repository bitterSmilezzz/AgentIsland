package layout

import (
	"errors"
	"time"
)

const (
	settleBudget   = 600 * time.Millisecond
	settleInterval = 40 * time.Millisecond
)

type Observation struct {
	Actual   *Rect   `json:"actual"`
	Error    *string `json:"error"`
	TimedOut bool    `json:"timed_out"`
}

// Settle waits for asynchronous geometry without issuing another write. Two
// consecutive matching samples prevent an animation frame from being accepted.
func Settle(read func() (Rect, error), accepts func(Rect) bool, elapsed func() time.Duration, pause func(time.Duration)) Observation {
	actual := (*Rect)(nil)
	matches := 0
	for {
		value, err := read()
		if err != nil {
			reason := err.Error()
			return Observation{Actual: actual, Error: &reason}
		}
		if !value.Valid() {
			reason := "窗口返回了无效尺寸"
			return Observation{Actual: actual, Error: &reason}
		}
		actual = &value
		if accepts(value) {
			matches++
		} else {
			matches = 0
		}
		if matches >= 2 {
			return Observation{Actual: actual}
		}
		remaining := settleBudget - elapsed()
		if remaining <= 0 {
			reason := "窗口尚未到达目标位置，请核对后重试"
			return Observation{Actual: actual, Error: &reason, TimedOut: true}
		}
		if remaining < settleInterval {
			pause(remaining)
		} else {
			pause(settleInterval)
		}
	}
}

type Part uint8

const (
	PartSize Part = iota
	PartPosition
	PartComplete
)

func (p Part) Accepts(actual, target Rect) bool {
	switch p {
	case PartSize:
		return mathAbs(actual.Width-target.Width) <= 1 && mathAbs(actual.Height-target.Height) <= 1
	case PartPosition:
		return mathAbs(actual.X-target.X) <= 1 && mathAbs(actual.Y-target.Y) <= 1
	default:
		return Matches(actual, target)
	}
}

func mathAbs(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

type Driver interface {
	Read() (Rect, error)
	Resize(target Rect) error
	MoveTo(target Rect) error
	Settle(target Rect, part Part) Observation
}

func settleSize(driver Driver, target Rect) error {
	observation := driver.Settle(target, PartSize)
	if !observation.TimedOut && observation.Error != nil {
		return errors.New(*observation.Error)
	}
	return nil
}

func movePosition(driver Driver, target Rect) error {
	actual, err := driver.Read()
	if err != nil {
		return err
	}
	if actual.X != target.X || actual.Y != target.Y {
		if err := driver.MoveTo(target); err != nil {
			return err
		}
		if observation := driver.Settle(target, PartPosition); observation.Error != nil {
			return errors.New(*observation.Error)
		}
	}
	return nil
}

// Adjust shrinks only the dimensions that must shrink, moves, then grows so a
// constrained edge does not reject the final rectangle.
func Adjust(driver Driver, target Rect) error {
	if !target.Valid() {
		return errors.New("目标窗口尺寸无效")
	}
	current, err := driver.Read()
	if err != nil {
		return err
	}
	intermediate := Rect{X: current.X, Y: current.Y, Width: current.Width, Height: current.Height}
	if target.Width < intermediate.Width {
		intermediate.Width = target.Width
	}
	if target.Height < intermediate.Height {
		intermediate.Height = target.Height
	}
	if intermediate.Width != current.Width || intermediate.Height != current.Height {
		if err := driver.Resize(intermediate); err != nil {
			return err
		}
		if err := settleSize(driver, intermediate); err != nil {
			return err
		}
	}
	if err := movePosition(driver, target); err != nil {
		return err
	}
	if target.Width > intermediate.Width || target.Height > intermediate.Height {
		if _, err := driver.Read(); err != nil {
			return err
		}
		if err := driver.Resize(target); err != nil {
			return err
		}
		if err := settleSize(driver, target); err != nil {
			return err
		}
		if err := movePosition(driver, target); err != nil {
			return err
		}
	}
	return nil
}
