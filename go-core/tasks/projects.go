package tasks

import (
	"errors"
	"slices"
)

// ProjectCreate mirrors tasks::Store::project_create.
func (s WriteStore) ProjectCreate(name string, revision uint64) (Data, error) {
	clean, err := Text(name)
	if err != nil {
		return Data{}, fail("invalid_input", err.Error())
	}
	return s.edit(revision, func(data *Data) error {
		id, err := newID()
		if err != nil {
			return err
		}
		data.Projects = append(data.Projects, Project{ID: id, Name: clean})
		return nil
	})
}

// ProjectDependenciesUpdate mirrors tasks::Store::project_dependencies_update.
func (s WriteStore) ProjectDependenciesUpdate(projectID string, dependencies []string, revision uint64) (Data, error) {
	return s.edit(revision, func(data *Data) error {
		index := slices.IndexFunc(data.Projects, func(project Project) bool { return project.ID == projectID })
		if index < 0 {
			return fail("not_found", "项目不存在")
		}
		graph := dependencyGraph(data)
		graph[index].Dependencies = dependencies
		if err := validateGraph(graph); err != nil {
			return dependencyError(err)
		}
		data.Projects[index].Dependencies = dependencies
		return nil
	})
}

// ProjectDelete mirrors tasks::Store::project_delete.
func (s WriteStore) ProjectDelete(projectID string, revision uint64) (Data, error) {
	return s.edit(revision, func(data *Data) error {
		if !slices.ContainsFunc(data.Projects, func(project Project) bool { return project.ID == projectID }) {
			return fail("not_found", "项目不存在")
		}
		graph := dependencyGraph(data)
		for _, entry := range graph {
			if entry.ID != projectID && slices.Contains(entry.Dependencies, projectID) {
				return fail("still_depended_on", "仍有其他项目依赖此项目")
			}
		}
		if slices.ContainsFunc(data.Tasks, func(task Task) bool { return task.ProjectID != nil && *task.ProjectID == projectID }) {
			return fail("project_in_use", "该项目仍有任务归属，请先调整任务项目")
		}
		data.Projects = slices.DeleteFunc(data.Projects, func(project Project) bool { return project.ID == projectID })
		return nil
	})
}

type projectNode struct {
	ID           string
	Dependencies []string
}

func dependencyGraph(data *Data) []projectNode {
	graph := make([]projectNode, 0, len(data.Projects))
	for _, project := range data.Projects {
		graph = append(graph, projectNode{ID: project.ID, Dependencies: project.Dependencies})
	}
	return graph
}

func validateGraph(graph []projectNode) error {
	indices := map[string]int{}
	for index, node := range graph {
		if _, exists := indices[node.ID]; exists {
			return errors.New("duplicate_project")
		}
		indices[node.ID] = index
	}
	dependents := make([][]int, len(graph))
	remaining := make([]int, len(graph))
	for projectIndex, node := range graph {
		seen := map[string]bool{}
		for _, dependency := range node.Dependencies {
			if seen[dependency] {
				return errors.New("duplicate_dependency")
			}
			seen[dependency] = true
			dependencyIndex, known := indices[dependency]
			if !known {
				return errors.New("unknown_dependency")
			}
			if dependencyIndex == projectIndex {
				return errors.New("self_dependency")
			}
			dependents[dependencyIndex] = append(dependents[dependencyIndex], projectIndex)
			remaining[projectIndex]++
		}
	}
	depth := make([]int, len(graph))
	ready := []int{}
	for index, count := range remaining {
		if count == 0 {
			ready = append(ready, index)
		}
	}
	processed := 0
	for len(ready) > 0 {
		dependencyIndex := ready[0]
		ready = ready[1:]
		processed++
		for _, projectIndex := range dependents[dependencyIndex] {
			if depth[dependencyIndex]+1 > depth[projectIndex] {
				depth[projectIndex] = depth[dependencyIndex] + 1
			}
			remaining[projectIndex]--
			if remaining[projectIndex] == 0 {
				ready = append(ready, projectIndex)
			}
		}
	}
	if processed != len(graph) {
		return errors.New("cycle")
	}
	for _, projectDepth := range depth {
		if projectDepth+1 > 8 {
			return errors.New("depth_exceeded")
		}
	}
	return nil
}

func dependencyError(reason error) error {
	switch reason.Error() {
	case "unknown_dependency":
		return fail("unknown_dependency", "依赖项目不存在")
	case "duplicate_dependency":
		return fail("duplicate_dependency", "依赖项目不能重复")
	case "duplicate_project":
		return fail("duplicate_project", "项目记录重复")
	case "cycle":
		return fail("dependency_cycle", "该依赖会形成循环")
	case "depth_exceeded":
		return fail("dependency_depth_exceeded", "依赖链最多 8 层")
	case "self_dependency":
		return fail("self_dependency", "项目不能依赖自己")
	case "still_depended_on":
		return fail("still_depended_on", "仍有其他项目依赖此项目")
	default:
		return fail("invalid_input", reason.Error())
	}
}

// ChecklistAdd mirrors tasks::Store::add_artifact_checklist_item.
func (s WriteStore) ChecklistAdd(taskID, artifactID, title string, revision uint64, now int64) (Data, error) {
	clean, err := Text(title)
	if err != nil {
		return Data{}, fail("invalid_input", err.Error())
	}
	return s.edit(revision, func(data *Data) error {
		task, _, err := s.taskAt(data, taskID)
		if err != nil {
			return err
		}
		if task.ArchivedMS != nil {
			return fail("invalid_input", "请先恢复任务")
		}
		runID, err := localChecklistRun(data, taskID, artifactID)
		if err != nil {
			return err
		}
		if err := s.verifyChecklistBody(data, artifactID); err != nil {
			return err
		}
		total := 0
		for _, artifact := range data.Artifacts {
			if artifact.Checklist != nil {
				total += len(artifact.Checklist.Items)
			}
		}
		if total >= maxChecklistItemsTotal {
			return fail("capacity", "验证清单达到本地条目上限")
		}
		index := slices.IndexFunc(data.Artifacts, func(item Artifact) bool { return item.ID == artifactID })
		if index < 0 {
			return fail("not_found", "产出版本不存在")
		}
		artifact := &data.Artifacts[index]
		if artifact.Checklist != nil && len(artifact.Checklist.Items) >= maxChecklistItemsPerArtifact {
			return fail("capacity", "此版本的验证项已达到上限")
		}
		itemID, err := newID()
		if err != nil {
			return err
		}
		if artifact.Checklist == nil {
			artifact.Checklist = &Checklist{}
		}
		artifact.Checklist.Items = append(artifact.Checklist.Items, CheckItem{ID: itemID, Title: clean, Status: "pending"})
		return touchChecklistOwner(data, taskID, runID, now)
	})
}

// checklistStatusValid mirrors the three values of the archived CheckStatus
// enum. Rust refuses an unknown status while decoding the request, so a bad
// value never reaches a write; Go takes a plain string, and without this check
// any spelling (including "pending " or "passed!" ) would be persisted into
// tasks.v1.json and read back by the interface as an unrecognised row.
func checklistStatusValid(status string) bool {
	switch status {
	case "pending", "passed", "failed":
		return true
	}
	return false
}

// ChecklistMark mirrors tasks::Store::mark_artifact_checklist_item.
func (s WriteStore) ChecklistMark(taskID, artifactID, itemID, status string, revision uint64, now int64) (Data, error) {
	if !checklistStatusValid(status) {
		return Data{}, fail("invalid_input", "验证项状态只能是待验、通过或未通过")
	}
	return s.edit(revision, func(data *Data) error {
		task, _, err := s.taskAt(data, taskID)
		if err != nil {
			return err
		}
		if task.ArchivedMS != nil {
			return fail("invalid_input", "请先恢复任务")
		}
		runID, err := localChecklistRun(data, taskID, artifactID)
		if err != nil {
			return err
		}
		if err := s.verifyChecklistBody(data, artifactID); err != nil {
			return err
		}
		index := slices.IndexFunc(data.Artifacts, func(item Artifact) bool { return item.ID == artifactID })
		if index < 0 {
			return fail("not_found", "产出版本不存在")
		}
		artifact := &data.Artifacts[index]
		if artifact.Checklist == nil {
			return fail("not_found", "验证项不存在")
		}
		itemIndex := slices.IndexFunc(artifact.Checklist.Items, func(item CheckItem) bool { return item.ID == itemID })
		if itemIndex < 0 {
			return fail("not_found", "验证项不存在")
		}
		artifact.Checklist.Items[itemIndex].Status = status
		artifact.Checklist.Items[itemIndex].Note = nil
		return touchChecklistOwner(data, taskID, runID, now)
	})
}

func localChecklistRun(data *Data, taskID, artifactID string) (string, error) {
	if !slices.ContainsFunc(data.Tasks, func(task Task) bool { return task.ID == taskID }) {
		return "", fail("not_found", "任务不存在")
	}
	index := slices.IndexFunc(data.Artifacts, func(item Artifact) bool { return item.ID == artifactID })
	if index < 0 {
		return "", fail("not_found", "产出版本不存在")
	}
	artifact := &data.Artifacts[index]
	if artifact.EventRef != nil {
		return "", fail("external_readonly_cannot_evolve", "来源事件产物不能保存本地验证清单")
	}
	if artifact.LocalContent == nil {
		return "", fail("content_missing", "此产出没有保存本地正文")
	}
	if !slices.ContainsFunc(data.Runs, func(run Run) bool { return run.ID == artifact.RunID && run.TaskID == taskID }) {
		return "", fail("source_mismatch", "产出版本不属于所选任务")
	}
	return artifact.RunID, nil
}

func (s WriteStore) verifyChecklistBody(data *Data, artifactID string) error {
	index := slices.IndexFunc(data.Artifacts, func(item Artifact) bool { return item.ID == artifactID })
	if index < 0 || data.Artifacts[index].LocalContent == nil {
		return fail("content_missing", "此产出没有保存本地正文")
	}
	content := *data.Artifacts[index].LocalContent
	root, err := s.blobRoot()
	if err != nil {
		return err
	}
	bytes, err := (BlobStore{Root: root}).Read(content.SHA256, content.Bytes)
	if err != nil {
		return fail("io_error", "本地产出正文不可读")
	}
	readable := LocalContent(string(bytes), NowMS())
	if !readable.Available {
		return fail("invalid_input", readable.Notice)
	}
	return nil
}

func touchChecklistOwner(data *Data, taskID, runID string, now int64) error {
	runIndex := slices.IndexFunc(data.Runs, func(run Run) bool { return run.ID == runID && run.TaskID == taskID })
	if runIndex < 0 {
		return fail("source_mismatch", "产出版本运行记录已不存在")
	}
	data.Runs[runIndex].Revision++
	index := slices.IndexFunc(data.Tasks, func(task Task) bool { return task.ID == taskID })
	if index < 0 {
		return fail("not_found", "任务不存在")
	}
	data.Tasks[index].Revision++
	data.Tasks[index].UpdatedMS = now
	return nil
}
