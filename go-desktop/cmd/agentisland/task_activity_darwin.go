package main

import (
	"log"
	"time"

	"agentisland.local/core/duration"
	"agentisland.local/core/events"
	"agentisland.local/core/sessionprobe"
	"agentisland.local/desktop/internal/engine"
)

type workSpan struct {
	pid          int
	processStart uint64
	started      time.Time
	lastSignal   time.Time
}

type taskActivity struct {
	spans     map[string]workSpan
	completed completionHistory
	durations *duration.Tracker
	emit      func(events.Event)
}

func (a *taskActivity) stats(agentID string, now time.Time) engine.WorkStats {
	stats := a.durations.Stats(agentID, duration.DefaultWindowMS, now.UnixMilli())
	return engine.WorkStats{
		TotalWorkTime: stats.TotalWorkTime, TaskCount: int64(stats.TaskCount),
		AverageDuration: stats.AverageDuration, MaxDuration: stats.MaxDuration,
		FormattedTotalTime: stats.FormattedTotalTime, FormattedAverage: stats.FormattedAverage,
	}
}

// observe applies the session signal and records qualified completions in the
// same sampling pass. The caller holds the sampler mutex.
func (a *taskActivity) observe(snapshot *engine.Snapshot, process processSample, probe sessionprobe.Probe, recentWrite bool, now time.Time, holdSeconds float64) {
	id := snapshot.ID
	span := a.spans[id]
	if process.pid != span.pid || process.start != span.processStart {
		span = workSpan{pid: process.pid, processStart: process.start}
	}
	if span.started.After(now) {
		span.started = now
	}
	if span.lastSignal.After(now) {
		span.lastSignal = now
	}
	if signal := probe.Signal; signal != nil {
		snapshot.SubagentCount = probe.SubagentCount
		switch signal.Kind {
		case sessionprobe.SignalAttention:
			snapshot.CurrentAction = signal.Message
			snapshot.Level, snapshot.LevelLabel = "attention", "待确认"
			if signal.Fingerprint == "" {
				delete(a.spans, id)
				return
			}
			fresh, err := a.completed.rememberKind(id, "attention", signal.Fingerprint)
			if err != nil {
				log.Print("attention history could not be saved; keeping the in-memory identity")
			}
			if fresh {
				a.emitEvent(events.Event{ID: eventIdentity(id, "attention", signal.Fingerprint), AgentID: id, AgentName: snapshot.Name, EventType: "attention", Timestamp: now.UnixMilli(), Message: &signal.Message})
			}
			delete(a.spans, id)
			return
		case sessionprobe.SignalCompleted:
			if recentWrite {
				snapshot.Level, snapshot.LevelLabel = "completed", "已完成"
				if !span.started.IsZero() {
					/* The same gap rule as the working branch: a span that began before
					 * a silence longer than the hold window did not run continuously,
					 * so its length is not a work duration and must not be recorded. */
					seconds := now.Sub(span.started).Seconds()
					if !span.lastSignal.IsZero() && now.Sub(span.lastSignal).Seconds() > holdSeconds {
						seconds = 0
					}
					if a.recordCompletion(id, signal.Fingerprint, seconds, now) {
						a.emitEvent(events.Event{ID: eventIdentity(id, "completed", signal.Fingerprint), AgentID: id, AgentName: snapshot.Name, EventType: "completed", Timestamp: now.UnixMilli(), Duration: seconds})
					}
				}
				delete(a.spans, id)
				return
			}
		case sessionprobe.SignalActive:
			snapshot.CurrentAction = signal.Message
			snapshot.Level, snapshot.LevelLabel = "working", "工作中"
		}
	}

	if snapshot.Level == "working" {
		/* A reading gap is not work. The span clock only means "seen working
		 * continuously", so a silence longer than the hold window restarts it —
		 * otherwise a sleep or a paused sampler is billed as labour and every
		 * duration report inflates. The same rule the hung verdict already uses. */
		if !span.lastSignal.IsZero() && now.Sub(span.lastSignal).Seconds() > holdSeconds {
			span.started = time.Time{}
		}
		if span.started.IsZero() {
			span.started = now
		}
		span.lastSignal = now
		a.spans[id] = span
		return
	}
	if !span.lastSignal.IsZero() && now.Sub(span.lastSignal).Seconds() < holdSeconds {
		snapshot.Level, snapshot.LevelLabel = "working", "工作中"
		a.spans[id] = span
		return
	}
	delete(a.spans, id)
}

func (a *taskActivity) recordCompletion(agentID, fingerprint string, seconds float64, now time.Time) bool {
	if seconds < duration.MinTaskSeconds || fingerprint == "" {
		return false
	}
	added, err := a.completed.remember(agentID, fingerprint)
	if err != nil {
		log.Print("completion history could not be saved; keeping the in-memory identity")
	}
	if added {
		a.durations.Record(agentID, seconds, now.UnixMilli())
	}
	return added
}

func (a *taskActivity) emitEvent(event events.Event) {
	if a.emit != nil {
		a.emit(event)
	}
}
