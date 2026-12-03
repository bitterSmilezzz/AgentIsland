package tasks

import "slices"

// ProjectObservations persists one sampler snapshot in a single transaction.
// Only tasks explicitly bound to an observed source are eligible. The caller
// serializes this transaction with other writes to the task document.
func (s WriteStore) ProjectObservations(events []SourceObservation, now int64) (*Data, error) {
	data, err := (Store{Path: s.Path}).Load()
	if err != nil {
		return nil, err
	}
	changed := false
	for _, event := range events {
		applied, err := projectObservation(&data, event, now)
		if err != nil {
			return nil, err
		}
		changed = changed || applied
	}
	if !changed {
		return nil, nil
	}
	updated, err := s.edit(data.Revision, func(current *Data) error {
		*current = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func projectObservation(data *Data, event SourceObservation, now int64) (bool, error) {
	title, err := observationTitle(event)
	if err != nil {
		return false, err
	}
	index := slices.IndexFunc(data.Tasks, func(task Task) bool {
		return task.Source != nil && sameSource(*task.Source, event.Source) && task.ArchivedMS == nil
	})
	if index < 0 || slices.ContainsFunc(data.EventReceipts, func(receipt Receipt) bool {
		return sameSource(receipt.Source, event.Source) && receipt.Fingerprint == event.Fingerprint
	}) {
		return false, nil
	}
	if len(data.EventReceipts) >= maxReceipts || (title != nil && len(data.Artifacts) >= maxArtifacts) {
		return false, fail("capacity", "来源记录已满，历史未改动")
	}
	artifactID, err := recordProgress(data, data.Tasks[index].ID, event.Status, event.Kind, title, now, true)
	if err != nil {
		return false, err
	}
	if artifactID != nil {
		position := slices.IndexFunc(data.Artifacts, func(artifact Artifact) bool { return artifact.ID == *artifactID })
		if position < 0 {
			return false, fail("capacity", "来源记录已满，历史未改动")
		}
		ref := event.Artifact.EventRef
		data.Artifacts[position].EventRef = &ref
	}
	data.EventReceipts = append(data.EventReceipts, Receipt{
		Source: event.Source, Fingerprint: event.Fingerprint, RunID: *data.Tasks[index].CurrentRunID,
	})
	return true, nil
}

func observationTitle(event SourceObservation) (*string, error) {
	claude := event.Source.AgentID == "claude"
	if event.Source.Validate() != nil || (event.Source.AgentID != "codex" && !claude) ||
		len(event.Fingerprint) != 64 || !lowercaseHexDigest(event.Fingerprint) {
		return nil, fail("invalid_input", "来源事件引用无效")
	}
	kind := "result_review"
	title := "本轮结果"
	switch event.Status {
	case "waiting":
		if event.Kind == nil {
			return nil, fail("invalid_input", "来源问题缺少明确关口")
		}
		kind = *event.Kind
		switch {
		case kind == "answer":
			title = "来源问题"
		case claude && kind == "plan_approval":
			title = "来源方案"
		default:
			return nil, fail("invalid_input", "不支持此来源关口类型")
		}
		if claude && event.Artifact == nil {
			return nil, nil
		}
	case "ready":
		if event.Kind != nil {
			return nil, fail("invalid_input", "来源完成事件不能创建关口")
		}
	default:
		return nil, fail("invalid_input", "不支持此来源事件状态")
	}
	if event.Artifact == nil || event.Artifact.Kind != kind || len(event.Artifact.EventRef) != 64 || !lowercaseHexDigest(event.Artifact.EventRef) {
		return nil, fail("invalid_input", "来源正文引用无效")
	}
	return &title, nil
}
