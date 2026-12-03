package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/audit"
	"agentisland.local/core/cleaner"
	"agentisland.local/core/events"
	"agentisland.local/core/forecast"
	"agentisland.local/core/layout"
	"agentisland.local/core/otlp"
	"agentisland.local/core/plan"
	"agentisland.local/core/projectauth"
	"agentisland.local/core/remote"
	"agentisland.local/core/report"
	"agentisland.local/core/settings"
	"agentisland.local/core/skillspackage"
	"agentisland.local/core/tasks"
	"agentisland.local/core/trees"
	"agentisland.local/desktop/internal/engine"
	"agentisland.local/desktop/internal/layoutnative"
	"agentisland.local/desktop/internal/uiassets"
	appversion "agentisland.local/desktop/internal/version"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// The packager stamps packageVersion from VERSION through the Go linker.
// An empty stamp identifies a source build and keeps its explicit preview paths.
var packageVersion string

func currentVersion() string {
	if packageVersion != "" {
		return packageVersion
	}
	return appversion.Version
}

func auditSnapshots(state engine.State) []audit.Snapshot {
	snapshots := make([]audit.Snapshot, 0, len(state.Snapshots))
	for _, snap := range state.Snapshots {
		cpu := snap.CPUPercent
		var usage *audit.Usage
		if snap.TokenUsage != nil {
			usage = &audit.Usage{Tokens24h: snap.TokenUsage.Tokens24h, TokensTotal: snap.TokenUsage.TokensTotal, Cost24h: snap.TokenUsage.Cost24h, CostTotal: snap.TokenUsage.CostTotal, CostEstimated: snap.TokenUsage.CostEstimated}
		}
		snapshots = append(snapshots, audit.Snapshot{ID: snap.ID, Name: snap.Name, Level: snap.Level, LevelLabel: snap.LevelLabel, ProvenanceSuffix: snap.ProvenanceSuffix, MemoryText: snap.MemoryText, PID: snap.PID, CPUPercent: &cpu, MemoryBytes: snap.MemoryBytes, Health: audit.Health{Score: snap.Health.Score, GradeLabel: snap.Health.GradeLabel, Suggestion: snap.Health.Suggestion}, TokenUsage: usage, Observability: audit.Observability{Code: snap.Observability.Code, Summary: snap.Observability.Summary, Evidence: snap.Observability.Evidence}})
	}
	return snapshots
}

func auditMarkdown(state engine.State, queue *events.Queue, now time.Time) audit.Export {
	var history []audit.Event
	if queue != nil {
		recent := queue.Recent()
		history = make([]audit.Event, 0, len(recent))
		for _, event := range recent {
			history = append(history, audit.Event{
				ID: event.ID, AgentID: event.AgentID, AgentName: event.AgentName,
				EventType: event.EventType, Timestamp: event.Timestamp, Duration: event.Duration,
				Message: event.Message, Detail: event.Detail,
			})
		}
	}
	grandTotal := audit.Usage(state.GrandTotal)
	return audit.Markdown(auditSnapshots(state), history, &grandTotal, now)
}

func resolveHomes(codexHome, agentHome, home string) (string, string) {
	codex := codexHome
	agent := agentHome
	if home == "" {
		return codex, agent
	}
	if codex == "" {
		codex = filepath.Join(home, ".codex")
	}
	if agent == "" {
		agent = home
	}
	return codex, agent
}

func main() {
	// Subcommands come from one table (cli.go) so the entry capability matrix can
	// be checked against the dispatch instead of against prose. Anything that is
	// not a subcommand falls through to the window's own flag parsing.
	if command, rest, ok := selectDesktopCommand(os.Args[1:]); ok {
		os.Exit(command.Run(rest))
	}
	store := flag.String("schedule-store", "", "explicit v1 schedule store for this preview")
	receipt := flag.Bool("ui-receipt", false, "print a JSON receipt after the page reaches the backend")
	shell := flag.String("shell", "workbench", "window shell: island, sidebar or workbench")
	route := flag.String("boot-route", "", "workbench page the UI opens first (e.g. schedules or todo)")
	todosDir := flag.String("todos-dir", "", "explicit directory for todos.json")
	settingsDir := flag.String("settings-dir", "", "explicit directory for settings.json")
	promptsLibrary := flag.String("prompts-library", "", "explicit path to prompts.v1.json")
	connectionsStore := flag.String("connections-store", "", "explicit path to connections.v1.json")
	layoutRules := flag.String("layout-rules", "", "explicit path to window-layouts.v1.json")
	layoutJournal := flag.String("layout-journal", "", "explicit path to window-layout-history.v1.json")
	providerDir := flag.String("provider-dir", "", "explicit provider store directory")
	exportDir := flag.String("export-dir", "", "explicit export destination directory")
	instructionBackupsDir := flag.String("instruction-backups-dir", "", "explicit instruction backup directory")
	codexHome := flag.String("codex-home", "", "explicit Codex home directory")
	agentHome := flag.String("agent-home", "", "explicit user home for skill roots")
	claudeHome := flag.String("claude-home", "", "explicit .claude directory for plan capture (defaults to ~/.claude)")
	launchDir := flag.String("launch-agent-dir", "", "explicit LaunchAgents directory for login items")
	launchctl := flag.String("launchctl", "/bin/launchctl", "launchctl executable used by login items")
	tasksStore := flag.String("tasks-store", "", "explicit path to tasks.v1.json")
	chiefResourcesStore := flag.String("chief-resources-store", "", "explicit path to chief-resources.v1.json")
	workspacesStore := flag.String("workspaces-store", "", "explicit path to workspaces.v1.json")
	motionSmoke := flag.Bool("motion-smoke", false, "run the explicit visible motion probe once")
	motionEdge := flag.String("motion-edge", "top", "probe dock edge: top, bottom, left or right")
	demo := flag.Bool("demo", false, "boot the synthetic demo layout")
	expand := flag.Bool("expand", false, "boot expanded")
	flag.Parse()
	if *shell != "island" && *shell != "sidebar" && *shell != "workbench" {
		fmt.Fprintf(os.Stderr, "unknown shell %q\n", *shell)
		os.Exit(2)
	}

	if *motionSmoke {
		*shell = "island"
		edge := *motionEdge
		switch edge {
		case "top", "bottom", "left", "right":
		default:
			edge = "top"
		}
		*motionEdge = edge
		dir, err := os.MkdirTemp("", "agentisland-motion-*")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if *settingsDir == "" {
			*settingsDir = filepath.Join(dir, "settings")
		}
		settingsStore := settings.NewStore(*settingsDir)
		current := settings.Default()
		current.DockEdge = edge
		current.ShellMode = "island"
		current.HideDockedSliver = false
		if err := settingsStore.Save(current); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if *store == "" {
			*store = filepath.Join(dir, "schedules.json")
		}
	}
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected positional arguments")
		os.Exit(2)
	}
	if *store == "" && packageVersion != "" {
		configDir, err := os.UserConfigDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "AgentIsland data directory unavailable: %v\n", err)
			os.Exit(2)
		}
		root := filepath.Join(configDir, "AgentIsland Go")
		defaults := []struct {
			path *string
			name string
		}{
			{store, "schedules.v1.json"},
			{settingsDir, "settings"},
			{todosDir, "todos"},
			{tasksStore, "tasks.v1.json"},
			{chiefResourcesStore, "chief-resources.v1.json"},
			{promptsLibrary, "prompts.v1.json"},
			{connectionsStore, "connections.v1.json"},
			{layoutRules, "window-layouts.v1.json"},
			{layoutJournal, "window-layout-history.v1.json"},
			{providerDir, "providers"},
			{exportDir, "exports"},
			{instructionBackupsDir, "instruction-backups"},
			{workspacesStore, "workspaces.v1.json"},
		}
		for _, entry := range defaults {
			if *entry.path == "" {
				*entry.path = filepath.Join(root, entry.name)
			}
		}
	}
	if *store == "" {
		fmt.Fprintln(os.Stderr, "an explicit --schedule-store is required for the Go desktop preview")
		os.Exit(2)
	}
	api := &uiassets.API{Store: *store, BootRoute: *route, TodosDir: *todosDir, SettingsDir: *settingsDir, PromptsLibrary: *promptsLibrary, WorkspacesPath: *workspacesStore, ConnectionsPath: *connectionsStore, LayoutRulesPath: *layoutRules, LayoutJournalPath: *layoutJournal, TasksPath: *tasksStore, ChiefResourcesPath: *chiefResourcesStore, ProviderDir: *providerDir, ExportDir: *exportDir, InstructionBackupsDir: *instructionBackupsDir, CodexHome: *codexHome, AgentHome: *agentHome, ClaudeHome: *claudeHome, Version: currentVersion()}
	if *receipt {
		api.OnSnapshot = func(tasks int) {
			fmt.Printf("UI_RECEIPT {\"command\":\"schedule_snapshot\",\"tasks\":%d}\n", tasks)
		}
	}

	app := application.New(application.Options{
		Name:        "AgentIsland",
		Description: "Agent 会话灵动岛监控器",
		Assets:      application.AssetOptions{Handler: uiassets.Handler(api)},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})
	app.Window.NewWithOptions(shellWindowOptions(*shell))
	api.Window = wailsWindow{app: app, name: *shell}
	api.Workbench = wailsWindow{app: app, name: "workbench"}
	api.Login = newLaunchdLogin(loginAgentsDir(*launchDir), *launchctl)
	api.LayoutAccess = newLayoutAccess()
	api.Layout = layout.NewStore()
	api.LayoutEnumerate = func() (uiassets.LayoutProbe, error) {
		probe, err := layoutnative.Enumerate(nil)
		if err != nil {
			return uiassets.LayoutProbe{}, err
		}
		return uiassets.LayoutProbe{Displays: probe.Displays, Windows: probe.Windows, Warnings: probe.Warnings, Handles: probe.Handles}, nil
	}
	if *agentHome != "" {
		api.SkillPackages = skillspackage.NewStore(*agentHome)
		api.SkillPicker = newSkillPicker(app, *shell)
	}
	if *settingsDir != "" && *tasksStore != "" && !*demo && !*motionSmoke {
		api.ProjectAuth = projectauth.NewConsentService(projectauth.NewStore(*settingsDir))
		api.ProjectPicker = newSkillPicker(app, *shell)
	}
	api.Frames = wailsFrames{app: app, name: *shell}
	api.LaunchSession = launchSession
	api.Demo = *demo || *motionSmoke
	api.Expand = *expand || *motionSmoke
	api.MotionEdge = *motionEdge
	api.TaskEvents = events.NewQueue()
	if *settingsDir != "" && !*demo && !*motionSmoke {
		if err := api.TaskEvents.EnablePersistence(filepath.Join(*settingsDir, "notify-ledger.json")); err != nil {
			log.Printf("notification ledger disabled: %v", err)
		}
	}
	var sampler *processSampler
	var liveState func() engine.State
	if *demo || *motionSmoke {
		api.TokenForecast = func() forecast.Report {
			return forecast.Evaluate(12080000, 0.84, api.SettingsSnapshot().DailyTokenBudget, time.Now())
		}
	} else {
		api.TokenForecast = func() forecast.Report {
			current := api.EngineState()
			if state, ok := current.(engine.State); ok {
				return forecast.Evaluate(state.GrandTotal.Tokens24h, state.GrandTotal.Cost24h, api.SettingsSnapshot().DailyTokenBudget, time.Now())
			}
			return forecast.Evaluate(0, 0, api.SettingsSnapshot().DailyTokenBudget, time.Now())
		}
	}
	if !*demo && !*motionSmoke {
		home, _ := os.UserHomeDir()
		codexHomePath, agentHomePath := resolveHomes(*codexHome, *agentHome, home)
		api.SourceCodexHome = codexHomePath
		api.SourceClaudeHome = *claudeHome
		if api.SourceClaudeHome == "" && agentHomePath != "" {
			api.SourceClaudeHome = filepath.Join(agentHomePath, ".claude")
		}
		sampler = newProcessSampler(codexHomePath, agentHomePath)
		sampler.claudeHome = api.SourceClaudeHome
		sampler.bindEventQueue(api.TaskEvents)
		api.Notifier = remote.NewNotifier()
		sampler.notifyOutbound = api.RemoteEvent
		api.EngineReport = func(agentID string) any {
			if sampler == nil {
				return nil
			}
			sampler.disabledAgents = api.SettingsSnapshot().DisabledAgents
			report := sampler.tokenReport(agentID)
			if agentID != "" && report.Usage.TokensTotal == 0 && report.Usage.Tokens24h == 0 && len(report.Models24h) == 0 {
				return nil
			}
			return report
		}
		if *settingsDir != "" {
			history, err := openCompletionHistory(filepath.Join(*settingsDir, "dedup-state.json"))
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
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for range ticker.C {
				snapshot := state()
				if api.TasksPath != "" {
					now := time.Now()
					current := api.SettingsSnapshot()
					captures := func() *plan.Store {
						runtime, err := api.ClaudePlanRuntimeForSampler()
						if err != nil {
							return nil
						}
						return runtime.Captures()
					}
					sampler.planCaptures = captures
					api.PlanCaptures = captures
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
		hit, ok := sampler.locate(*pid)
		if !ok {
			return uiassets.TerminateReceipt{Reason: "未找到该进程"}
		}
		// The argv match is what keeps this from killing an unrelated process
		// that happened to reuse the pid.
		if !cleaner.ProfileMatchesArgv(*profile, hit.Name, hit.Path, readProcessArgs(*pid)) {
			return uiassets.TerminateReceipt{Reason: "进程与档案不匹配"}
		}
		alive := func(target int) bool { return syscall.Kill(target, 0) == nil }
		cleaner.Terminate(*pid, func(target, signal int) error { return syscall.Kill(target, syscall.Signal(signal)) }, alive, 300*time.Millisecond)
		if alive(*pid) {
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
		return otlp.Export(endpoint, otlp.Snapshot{TokensTotal: state.GrandTotal.TokensTotal, CostTotal: state.GrandTotal.CostTotal, AgentsRunning: running, PendingEvents: state.PendingEvents, Version: api.Version}, time.Now())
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
			grandTokens = liveState().GrandTotal.TokensTotal
			grandCost = liveState().GrandTotal.CostTotal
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
	if *motionSmoke {
		api.MotionEnabled = true
		api.MotionStarted = &atomic.Bool{}
		api.MotionWindow = wailsMotionWindow{app: app, name: "island"}
		api.MotionFinish = func(passed bool) {
			if passed {
				os.Exit(0)
			}
			os.Exit(2)
		}
		go scheduleMotionProbe(app, api.MotionStarted)
	}
	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
