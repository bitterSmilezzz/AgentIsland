package uiassets

import (
	"errors"
	"os"
	"slices"

	"agentisland.local/core/tasks"
)

// PublishTaskObservations is called after releasing the sampler lock. A
// snapshot replaces the previous choices and writes at most one task revision.
func (a *API) PublishTaskObservations(choices []tasks.ObservedChoice, nowMS int64) {
	data, err := a.projectTaskObservations(choices, nowMS)
	if err != nil {
		a.Publish("tasks://error", map[string]string{"message": err.Error()})
	} else if data != nil {
		a.Publish("tasks://changed", data.Revision)
	}
}

func (a *API) projectTaskObservations(choices []tasks.ObservedChoice, nowMS int64) (*tasks.Data, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	a.ObservedSources.Publish(choices)
	if len(choices) == 0 || a.TasksPath == "" {
		return nil, nil
	}
	file, err := os.Lstat(a.TasksPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("任务文件不可读，原文件已保留")
	}
	events := make([]tasks.SourceObservation, 0, len(choices))
	keys := make([]string, 0, len(choices))
	for _, choice := range choices {
		event := choice.Observation
		events = append(events, event)
		keys = append(keys, event.Source.AgentID+":"+event.Source.SessionID+":"+event.Fingerprint)
	}
	// A changed file can contain a new binding even if the observation did not
	// change. The in-memory shortcut never replaces the persisted receipts.
	previous := a.projectedTaskFile
	if slices.Equal(keys, a.projectedTaskEvents) && previous != nil && os.SameFile(file, previous) &&
		file.Size() == previous.Size() && file.ModTime() == previous.ModTime() {
		return nil, nil
	}
	updated, err := (tasks.WriteStore{Path: a.TasksPath}).ProjectObservations(events, nowMS)
	if err == nil {
		a.projectedTaskFile = file
		a.projectedTaskEvents = keys
	}
	return updated, err
}
