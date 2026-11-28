package engine

import "testing"

func TestDecideLevelRules(t *testing.T) {
	none := func() *float64 { return nil }
	value := func(v float64) *float64 { return &v }
	if level := DecideLevel(false, none(), none(), 600, 6); level != "offline" {
		t.Fatalf("offline: %s", level)
	}
	if level := DecideLevel(true, value(0), value(5), 600, 6); level != "working" {
		t.Fatalf("recent write: %s", level)
	}
	if level := DecideLevel(true, value(0), value(300000), 600, 6); level != "idle" {
		t.Fatalf("idle: %s", level)
	}
	if level := DecideLevel(true, value(25), value(300000), 600, 6); level != "working" {
		t.Fatalf("cpu: %s", level)
	}
}
