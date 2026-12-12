package main

import (
	"log"
	"path/filepath"
	"syscall"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/audit"
	"agentisland.local/core/cleaner"
	"agentisland.local/core/forecast"
	"agentisland.local/core/otlp"
	"agentisland.local/core/plan"
	"agentisland.local/core/report"
	"agentisland.local/core/settings"
	"agentisland.local/core/tasks"
	"agentisland.local/core/trees"
	"agentisland.local/desktop/internal/engine"
	"agentisland.local/desktop/internal/uiassets"
)

// tokenForecast uses the same enabled usage sources as the analysis page. A
// missing source invalidates the projection, while measured zero still counts.
func (s *processSampler) tokenForecast(state engine.State, current settings.Settings, now time.Time) *forecast.Report {
	sources := s.usageSources(current.DisabledAgents)
	if len(sources) == 0 {
		return nil
	}
	usage := make(map[string]*engine.TokenUsage, len(state.Snapshots))
	for _, snapshot := range state.Snapshots {
		usage[snapshot.ID] = snapshot.TokenUsage
	}
	var tokens int64
	var cost float64
	for _, source := range sources {
		measured := usage[source.ID]
		if measured == nil {
			return nil
		}
		tokens += measured.Tokens24h
		cost += measured.Cost24h
	}
	result := forecast.Evaluate(tokens, cost, current.DailyTokenBudget, now)
	return &result
}

// terminateRefusal names why this pid must not be signalled, or "" when it may be.
//
// It is a function rather than inline code so the decision can be exercised
// without a window: every branch below is a way the wrong process could be killed,
// and the interface tells the user to press this button.
func terminateRefusal(profile agents.AgentProfile, pid int, read func() ([]processSample, time.Time), argv func(int) []string) string {
	if pid < cleaner.MinTargetPID {
		return "进程号无效"
	}
	samples, _ := read()
	for _, sample := range samples {
		if sample.pid != pid {
			continue
		}
		// A zombie has already exited: the receipt must not claim a kill that had
		// nothing to kill.
		if sample.zombie {
			return "进程已退出"
		}
		// The argv match is what keeps this from killing an unrelated process that
		// reused the pid.
		if !cleaner.ProfileMatchesArgv(profile, sample.name, sample.path, argv(pid)) {
			return "进程与档案不匹配"
		}
		return ""
	}
	return "未找到该进程"
}

func bindLiveMonitor(api *uiassets.API, agentHomePath string) {
	var sampler *processSampler
	var liveState func() engine.State
	if !api.Demo {
		sampler = newProcessSampler(api.SourceCodexHome, agentHomePath)
		sampler.claudeHome = api.SourceClaudeHome
		sampler.bindEventQueue(api.TaskEvents)
		sampler.notifyOutbound = api.RemoteEvent
		if api.TasksPath != "" {
			// Both consumers share a lazy resolver set before the sampler and HTTP bridge run.
			captures := func() *plan.Store {
				runtime, err := api.ClaudePlanRuntimeForSampler()
				if err != nil {
					return nil
				}
				return runtime.Captures()
			}
			sampler.planCaptures = captures
			api.PlanCaptures = captures
		}
		api.EngineReport = func(agentID string) any {
			if sampler == nil {
				return nil
			}
			report := sampler.tokenReport(agentID, api.SettingsSnapshot().DisabledAgents)
			if agentID != "" && report.Usage == nil {
				return nil
			}
			return report
		}
		if api.SettingsDir != "" {
			history, err := openCompletionHistory(filepath.Join(api.SettingsDir, "dedup-state.json"))
			if err != nil {
				log.Print("completion history unreadable; persistence disabled")
			}
			sampler.taskActivity.completed = history
		}
		state := func() engine.State {
			current := api.SettingsSnapshot()
			result := sampler.snapshotState(current)
			if api.TaskEvents != nil {
				result.LatestEvent, result.PendingEvents, result.EventNavigation = api.TaskEvents.Snapshot()
				result.NotifyPersistence = api.TaskEvents.PersistenceStatus()
				result.NotifyRestored = int64(api.TaskEvents.RestoredCount())
				stats := api.TaskEvents.Stats()
				result.NotifyDuplicates = int64(stats.Duplicates)
				result.NotifyConflicts = int64(stats.Conflicts)
				result.NotifyEvicted = int64(stats.Evicted)
				result.NotifyUnacked = result.PendingEvents
				if result.LatestEvent != nil {
					result.NotifyUnacked++
				}
			}
			if api.Notifier != nil {
				result.NotifyOutbound = api.Notifier.LatencySummary()
			}
			return result
		}
		liveState = state
		api.EngineState = func() any { return state() }
		api.TokenForecast = func() *forecast.Report {
			current := api.SettingsSnapshot()
			return sampler.tokenForecast(sampler.snapshotState(current), current, time.Now())
		}
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for range ticker.C {
				snapshot := state()
				if api.TasksPath != "" {
					now := time.Now()
					current := api.SettingsSnapshot()
					var choices []tasks.ObservedChoice
					for _, agent := range []string{"codex", "claude"} {
						if choice := sampler.taskChoice(agent, snapshot, current, now); choice != nil {
							choices = append(choices, *choice)
						}
					}
					api.PublishTaskObservations(choices, now.UnixMilli())
				}
				api.Publish("engine://tick", snapshot)
			}
		}()
	}
	api.AuditCSV = func() audit.Export {
		if liveState == nil {
			return audit.Export{}
		}
		return audit.CSV(auditSnapshots(liveState()), time.Now())
	}
	api.AuditMarkdown = func() audit.Export {
		if liveState == nil {
			return audit.Export{}
		}
		return auditMarkdown(liveState(), api.TaskEvents, time.Now())
	}
	api.TerminateAgent = func(agent string, pid *int) uiassets.TerminateReceipt {
		// Every refusal names itself. The interface tells the user to reset a
		// hung agent, so a silent no-op would read as "done" when nothing was.
		if pid == nil {
			return uiassets.TerminateReceipt{Reason: "没有进程号"}
		}
		if *pid < cleaner.MinTargetPID {
			return uiassets.TerminateReceipt{Reason: "进程号无效"}
		}
		if sampler == nil {
			return uiassets.TerminateReceipt{Reason: "采样器不可用"}
		}
		var profile *agents.AgentProfile
		for _, candidate := range agents.BuiltinProfiles() {
			if candidate.ID == agent {
				profile = &candidate
				break
			}
		}
		if profile == nil {
			return uiassets.TerminateReceipt{Reason: "未知档案"}
		}
		// A fresh table, not the sampler's snapshot. The snapshot is up to two
		// seconds old, and that window is exactly where a pid gets reused -- the
		// same hazard clean's Plan handles by comparing two tables. Without this,
		// this button would be a second, weaker knife: it would match a profile
		// against a process that has already been replaced.
		refusal := terminateRefusal(*profile, *pid, readProcessSamples, readProcessArgs)
		if refusal != "" {
			return uiassets.TerminateReceipt{Reason: refusal}
		}
		cleaner.Terminate(*pid, func(target, signal int) error { return syscall.Kill(target, syscall.Signal(signal)) }, processIsAlive, 300*time.Millisecond)
		// processIsAlive, not kill(pid, 0): a process that exited and has not been
		// collected yet is a zombie, and the raw probe reports it as running -- so
		// this receipt would claim a kill failed when it actually worked.
		if processIsAlive(*pid) {
			return uiassets.TerminateReceipt{Reason: "已发送终止信号，进程仍在运行"}
		}
		return uiassets.TerminateReceipt{Terminated: true, Reason: "已终止"}
	}
	api.ExportOTLP = func(endpoint string) (otlp.Receipt, error) {
		if liveState == nil {
			return otlp.Receipt{}, otlp.ErrUnavailable
		}
		state := liveState()
		running := uint32(0)
		for _, snap := range state.Snapshots {
			if snap.PID != nil {
				running++
			}
		}
		snapshot := otlp.Snapshot{AgentsRunning: running, PendingEvents: state.PendingEvents, Version: api.Version}
		if total := state.GrandTotal; total != nil {
			snapshot.TokensTotal, snapshot.CostTotal = total.TokensTotal, total.CostTotal
		} else {
			// A partial machine total would be exported as a measured zero.
			snapshot.TotalsUnknown = true
		}
		return otlp.Export(endpoint, snapshot, time.Now())
	}
	api.TokenReportCSV = func(rangeValue string) report.Export {
		if sampler == nil {
			return report.Export{}
		}
		return report.CSV(sampler.tokenTimeline(rangeValue), time.Now())
	}
	api.TokenReportMarkdown = func(rangeValue string) report.Export {
		if sampler == nil {
			return report.Export{}
		}
		timeline := sampler.tokenTimeline(rangeValue)
		grandTokens := int64(0)
		grandCost := 0.0
		if liveState != nil {
			if total := liveState().GrandTotal; total != nil {
				grandTokens, grandCost = total.TokensTotal, total.CostTotal
			}
		}
		return report.Markdown(timeline, grandTokens, grandCost, time.Now())
	}
	api.AgentTree = func(agent string) (trees.Report, bool) {
		if sampler == nil || liveState == nil {
			return trees.Report{}, false
		}
		for _, snap := range liveState().Snapshots {
			if snap.ID == agent && snap.PID != nil {
				return sampler.tree(uint32(*snap.PID)), true
			}
		}
		return trees.Report{}, false
	}
}
