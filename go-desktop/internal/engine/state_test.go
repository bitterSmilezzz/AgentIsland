package engine

import (
	"encoding/json"
	"testing"
)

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
	if len(state.Snapshots) != 2 || state.GrandTotal == nil || state.GrandTotal.CostEstimated {
		t.Fatalf("state: %+v", state)
	}
	usage := &TokenUsage{Tokens24h: 10, CostEstimated: true}
	rebuilt := BuildState([]Snapshot{{TokenUsage: usage}}, "top", "island", "right", "system")
	if rebuilt.GrandTotal == nil || rebuilt.GrandTotal.Tokens24h != 10 || !rebuilt.GrandTotal.CostEstimated {
		t.Fatalf("sum: %+v", rebuilt.GrandTotal)
	}
}

// 合计用量跨工具求和，所以缺失必须按同一条口径处理：任何一行没取到读数，
// 合计就不能是一个看起来完整的数字。两种情况仍要分开：
// 一行都没在跑时合计是实测零；跑了但有工具读不到时合计是未知。
func TestBuildStateGrandTotalKeepsMissingReadingsDistinct(t *testing.T) {
	zero := &TokenUsage{}
	readable := &TokenUsage{Tokens24h: 10, Cost24h: 0.5}
	pid := 7
	for _, tc := range []struct {
		name       string
		snapshots  []Snapshot
		wantNil    bool
		wantTokens int64
	}{
		{name: "nothing is running", snapshots: []Snapshot{
			{Name: "Codex", Level: "offline", ProcessRunning: false},
			{Name: "Claude", Level: "offline", ProcessRunning: false},
		}, wantTokens: 0},
		{name: "running tools were all read", snapshots: []Snapshot{
			{Name: "Codex", Level: "idle", ProcessRunning: true, PID: &pid, TokenUsage: readable},
			{Name: "Claude", Level: "idle", ProcessRunning: true, PID: &pid, TokenUsage: zero},
		}, wantTokens: 10},
		{name: "a running tool could not be read", snapshots: []Snapshot{
			{Name: "Codex", Level: "idle", ProcessRunning: true, PID: &pid, TokenUsage: readable},
			{Name: "Claude", Level: "idle", ProcessRunning: true, PID: &pid},
		}, wantNil: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := BuildState(tc.snapshots, "top", "island", "right", "system")
			if tc.wantNil {
				if state.GrandTotal != nil {
					t.Fatalf("a missing reading must leave the sum unknown: %+v", state.GrandTotal)
				}
				data, err := json.Marshal(state)
				if err != nil {
					t.Fatal(err)
				}
				var got struct {
					GrandTotal *TokenUsage `json:"grand_total"`
				}
				if err := json.Unmarshal(data, &got); err != nil {
					t.Fatal(err)
				}
				if got.GrandTotal != nil {
					t.Fatalf("wire grand_total = %+v, want null", got.GrandTotal)
				}
				return
			}
			if state.GrandTotal == nil || state.GrandTotal.Tokens24h != tc.wantTokens {
				t.Fatalf("measured sum = %+v, want %d tokens", state.GrandTotal, tc.wantTokens)
			}
		})
	}
}

func TestBuildStateAggregatesFlagsFromTokenUsageThatCanBeMissing(t *testing.T) {
	working := &TokenUsage{Tokens24h: 10}
	if state := BuildState([]Snapshot{
		{Name: "Codex", Level: "working", ProcessRunning: true, TokenUsage: working},
		{Name: "Claude", Level: "attention", ProcessRunning: true},
	}, "top", "island", "right", "system"); !state.AnyWorking || !state.HasAttention || state.Demo {
		t.Fatalf("state flags: %+v", state)
	}
}
