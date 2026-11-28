package schedule

import (
	"fmt"
	"math"
	"time"
)

type Snapshot struct {
	NextWakeMS int64      `json:"next_wake_ms"`
	NowMS      int64      `json:"now_ms"`
	Schema     int        `json:"schema"`
	Tasks      []TaskView `json:"tasks"`
}

type TaskView struct {
	FireCount        uint64 `json:"fire_count"`
	ID               string `json:"id"`
	MissedCount      uint64 `json:"missed_count"`
	NextOccurrenceMS *int64 `json:"next_occurrence_ms"`
	Spec             string `json:"spec"`
	State            string `json:"state"`
}

const idleWakeMS = 60_000

// ReadSnapshot is the read-only projection of a version 1 Rust schedule store.
func ReadSnapshot(path string, nowMS int64, loc *time.Location) (Snapshot, error) {
	store, err := load(path)
	if err != nil {
		return Snapshot{}, err
	}
	result := Snapshot{
		NowMS: nowMS, Schema: schemaVersion, Tasks: make([]TaskView, 0, len(store.tasks)),
	}
	var wake *int64
	for _, task := range store.tasks {
		next := task.spec.nextOccurrence(nowMS, loc)
		result.Tasks = append(result.Tasks, TaskView{
			ID: task.id, Spec: task.spec.display(), State: task.state,
			FireCount: task.fireCount, MissedCount: task.missedCount, NextOccurrenceMS: next,
		})
		// Every task has a preview, but only these states drive the scheduler.
		if next != nil && task.canWake() &&
			(wake == nil || *next < *wake) {
			wake = next
		}
	}
	if wake != nil {
		result.NextWakeMS = *wake
	} else if nowMS > math.MaxInt64-idleWakeMS {
		result.NextWakeMS = math.MaxInt64
	} else {
		result.NextWakeMS = nowMS + idleWakeMS
	}
	return result, nil
}

func (s spec) display() string {
	switch s.kind {
	case "once":
		return fmt.Sprintf("Once { target_ms: %d }", s.targetMS)
	case "hourly":
		return fmt.Sprintf("Hourly { minute: %d }", s.minute)
	case "daily":
		return fmt.Sprintf("Daily { hour: %d, minute: %d }", s.hour, s.minute)
	default: // weekly is the only other kind accepted by load.
		return fmt.Sprintf("Weekly { weekday: %d, hour: %d, minute: %d }", s.weekday, s.hour, s.minute)
	}
}
