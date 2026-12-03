package uiassets

import (
	"errors"
	"os"

	"agentisland.local/core/tasks"
)

// PublishCodexObservation is called by the desktop sampler after its lock is
// released. The event is projected through the same write lock as UI edits.
func (a *API) PublishCodexObservation(choice *tasks.ObservedChoice, nowMS int64) {
	data, err := a.projectCodexObservation(choice, nowMS)
	if err != nil {
		a.Publish("tasks://error", map[string]string{"message": err.Error()})
	} else if data != nil {
		a.Publish("tasks://changed", data.Revision)
	}
}

func (a *API) projectCodexObservation(choice *tasks.ObservedChoice, nowMS int64) (*tasks.Data, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	if choice == nil {
		a.ObservedSources.Publish(nil)
		return nil, nil
	}
	a.ObservedSources.Publish([]tasks.ObservedChoice{*choice})
	if a.TasksPath == "" {
		return nil, nil
	}
	file, err := os.Lstat(a.TasksPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("任务文件不可读，原文件已保留")
	}
	// A changed document must be rechecked so a task newly linked to the same
	// observation can receive it. The persisted receipt remains authoritative.
	fingerprint := choice.Observation.Fingerprint
	previous := a.codexProjectedFile
	if fingerprint == a.codexProjectedEvent && previous != nil && os.SameFile(file, previous) &&
		file.Size() == previous.Size() && file.ModTime() == previous.ModTime() {
		return nil, nil
	}
	updated, err := (tasks.WriteStore{Path: a.TasksPath}).ProjectObservation(choice.Observation, nowMS)
	if err == nil {
		a.codexProjectedFile = file
		a.codexProjectedEvent = fingerprint
	}
	return updated, err
}
