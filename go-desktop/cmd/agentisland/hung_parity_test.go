package main

import (
	"testing"
	"time"

	"agentisland.local/core/cleaner"
	"agentisland.local/desktop/internal/engine"
)

// SUP-01 / GW-09: the two sustained-observation rules must agree.
//
// go-core must not depend on go-desktop, so cleaner carries its own copy of the
// rule the engine owns. The alternative -- importing the engine from go-core --
// would invert the module direction. A copy that is not pinned is exactly how the
// CLI and the island end up disagreeing about whether an agent is stuck, so this
// case runs one reading sequence through both and compares every verdict.
func TestCleanerObservationAgreesWithTheEngine(t *testing.T) {
	duration := time.Minute
	threshold := 50.0
	start := time.Unix(1_800_000_000, 0)

	sequences := map[string][]map[int]float64{
		"continuously high": {
			{910: 90}, {910: 90}, {910: 90}, {910: 90}, {910: 90}, {910: 90}, {910: 90},
		},
		"one dip": {
			{910: 90}, {910: 90}, {910: 10}, {910: 90}, {910: 90}, {910: 90}, {910: 90},
		},
		"exactly at the threshold": {
			{910: 50}, {910: 50}, {910: 50}, {910: 50}, {910: 50}, {910: 50}, {910: 50},
		},
		"just below the threshold": {
			{910: 49.9}, {910: 49.9}, {910: 49.9}, {910: 49.9}, {910: 49.9}, {910: 49.9}, {910: 49.9},
		},
		"missing readings in the middle": {
			{910: 90}, {}, {}, {910: 90}, {910: 90}, {910: 90}, {910: 90},
		},
	}
	for name, samples := range sequences {
		t.Run(name, func(t *testing.T) {
			plan := cleaner.ObservationPlan{Samples: len(samples), Interval: 10 * time.Second, Duration: duration, CPUThreshold: threshold}
			observer := cleaner.NewHungObserver([]int{910}, plan)
			engineState := &engine.SustainedObservation{}
			for index, sample := range samples {
				stamp := start.Add(time.Duration(index) * 10 * time.Second)
				observer.Observe(stamp, sample)
				if cpu, ok := sample[910]; ok {
					engineState.Observe(stamp, cpu, threshold, duration)
				}
			}
			end := start.Add(time.Duration(len(samples)-1) * 10 * time.Second)
			cleanerVerdict := observer.Verdicts(end)[0].Verdict
			engineVerdict := engineState.Verdict(end, duration)
			if (cleanerVerdict == nil) != (engineVerdict == nil) {
				t.Fatalf("unknown-ness differs: cleaner=%v engine=%v", cleanerVerdict, engineVerdict)
			}
			if cleanerVerdict != nil && *cleanerVerdict != *engineVerdict {
				t.Fatalf("verdict differs: cleaner=%v engine=%v", *cleanerVerdict, *engineVerdict)
			}
		})
	}
}
