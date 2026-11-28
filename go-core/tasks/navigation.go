package tasks

import "slices"

// NavigationSource resolves only stored ownership for opening a session:
// historical records must not inherit the task's newer source.
func (d Data) NavigationSource(taskID, runID, artifactID string, revision uint64) (*Source, error) {
	if d.Revision != revision {
		return nil, fail("conflict", "任务已更新，请刷新后重试")
	}
	index := slices.IndexFunc(d.Tasks, func(task Task) bool { return task.ID == taskID })
	if index < 0 {
		return nil, fail("not_found", "任务不存在")
	}
	task := d.Tasks[index]
	var artifact *Artifact
	if artifactID != "" {
		position := slices.IndexFunc(d.Artifacts, func(item Artifact) bool { return item.ID == artifactID })
		if position < 0 {
			return nil, fail("not_found", "产出引用不存在")
		}
		artifact = &d.Artifacts[position]
		if runID != "" && runID != artifact.RunID {
			return nil, fail("source_mismatch", "产出引用不属于所选运行")
		}
	}
	if runID == "" && artifact != nil {
		runID = artifact.RunID
	}
	if runID != "" {
		position := slices.IndexFunc(d.Runs, func(item Run) bool { return item.ID == runID && item.TaskID == task.ID })
		if position < 0 {
			return nil, fail("source_mismatch", "运行记录不属于所选任务")
		}
		source := d.Runs[position].Source
		if source == nil {
			return nil, fail("source_missing", "这次运行未保存来源会话")
		}
		return source, nil
	}
	if task.Source == nil {
		return nil, fail("source_missing", "任务尚未关联来源")
	}
	return task.Source, nil
}
