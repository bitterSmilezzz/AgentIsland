package tasks

import (
	"strconv"
	"strings"
)

// ArtifactVersion is one immutable local version of a logical artifact.
type ArtifactVersion struct {
	LogicalID string  `json:"logical_id"`
	EntryID   string  `json:"entry_id"`
	RunID     string  `json:"run_id"`
	Title     string  `json:"title"`
	Revision  uint64  `json:"revision"`
	EventRef  *string `json:"event_ref"`
}

// ArtifactCompare is returned only after an explicit user comparison.
type ArtifactCompare struct {
	FromRevision uint64 `json:"fromRevision"`
	ToRevision   uint64 `json:"toRevision"`
	TitleFrom    string `json:"titleFrom"`
	TitleTo      string `json:"titleTo"`
	TitleChanged bool   `json:"titleChanged"`
	CrossRun     bool   `json:"crossRun"`
	ContentDiff  string `json:"contentDiff"`
}

func (d Data) localArtifactVersionRef(taskID, artifactID string) (*ArtifactVersion, *LocalArtifactContentRef, error) {
	taskFound := false
	for _, task := range d.Tasks {
		if task.ID == taskID {
			taskFound = true
			break
		}
	}
	if !taskFound {
		return nil, nil, fail("not_found", "任务不存在")
	}
	for _, artifact := range d.Artifacts {
		if artifact.ID != artifactID {
			continue
		}
		runFound := false
		for _, run := range d.Runs {
			if run.ID == artifact.RunID && run.TaskID == taskID {
				runFound = true
				break
			}
		}
		if !runFound {
			return nil, nil, fail("source_mismatch", "产出版本不属于所选任务")
		}
		if artifact.EventRef != nil {
			return nil, nil, fail("external_readonly_cannot_evolve", "来源事件产物不能创建本地版本")
		}
		if artifact.LocalContent == nil {
			return nil, nil, fail("content_missing", "本地产出版本没有保存正文")
		}
		logicalID := artifact.ID
		if artifact.LogicalID != nil {
			logicalID = *artifact.LogicalID
		}
		version := &ArtifactVersion{
			LogicalID: logicalID, EntryID: artifact.ID, RunID: artifact.RunID,
			Title: artifact.Title, Revision: artifact.Revision, EventRef: artifact.EventRef,
		}
		content := *artifact.LocalContent
		return version, &content, nil
	}
	return nil, nil, fail("not_found", "所选产出版本不存在")
}

// LocalArtifactVersionPair resolves two exact local versions after checking
// task ownership, chain identity, and the revision supplied by the UI.
func (d Data) LocalArtifactVersionPair(taskID, fromID, toID string, expected uint64) (*ArtifactVersion, *LocalArtifactContentRef, *ArtifactVersion, *LocalArtifactContentRef, error) {
	if d.Revision != expected {
		return nil, nil, nil, nil, fail("conflict", "任务已更新，请刷新后重试")
	}
	from, fromContent, err := d.localArtifactVersionRef(taskID, fromID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	to, toContent, err := d.localArtifactVersionRef(taskID, toID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if from.LogicalID != to.LogicalID {
		return nil, nil, nil, nil, fail("source_mismatch", "所选版本不属于同一逻辑产出")
	}
	return from, fromContent, to, toContent, nil
}

// CompareContent compares metadata and bodies of two local versions.
func CompareContent(from, to ArtifactVersion, fromBody, toBody string) (ArtifactCompare, error) {
	if from.LogicalID != to.LogicalID {
		return ArtifactCompare{}, fail("source_mismatch", "所选版本不属于同一逻辑产出")
	}
	if from.EventRef != nil || to.EventRef != nil {
		return ArtifactCompare{}, fail("external_readonly_cannot_evolve", "来源事件产物不能创建本地版本")
	}
	return ArtifactCompare{
		FromRevision: from.Revision, ToRevision: to.Revision,
		TitleFrom: from.Title, TitleTo: to.Title, TitleChanged: from.Title != to.Title,
		CrossRun:    from.RunID != to.RunID,
		ContentDiff: LineDiff(from.Revision, to.Revision, fromBody, toBody),
	}, nil
}

const maxLCSCells = 250_000

// LineDiff uses LCS for small bodies. Past the cell budget it falls back to
// one exact change interval between the common prefix and suffix, so a 64 KiB
// body can never trigger unbounded computation.
func LineDiff(fromRevision, toRevision uint64, from, to string) string {
	var oldLines, newLines []string
	if from != "" {
		oldLines = splitInclusive(from)
	}
	if to != "" {
		newLines = splitInclusive(to)
	}
	output := "--- v" + strconv.FormatUint(fromRevision, 10) + "\n+++ v" + strconv.FormatUint(toRevision, 10) + "\n"
	if from == to {
		return output + "正文没有变化\n"
	}
	cells := uint64(len(oldLines)+1) * uint64(len(newLines)+1)
	if cells > maxLCSCells {
		prefix := 0
		for prefix < minInt(len(oldLines), len(newLines)) && oldLines[prefix] == newLines[prefix] {
			prefix++
		}
		suffix := 0
		for suffix < minInt(len(oldLines)-prefix, len(newLines)-prefix) && oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
			suffix++
		}
		output += "大段正文采用单一变更区间显示\n"
		for _, line := range oldLines[:prefix] {
			output = pushDiffLine(output, ' ', line)
		}
		for _, line := range oldLines[prefix : len(oldLines)-suffix] {
			output = pushDiffLine(output, '-', line)
		}
		for _, line := range newLines[prefix : len(newLines)-suffix] {
			output = pushDiffLine(output, '+', line)
		}
		for _, line := range oldLines[len(oldLines)-suffix:] {
			output = pushDiffLine(output, ' ', line)
		}
		return output
	}
	columns := len(newLines) + 1
	lcs := make([]uint32, cells)
	for oldIndex := len(oldLines) - 1; oldIndex >= 0; oldIndex-- {
		for newIndex := len(newLines) - 1; newIndex >= 0; newIndex-- {
			cell := oldIndex*columns + newIndex
			if oldLines[oldIndex] == newLines[newIndex] {
				lcs[cell] = 1 + lcs[(oldIndex+1)*columns+newIndex+1]
			} else {
				left := lcs[(oldIndex+1)*columns+newIndex]
				right := lcs[oldIndex*columns+newIndex+1]
				if right > left {
					left = right
				}
				lcs[cell] = left
			}
		}
	}
	oldIndex, newIndex := 0, 0
	for oldIndex < len(oldLines) && newIndex < len(newLines) {
		switch {
		case oldLines[oldIndex] == newLines[newIndex]:
			output = pushDiffLine(output, ' ', oldLines[oldIndex])
			oldIndex++
			newIndex++
		case lcs[(oldIndex+1)*columns+newIndex] >= lcs[oldIndex*columns+newIndex+1]:
			output = pushDiffLine(output, '-', oldLines[oldIndex])
			oldIndex++
		default:
			output = pushDiffLine(output, '+', newLines[newIndex])
			newIndex++
		}
	}
	for ; oldIndex < len(oldLines); oldIndex++ {
		output = pushDiffLine(output, '-', oldLines[oldIndex])
	}
	for ; newIndex < len(newLines); newIndex++ {
		output = pushDiffLine(output, '+', newLines[newIndex])
	}
	return output
}

func pushDiffLine(output string, marker rune, line string) string {
	return output + string(marker) + line + suffixNewline(line)
}

func suffixNewline(line string) string {
	if strings.HasSuffix(line, "\n") {
		return ""
	}
	return "\n"
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func splitInclusive(value string) []string {
	lines := strings.SplitAfter(value, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
