package uiassets

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"agentisland.local/core/agents"
	"agentisland.local/core/audit"
	"agentisland.local/core/capabilities"
	"agentisland.local/core/chiefresource"
	"agentisland.local/core/connections"
	"agentisland.local/core/events"
	"agentisland.local/core/forecast"
	"agentisland.local/core/layout"
	"agentisland.local/core/layoutstore"
	"agentisland.local/core/mcp"
	"agentisland.local/core/otlp"
	"agentisland.local/core/plan"
	"agentisland.local/core/projectauth"
	"agentisland.local/core/prompts"
	"agentisland.local/core/provider"
	"agentisland.local/core/remote"
	"agentisland.local/core/render"
	"agentisland.local/core/report"
	"agentisland.local/core/schedule"
	"agentisland.local/core/sessioncatalog"
	"agentisland.local/core/settings"
	"agentisland.local/core/skills"
	"agentisland.local/core/skillspackage"
	"agentisland.local/core/tasks"
	"agentisland.local/core/todos"
	"agentisland.local/core/toolbudget"
	"agentisland.local/core/trees"
	"agentisland.local/core/update"
	"agentisland.local/core/workspaces"
	"agentisland.local/desktop/internal/selftest"
)

//go:embed all:assets
var files embed.FS

//go:embed shim.js
var shim []byte

const shimTag = "<script src=\"/shim.js\"></script>"

// WindowControl is the native window surface the HTTP API may drive. The
// Wails shell implements it; tests substitute a recorder so the contract is
// verified without a GUI.
type WindowControl interface {
	Visible() bool
	Show()
	Hide()
	// Destroy releases the native window so a later Show can recreate it.
	Destroy()
	// Exists reports whether the native window currently exists.
	Exists() bool
}

// API handles the workbench commands currently implemented by Go.
type API struct {
	Store string
	Now   func() time.Time
	// Presence overrides the native idle/sleep probes. It keeps the away
	// decision testable: the real probes follow the user's keyboard and
	// mouse, so a gate that reads them only passes while nobody touches
	// the machine.
	Presence        func() remote.Presence
	OnSnapshot      func(int)
	BootRoute       string
	TodosDir        string
	SettingsDir     string
	PromptsLibrary  string
	ToolProfiles    []toolbudget.Profile
	ToolUsage       toolbudget.Usage
	WorkspacesPath  string
	ConnectionsPath string
	// CredentialLookup resolves a connection credential reference. The schema
	// only accepts an environment variable name as a reference, so the natural
	// implementation reads the process environment; it is a field so the probe's
	// credential source stays injectable for tests.
	CredentialLookup      connections.KeychainLookup
	LayoutRulesPath       string
	LayoutJournalPath     string
	TasksPath             string
	ChiefResourcesPath    string
	ProviderDir           string
	CodexHome             string
	SourceCodexHome       string
	SourceClaudeHome      string
	ExportDir             string
	InstructionBackupsDir string
	AgentHome             string
	ClaudeHome            string
	Version               string
	claudeMu              sync.Mutex
	claudeRuntime         *plan.Runtime
	// PlanCaptures is supplied by the shell. It returns the enabled capture
	// cache only while opt-in capture is running.
	PlanCaptures    func() *plan.Store
	ProjectAuth     *projectauth.ConsentService
	Notifier        *remote.Notifier
	ProjectPicker   SkillPicker
	UpdateState     update.CommandState
	Logf            func(string)
	Window          WindowControl
	Workbench       WindowControl
	Frames          FrameControl
	Login           LoginControl
	LayoutAccess    LayoutAccess
	Layout          *layout.Store
	LayoutEnumerate func() (LayoutProbe, error)
	MotionEnabled   bool
	MotionStarted   *atomic.Bool
	MotionWindow    MotionWindow
	MotionFinish    func(passed bool)
	MotionEdge      string
	EngineState     func() any
	EngineReport    func(agentID string) any
	TokenForecast   func() *forecast.Report
	AgentTree       func(agent string) (trees.Report, bool)
	TaskEvents      *events.Queue
	// NotifyLatency is the HTTP-accept-to-enqueue measurement NOT-01 asks for.
	// Nil is a valid state: no samples then, and the report says unknown.
	NotifyLatency       *NotifyIntakeLatency
	AuditCSV            func() audit.Export
	AuditMarkdown       func() audit.Export
	TokenReportCSV      func(rangeValue string) report.Export
	TokenReportMarkdown func(rangeValue string) report.Export
	TerminateAgent      func(agent string, pid *int) TerminateReceipt
	ExportOTLP          func(endpoint string) (otlp.Receipt, error)
	Demo                bool
	Expand              bool
	SkillPackages       *skillspackage.Store
	SkillPicker         SkillPicker
	Lease               WorkbenchLease
	After               func(time.Duration, func()) LeaseTimer
	LaunchSession       func(agents.Target) error
	ObservedSources     tasks.ObservedSources
	projectedTaskFile   os.FileInfo
	projectedTaskEvents []string
	Events              eventHub
	sessionCatalog      sessioncatalog.Store
}

// Store commands read-modify-write their files. Rust serialises those with a
// per-store mutex; without the same guarantee two rapid writes from the UI
// can drop one another (the browser regression caught exactly that).
var storeMu sync.Mutex

type invokeRequest struct {
	Cmd  string
	Args json.RawMessage
}

// Handler adapts the API for the Wails asset server.

func reportRange(body json.RawMessage) string {
	var arguments struct {
		Range string `json:"range"`
	}
	if err := json.Unmarshal(body, &arguments); err != nil {
		return "day"
	}
	switch arguments.Range {
	case "week", "month", "day":
		return arguments.Range
	default:
		return "day"
	}
}

func Handler(api *API) http.Handler { return api.Routes() }

func (a *API) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/invoke", a.invoke)
	mux.HandleFunc("/api/events", a.events)
	mux.HandleFunc("/shim.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(shim)
	})
	sub, err := fs.Sub(files, "assets")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			fileServer.ServeHTTP(w, r)
			return
		}
		data, err := fs.ReadFile(files, "assets/index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		page := strings.Replace(string(data), "</head>", shimTag+"</head>", 1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
	return mux
}

// expectedRevisionOf reads the caller's expected revision. The second result
// reports whether the caller supplied one at all: a command without it must
// not be treated as a no-op just because both revisions happen to be zero.
func expectedRevisionOf(request invokeRequest) (uint64, bool, error) {
	var args map[string]json.RawMessage
	if err := json.Unmarshal(request.Args, &args); err != nil {
		return 0, false, nil
	}
	raw, ok := args["expectedRevision"]
	if !ok {
		return 0, false, nil
	}
	var revision uint64
	if err := json.Unmarshal(raw, &revision); err != nil {
		return 0, true, tasks.Error{Code: "invalid_input", Message: "invalid task revision"}
	}
	return revision, true, nil
}

func (a *API) taskEdit(request invokeRequest) (tasks.Data, error) {
	var args map[string]json.RawMessage
	if err := json.Unmarshal(request.Args, &args); err != nil {
		return tasks.Data{}, tasks.Error{Code: "invalid_input", Message: "invalid task arguments"}
	}
	store := tasks.WriteStore{Path: a.TasksPath}
	revision := uint64(0)
	if raw, ok := args["expectedRevision"]; ok {
		if err := json.Unmarshal(raw, &revision); err != nil {
			return tasks.Data{}, tasks.Error{Code: "invalid_input", Message: "invalid task revision"}
		}
		delete(args, "expectedRevision")
	}
	now := a.now().UnixMilli()
	stringArg := func(name string) (string, bool, error) {
		raw, ok := args[name]
		if !ok || string(raw) == "null" {
			return "", false, nil
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", false, tasks.Error{Code: "invalid_input", Message: "invalid task arguments"}
		}
		return value, true, nil
	}
	require := func(name string) (string, error) {
		value, present, err := stringArg(name)
		if err != nil {
			return "", err
		}
		if !present || value == "" {
			return "", tasks.Error{Code: "invalid_input", Message: "invalid task arguments"}
		}
		return value, nil
	}
	switch request.Cmd {
	case "task_create", "task_update", "task_project_create":
		titleKey := "title"
		if request.Cmd == "task_project_create" {
			titleKey = "name"
		}
		name, err := require(titleKey)
		if err != nil {
			return tasks.Data{}, err
		}
		var project *string
		if request.Cmd != "task_project_create" {
			value, present, err := stringArg("projectId")
			if err != nil {
				return tasks.Data{}, err
			}
			if present {
				project = &value
			}
		}
		if request.Cmd == "task_create" {
			return store.Create(name, project, revision, now)
		}
		if request.Cmd == "task_project_create" {
			return store.ProjectCreate(name, revision)
		}
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		return store.Update(id, name, project, revision, now)
	case "task_archive":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		archived := false
		if raw, ok := args["archived"]; ok {
			if err := json.Unmarshal(raw, &archived); err != nil {
				return tasks.Data{}, tasks.Error{Code: "invalid_input", Message: "invalid task arguments"}
			}
		}
		return store.Archive(id, archived, revision, now)
	case "task_link_source":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		agent, err := require("agent")
		if err != nil {
			return tasks.Data{}, err
		}
		session, err := require("sessionId")
		if err != nil {
			return tasks.Data{}, err
		}
		linked, err := a.ObservedSources.LinkSource(agent, session)
		if err != nil {
			return tasks.Data{}, err
		}
		return store.Link(id, linked, revision, now)
	case "task_mark_handled":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		runID, err := require("runId")
		if err != nil {
			return tasks.Data{}, err
		}
		attentionID, err := require("attentionId")
		if err != nil {
			return tasks.Data{}, err
		}
		return store.Handled(id, runID, attentionID, revision, now)
	case "task_record_progress":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		status, err := require("status")
		if err != nil {
			return tasks.Data{}, err
		}
		kind, hasKind, err := stringArg("kind")
		if err != nil {
			return tasks.Data{}, err
		}
		var kindPointer *string
		if hasKind {
			kindPointer = &kind
		}
		title, hasTitle, err := stringArg("artifactTitle")
		if err != nil {
			return tasks.Data{}, err
		}
		var titlePointer *string
		if hasTitle {
			titlePointer = &title
		}
		content, hasContent, err := stringArg("artifactContent")
		if err != nil {
			return tasks.Data{}, err
		}
		var contentPointer *string
		if hasContent {
			contentPointer = &content
		}
		return store.RecordProgress(id, status, kindPointer, titlePointer, contentPointer, revision, now)
	case "task_record_artifact_version":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		artifactID, err := require("artifactId")
		if err != nil {
			return tasks.Data{}, err
		}
		title, err := require("artifactTitle")
		if err != nil {
			return tasks.Data{}, err
		}
		content, hasContent, err := stringArg("artifactContent")
		if err != nil {
			return tasks.Data{}, err
		}
		if !hasContent {
			return tasks.Data{}, tasks.Error{Code: "invalid_input", Message: "invalid task arguments"}
		}
		return store.RecordArtifactVersion(id, artifactID, title, content, revision, now)
	case "task_restore_artifact_version":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		artifactID, err := require("artifactId")
		if err != nil {
			return tasks.Data{}, err
		}
		return store.RestoreArtifactVersion(id, artifactID, revision, now)
	case "task_artifact_checklist_add":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		artifactID, err := require("artifactId")
		if err != nil {
			return tasks.Data{}, err
		}
		title, err := require("title")
		if err != nil {
			return tasks.Data{}, err
		}
		return store.ChecklistAdd(id, artifactID, title, revision, now)
	case "task_artifact_checklist_mark":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		artifactID, err := require("artifactId")
		if err != nil {
			return tasks.Data{}, err
		}
		itemID, err := require("itemId")
		if err != nil {
			return tasks.Data{}, err
		}
		status, err := require("status")
		if err != nil {
			return tasks.Data{}, err
		}
		return store.ChecklistMark(id, artifactID, itemID, status, revision, now)
	case "task_board_change_status":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		sourceColumn, err := require("sourceColumn")
		if err != nil {
			return tasks.Data{}, err
		}
		targetColumn, err := require("targetColumn")
		if err != nil {
			return tasks.Data{}, err
		}
		status, err := require("status")
		if err != nil {
			return tasks.Data{}, err
		}
		kind, hasKind, err := stringArg("kind")
		if err != nil {
			return tasks.Data{}, err
		}
		var kindPointer *string
		if hasKind {
			kindPointer = &kind
		}
		return store.BoardChangeStatus(id, tasks.BoardColumn(sourceColumn), tasks.BoardColumn(targetColumn), status, kindPointer, revision, now)
	case "task_board_move_project":
		id, err := require("id")
		if err != nil {
			return tasks.Data{}, err
		}
		sourceColumn, err := require("sourceColumn")
		if err != nil {
			return tasks.Data{}, err
		}
		project, hasProject, err := stringArg("projectId")
		if err != nil {
			return tasks.Data{}, err
		}
		var projectPointer *string
		if hasProject {
			projectPointer = &project
		}
		return store.BoardMoveProject(id, tasks.BoardColumn(sourceColumn), projectPointer, revision, now)
	case "task_project_delete":
		projectID, err := require("projectId")
		if err != nil {
			return tasks.Data{}, err
		}
		return a.deleteTaskProject(store, projectID, revision)
	case "task_project_dependencies_update":
		projectID, err := require("projectId")
		if err != nil {
			return tasks.Data{}, err
		}
		raw, ok := args["dependencies"]
		if !ok {
			return tasks.Data{}, tasks.Error{Code: "invalid_input", Message: "invalid task arguments"}
		}
		var dependencies []string
		if err := json.Unmarshal(raw, &dependencies); err != nil {
			return tasks.Data{}, tasks.Error{Code: "invalid_input", Message: "invalid task arguments"}
		}
		return store.ProjectDependenciesUpdate(projectID, dependencies, revision)
	}
	return tasks.Data{}, tasks.Error{Code: "invalid_input", Message: "unknown task command"}
}

func (a *API) openSession(w http.ResponseWriter, target agents.Target) {
	if a.LaunchSession == nil {
		writeError(w, http.StatusServiceUnavailable, "当前构建未接入工具会话跳转")
		return
	}
	if err := a.LaunchSession(target); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, target)
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *API) invoke(w http.ResponseWriter, r *http.Request) {
	var intakeStartedAt time.Time
	if a.NotifyLatency != nil {
		intakeStartedAt = a.now()
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "invoke requires application/json")
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeError(w, http.StatusForbidden, "invoke requires a same-site request")
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	var request invokeRequest
	if err := decoder.Decode(&request); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeError(w, http.StatusBadRequest, "invoke body is not valid json")
		return
	}
	switch request.Cmd {
	case "redact_preview", "provider_read_models", "update_check", "session_catalog_read", "session_catalog_open", "task_sources", "session_open_observed", "task_artifact_content",
		"drain_navigation", "show_workbench", "hide_workbench", "window_is_visible", "task_show_workbench",
		"place_island", "place_sidebar", "set_dock_edge", "set_sidebar_width", "snap_nearest_edge",
		"set_workbench_draft", "skills_package_inventory", "skills_package_recoveries", "skills_package_restore_preview", "skills_package_restore", "skills_package_apply", "skills_package_cancel", "skills_package_sync_preview", "skills_package_edit_read", "skills_package_edit_preview", "skills_package_edit_close", "skills_package_choose", "skills_package_trash_preview", "skills_package_trash":
	default:
		storeMu.Lock()
		defer storeMu.Unlock()
	}
	switch request.Cmd {
	case "skills_package_restore_preview", "skills_package_restore":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		var args struct{ ID, Revision *string }
		if err := json.Unmarshal(request.Args, &args); err != nil || args.ID == nil || args.Revision == nil {
			writeError(w, http.StatusBadRequest, "invalid skill restore preview arguments")
			return
		}
		if request.Cmd == "skills_package_restore" {
			result, err := a.SkillPackages.Restore(*args.ID, *args.Revision)
			if err != nil {
				writeSkillError(w, err)
				return
			}
			writeJSON(w, result)
			return
		}
		preview, err := a.SkillPackages.RestorePreview(*args.ID, *args.Revision)
		if err != nil {
			writeSkillError(w, err)
			return
		}
		writeJSON(w, preview)
		return
	case "skills_package_trash_preview", "skills_package_trash":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		if request.Cmd == "skills_package_trash_preview" {
			var args struct{ ID *string }
			if err := json.Unmarshal(request.Args, &args); err != nil || args.ID == nil {
				writeError(w, http.StatusBadRequest, "invalid skill trash preview arguments")
				return
			}
			preview, err := a.SkillPackages.TrashPreview(*args.ID, a.now().UnixMilli())
			if err != nil {
				writeSkillError(w, err)
				return
			}
			writeJSON(w, preview)
			return
		}
		var args struct{ PlanID *string }
		if err := json.Unmarshal(request.Args, &args); err != nil || args.PlanID == nil {
			writeError(w, http.StatusBadRequest, "invalid skill trash arguments")
			return
		}
		result, err := a.SkillPackages.Trash(*args.PlanID, a.now().UnixMilli())
		if err != nil {
			writeSkillError(w, err)
			return
		}
		writeJSON(w, result)
		return
	case "skills_package_choose":
		if a.SkillPackages == nil || a.SkillPicker == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		var chooseArgs struct{ Target *string }
		if err := json.Unmarshal(request.Args, &chooseArgs); err != nil {
			writeError(w, http.StatusBadRequest, "invalid skill choose arguments")
			return
		}
		target := skillspackage.ToolCodex
		if chooseArgs.Target != nil {
			parsed, err := parseSkillTool(*chooseArgs.Target)
			if err != nil {
				writeError(w, http.StatusBadRequest, "技能安装目标不受支持")
				return
			}
			target = parsed
		}
		path, chosen, err := a.SkillPicker.PickDirectory("选择技能目录", "选择根部包含 SKILL.md 的本地目录。下一步先预览，不立即安装。")
		if err != nil {
			writeSkillError(w, err)
			return
		}
		if !chosen {
			writeJSON(w, nil)
			return
		}
		preview, err := a.SkillPackages.PreviewDirectory(path, target, a.now().UnixMilli())
		if err != nil {
			writeSkillError(w, err)
			return
		}
		writeJSON(w, preview)
		return
	case "skills_package_edit_read":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		var readArgs struct {
			ID         *string
			Generation *string
		}
		if err := json.Unmarshal(request.Args, &readArgs); err != nil || readArgs.ID == nil || readArgs.Generation == nil {
			writeError(w, http.StatusBadRequest, "invalid skill edit read arguments")
			return
		}
		document, err := a.SkillPackages.EditRead(*readArgs.ID, *readArgs.Generation, a.now().UnixMilli())
		if err != nil {
			writeSkillError(w, err)
			return
		}
		writeJSON(w, document)
		return
	case "skills_package_edit_preview":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		var previewArgs struct {
			Ticket *string
			Body   *string
		}
		if err := json.Unmarshal(request.Args, &previewArgs); err != nil || previewArgs.Ticket == nil || previewArgs.Body == nil {
			writeError(w, http.StatusBadRequest, "invalid skill edit preview arguments")
			return
		}
		preview, err := a.SkillPackages.EditPreview(*previewArgs.Ticket, *previewArgs.Body, a.now().UnixMilli())
		if err != nil {
			writeSkillError(w, err)
			return
		}
		writeJSON(w, preview)
		return
	case "skills_package_edit_close":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		var closeArgs struct{ Ticket *string }
		if err := json.Unmarshal(request.Args, &closeArgs); err != nil || closeArgs.Ticket == nil {
			writeError(w, http.StatusBadRequest, "invalid skill edit close arguments")
			return
		}
		a.SkillPackages.EditClose(*closeArgs.Ticket)
		writeJSON(w, nil)
		return
	case "skills_package_sync_preview":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		var syncArgs struct {
			ID         *string
			Generation *string
			Target     *string
		}
		if err := json.Unmarshal(request.Args, &syncArgs); err != nil || syncArgs.ID == nil || syncArgs.Generation == nil || syncArgs.Target == nil {
			writeError(w, http.StatusBadRequest, "invalid skill sync preview arguments")
			return
		}
		target, err := parseSkillTool(*syncArgs.Target)
		if err != nil {
			writeError(w, http.StatusBadRequest, "技能同步目标不受支持")
			return
		}
		preview, err := a.SkillPackages.SyncPreview(*syncArgs.ID, *syncArgs.Generation, target, a.now().UnixMilli())
		if err != nil {
			writeSkillError(w, err)
			return
		}
		writeJSON(w, preview)
		return
	case "skills_package_apply":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		var applyArgs struct{ PlanID *string }
		if err := json.Unmarshal(request.Args, &applyArgs); err != nil || applyArgs.PlanID == nil {
			writeError(w, http.StatusBadRequest, "invalid skill apply arguments")
			return
		}
		result, err := a.SkillPackages.Apply(*applyArgs.PlanID, a.now().UnixMilli())
		if err != nil {
			writeSkillError(w, err)
			return
		}
		writeJSON(w, result)
		return
	case "skills_package_cancel":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		var cancelArgs struct{ PlanID *string }
		if err := json.Unmarshal(request.Args, &cancelArgs); err != nil || cancelArgs.PlanID == nil {
			writeError(w, http.StatusBadRequest, "invalid skill cancel arguments")
			return
		}
		a.SkillPackages.Cancel(*cancelArgs.PlanID)
		writeJSON(w, nil)
		return
	case "skills_package_recoveries":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		records, err := a.SkillPackages.Recoveries()
		if err != nil {
			writeSkillError(w, err)
			return
		}
		writeJSON(w, records)
		return
	case "skills_package_inventory":
		if a.SkillPackages == nil {
			writeError(w, http.StatusServiceUnavailable, "skill packages are unavailable in this build")
			return
		}
		inventory, err := a.SkillPackages.Inventory()
		if err != nil {
			writeSkillError(w, err)
			return
		}
		writeJSON(w, inventory)
		return
	case "window_layout_capabilities":
		a.layoutCapabilities(w)
		return
	case "window_layout_candidates":
		a.layoutCandidates(w)
		return
	case "window_layout_preview":
		a.layoutPreview(w, request.Args)
		return
	case "window_layout_resolve_rule":
		a.layoutResolveRule(w, request.Args)
		return
	case "window_layout_save_rule":
		a.layoutSaveRule(w, request.Args)
		return
	case "window_layout_apply":
		a.layoutApply(w, request.Args)
		return
	case "window_layout_undo":
		a.layoutUndo(w, request.Args)
		return
	case "window_layout_recovery_preview":
		a.layoutRecoveryPreview(w, request.Args)
		return
	case "task_project_authorization_snapshot", "task_project_authorization_choose_root",
		"task_project_authorization_cancel_consent", "task_project_authorization_confirm",
		"task_project_authorization_revoke", "task_project_authorization_set_history":
		a.projectAuthorization(w, request)
		return
	case "claude_plan_status":
		a.claudePlanStatus(w)
		return
	case "claude_plan_resume":
		a.claudePlanResume(w, request.Args)
		return
	case "claude_plan_pause":
		a.claudePlanPause(w)
		return
	case "claude_plan_preview":
		a.claudePlanPreview(w, request.Args)
		return
	case "claude_plan_apply":
		a.claudePlanApply(w, request.Args)
		return
	case "claude_plan_cancel":
		a.claudePlanCancel(w)
		return
	case "get_engine_state":
		if a.EngineState != nil {
			writeJSON(w, a.EngineState())
			return
		}
		if a.Demo {
			current := a.settingsSnapshot()
			writeJSON(w, demoEngineState(current.DockEdge, current.ShellMode))
			return
		}
		writeError(w, http.StatusServiceUnavailable, "引擎采样尚未接入本构建")
		return
	case "get_report":
		if a.EngineReport != nil {
			var arguments struct {
				AgentID string `json:"agentId"`
			}
			if err := json.Unmarshal(request.Args, &arguments); err != nil {
				writeError(w, http.StatusBadRequest, "invalid report arguments")
				return
			}
			writeJSON(w, a.EngineReport(arguments.AgentID))
			return
		}
		if a.Demo {
			writeJSON(w, demoReport())
			return
		}
		if a.EngineState != nil {
			writeJSON(w, nil)
			return
		}
		writeError(w, http.StatusServiceUnavailable, "引擎采样尚未接入本构建")
		return

	case "redact_preview":
		a.redactPreview(w, request.Args)
		return
	case "get_gateway_ledger":
		current, err := settings.NewStore(a.SettingsDir).ReadOnly()
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "无法读取网关账本设置")
			return
		}
		writeJSON(w, ReadGatewayLedger(current.GatewayStateDir, current.GatewayConfigPath))
		return
	case "get_gateway_observation":
		// Same settings source as the ledger view: one state directory, read-only.
		// The window width is a request argument because it is a way of looking at
		// the data, not a property of the data.
		current, err := settings.NewStore(a.SettingsDir).ReadOnly()
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "无法读取网关观测设置")
			return
		}
		// The page sends `windowMs`; `window_ms` is also accepted because a
		// caller in this repository used it. Reading only one spelling silently
		// discarded the other, so the window the user asked for never reached the
		// reader and the view always fell back to the single aggregate.
		var args struct {
			WindowMS  int64 `json:"window_ms"`
			WindowMS2 int64 `json:"windowMs"`
		}
		if len(request.Args) > 0 {
			if err := json.Unmarshal(request.Args, &args); err != nil {
				writeError(w, http.StatusBadRequest, "invalid observation arguments")
				return
			}
		}
		window := args.WindowMS
		if window == 0 {
			window = args.WindowMS2
		}
		if window < 0 {
			writeError(w, http.StatusBadRequest, "invalid observation arguments")
			return
		}
		writeJSON(w, ReadGatewayObservation(current.GatewayStateDir, window))
		return
	case "provider_scan_tools":
		writeJSON(w, provider.ScanTools(a.CodexHome))
		return
	case "save_settings":
		var replacement map[string]json.RawMessage
		if err := json.Unmarshal(request.Args, &replacement); err != nil {
			writeError(w, http.StatusBadRequest, "invalid settings arguments")
			return
		}
		next, err := a.saveSetting(replacement)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, next)
		a.Events.broadcast("settings://changed", next)
		return
	case "audit_report_markdown":
		if a.AuditMarkdown == nil {
			writeError(w, http.StatusServiceUnavailable, "审计导出尚未接入")
			return
		}
		writeJSON(w, a.AuditMarkdown())
		return

	case "audit_report_csv":
		if a.AuditCSV == nil {
			writeError(w, http.StatusServiceUnavailable, "审计导出尚未接入")
			return
		}
		writeJSON(w, a.AuditCSV())
		return
	case "report_text":
		if a.AuditCSV == nil {
			writeError(w, http.StatusServiceUnavailable, "审计导出尚未接入")
			return
		}
		var arguments struct {
			Format string `json:"format"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid report arguments")
			return
		}
		if arguments.Format == "csv" {
			writeJSON(w, a.AuditCSV().Content)
			return
		}
		if (arguments.Format == "md" || arguments.Format == "markdown") && a.AuditMarkdown != nil {
			writeJSON(w, a.AuditMarkdown().Content)
			return
		}
		writeError(w, http.StatusServiceUnavailable, "markdown 报告尚未接入")
		return

	case "notify_external":
		a.notifyExternal(w, request.Args, intakeStartedAt)
		return
	case "token_report_csv":
		if a.TokenReportCSV == nil {
			writeError(w, http.StatusServiceUnavailable, "token 报表尚未接入")
			return
		}
		writeJSON(w, a.TokenReportCSV(reportRange(request.Args)))
		return
	case "token_report_markdown":
		if a.TokenReportMarkdown == nil {
			writeError(w, http.StatusServiceUnavailable, "token 报表尚未接入")
			return
		}
		writeJSON(w, a.TokenReportMarkdown(reportRange(request.Args)))
		return

	case "clear_latest_event":
		a.clearLatestEvent(w)
		return

	case "run_selftest":
		writeJSON(w, selftest.Run())
		return
	case "export_otlp_metrics":
		if a.ExportOTLP == nil {
			writeError(w, http.StatusServiceUnavailable, "OTLP 导出尚未接入")
			return
		}
		var arguments struct {
			Endpoint string `json:"endpoint"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_address")
			return
		}
		receipt, err := a.ExportOTLP(arguments.Endpoint)
		if err != nil {
			code := "unavailable"
			switch {
			case errors.Is(err, otlp.ErrInvalidAddress):
				code = "invalid_address"
			case errors.Is(err, otlp.ErrInsecureTransport):
				code = "insecure_transport"
			case errors.Is(err, otlp.ErrHttpStatus):
				code = "http_status"
			}
			writeError(w, http.StatusBadRequest, code)
			return
		}
		writeJSON(w, receipt)
		return

	case "terminate_agent":
		var arguments struct {
			PID   *int   `json:"pid"`
			Agent string `json:"agent_id"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid terminate arguments")
			return
		}
		if a.TerminateAgent == nil {
			// No hook means this build cannot terminate anything. Saying so is
			// the difference between "nothing happened" and "nothing to do".
			writeJSON(w, TerminateReceipt{Reason: "本构建没有接入终止通道"})
			return
		}
		writeJSON(w, a.TerminateAgent(arguments.Agent, arguments.PID))
		return

	case "reposition_now":
		a.placeIsland(w, request)
		return
	case "collapse_to_tray":
		a.Publish("ui://collapse", nil)
		writeJSON(w, nil)
		return

	case "agent_process_tree":
		if a.AgentTree == nil {
			writeJSON(w, nil)
			return
		}
		var arguments struct {
			Agent string `json:"agent"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid tree arguments")
			return
		}
		report, ok := a.AgentTree(arguments.Agent)
		if !ok {
			writeJSON(w, nil)
			return
		}
		writeJSON(w, report)
		return

	case "token_forecast":
		if a.TokenForecast == nil {
			writeError(w, http.StatusServiceUnavailable, "引擎采样尚未接入本构建")
			return
		}
		writeJSON(w, a.TokenForecast())
		return
	case "open_agent_session":
		a.openAgentSession(w, request.Args)
		return
	case "motion_probe_frame":
		a.motionProbeFrame(w)
		return
	case "motion_probe_finish":
		a.motionProbeFinish(w, request.Args)
		return
	case "window_layout_open_permissions":
		a.layoutOpenPermissions(w)
		return
	case "set_launch_at_login":
		a.setLoginAtLogin(w, request)
		return
	case "launch_at_login_state":
		a.loginAtLoginState(w)
		return
	case "get_boot_args":
		writeJSON(w, map[string]any{"demo": a.Demo, "expand": a.Expand, "route": a.BootRoute})
	case "drain_navigation":
		writeJSON(w, a.Events.drainNavigation(r.Header.Get(shellHeader)))
	case "task_show_workbench":
		if a.Workbench == nil {
			writeError(w, http.StatusServiceUnavailable, "window control is unavailable in this build")
			return
		}
		a.showTaskWorkbench(w, request)
	case "set_workbench_draft":
		var draft struct {
			Dirty *bool `json:"dirty"`
		}
		decoder := json.NewDecoder(bytes.NewReader(request.Args))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&draft); err != nil || draft.Dirty == nil {
			writeError(w, http.StatusBadRequest, "invalid workbench draft arguments")
			return
		}
		a.Lease.SetDirty(*draft.Dirty)
		writeJSON(w, nil)
		return
	case "todos_list", "todos_add", "todos_toggle", "todos_remove", "todos_clear_done":
		if a.TodosDir == "" {
			writeError(w, http.StatusServiceUnavailable, "todo store is not configured")
			return
		}
		var arguments struct {
			Text string
			ID   string
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid todo arguments")
			return
		}
		store := todos.New(a.TodosDir)
		var list todos.List
		var err error
		switch request.Cmd {
		case "todos_list":
			list = store.Snapshot(a.now().UnixMilli())
		case "todos_add":
			list, err = store.Add(arguments.Text, a.now().UnixMilli())
		case "todos_toggle":
			list, err = store.Toggle(arguments.ID)
		case "todos_remove":
			list, err = store.Remove(arguments.ID)
		default:
			list, err = store.ClearDone()
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, list)
	case "window_is_visible":
		visible := true
		window := a.Window
		if r.Header.Get(shellHeader) == workbenchShell && a.Workbench != nil {
			window = a.Workbench
		}
		if window != nil {
			visible = window.Visible()
		}
		writeJSON(w, visible)
	case "show_workbench", "hide_workbench":
		if a.Workbench == nil {
			writeError(w, http.StatusServiceUnavailable, "window control is unavailable in this build")
			return
		}
		a.setWorkbenchVisible(request.Cmd == "show_workbench")
		writeJSON(w, nil)
	case "place_island", "place_sidebar", "set_dock_edge", "set_sidebar_width", "snap_nearest_edge":
		if a.Frames == nil {
			writeError(w, http.StatusServiceUnavailable, "window geometry is unavailable in this build")
			return
		}
		switch request.Cmd {
		case "place_island":
			a.placeIsland(w, request)
		case "place_sidebar":
			a.placeSidebar(w)
		case "set_dock_edge":
			a.setDockEdge(w, request)
		case "set_sidebar_width":
			a.setSidebarWidth(w, request)
		default:
			a.snapNearestEdge(w, request)
		}
		return
	case "set_shell_mode", "set_sidebar_edge":
		if a.SettingsDir == "" {
			writeError(w, http.StatusServiceUnavailable, "settings store is not configured")
			return
		}
		var arguments struct {
			Mode string
			Edge string
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid shell arguments")
			return
		}
		store := settings.NewStore(a.SettingsDir)
		current := store.Load()
		patch := map[string]json.RawMessage{}
		if request.Cmd == "set_shell_mode" {
			encoded, _ := json.Marshal(strings.ToLower(arguments.Mode))
			patch["shell_mode"] = encoded
		} else {
			encoded, _ := json.Marshal(arguments.Edge)
			patch["sidebar_edge"] = encoded
		}
		next, err := current.Patch(patch)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := store.Save(next); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if request.Cmd == "set_shell_mode" {
			writeJSON(w, next.ShellMode)
		} else {
			if a.Frames != nil {
				if err := a.placeSidebarFrame(); err != nil {
					writeError(w, http.StatusInternalServerError, err.Error())
					return
				}
			}
			writeJSON(w, next.SidebarEdge)
		}
	case "prompts_list", "prompt_save", "prompt_remove":
		if a.PromptsLibrary == "" {
			writeError(w, http.StatusServiceUnavailable, "prompt library is not configured")
			return
		}
		store := prompts.NewStore(a.PromptsLibrary)
		var arguments struct {
			ID       string
			Draft    prompts.Draft
			Revision uint64
		}
		if request.Cmd != "prompts_list" {
			if err := json.Unmarshal(request.Args, &arguments); err != nil {
				writeError(w, http.StatusBadRequest, "invalid prompt arguments")
				return
			}
		}
		var list prompts.List
		var err error
		switch request.Cmd {
		case "prompts_list":
			list, err = store.List()
		case "prompt_save":
			var id *string
			if arguments.ID != "" {
				id = &arguments.ID
			}
			list, err = store.Save(id, arguments.Draft, arguments.Revision)
		default:
			list, err = store.Remove(arguments.ID, arguments.Revision)
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, list)
	case "prompt_preview", "prompt_apply", "prompt_preview_restore", "prompt_restore":
		if a.PromptsLibrary == "" {
			writeError(w, http.StatusServiceUnavailable, "prompt library is not configured")
			return
		}
		var arguments struct {
			Target   string `json:"target"`
			ID       string `json:"id"`
			Revision uint64 `json:"expectedRevision"`
			PlanID   string `json:"planId"`
			Name     string `json:"name"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid prompt arguments")
			return
		}
		client, err := prompts.ForClient(a.PromptsLibrary, prompts.Client(strings.ToLower(arguments.Target)), a.AgentHome)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		switch request.Cmd {
		case "prompt_preview":
			preview, err := client.Preview(arguments.ID, arguments.Revision)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, preview)
		case "prompt_preview_restore":
			preview, err := client.PreviewRestore(arguments.Name)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, preview)
		case "prompt_apply":
			applied, err := client.Apply(arguments.ID, arguments.Revision, arguments.PlanID)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, applied)
		case "prompt_restore":
			applied, err := client.Restore(arguments.Name, arguments.PlanID)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, applied)
		}
		return
	case "workspaces_list", "workspace_catalog", "workspace_save", "workspace_remove", "workspace_preview":
		if a.WorkspacesPath == "" {
			writeError(w, http.StatusServiceUnavailable, "workspace store is not configured")
			return
		}
		store := workspaces.NewStore(a.WorkspacesPath)
		catalog := workspaces.DefaultCatalog()
		switch request.Cmd {
		case "workspaces_list":
			list, err := store.List()
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, list)
			return
		}
		if a.ProviderDir != "" {
			if profiles, err := provider.WorkspaceProfiles(filepath.Join(a.ProviderDir, "profiles.json")); err == nil {
				catalog = catalog.WithProfiles(profiles)
			}
		}
		if request.Cmd == "workspace_catalog" {
			writeJSON(w, catalog)
			return
		}
		var arguments struct {
			ID               string
			Draft            workspaces.Draft
			ExpectedRevision uint64
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid workspace arguments")
			return
		}
		var list workspaces.List
		var err error
		switch request.Cmd {
		case "workspace_save":
			var id *string
			if arguments.ID != "" {
				id = &arguments.ID
			}
			list, err = store.Save(id, arguments.Draft, arguments.ExpectedRevision, catalog)
		case "workspace_remove":
			list, err = store.Remove(arguments.ID, arguments.ExpectedRevision)
		default:
			var preview workspaces.Preview
			preview, err = store.Preview(arguments.ID, arguments.ExpectedRevision, catalog)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, preview)
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, list)
	case "remote_preview":
		var arguments struct {
			Args *render.PreviewArgs `json:"args"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid preview arguments")
			return
		}
		cfg := settings.Default()
		if a.SettingsDir != "" {
			cfg = settings.NewStore(a.SettingsDir).Load()
		}
		channel, _ := render.ResolveKind(&cfg.RemoteKind)
		config, ok := cfg.RemoteChannels[string(channel)]
		if !ok {
			config = settings.ChannelConfig{}
		}
		var args render.PreviewArgs
		if arguments.Args != nil {
			args = *arguments.Args
		}
		writeJSON(w, render.BuildPreview(render.BuildInputs(args), channel, config, nil))
		return
	case "remote_recent":
		writeJSON(w, a.remoteNotifierInstance().Recent())
		return
	case "remote_escalations":
		writeJSON(w, a.remoteNotifierInstance().Escalations())
		return
	case "remote_status":
		a.remoteStatus(w)
		return
	case "remote_secret_set":
		a.remoteSecretSet(w, request.Args)
		return
	case "remote_secret_delete":
		a.remoteSecretDelete(w)
		return
	case "remote_send_test":
		a.remoteSendTest(w)
		return
	case "window_layout_rules_list", "window_layout_remove_rule":
		if a.LayoutRulesPath == "" {
			writeError(w, http.StatusServiceUnavailable, "layout rule store is not configured")
			return
		}
		store := layoutstore.NewRulesStoreForTools(a.LayoutRulesPath, agents.KnownTool)
		if request.Cmd == "window_layout_rules_list" {
			list, err := store.List()
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, list)
			return
		}
		var arguments struct {
			ID               string
			ExpectedRevision uint64
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid layout rule arguments")
			return
		}
		list, err := store.Remove(arguments.ID, arguments.ExpectedRevision)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, list)
		return
	case "window_layout_history", "window_layout_history_remove":
		if a.LayoutJournalPath == "" {
			writeError(w, http.StatusServiceUnavailable, "layout journal is not configured")
			return
		}
		store := layoutstore.NewJournalStore(a.LayoutJournalPath)
		if request.Cmd == "window_layout_history" {
			list, err := store.List()
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, list)
			return
		}
		var arguments struct {
			ID               string
			ExpectedRevision string
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid history arguments")
			return
		}
		list, err := store.Remove(arguments.ID, arguments.ExpectedRevision)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, list)
		return
	case "workspace_apply_profile", "workspace_restore_profile":
		if a.WorkspacesPath == "" || a.ProviderDir == "" || a.CodexHome == "" {
			writeError(w, http.StatusServiceUnavailable, "workspace profile store is not configured")
			return
		}
		var arguments struct {
			Context         workspaces.JournalContext `json:"context"`
			ID              string                    `json:"id"`
			Name            string                    `json:"name"`
			Revision        string                    `json:"revision"`
			BackupRevision  string                    `json:"backupRevision"`
			ExpectedProfile *provider.CodexProfile    `json:"expectedProfile"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid workspace profile arguments")
			return
		}
		store := workspaces.NewStore(a.WorkspacesPath)
		if err := store.CheckProfileContext(arguments.Context); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		journal := workspaces.NewJournalStore(workspaces.JournalPath(a.WorkspacesPath))
		target := filepath.Join(a.CodexHome, "config.toml")
		var result workspaces.JournalApplied
		var err error
		if request.Cmd == "workspace_apply_profile" {
			if arguments.Context.ProfileID != arguments.ID || arguments.Context.RecoveryOperationID != nil || arguments.ExpectedProfile == nil {
				writeError(w, http.StatusBadRequest, "工作空间应用目标不匹配")
				return
			}
			expected := *arguments.ExpectedProfile
			id := arguments.ID
			revision := arguments.Revision
			result, err = journal.Execute(arguments.Context, nil, a.now().UnixMilli(), func() (provider.ApplyResult, error) {
				profile, err := provider.ProfileForApply(a.ProviderDir, id, expected)
				if err != nil {
					return provider.ApplyResult{}, err
				}
				return provider.ApplyProfile(target, a.ProviderDir, profile, revision, a.now().UnixMilli())
			})
		} else {
			name := arguments.Name
			revision := arguments.Revision
			backupRevision := arguments.BackupRevision
			result, err = journal.Execute(arguments.Context, &name, a.now().UnixMilli(), func() (provider.ApplyResult, error) {
				return provider.RestoreConfig(target, a.ProviderDir, name, revision, backupRevision, a.now().UnixMilli())
			})
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, result)
		return
	case "workspace_operations":
		if a.WorkspacesPath == "" {
			writeError(w, http.StatusServiceUnavailable, "workspace store is not configured")
			return
		}
		var arguments struct{ ID string }
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid workspace identity")
			return
		}
		if !workspaces.ValidUUID(arguments.ID) {
			writeError(w, http.StatusBadRequest, "工作空间身份无效")
			return
		}
		records, err := workspaces.ReadJournal(workspaces.JournalPath(a.WorkspacesPath))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		filtered := []workspaces.JournalRecord{}
		for _, record := range records {
			if record.WorkspaceID == arguments.ID {
				filtered = append(filtered, record)
			}
		}
		writeJSON(w, filtered)
		return
	case "skills_preview", "skills_apply":
		if a.CodexHome == "" || a.AgentHome == "" {
			writeError(w, http.StatusServiceUnavailable, "capability inventory is not configured: pass --codex-home and --agent-home")
			return
		}
		var arguments struct {
			Operation struct {
				ID      string `json:"id"`
				Enabled *bool  `json:"enabled"`
			} `json:"operation"`
			Revision string `json:"revision"`
			PlanID   string `json:"planId"`
		}
		decoder := json.NewDecoder(bytes.NewReader(request.Args))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&arguments); err != nil || arguments.Operation.Enabled == nil {
			writeError(w, http.StatusBadRequest, "invalid skill operation arguments")
			return
		}
		operation := skills.Operation{ID: arguments.Operation.ID, Enabled: *arguments.Operation.Enabled}
		target := filepath.Join(a.CodexHome, "config.toml")
		if request.Cmd == "skills_apply" {
			if a.ProviderDir == "" {
				writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
				return
			}
			applied, err := skills.ApplyToggle(target, a.AgentHome, filepath.Join(a.ProviderDir, "backups"), operation, arguments.Revision, arguments.PlanID, a.now().UnixMilli())
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, applied)
			return
		}
		preview, err := skills.PreviewToggle(target, a.AgentHome, operation, arguments.Revision)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, preview)
		return
	case "mcp_apply":
		if a.CodexHome == "" {
			writeError(w, http.StatusServiceUnavailable, "capability inventory is not configured: pass --codex-home")
			return
		}
		var arguments struct {
			Operation json.RawMessage `json:"operation"`
			Revision  string          `json:"revision"`
			PlanID    string          `json:"planId"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid apply arguments")
			return
		}
		var operation mcp.Operation
		if err := json.Unmarshal(arguments.Operation, &operation); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		storeDir := a.ProviderDir
		if storeDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		applied, err := mcp.Apply(filepath.Join(a.CodexHome, "config.toml"), filepath.Join(storeDir, "backups"), operation, arguments.Revision, arguments.PlanID, a.now().UnixMilli())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, applied)
		return
	case "mcp_preview":
		if a.CodexHome == "" {
			writeError(w, http.StatusServiceUnavailable, "capability inventory is not configured: pass --codex-home")
			return
		}
		var arguments struct {
			Operation json.RawMessage `json:"operation"`
			Revision  string          `json:"revision"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid preview arguments")
			return
		}
		var operation mcp.Operation
		if err := json.Unmarshal(arguments.Operation, &operation); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		preview, err := mcp.PreviewOperation(filepath.Join(a.CodexHome, "config.toml"), operation, arguments.Revision)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, preview)
		return
	case "chief_resources_snapshot", "chief_resources_save", "chief_resources_delete":
		if a.ChiefResourcesPath == "" {
			writeError(w, http.StatusServiceUnavailable, "chief resource store is not configured")
			return
		}
		snapshot, err := chiefResourceCommand(a.ChiefResourcesPath, request)
		if err != nil {
			var resourceErr chiefresource.Error
			if errors.As(err, &resourceErr) {
				writeCommandError(w, resourceErr.Code, resourceErr.Message)
			} else {
				writeError(w, http.StatusBadRequest, err.Error())
			}
			return
		}
		writeJSON(w, snapshot)
		if request.Cmd != "chief_resources_snapshot" {
			a.Events.broadcast("chief-resources://changed", snapshot.Revision)
		}
		return
	case "task_sources":
		choices, err := a.ObservedSources.List()
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(tasks.Error{Code: "observations_unavailable", Message: err.Error()})
			return
		}
		writeJSON(w, choices)
		return
	case "session_open_observed":
		var arguments struct {
			Source tasks.Source `json:"source"`
		}
		decoder := json.NewDecoder(bytes.NewReader(request.Args))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&arguments); err != nil || arguments.Source.Validate() != nil {
			writeError(w, http.StatusBadRequest, "invalid session open arguments")
			return
		}
		target, err := a.ObservedSources.Target(arguments.Source)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		a.openSession(w, target)
		return
	case "session_catalog_open":
		if a.CodexHome == "" || a.AgentHome == "" {
			writeError(w, http.StatusServiceUnavailable, "capability inventory is not configured: pass --codex-home and --agent-home")
			return
		}
		var arguments struct {
			Generation string       `json:"generation"`
			Source     tasks.Source `json:"source"`
		}
		decoder := json.NewDecoder(bytes.NewReader(request.Args))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid session open arguments")
			return
		}
		target, err := a.sessionCatalog.Target(arguments.Generation, arguments.Source)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		a.openSession(w, target)
		return
	case "session_catalog_read":
		if a.CodexHome == "" || a.AgentHome == "" {
			writeError(w, http.StatusServiceUnavailable, "capability inventory is not configured: pass --codex-home and --agent-home")
			return
		}
		catalog := a.sessionCatalog.Read(sessioncatalog.Roots(a.CodexHome, a.AgentHome))
		writeJSON(w, catalog)
		return
	case "prompt_backups":
		if a.InstructionBackupsDir == "" {
			writeError(w, http.StatusServiceUnavailable, "instruction backups are not configured")
			return
		}
		var arguments struct {
			Target string `json:"target"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid backup arguments")
			return
		}
		dir, err := prompts.ClientBackups(a.InstructionBackupsDir, arguments.Target, a.AgentHome)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		backups, err := prompts.Backups(dir)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, backups)
		return
	case "mcp_inspect":
		if a.CodexHome == "" {
			writeError(w, http.StatusServiceUnavailable, "capability inventory is not configured: pass --codex-home")
			return
		}
		snapshot, err := mcp.Inspect(filepath.Join(a.CodexHome, "config.toml"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, snapshot)
		return
	case "skills_inspect":
		if a.CodexHome == "" || a.AgentHome == "" {
			writeError(w, http.StatusServiceUnavailable, "capability inventory is not configured: pass --codex-home and --agent-home")
			return
		}
		snapshot, err := skills.Inspect(filepath.Join(a.CodexHome, "config.toml"), a.AgentHome)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, snapshot)
		return
	case "skills_package_capability":
		writeJSON(w, runtime.GOOS == "darwin")
		return
	case "task_artifact_compare":
		if a.TasksPath == "" {
			writeError(w, http.StatusServiceUnavailable, "task store is not configured")
			return
		}
		var arguments struct {
			ID               string `json:"id"`
			FromArtifactID   string `json:"fromArtifactId"`
			ToArtifactID     string `json:"toArtifactId"`
			ExpectedRevision uint64 `json:"expectedRevision"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid compare arguments")
			return
		}
		data, err := tasks.Store{Path: a.TasksPath}.Load()
		if err != nil {
			writeTaskError(w, err)
			return
		}
		from, fromRef, to, toRef, err := data.LocalArtifactVersionPair(arguments.ID, arguments.FromArtifactID, arguments.ToArtifactID, arguments.ExpectedRevision)
		if err != nil {
			writeTaskError(w, err)
			return
		}
		root := filepath.Join(filepath.Dir(a.TasksPath), "task-artifact-content")
		store := tasks.BlobStore{Root: root}
		readBody := func(reference *tasks.LocalArtifactContentRef) (string, error) {
			body, err := store.Read(reference.SHA256, reference.Bytes)
			if err != nil {
				return "", err
			}
			if !utf8.Valid(body) {
				return "", errors.New("本地产出正文格式无效，无法比较")
			}
			readable := tasks.LocalContent(string(body), tasks.NowMS())
			if !readable.Available {
				return "", errors.New(readable.Notice)
			}
			if readable.Text == nil {
				return "", errors.New("本地产出正文不存在，无法比较")
			}
			return *readable.Text, nil
		}
		fromBody, err := readBody(fromRef)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		toBody, err := readBody(toRef)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		result, err := tasks.CompareContent(*from, *to, fromBody, toBody)
		if err != nil {
			writeTaskError(w, err)
			return
		}
		latest, err := tasks.Store{Path: a.TasksPath}.Load()
		if err != nil {
			writeTaskError(w, err)
			return
		}
		if latest.Revision != arguments.ExpectedRevision {
			writeError(w, http.StatusBadRequest, "任务已更新，请刷新后重试")
			return
		}
		writeJSON(w, result)
		return
	case "task_artifact_content", "task_artifact_export":
		if a.TasksPath == "" {
			writeError(w, http.StatusServiceUnavailable, "task store is not configured")
			return
		}
		var arguments struct {
			ID               string  `json:"id"`
			RunID            string  `json:"runId"`
			ArtifactID       string  `json:"artifactId"`
			ExpectedRevision *uint64 `json:"expectedRevision"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil || arguments.ExpectedRevision == nil {
			writeError(w, http.StatusBadRequest, "invalid artifact arguments")
			return
		}
		if request.Cmd == "task_artifact_export" {
			if a.ExportDir == "" {
				writeError(w, http.StatusServiceUnavailable, "产出导出目录未配置")
				return
			}
			path, err := (tasks.WriteStore{Path: a.TasksPath}).ExportArtifact(arguments.ID, arguments.RunID, arguments.ArtifactID, *arguments.ExpectedRevision, a.ExportDir)
			if err != nil {
				writeTaskError(w, err)
				return
			}
			writeJSON(w, path)
			return
		}
		store := tasks.Store{Path: a.TasksPath}
		data, err := store.Load()
		if err != nil {
			writeTaskError(w, err)
			return
		}
		contentRef, err := data.LocalArtifactContentRef(arguments.ID, arguments.RunID, arguments.ArtifactID, *arguments.ExpectedRevision)
		if err != nil {
			writeTaskError(w, err)
			return
		}
		var preview tasks.Content
		if contentRef != nil {
			root := filepath.Join(filepath.Dir(a.TasksPath), "task-artifact-content")
			preview, err = (tasks.BlobStore{Root: root}).Preview(*contentRef, a.now().UnixMilli())
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		} else {
			if a.SourceCodexHome == "" && a.SourceClaudeHome == "" {
				writeError(w, http.StatusServiceUnavailable, "来源事件正文未配置，请在来源工具中查看")
				return
			}
			source, err := data.NavigationSource(arguments.ID, arguments.RunID, arguments.ArtifactID, *arguments.ExpectedRevision)
			if err != nil {
				writeTaskError(w, err)
				return
			}
			for _, artifact := range data.Artifacts {
				if artifact.ID == arguments.ArtifactID && artifact.EventRef != nil {
					nowMS := a.now().UnixMilli()
					if source.AgentID == "claude" {
						var capture sessioncatalog.ClaudeCapture
						cache := a.PlanCaptures
						if cache == nil {
							cache = func() *plan.Store {
								if runtime, runtimeErr := a.claudePlanRuntime(); runtimeErr == nil {
									return runtime.Captures()
								}
								return nil
							}
						}
						if captures := cache(); captures != nil {
							capture = captures.ReadBound
						}
						preview = sessioncatalog.ReadClaudeArtifact(r.Context(), a.SourceClaudeHome, *source, *artifact.EventRef, artifact.Kind, nowMS, capture)
					} else {
						preview = sessioncatalog.ReadCodexArtifact(r.Context(), a.SourceCodexHome, *source, *artifact.EventRef, artifact.Kind, nowMS)
					}
					break
				}
			}
		}
		latest, err := store.Load()
		if err != nil {
			writeTaskError(w, err)
			return
		}
		if latest.Revision != *arguments.ExpectedRevision {
			writeTaskError(w, tasks.Error{Code: "conflict", Message: "任务已更新，请刷新后重试"})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, preview)
		return
	case "task_open_source":
		if a.TasksPath == "" {
			writeError(w, http.StatusServiceUnavailable, "task store is not configured")
			return
		}
		var arguments struct {
			ID               string  `json:"id"`
			RunID            *string `json:"runId"`
			ArtifactID       *string `json:"artifactId"`
			ExpectedRevision uint64  `json:"expectedRevision"`
		}
		decoder := json.NewDecoder(bytes.NewReader(request.Args))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&arguments); err != nil || arguments.ID == "" {
			writeError(w, http.StatusBadRequest, "invalid source arguments")
			return
		}
		runID, artifactID := "", ""
		if arguments.RunID != nil {
			runID = *arguments.RunID
		}
		if arguments.ArtifactID != nil {
			artifactID = *arguments.ArtifactID
		}
		data, err := tasks.Store{Path: a.TasksPath}.Load()
		if err != nil {
			writeTaskError(w, err)
			return
		}
		source, err := data.NavigationSource(arguments.ID, runID, artifactID, arguments.ExpectedRevision)
		if err != nil {
			writeTaskError(w, err)
			return
		}
		target, err := agents.StoredTarget(source.AgentID, source.ThreadID)
		if err != nil {
			writeTaskError(w, tasks.Error{Code: "source_unavailable", Message: err.Error()})
			return
		}
		if a.LaunchSession == nil {
			writeError(w, http.StatusServiceUnavailable, "当前构建未接入工具会话跳转")
			return
		}
		if err := a.LaunchSession(*target); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, *target)
		return
	case "task_create", "task_update", "task_archive", "task_link_source", "task_mark_handled",
		"task_record_progress", "task_record_artifact_version", "task_restore_artifact_version",
		"task_artifact_checklist_add", "task_artifact_checklist_mark", "task_board_change_status",
		"task_board_move_project", "task_project_create", "task_project_delete", "task_project_dependencies_update":
		if a.TasksPath == "" {
			writeError(w, http.StatusServiceUnavailable, "task store is not configured")
			return
		}
		result, err := a.taskEdit(request)
		if err != nil {
			writeTaskError(w, err)
			return
		}
		writeJSON(w, result)
		// 同项目/同列 no-op 不推进 revision，因此不广播：广播会让所有窗口在
		// 没有真实变化时重新拉快照。Rust 版用 data.revision == expected_revision
		// 判过这件事，这里保持同一口径。
		if expected, supplied, _ := expectedRevisionOf(request); !supplied || result.Revision != expected {
			a.Events.broadcast("tasks://changed", result.Revision)
		}
		return
	case "tasks_attention_summary":
		if a.TasksPath == "" {
			writeError(w, http.StatusServiceUnavailable, "task store is not configured")
			return
		}
		data, err := tasks.Store{Path: a.TasksPath}.Load()
		if err != nil {
			writeTaskError(w, err)
			return
		}
		writeJSON(w, tasks.Summarize(data))
		return
	case "provider_keep_current":
		if a.ProviderDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		if err := provider.KeepCurrent(a.ProviderDir); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, nil)
		return
	case "provider_preview_backup":
		if a.ProviderDir == "" || a.CodexHome == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		var arguments struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid preview arguments")
			return
		}
		configPath := filepath.Join(a.CodexHome, "config.toml")
		backupsDir := filepath.Join(a.ProviderDir, "backups")
		preview, err := provider.PreviewBackup(configPath, backupsDir, arguments.Name)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, preview)
		return
	case "provider_restore_backup":
		if a.ProviderDir == "" || a.CodexHome == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		var arguments struct {
			Name                 string `json:"name"`
			Revision             string `json:"revision"`
			BackupRevision       string `json:"backupRevision"`
			LegacyBackupRevision string `json:"backup_revision"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid restore arguments")
			return
		}
		if arguments.BackupRevision == "" {
			arguments.BackupRevision = arguments.LegacyBackupRevision
		}
		target := filepath.Join(a.CodexHome, "config.toml")
		result, err := provider.RestoreConfig(target, a.ProviderDir, arguments.Name, arguments.Revision, arguments.BackupRevision, a.now().UnixMilli())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, result)
		return
	case "provider_apply_profile", "provider_reapply":
		if a.ProviderDir == "" || a.CodexHome == "" {
			writeError(w, http.StatusServiceUnavailable, "provider status is not configured")
			return
		}
		target := filepath.Join(a.CodexHome, "config.toml")
		var arguments struct {
			ID              string                 `json:"id"`
			Revision        string                 `json:"revision"`
			ExpectedProfile *provider.CodexProfile `json:"expectedProfile"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid provider apply arguments")
			return
		}
		var result provider.ApplyResult
		var err error
		if request.Cmd == "provider_reapply" {
			result, err = provider.ReapplyProfile(target, a.ProviderDir, arguments.Revision, a.now().UnixMilli())
		} else {
			if arguments.ExpectedProfile == nil {
				writeError(w, http.StatusBadRequest, "invalid provider apply arguments")
				return
			}
			var profile provider.CodexProfile
			profile, err = provider.ProfileForApply(a.ProviderDir, arguments.ID, *arguments.ExpectedProfile)
			if err == nil {
				result, err = provider.ApplyProfile(target, a.ProviderDir, profile, arguments.Revision, a.now().UnixMilli())
			}
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, result)
		return
	case "provider_export_file":
		if a.ProviderDir == "" || a.ExportDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider export is not configured")
			return
		}
		path, err := provider.ExportToFile(a.ProviderDir, a.ExportDir, a.now().UnixMilli())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, path)
		return
	case "provider_export_encrypted_file":
		if a.ProviderDir == "" || a.ExportDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider export is not configured")
			return
		}
		var arguments struct {
			Passphrase string `json:"passphrase"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid export arguments")
			return
		}
		path, err := provider.ExportEncryptedToFile(a.ProviderDir, a.ExportDir, a.now().UnixMilli(), arguments.Passphrase)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, path)
		return
	case "provider_preview_encrypted_import":
		if a.ProviderDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		var arguments struct {
			Content    []byte `json:"content"`
			Passphrase string `json:"passphrase"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid encrypted import arguments")
			return
		}
		preview, text, err := provider.PreviewEncryptedImport(a.ProviderDir, arguments.Content, arguments.Passphrase)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, struct {
			Preview provider.ImportPreview `json:"preview"`
			Text    string                 `json:"text"`
		}{Preview: preview, Text: text})
		return
	case "provider_preview_import":
		if a.ProviderDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		var arguments struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid import arguments")
			return
		}
		preview, err := provider.PreviewImport(a.ProviderDir, arguments.Text)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, preview)
		return
	case "provider_import_bundle":
		if a.ProviderDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		var arguments struct {
			Text     string `json:"text"`
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid import arguments")
			return
		}
		count, err := provider.ImportBundle(a.ProviderDir, arguments.Text, arguments.Revision)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, count)
		return
	case "provider_save_profile":
		if a.ProviderDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		var candidate provider.CodexProfile
		if err := json.Unmarshal(request.Args, &candidate); err != nil {
			writeError(w, http.StatusBadRequest, "invalid profile arguments")
			return
		}
		saved, err := provider.SaveProfile(a.ProviderDir, candidate)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, saved)
		return
	case "provider_delete_profile":
		if a.ProviderDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		var arguments struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid profile arguments")
			return
		}
		if err := provider.DeleteProfile(a.ProviderDir, arguments.ID); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"deleted": true})
		return
	case "provider_read_models":
		if a.ProviderDir == "" || a.CodexHome == "" {
			writeError(w, http.StatusServiceUnavailable, "provider status is not configured")
			return
		}
		var arguments struct {
			ID              string                `json:"id"`
			ExpectedProfile provider.CodexProfile `json:"expectedProfile"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid model read arguments")
			return
		}
		invalidated := func() {
			writeCommandError(w, "target_invalidated", "档位已变化或不可核对，请刷新目录后重新读取模型")
		}
		profile, err := provider.ProfileForApply(a.ProviderDir, arguments.ID, arguments.ExpectedProfile)
		if err != nil {
			invalidated()
			return
		}
		result, err := provider.HTTPReadModels(profile, time.Now().UnixMilli())
		// The network wait must not accept a changed target: re-read after it.
		if _, checkErr := provider.ProfileForApply(a.ProviderDir, arguments.ID, profile); checkErr != nil {
			invalidated()
			return
		}
		if err != nil {
			code := "read_failed"
			var readErr provider.ReadError
			if errors.As(err, &readErr) {
				code = readErr.Code
			}
			writeCommandError(w, code, err.Error())
			return
		}
		writeJSON(w, result)
		return
	case "provider_status":
		if a.ProviderDir == "" || a.CodexHome == "" {
			writeError(w, http.StatusServiceUnavailable, "provider status is not configured")
			return
		}
		configPath := filepath.Join(a.CodexHome, "config.toml")
		profiles, err := provider.ListChecked(filepath.Join(a.ProviderDir, "profiles.json"))
		if err != nil {
			// Rust records the profile error on the status instead of failing the
			// command: the page still needs to show the configuration side.
			status := provider.InspectCodexConfig(&configPath, nil, a.ProviderDir)
			message := err.Error()
			status.RecordError = &message
			writeJSON(w, status)
			return
		}
		writeJSON(w, provider.InspectCodexConfig(&configPath, profiles, a.ProviderDir))
		return
	case "provider_list_profiles", "provider_list_backups":
		if a.ProviderDir == "" {
			writeError(w, http.StatusServiceUnavailable, "provider store is not configured")
			return
		}
		if request.Cmd == "provider_list_profiles" {
			profiles, err := provider.ListChecked(filepath.Join(a.ProviderDir, "profiles.json"))
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, profiles)
			return
		}
		backups, err := provider.ListBackups(filepath.Join(a.ProviderDir, "backups"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, backups)
		return
	case "provider_capabilities":
		if a.CodexHome == "" || a.AgentHome == "" {
			writeError(w, http.StatusServiceUnavailable, "capability inventory is not configured: pass --codex-home and --agent-home")
			return
		}
		writeJSON(w, capabilities.InventoryAt(a.AgentHome, a.CodexHome, "~/.codex"))
		return
	case "tasks_snapshot":
		if a.TasksPath == "" {
			writeError(w, http.StatusServiceUnavailable, "task store is not configured")
			return
		}
		data, err := tasks.Store{Path: a.TasksPath}.Load()
		if err != nil {
			writeTaskError(w, err)
			return
		}
		writeJSON(w, data)
		return
	case "connections_list":
		if a.ConnectionsPath == "" {
			writeError(w, http.StatusServiceUnavailable, "connection store is not configured")
			return
		}
		snapshot, err := connections.NewStore(a.ConnectionsPath).List()
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, snapshot)
		return
	case "connection_save", "connection_remove":
		if a.ConnectionsPath == "" {
			writeError(w, http.StatusServiceUnavailable, "connection store is not configured")
			return
		}
		store := connections.NewStore(a.ConnectionsPath)
		var arguments struct {
			ID               string
			Config           connections.Draft
			ExpectedRevision uint64
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid connection arguments")
			return
		}
		var snapshot connections.Snapshot
		var err error
		if request.Cmd == "connection_save" {
			snapshot, err = store.Save(arguments.Config, arguments.ExpectedRevision, uint64(time.Now().UnixMilli()))
		} else {
			snapshot, err = store.Remove(arguments.ID, arguments.ExpectedRevision)
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, snapshot)
		return
	case "connection_test":
		if a.ConnectionsPath == "" {
			writeError(w, http.StatusServiceUnavailable, "connection store is not configured")
			return
		}
		// The page sends the revision it rendered from. Ignoring it would let a
		// probe run against a list the user is no longer looking at, and the
		// receipt would then be filed under a row that has since changed.
		var arguments struct {
			ID               string `json:"id"`
			ExpectedRevision uint64 `json:"expectedRevision"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil || arguments.ID == "" {
			writeError(w, http.StatusBadRequest, "invalid connection arguments")
			return
		}
		snapshot, err := connections.NewStore(a.ConnectionsPath).List()
		if err == nil && snapshot.Revision != arguments.ExpectedRevision {
			writeError(w, http.StatusConflict, "连接配置已变化，请刷新后重试")
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		chosen, found := connections.Item(snapshot, arguments.ID)
		if !found {
			writeError(w, http.StatusNotFound, "连接不存在")
			return
		}
		// The probe still decides nothing about where a credential lives: this
		// command supplies the lookup, and the probe refuses with its own sentence
		// when the reference is unset or the value is missing.
		result, err := connections.ProbeWithDefaults(context.Background(), chosen, a.CredentialLookup)
		if err != nil {
			// A refusal is still an answer the page has to render: it shows a
			// status word and a sentence, so the category travels with it instead of
			// being folded into one 400.
			writeJSON(w, buildConnectionProbeReceipt(chosen.ID, result, err))
			return
		}
		writeJSON(w, buildConnectionProbeReceipt(chosen.ID, result, nil))
		return
	case "update_current_version":
		writeJSON(w, a.Version)
		return
	case "update_session_status":
		session, err := a.UpdateState.SessionStatus()
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		writeJSON(w, session)
		return
	case "update_dismiss_rejection":
		if err := a.UpdateState.DismissRejection(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, nil)
		return
	case "update_skipped_version":
		if a.SettingsDir == "" {
			writeError(w, http.StatusServiceUnavailable, "settings store is not configured")
			return
		}
		writeJSON(w, settings.NewStore(a.SettingsDir).Load().SkippedUpdateVersion)
		return
	case "update_skip_version", "update_restore_skipped_version":
		if a.SettingsDir == "" {
			writeError(w, http.StatusServiceUnavailable, "settings store is not configured")
			return
		}
		store := settings.NewStore(a.SettingsDir)
		persist := func(version *string) error {
			next := store.Load()
			next.SkippedUpdateVersion = version
			next = next.Normalized()
			if err := store.Save(next); err != nil {
				return errors.New("无法保存更新设置，请检查磁盘空间或权限")
			}
			return nil
		}
		if request.Cmd == "update_skip_version" {
			skipped, err := a.UpdateState.SkipAvailableVersion(func(version string) error {
				return persist(&version)
			})
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, skipped)
			return
		}
		if err := a.UpdateState.RestoreSkippedVersion(func() error { return persist(nil) }); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, nil)
		return
	case "update_check", "update_install", "update_restart":
		// The network updater is not ported. The state machine still runs, so a
		// refused sequence reports the same refusal the Rust commands do, and a
		// check we cannot perform reports why instead of claiming "no update".
		switch request.Cmd {
		case "update_check":
			if err := a.UpdateState.BeginCheck(); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			a.UpdateState.AbortCheck(update.NoUpdaterReason)
			writeError(w, http.StatusServiceUnavailable, update.NoUpdaterReason)
		case "update_install":
			if err := a.UpdateState.BeginInstall(); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			if err := a.UpdateState.FinishInstall(errors.New(update.NoUpdaterReason)); err != nil {
				writeError(w, http.StatusServiceUnavailable, err.Error())
				return
			}
			writeError(w, http.StatusServiceUnavailable, update.NoUpdaterReason)
		default:
			if !a.UpdateState.TakeRestart() {
				writeError(w, http.StatusBadRequest, "没有已成功安装且等待重启的更新")
				return
			}
			writeError(w, http.StatusServiceUnavailable, "本构建没有可重启的已安装更新")
		}
		return
	case "tool_budget_list", "tool_budget_set":
		if a.SettingsDir == "" {
			writeError(w, http.StatusServiceUnavailable, "settings store is not configured")
			return
		}
		store := settings.NewStore(a.SettingsDir)
		cfg := store.Load()
		profiles := a.ToolProfiles
		if profiles == nil {
			profiles = toolbudget.DefaultProfiles
		}
		usage := a.ToolUsage
		if usage == nil {
			usage = toolbudget.Usage{}
		}
		switch request.Cmd {
		case "tool_budget_list":
			writeJSON(w, toolbudget.Build(cfg, profiles, usage))
			return
		}
		var arguments struct {
			AgentID        string `json:"agentId"`
			Budget         int64  `json:"budget"`
			ExpectedBudget int64  `json:"expectedBudget"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid tool budget arguments")
			return
		}
		next, err := toolbudget.Set(store, profiles, arguments.AgentID, arguments.Budget, arguments.ExpectedBudget)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, toolbudget.Build(next, profiles, usage))
	case "log_from_ui":
		var arguments struct {
			Message string
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid log message")
			return
		}
		if a.Logf != nil {
			a.Logf("[webview] " + arguments.Message)
		}
		writeJSON(w, nil)
	case "get_settings":
		if a.SettingsDir == "" {
			writeError(w, http.StatusServiceUnavailable, "settings store is not configured")
			return
		}
		writeJSON(w, settings.NewStore(a.SettingsDir).Load())
	case "patch_settings":
		if a.SettingsDir == "" {
			writeError(w, http.StatusServiceUnavailable, "settings store is not configured")
			return
		}
		var arguments struct {
			Patch map[string]json.RawMessage
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil {
			writeError(w, http.StatusBadRequest, "invalid settings patch")
			return
		}
		store := settings.NewStore(a.SettingsDir)
		current := store.Load()
		next, err := current.Patch(arguments.Patch)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := store.Save(next); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, next)
		a.Events.broadcast("settings://changed", next)
		return
	case "schedule_snapshot":
		if a.Store == "" {
			writeError(w, http.StatusServiceUnavailable, "schedule store is not configured")
			return
		}
		view, err := schedule.ReadSnapshot(a.Store, a.now().UnixMilli(), time.Local)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		if a.OnSnapshot != nil {
			a.OnSnapshot(len(view.Tasks))
		}
		writeJSON(w, view)
	case "schedule_add", "schedule_set_paused", "schedule_remove":
		if err := a.editSchedule(request); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, nil)
	default:
		// Unknown commands must fail loudly: the UI shows the message, and a
		// silent success would look like a working feature.
		writeError(w, http.StatusNotFound, "unknown command: "+request.Cmd)
	}
}

func (a *API) editSchedule(request invokeRequest) error {
	var args struct {
		ID      string
		Spec    json.RawMessage
		Overlap string
		Paused  *bool
	}
	if err := json.Unmarshal(request.Args, &args); err != nil || args.ID == "" {
		return errors.New("schedule edit requires a task id")
	}
	store, err := schedule.OpenStore(a.Store)
	if err != nil {
		return err
	}
	now := a.now().UnixMilli()
	switch request.Cmd {
	case "schedule_add":
		return store.Add(args.ID, args.Spec, args.Overlap, now)
	case "schedule_set_paused":
		if args.Paused == nil {
			return errors.New("schedule edit requires a paused value")
		}
		return store.SetPaused(args.ID, *args.Paused, now)
	default:
		return store.Remove(args.ID, now)
	}
}

func chiefResourceCommand(path string, request invokeRequest) (chiefresource.Snapshot, error) {
	switch request.Cmd {
	case "chief_resources_snapshot":
		return chiefresource.Load(path)
	case "chief_resources_save":
		var arguments struct {
			Profile *struct {
				chiefresource.Profile
				ID *string `json:"id"`
			} `json:"profile"`
			ExpectedRevision *uint64 `json:"expectedRevision"`
		}
		decoder := json.NewDecoder(bytes.NewReader(request.Args))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&arguments); err != nil || arguments.Profile == nil || arguments.Profile.ID == nil || arguments.ExpectedRevision == nil {
			return chiefresource.Snapshot{}, errors.New("invalid chief resource save arguments")
		}
		profile := arguments.Profile.Profile
		profile.ID = *arguments.Profile.ID
		return chiefresource.Save(path, profile, *arguments.ExpectedRevision)
	default:
		var arguments struct {
			ID               *string `json:"id"`
			ExpectedRevision *uint64 `json:"expectedRevision"`
		}
		if err := json.Unmarshal(request.Args, &arguments); err != nil || arguments.ID == nil || arguments.ExpectedRevision == nil {
			return chiefresource.Snapshot{}, errors.New("invalid chief resource delete arguments")
		}
		return chiefresource.Delete(path, *arguments.ID, *arguments.ExpectedRevision)
	}
}

// writeCommandError preserves the structured Rust command error shape.
func writeCommandError(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": message})
}

func writeTaskError(w http.ResponseWriter, err error) {
	var taskError tasks.Error
	if errors.As(err, &taskError) {
		writeCommandError(w, taskError.Code, taskError.Message)
		return
	}
	writeCommandError(w, "read_only", err.Error())
}

// connectionProbeReceipt is the shape the connections page reads: it names the
// connection, its status word, the sentence to show, and the balance it could
// actually read. ProbeResult alone carries none of the first three — the page
// keys its per-row cache on connection_id, so answering with the raw result
// left every row unlabelled.
type connectionProbeReceipt struct {
	ConnectionID   string                `json:"connection_id"`
	CheckedAtMS    int64                 `json:"checked_at_ms"`
	Status         string                `json:"status"`
	FailureCode    *string               `json:"failure_code"`
	ServiceVersion *string               `json:"service_version"`
	Reason         string                `json:"reason"`
	ModelsVerified bool                  `json:"models_verified"`
	UsageVerified  bool                  `json:"usage_verified"`
	Balance        *connectionProbeMoney `json:"balance"`
}

type connectionProbeMoney struct {
	Amount  float64 `json:"amount"`
	Unit    string  `json:"unit"`
	RawText string  `json:"raw_text"`
	Plan    string  `json:"plan"`
}

// connectionProbeReceipt keeps the failure categories the probe classifies. A
// 401 and an unreachable host are both "the probe failed", but the user's next
// step differs: fix the credential, or fix the address.
func buildConnectionProbeReceipt(id string, result connections.ProbeResult, err error) connectionProbeReceipt {
	receipt := connectionProbeReceipt{ConnectionID: id, CheckedAtMS: time.Now().UnixMilli()}
	if err != nil {
		category := connections.FailureOf(err)
		status, code := "error", "probe_failed"
		switch category {
		case connections.ProbeFailedAuth:
			status, code = "auth_failed", "unauthorized"
		case connections.ProbeFailedPermission:
			status, code = "permission_denied", "forbidden"
		case connections.ProbeFailedOffline:
			status, code = "offline", "unreachable"
		case connections.ProbeFailedCredential:
			status, code = "auth_failed", "credential_unavailable"
		case connections.ProbeFailedUnsupported:
			status, code = "unsupported", "nothing_declared"
		}
		receipt.Status = status
		receipt.FailureCode = &code
		receipt.Reason = err.Error()
		return receipt
	}
	receipt.Status = "readable"
	if result.Balance != nil {
		amount := *result.Balance
		receipt.Balance = &connectionProbeMoney{Amount: amount, Unit: result.Unit, RawText: probeMoneyText(amount, result.Unit), Plan: result.Plan}
		receipt.UsageVerified = true
	}
	switch {
	case receipt.Balance != nil && result.Plan != "":
		receipt.Reason = "服务状态可读；余额/用量已核实（" + receipt.Balance.RawText + "），套餐为 " + result.Plan + "。"
	case receipt.Balance != nil:
		receipt.Reason = "服务状态可读；余额/用量已核实（" + receipt.Balance.RawText + "）。"
	case result.Refreshed:
		receipt.Reason = "令牌已刷新；连接没有声明余额读取，用量保持未核实。"
	default:
		receipt.Reason = "服务状态可读；连接没有声明余额读取，用量保持未核实。"
	}
	if result.PlanMissing {
		receipt.Reason += " 声明的套餐路径没有读数，未显示套餐。"
	}
	return receipt
}

// probeMoneyText renders the reading exactly as the page shows it. The number
// is formatted without an exponent so a large balance does not become "1e+06".
func probeMoneyText(amount float64, unit string) string {
	text := strconv.FormatFloat(amount, 'f', -1, 64)
	if unit == "" {
		return text
	}
	return text + " " + unit
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(message))
}

// Publish broadcasts one event to subscribed shells (engine ticks, navigation).
// writeSkillError maps a skill-package failure to the status the page acts on.
//
// A platform that lacks the handle-relative file layer is not a bad request:
// the page must tell the operator "this build cannot do it here" (503) rather
// than point at the arguments (400). Everything else stays 400, because those
// really are bad requests, stale previews or unreadable directories.
func writeSkillError(w http.ResponseWriter, err error) {
	if errors.Is(err, skillspackage.ErrUnsupportedPlatform) {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}

func (a *API) Publish(name string, payload any) { a.Events.broadcast(name, payload) }

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func parseSkillTool(value string) (skillspackage.Tool, error) {
	switch value {
	case "codex":
		return skillspackage.ToolCodex, nil
	case "claude":
		return skillspackage.ToolClaude, nil
	default:
		return "", errors.New("unsupported tool")
	}
}
