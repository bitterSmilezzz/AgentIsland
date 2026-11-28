package layout

import (
	"errors"
	"testing"
	"time"
)

type fakeClock struct{ now time.Duration }

func (c *fakeClock) elapsed() time.Duration       { return c.now }
func (c *fakeClock) pause(duration time.Duration) { c.now += duration }

func TestSettleRequiresTwoConsecutiveSamples(t *testing.T) {
	clock := &fakeClock{}
	samples := 0
	sequence := []float64{0, 10, 5, 10, 10}
	observation := Settle(func() (Rect, error) {
		value := sequence[samples]
		samples++
		return Rect{X: value, Width: 600, Height: 400}, nil
	}, func(rect Rect) bool { return rect.X == 10 }, clock.elapsed, clock.pause)
	if observation.Error != nil || samples != 5 || clock.now != 160*time.Millisecond {
		t.Fatalf("settle: %+v samples=%d elapsed=%s", observation, samples, clock.now)
	}
}

func TestSettleStopsAtBudgetAndKeepsActual(t *testing.T) {
	clock := &fakeClock{}
	observation := Settle(func() (Rect, error) {
		return Rect{X: 3, Width: 600, Height: 400}, nil
	}, func(rect Rect) bool { return rect.X == 10 }, clock.elapsed, clock.pause)
	if observation.Error == nil || !observation.TimedOut || observation.Actual == nil || observation.Actual.X != 3 || clock.now != 600*time.Millisecond {
		t.Fatalf("settle: %+v elapsed=%s", observation, clock.now)
	}
}

func TestSettleStopsOnIdentityLoss(t *testing.T) {
	clock := &fakeClock{}
	samples := 0
	observation := Settle(func() (Rect, error) {
		samples++
		if samples == 1 {
			return Rect{X: 3, Width: 600, Height: 400}, nil
		}
		return Rect{}, errors.New("工具已退出")
	}, func(rect Rect) bool { return false }, clock.elapsed, clock.pause)
	if observation.Error == nil || *observation.Error != "工具已退出" || observation.TimedOut || observation.Actual == nil || observation.Actual.X != 3 || samples != 2 {
		t.Fatalf("settle: %+v samples=%d", observation, samples)
	}
}

type constrainedDriver struct {
	rect   Rect
	writes int
}

func (d *constrainedDriver) Read() (Rect, error) { return d.rect, nil }

func (d *constrainedDriver) Resize(target Rect) error {
	d.writes++
	if target.Width < 1024-d.rect.X {
		d.rect.Width = target.Width
	} else {
		d.rect.Width = 1024 - d.rect.X
	}
	if target.Height < 714-d.rect.Y {
		d.rect.Height = target.Height
	} else {
		d.rect.Height = 714 - d.rect.Y
	}
	return nil
}

func (d *constrainedDriver) MoveTo(target Rect) error {
	d.writes++
	d.rect.X = target.X
	d.rect.Y = target.Y
	return nil
}

func (d *constrainedDriver) Settle(target Rect, part Part) Observation {
	actual := d.rect
	if part.Accepts(actual, target) {
		return Observation{Actual: &actual}
	}
	reason := "constrained"
	return Observation{Actual: &actual, Error: &reason, TimedOut: true}
}

func TestAdjustRestoresWideOriginalInsideScreen(t *testing.T) {
	driver := &constrainedDriver{rect: Rect{X: 518, Y: 30, Width: 506, Height: 684}}
	target := Rect{X: 30, Y: 30, Width: 994, Height: 684}
	if err := Adjust(driver, target); err != nil {
		t.Fatal(err)
	}
	if !PartComplete.Accepts(driver.rect, target) {
		t.Fatalf("right-edge resize lost width: %+v", driver.rect)
	}
}

func TestAdjustMixedShrinkAndGrowthFitsBeforeExpansion(t *testing.T) {
	driver := &constrainedDriver{rect: Rect{X: 518, Y: 30, Width: 506, Height: 684}}
	target := Rect{X: 0, Y: 100, Width: 900, Height: 500}
	if err := Adjust(driver, target); err != nil {
		t.Fatal(err)
	}
	if !PartComplete.Accepts(driver.rect, target) || driver.writes != 3 {
		t.Fatalf("adjust: %+v writes=%d", driver.rect, driver.writes)
	}
}

type delayedDriver struct {
	inner   *constrainedDriver
	pending *Rect
}

func (d *delayedDriver) Read() (Rect, error)      { return d.inner.Read() }
func (d *delayedDriver) Resize(target Rect) error { return d.inner.Resize(target) }
func (d *delayedDriver) MoveTo(target Rect) error {
	value := target
	d.pending = &value
	return nil
}

func (d *delayedDriver) Settle(target Rect, part Part) Observation {
	if part == PartPosition && d.pending != nil {
		_ = d.inner.MoveTo(*d.pending)
		d.pending = nil
	}
	return d.inner.Settle(target, part)
}

func TestAdjustAsynchronousMoveSettlesBeforeGrowth(t *testing.T) {
	driver := &delayedDriver{inner: &constrainedDriver{rect: Rect{X: 518, Y: 30, Width: 506, Height: 684}}}
	target := Rect{X: 30, Y: 30, Width: 994, Height: 684}
	if err := Adjust(driver, target); err != nil {
		t.Fatal(err)
	}
	if !PartComplete.Accepts(driver.inner.rect, target) {
		t.Fatalf("delayed adjust: %+v", driver.inner.rect)
	}
}

type minimumDriver struct{ inner *constrainedDriver }

func (d minimumDriver) Read() (Rect, error) { return d.inner.Read() }
func (d minimumDriver) Resize(target Rect) error {
	if target.Width < 800 {
		target.Width = 800
	}
	return d.inner.Resize(target)
}
func (d minimumDriver) MoveTo(target Rect) error { return d.inner.MoveTo(target) }
func (d minimumDriver) Settle(target Rect, part Part) Observation {
	return d.inner.Settle(target, part)
}

func TestAdjustMinimumSizeRejectionKeepsActual(t *testing.T) {
	driver := minimumDriver{inner: &constrainedDriver{rect: Rect{X: 0, Y: 30, Width: 1024, Height: 684}}}
	target := Rect{X: 100, Y: 30, Width: 506, Height: 684}
	if err := Adjust(driver, target); err != nil {
		t.Fatal(err)
	}
	observation := driver.Settle(target, PartComplete)
	if observation.Error == nil || observation.Actual == nil || observation.Actual.Width != 800 || driver.inner.writes != 2 {
		t.Fatalf("minimum: %+v writes=%d", observation, driver.inner.writes)
	}
}

type lostDriver struct{ inner *constrainedDriver }

func (d lostDriver) Read() (Rect, error) {
	if d.inner.writes > 0 {
		return Rect{}, errors.New("identity lost")
	}
	return d.inner.Read()
}
func (d lostDriver) Resize(target Rect) error                  { return d.inner.Resize(target) }
func (d lostDriver) MoveTo(target Rect) error                  { return d.inner.MoveTo(target) }
func (d lostDriver) Settle(target Rect, part Part) Observation { return d.inner.Settle(target, part) }

func TestAdjustIdentityLossPreventsFurtherWrites(t *testing.T) {
	driver := lostDriver{inner: &constrainedDriver{rect: Rect{X: 518, Y: 30, Width: 506, Height: 684}}}
	err := Adjust(driver, Rect{X: 0, Y: 100, Width: 900, Height: 500})
	if err == nil || err.Error() != "identity lost" || driver.inner.writes != 1 {
		t.Fatalf("identity loss: %v writes=%d", err, driver.inner.writes)
	}
}
