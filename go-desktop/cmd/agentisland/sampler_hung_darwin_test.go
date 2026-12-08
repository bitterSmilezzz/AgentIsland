package main

import (
	"runtime"
	"testing"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/settings"
)

func TestSamplerHungVerdictNeedsContinuousCPUForTheSameProcess(t *testing.T) {
	config := settings.Default()
	config.RunawayCPUThreshold = 80
	config.RunawayDurationThreshold = 30
	start := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for _, name := range []string{"gap", "pid reused", "CPU counter reset"} {
		t.Run(name, func(t *testing.T) {
			sampler := newProcessSampler("", t.TempDir())
			for _, profile := range sampler.profiles {
				if profile.ID == "antigravity" {
					sampler.profiles = []agents.AgentProfile{profile}
					break
				}
			}
			process := processSample{pid: 904, start: 4, name: "Antigravity", path: "/Applications/Antigravity.app/Contents/MacOS/Antigravity"}
			check := func(seconds int, want *bool) {
				t.Helper()
				state := sampler.snapshotSamples([]processSample{process}, start.Add(time.Duration(seconds)*time.Second), config)
				if len(state.Snapshots) != 1 || state.Snapshots[0].PID == nil {
					t.Fatalf("expected one matched process, got %+v", state.Snapshots)
				}
				got := state.Snapshots[0].IsHung
				if want == nil {
					if got != nil {
						t.Fatalf("after %ds, interrupted observation must be unknown, got %t", seconds, *got)
					}
				} else if got == nil || *got != *want {
					t.Fatalf("after %ds, continuous CPU must yield %t, got %v", seconds, *want, got)
				}
			}
			addCPU := func(seconds int) {
				process.cpuNs += uint64(time.Duration(seconds)*time.Second) * uint64(runtime.NumCPU())
			}
			hung := true
			check(0, nil)
			for _, second := range []int{10, 20, 30} {
				addCPU(10)
				sampler.snapshotSamples([]processSample{process}, start.Add(time.Duration(second)*time.Second), config)
			}
			addCPU(10)
			check(40, &hung)

			interruptionAt := 50
			switch name {
			case "gap":
				interruptionAt = 100
				addCPU(60)
			case "pid reused":
				process.start++
				process.cpuNs = 0
			case "CPU counter reset":
				process.cpuNs = 0
			}
			check(interruptionAt, nil)
			addCPU(10)
			check(interruptionAt+10, nil)
		})
	}
}
