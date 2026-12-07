package tasks

import (
	"errors"
	"slices"
)

// BoardColumn mirrors task_board_drag::BoardColumn. The four status columns
// are derived from run state; only the project group accepts ownership drags.
type BoardColumn string

const (
	ColumnAttention    BoardColumn = "attention"
	ColumnRunning      BoardColumn = "running"
	ColumnQueued       BoardColumn = "queued"
	ColumnFinished     BoardColumn = "finished"
	ColumnProjectGroup BoardColumn = "project_group"
)

// BoardColumnOf mirrors tasks::board_column.
func BoardColumnOf(data *Data, task *Task) BoardColumn {
	var run *Run
	if task.CurrentRunID != nil {
		if index := slices.IndexFunc(data.Runs, func(item Run) bool { return item.ID == *task.CurrentRunID }); index >= 0 {
			run = &data.Runs[index]
		}
	}
	if run == nil {
		return ColumnQueued
	}
	attentionOpen := slices.ContainsFunc(data.Attentions, func(attention Attention) bool {
		return attention.RunID == run.ID && attention.State == "open"
	})
	if attentionOpen || run.Status == "waiting" || run.Status == "failed" {
		return ColumnAttention
	}
	switch run.Status {
	case "running":
		return ColumnRunning
	case "queued":
		return ColumnQueued
	default:
		return ColumnFinished
	}
}

// statusMatchesColumn mirrors tasks::status_matches_board_column.
func statusMatchesColumn(status string, kind *string, target BoardColumn) bool {
	switch target {
	case ColumnAttention:
		if status == "failed" && kind == nil {
			return true
		}
		if kind == nil {
			return false
		}
		if status == "waiting" {
			return *kind == "answer" || *kind == "plan_approval" || *kind == "confirmation"
		}
		if status == "ready" {
			return *kind == "result_review"
		}
		return false
	case ColumnRunning:
		return status == "running" && kind == nil
	case ColumnQueued:
		return status == "queued" && kind == nil
	case ColumnFinished:
		return (status == "ready" || status == "cancelled") && kind == nil
	default:
		return false
	}
}

// resolveDrag mirrors task_board_drag::resolve_drag for the two store paths.
func resolveDrag(task *Task, currentColumn BoardColumn, sourceColumn, targetColumn BoardColumn, targetProject *string, revision uint64, data *Data) error {
	if task == nil {
		return fail("not_found", "任务不存在")
	}
	if task.ArchivedMS != nil {
		return fail("task_archived", "已归档任务不能拖动")
	}
	if revision != data.Revision {
		return fail("stale_revision", "任务已更新，请刷新后重试")
	}
	if sourceColumn != currentColumn {
		return fail("source_column_mismatch", "任务所在看板列已变化，拖放未应用")
	}
	if sourceColumn == targetColumn && targetColumn != ColumnProjectGroup {
		return errNoop
	}
	if targetColumn == ColumnProjectGroup {
		if targetProject != nil && !slices.ContainsFunc(data.Projects, func(project Project) bool { return project.ID == *targetProject }) {
			return fail("target_not_found", "目标项目不存在")
		}
		if (task.ProjectID == nil && targetProject == nil) || (task.ProjectID != nil && targetProject != nil && *task.ProjectID == *targetProject) {
			return errNoop
		}
		// Mirrors DragAction::ChangeOwnership: a drop on the project group is a
		// change of ownership, not a no-op. Returning errNoop here made the
		// caller's ProjectID write unreachable, so a drop silently did nothing
		// and reported success.
		return errOwnershipChange
	}
	return nil
}

var errNoop = errors.New("drag noop")

// errOwnershipChange means the drop must move the task to another project.
var errOwnershipChange = errors.New("drag ownership change")

// BoardMoveProject mirrors tasks::Store::board_move_project.
func (s WriteStore) BoardMoveProject(taskID string, sourceColumn BoardColumn, projectID *string, revision uint64, now int64) (Data, error) {
	data, err := (Store{Path: s.Path}).Load()
	if err != nil {
		return Data{}, err
	}
	task, taskIndex, err := s.taskAt(&data, taskID)
	if err != nil {
		return Data{}, err
	}
	currentColumn := BoardColumnOf(&data, task)
	if err := resolveDrag(task, currentColumn, sourceColumn, ColumnProjectGroup, projectID, revision, &data); err != nil {
		if errors.Is(err, errNoop) {
			return data, nil
		}
		// errOwnershipChange is the expected answer for this path: the caller
		// performs the write below. Any other error is a refusal.
		if !errors.Is(err, errOwnershipChange) {
			return Data{}, err
		}
	}
	if task.ProjectID == nil && projectID == nil {
		return data, nil
	}
	if task.ProjectID != nil && projectID != nil && *task.ProjectID == *projectID {
		return data, nil
	}
	data.Tasks[taskIndex].ProjectID = projectID
	data.Tasks[taskIndex].UpdatedMS = now
	data.Tasks[taskIndex].Revision++
	if data.Revision == ^uint64(0) {
		return Data{}, fail("capacity", "任务版本已达上限")
	}
	data.Revision++
	if err := s.write(&data); err != nil {
		return Data{}, err
	}
	return data, nil
}

// BoardChangeStatus mirrors tasks::Store::board_change_status.
func (s WriteStore) BoardChangeStatus(taskID string, sourceColumn, targetColumn BoardColumn, status string, kind *string, revision uint64, now int64) (Data, error) {
	if status == "accepted" {
		return Data{}, fail("invalid_input", "拖放只能记录本地进度，不能标记来源已验收")
	}
	data, err := (Store{Path: s.Path}).Load()
	if err != nil {
		return Data{}, err
	}
	task, _, err := s.taskAt(&data, taskID)
	if err != nil {
		return Data{}, err
	}
	currentColumn := BoardColumnOf(&data, task)
	if err := resolveDrag(task, currentColumn, sourceColumn, targetColumn, nil, revision, &data); err != nil {
		if errors.Is(err, errNoop) {
			return data, nil
		}
		return Data{}, err
	}
	if !statusMatchesColumn(status, kind, targetColumn) {
		return Data{}, fail("invalid_input", "所选本地进度与拖放目标不匹配")
	}
	if _, err := recordProgress(&data, taskID, status, kind, nil, now, false); err != nil {
		return Data{}, err
	}
	if data.Revision == ^uint64(0) {
		return Data{}, fail("capacity", "任务版本已达上限")
	}
	data.Revision++
	if err := s.write(&data); err != nil {
		return Data{}, err
	}
	return data, nil
}
