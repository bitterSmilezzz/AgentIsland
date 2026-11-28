package engine

import "testing"

func TestLevelUsesProfileFloorOnlyToRaise(t *testing.T) {
	if level, _ := Level(30, nil, 6); level != "working" {
		t.Fatalf("threshold: %s", level)
	}
	floor := 20.0
	if level, _ := Level(10, &floor, 6); level != "idle" {
		t.Fatalf("floor must raise: %s", level)
	}
	if level, _ := Level(25, &floor, 6); level != "working" {
		t.Fatalf("above floor: %s", level)
	}
}

func TestBuildStateAggregatesFlags(t *testing.T) {
	state := BuildState([]Snapshot{{Level: "working"}, {Level: "attention"}}, "top", "island", "right", "system")
	if !state.AnyWorking || !state.HasAttention || state.Demo {
		t.Fatalf("state flags: %+v", state)
	}
	if len(state.Snapshots) != 2 || state.GrandTotal.CostEstimated {
		t.Fatalf("state: %+v", state)
	}
	usage := &TokenUsage{Tokens24h: 10, CostEstimated: true}
	rebuilt := BuildState([]Snapshot{{TokenUsage: usage}}, "top", "island", "right", "system")
	if rebuilt.GrandTotal.Tokens24h != 10 || !rebuilt.GrandTotal.CostEstimated {
		t.Fatalf("sum: %+v", rebuilt.GrandTotal)
	}
}
