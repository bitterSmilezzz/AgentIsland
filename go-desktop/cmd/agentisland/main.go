package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"agentisland.local/core/audit"
	"agentisland.local/core/events"
	"agentisland.local/core/forecast"
	"agentisland.local/core/layout"
	"agentisland.local/core/projectauth"
	"agentisland.local/core/remote"
	"agentisland.local/core/settings"
	"agentisland.local/core/skillspackage"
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
	var grandTotal *audit.Usage
	if total := state.GrandTotal; total != nil {
		converted := audit.Usage(*total)
		grandTotal = &converted
	}
	return audit.Markdown(auditSnapshots(state), history, grandTotal, now)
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
	// The connection probe borrows the keychain reader the notification path
	// already uses: one credential backend, not a second convention for the
	// same namespace.
	// A connection credential reference is an environment variable name — the
	// schema refuses any other kind — so the probe reads the process
	// environment. Reading the keychain here would look correct and never
	// resolve a stored reference.
	api.CredentialLookup = func(name string) (string, bool) { return os.LookupEnv(name) }
	if *receipt {
		api.OnSnapshot = func(tasks int) {
			fmt.Printf("UI_RECEIPT {\"command\":\"schedule_snapshot\",\"tasks\":%d}\n", tasks)
		}
	}

	app := application.New(desktopApplicationOptions(api, api.TaskEvents))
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
	// NOT-01's measurement lives with the running app, not only in tests: the
	// report is unknown until enough notifications have actually arrived.
	api.NotifyLatency = &uiassets.NotifyIntakeLatency{}
	if *settingsDir != "" && !*demo && !*motionSmoke {
		if err := api.TaskEvents.EnablePersistence(filepath.Join(*settingsDir, "notify-ledger.json")); err != nil {
			log.Printf("notification ledger disabled: %v", err)
		}
	}
	var agentHomePath string
	if *demo || *motionSmoke {
		api.TokenForecast = func() *forecast.Report {
			result := forecast.Evaluate(12080000, 0.84, api.SettingsSnapshot().DailyTokenBudget, time.Now())
			return &result
		}
	} else {
		home, _ := os.UserHomeDir()
		api.SourceCodexHome, agentHomePath = resolveHomes(*codexHome, *agentHome, home)
		api.SourceClaudeHome = *claudeHome
		if api.SourceClaudeHome == "" && agentHomePath != "" {
			api.SourceClaudeHome = filepath.Join(agentHomePath, ".claude")
		}
		api.Notifier = remote.NewNotifier()
	}
	bindLiveMonitor(api, agentHomePath)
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
		// Run returning an error means the platform loop never reached the
		// shutdown hook, so the ledger is closed here too. os.Exit skips deferred
		// work, which is why this cannot be a defer.
		closeNotifyLedger(api.TaskEvents)
		os.Exit(1)
	}
}
