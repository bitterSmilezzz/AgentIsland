package tasks

import (
	"errors"
	"strings"

	"agentisland.local/core/prompts"
)

// ErrInvalid is the single refusal for a document that cannot be trusted.
var ErrInvalid = errors.New("任务记录版本或关联不完整，原文件已保留")

func invalid() error { return ErrInvalid }

// Text accepts a trimmed 1–500 character name and refuses credential shapes.
func Text(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || len([]rune(trimmed)) > 500 {
		return "", errors.New("名称需为 1–500 个字符")
	}
	if strings.Contains(trimmed, "-----BEGIN") {
		return "", errors.New("名称不能包含凭据")
	}
	for _, word := range strings.Fields(trimmed) {
		if strings.HasPrefix(word, "sk-") && len(word) > 20 {
			return "", errors.New("名称不能包含凭据")
		}
	}
	return trimmed, nil
}

func validUUID(id string) bool {
	digits := 0
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c == '-' {
			if len(id) != 36 {
				return false
			}
			if i != 8 && i != 13 && i != 18 && i != 23 {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
		digits++
	}
	return digits == 32
}

func alphanumericDash(value string) bool {
	for _, c := range []byte(value) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func hexDigest(value string) bool {
	for _, c := range []byte(value) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func lowercaseHexDigest(value string) bool {
	for _, c := range []byte(value) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (s Source) Validate() error {
	if s.AgentID == "" || len(s.AgentID) > 80 || !alphanumericDash(s.AgentID) {
		return errors.New("来源标识无效")
	}
	if len(s.SessionID) != 64 || !hexDigest(s.SessionID) {
		return errors.New("来源标识无效")
	}
	if s.ThreadID != nil && !validUUID(*s.ThreadID) {
		return errors.New("来源标识无效")
	}
	return nil
}

func (d Data) Validate() error {
	if d.SchemaVersion != 1 {
		return invalid()
	}
	ids := map[string]bool{}
	collect := func(id string) bool {
		if id == "" || ids[id] {
			return false
		}
		ids[id] = true
		return true
	}
	for _, project := range d.Projects {
		if !collect(project.ID) {
			return invalid()
		}
	}
	for _, task := range d.Tasks {
		if !collect(task.ID) {
			return invalid()
		}
	}
	for _, run := range d.Runs {
		if !collect(run.ID) {
			return invalid()
		}
	}
	for _, attention := range d.Attentions {
		if !collect(attention.ID) {
			return invalid()
		}
	}
	for _, artifact := range d.Artifacts {
		if !collect(artifact.ID) {
			return invalid()
		}
	}
	for _, project := range d.Projects {
		if _, err := Text(project.Name); err != nil {
			return invalid()
		}
	}
	if err := d.validateDependencies(); err != nil {
		return invalid()
	}
	if err := d.validateRelations(); err != nil {
		return err
	}
	return d.validateArtifacts()
}

func (d Data) validateDependencies() error {
	known := map[string]bool{}
	for _, project := range d.Projects {
		if known[project.ID] {
			return errors.New("项目记录重复")
		}
		known[project.ID] = true
	}
	graph := map[string][]string{}
	for _, project := range d.Projects {
		seen := map[string]bool{}
		for _, dependency := range project.Dependencies {
			if !known[dependency] {
				return errors.New("依赖项目不存在")
			}
			if dependency == project.ID {
				return errors.New("项目不能依赖自己")
			}
			if seen[dependency] {
				return errors.New("依赖项目不能重复")
			}
			seen[dependency] = true
		}
		graph[project.ID] = project.Dependencies
	}
	for id := range graph {
		depth, err := dependencyDepth(graph, id, map[string]int{})
		if err != nil {
			return err
		}
		if depth > 8 {
			return errors.New("依赖链最多 8 层")
		}
	}
	return nil
}

func dependencyDepth(graph map[string][]string, id string, state map[string]int) (int, error) {
	switch state[id] {
	case 1:
		return 0, errors.New("该依赖会形成循环")
	case 2:
		return 0, nil
	}
	state[id] = 1
	depth := 1
	for _, dependency := range graph[id] {
		child, err := dependencyDepth(graph, dependency, state)
		if err != nil {
			return 0, err
		}
		if child+1 > depth {
			depth = child + 1
		}
	}
	state[id] = 2
	return depth, nil
}

func (d Data) validateRelations() error {
	runs := map[string]Run{}
	for _, run := range d.Runs {
		runs[run.ID] = run
	}
	tasks := map[string]Task{}
	for _, task := range d.Tasks {
		tasks[task.ID] = task
	}
	projects := map[string]bool{}
	for _, project := range d.Projects {
		projects[project.ID] = true
	}
	for _, task := range d.Tasks {
		if task.ProjectID != nil && !projects[*task.ProjectID] {
			return invalid()
		}
		if task.CurrentRunID != nil {
			run, ok := runs[*task.CurrentRunID]
			if !ok || run.TaskID != task.ID {
				return invalid()
			}
		}
		if _, err := Text(task.Title); err != nil {
			return invalid()
		}
		if task.Source != nil {
			if err := task.Source.Validate(); err != nil {
				return invalid()
			}
		}
	}
	for _, run := range d.Runs {
		if run.Source != nil {
			if err := run.Source.Validate(); err != nil {
				return invalid()
			}
		}
		if _, ok := tasks[run.TaskID]; !ok {
			return invalid()
		}
	}
	for _, attention := range d.Attentions {
		if _, ok := runs[attention.RunID]; !ok {
			return invalid()
		}
		if attention.ArtifactID != nil {
			matched := false
			for _, artifact := range d.Artifacts {
				if artifact.ID == *attention.ArtifactID && artifact.RunID == attention.RunID {
					matched = true
					break
				}
			}
			if !matched {
				return invalid()
			}
		}
	}
	return nil
}

func (d Data) validateArtifacts() error {
	runs := map[string]Run{}
	for _, run := range d.Runs {
		runs[run.ID] = run
	}
	type chain struct {
		owner     string
		revisions map[uint64]bool
	}
	chains := map[string]*chain{}
	checklistTotal := 0
	localBytes := int64(0)
	for _, artifact := range d.Artifacts {
		if artifact.Revision == 0 || (artifact.LogicalID != nil && *artifact.LogicalID == "") {
			return invalid()
		}
		if artifact.EventRef != nil && (len(*artifact.EventRef) != 64 || !hexDigest(*artifact.EventRef)) {
			return invalid()
		}
		run, ok := runs[artifact.RunID]
		if !ok {
			return invalid()
		}
		if artifact.LogicalID != nil {
			if artifact.EventRef != nil || artifact.LocalContent == nil {
				return invalid()
			}
			entry, exists := chains[*artifact.LogicalID]
			if !exists {
				entry = &chain{owner: run.TaskID, revisions: map[uint64]bool{}}
				chains[*artifact.LogicalID] = entry
			}
			if entry.owner != run.TaskID || entry.revisions[artifact.Revision] {
				return invalid()
			}
			entry.revisions[artifact.Revision] = true
		} else if artifact.Revision != 1 {
			return invalid()
		}
		if artifact.LocalContent != nil {
			content := *artifact.LocalContent
			if artifact.EventRef != nil || len(content.SHA256) != 64 || !lowercaseHexDigest(content.SHA256) || content.Bytes > maxStoredArtifactBodyBytes {
				return invalid()
			}
			localBytes += content.Bytes
		}
		if artifact.Checklist != nil {
			items := artifact.Checklist.Items
			if len(items) > maxChecklistItemsPerArtifact {
				return invalid()
			}
			if len(items) > 0 && (artifact.EventRef != nil || artifact.LocalContent == nil) {
				return invalid()
			}
			checklistTotal += len(items)
			if checklistTotal > maxChecklistItemsTotal {
				return invalid()
			}
			seen := map[string]bool{}
			for _, item := range items {
				if !validUUID(item.ID) || seen[item.ID] {
					return invalid()
				}
				seen[item.ID] = true
				if strings.TrimSpace(item.Title) != item.Title || prompts.KnownPrivate(item.Title) {
					return invalid()
				}
				if _, err := Text(item.Title); err != nil {
					return invalid()
				}
				if item.Note != nil && (len(*item.Note) > maxChecklistNoteBytes || prompts.KnownPrivate(*item.Note)) {
					return invalid()
				}
			}
		}
	}
	for logicalID, entry := range chains {
		rooted := false
		for _, artifact := range d.Artifacts {
			if artifact.ID == logicalID && artifact.LogicalID != nil && *artifact.LogicalID == logicalID && artifact.Revision == 1 {
				rooted = true
				break
			}
		}
		if !rooted {
			return invalid()
		}
		for index := 0; index < len(entry.revisions); index++ {
			if !entry.revisions[uint64(index)+1] {
				return invalid()
			}
		}
	}
	if localBytes > maxTotalArtifactBytes {
		return invalid()
	}
	sources := map[string]bool{}
	for _, task := range d.Tasks {
		if task.Source == nil {
			continue
		}
		key := task.Source.AgentID + "\x00" + task.Source.SessionID
		if sources[key] {
			return invalid()
		}
		sources[key] = true
	}
	if len(d.EventReceipts) > maxReceipts {
		return invalid()
	}
	type receiptKey struct{ agent, session, fingerprint string }
	receipts := map[receiptKey]bool{}
	for _, receipt := range d.EventReceipts {
		if err := receipt.Source.Validate(); err != nil {
			return invalid()
		}
		if receipt.Fingerprint == "" || len(receipt.Fingerprint) > 128 {
			return invalid()
		}
		key := receiptKey{receipt.Source.AgentID, receipt.Source.SessionID, receipt.Fingerprint}
		if receipts[key] {
			return invalid()
		}
		receipts[key] = true
		run, ok := runs[receipt.RunID]
		if !ok {
			return invalid()
		}
		matched := false
		for _, task := range d.Tasks {
			if task.ID == run.TaskID && task.Source != nil && sameSource(*task.Source, receipt.Source) {
				matched = true
				break
			}
		}
		if !matched {
			return invalid()
		}
	}
	return nil
}

func sameSource(a, b Source) bool {
	if a.AgentID != b.AgentID || a.SessionID != b.SessionID {
		return false
	}
	if a.ThreadID == nil || b.ThreadID == nil {
		return a.ThreadID == nil && b.ThreadID == nil
	}
	return *a.ThreadID == *b.ThreadID
}
