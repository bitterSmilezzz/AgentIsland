package uiassets

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"agentisland.local/core/tasks"
)

const (
	workbenchShell  = "workbench"
	shellHeader     = "X-AgentIsland-Shell"
	navigationEvent = "deeplink://navigate"
)

func (a *API) taskNavigation(args json.RawMessage) (string, error) {
	var selection struct {
		ID               *string
		RunID            *string
		ExpectedRevision *uint64
	}
	if err := json.Unmarshal(args, &selection); err != nil {
		return "", errors.New("invalid task navigation arguments")
	}
	if selection.ID == nil {
		return "Tasks", nil
	}
	if a.TasksPath == "" {
		return "", errors.New("task store is not configured")
	}
	snapshot, err := (tasks.Store{Path: a.TasksPath}).Load()
	if err != nil {
		return "", err
	}
	if selection.ExpectedRevision == nil || *selection.ExpectedRevision != snapshot.Revision {
		return "", errors.New("任务已更新，请重新点击")
	}
	index := slices.IndexFunc(snapshot.Tasks, func(task tasks.Task) bool {
		return task.ID == *selection.ID && task.ArchivedMS == nil
	})
	if index < 0 {
		return "", errors.New("任务已归档或不可用")
	}
	run := snapshot.Tasks[index].CurrentRunID
	if (run == nil) != (selection.RunID == nil) || (run != nil && *run != *selection.RunID) {
		return "", errors.New("这次运行已更新，请重新点击")
	}
	id, err := json.Marshal(*selection.ID)
	if err != nil {
		return "", errors.New("任务导航不可用")
	}
	return "Task(" + string(id) + ")", nil
}

func (a *API) showTaskWorkbench(w http.ResponseWriter, request invokeRequest) {
	// Keep task revision validation and enqueue ordered with task writes. Wails
	// window operations can dispatch to the main thread and run after unlock.
	storeMu.Lock()
	action, err := a.taskNavigation(request.Args)
	if err == nil {
		a.Events.enqueueNavigation(action)
	}
	storeMu.Unlock()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	a.setWorkbenchVisible(true)
	writeJSON(w, nil)
}

func (a *API) setWorkbenchVisible(visible bool) {
	if visible {
		if !a.Workbench.Exists() {
			// A recreated workbench starts dirty until its page reports a draft.
			a.Lease.Created()
		}
		a.Lease.Shown()
		a.Workbench.Show()
	} else {
		a.Workbench.Hide()
		a.scheduleWorkbenchRelease(a.Lease.Hidden(), a.after())
	}
	a.Events.publish(workbenchShell, "ui://visibility", visible)
}

// after defaults to the real clock; tests inject a manual timer.
func (a *API) after() func(time.Duration, func()) LeaseTimer {
	if a.After != nil {
		return a.After
	}
	return func(delay time.Duration, callback func()) LeaseTimer { return time.AfterFunc(delay, callback) }
}
