package tasks

import "slices"

// ProjectObservation appends a trusted question or result only for a task
// already bound to that exact session. The caller serializes store writes.
func (s WriteStore) ProjectObservation(event SourceObservation, now int64) (*Data, error) {
	if event.Source.Validate() != nil || event.Source.AgentID != "codex" || len(event.Fingerprint) != 64 || !lowercaseHexDigest(event.Fingerprint) ||
		event.Artifact == nil || len(event.Artifact.EventRef) != 64 || !lowercaseHexDigest(event.Artifact.EventRef) {
		return nil, fail("invalid_input", "来源事件引用无效")
	}
	title := "本轮结果"
	switch event.Artifact.Kind {
	case "answer":
		if event.Status != "waiting" || event.Kind == nil || *event.Kind != "answer" {
			return nil, fail("invalid_input", "问题引用缺少明确关口")
		}
		title = "来源问题"
	case "result_review":
		if event.Status != "ready" || event.Kind != nil {
			return nil, fail("invalid_input", "结果引用缺少完成证据")
		}
	default:
		return nil, fail("invalid_input", "不支持此来源事件类型")
	}
	data, err := (Store{Path: s.Path}).Load()
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(data.Tasks, func(task Task) bool {
		return task.Source != nil && sameSource(*task.Source, event.Source) && task.ArchivedMS == nil
	})
	if index < 0 || slices.ContainsFunc(data.EventReceipts, func(receipt Receipt) bool {
		return sameSource(receipt.Source, event.Source) && receipt.Fingerprint == event.Fingerprint
	}) {
		return nil, nil
	}
	if len(data.EventReceipts) >= maxReceipts || len(data.Artifacts) >= maxArtifacts {
		return nil, fail("capacity", "来源记录已满，历史未改动")
	}
	taskID := data.Tasks[index].ID
	updated, err := s.edit(data.Revision, func(current *Data) error {
		artifactID, err := recordProgress(current, taskID, event.Status, event.Kind, &title, now, true)
		if err != nil {
			return err
		}
		for i := range current.Artifacts {
			if current.Artifacts[i].ID == *artifactID {
				ref := event.Artifact.EventRef
				current.Artifacts[i].EventRef = &ref
				current.EventReceipts = append(current.EventReceipts, Receipt{
					Source: event.Source, Fingerprint: event.Fingerprint, RunID: current.Artifacts[i].RunID,
				})
				return nil
			}
		}
		return fail("capacity", "来源记录已满，历史未改动")
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}
