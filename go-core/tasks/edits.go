package tasks

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agentisland.local/core/internal/wirejson"
	"agentisland.local/core/prompts"
)

const maxArtifacts = 2_000

// WriteStore appends versioned edits on top of the same v1 document the
// read-only Store loads. Every mutation re-validates the full document and
// republishes it atomically; a refused edit leaves the old file untouched.
type WriteStore struct{ Path string }

func newID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", fail("io_error", "任务服务暂不可用")
	}
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), nil
}

func (s WriteStore) blobRoot() (string, error) {
	parent := filepath.Dir(s.Path)
	if parent == "" {
		return "", fail("io_error", "任务目录不可用")
	}
	return filepath.Join(parent, "task-artifact-content"), nil
}

// edit applies the mutation to a loaded document under the aggregate
// revision check, then republishes and returns the next revision.
func (s WriteStore) edit(revision uint64, mutate func(*Data) error) (Data, error) {
	data, err := (Store{Path: s.Path}).Load()
	if err != nil {
		return Data{}, err
	}
	if data.Revision != revision {
		return Data{}, fail("stale_revision", "任务已更新，请刷新后重试")
	}
	if err := mutate(&data); err != nil {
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

func (s WriteStore) write(data *Data) error {
	data.EvictedArtifacts = enforceArtifactCap(data)
	if len(data.Artifacts) > maxArtifacts {
		return fail("capacity", "产出版本留存达到上限；历史未改动")
	}
	payload, err := marshalDocument(data)
	if err != nil {
		return fail("io_error", "任务编码失败")
	}
	if len(payload) > maxBytes {
		return fail("capacity", "任务记录达到容量上限；未删除旧记录")
	}
	if err := data.Validate(); err != nil {
		return fail("read_only", err.Error())
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail("io_error", "任务目录不可写")
	}
	staged, err := os.CreateTemp(dir, "."+filepath.Base(s.Path)+".agentisland-*.tmp")
	if err != nil {
		return fail("io_error", "任务目录不可写")
	}
	stagedPath := staged.Name()
	defer os.Remove(stagedPath)
	if _, err := staged.Write(payload); err != nil || staged.Sync() != nil || staged.Close() != nil {
		return fail("io_error", "任务保存失败，原记录已保留")
	}
	check, err := (Store{Path: stagedPath}).Load()
	if err != nil {
		return fail("io_error", "任务保存失败，原记录已保留")
	}
	if check.Revision != data.Revision {
		return fail("io_error", "任务保存失败，原记录已保留")
	}
	if err := os.Rename(stagedPath, s.Path); err != nil {
		return fail("io_error", "任务保存失败，原记录已保留")
	}
	return nil
}

func marshalDocument(data *Data) ([]byte, error) {
	return wirejson.Encode(*data, "  ")
}

func enforceArtifactCap(data *Data) uint64 {
	evicted := data.EvictedArtifacts
	for len(data.Artifacts) > maxArtifacts {
		index := slices.IndexFunc(data.Artifacts, func(artifact Artifact) bool {
			if artifact.LogicalID != nil {
				return false
			}
			return !slices.ContainsFunc(data.Attentions, func(attention Attention) bool {
				return attention.ArtifactID != nil && *attention.ArtifactID == artifact.ID
			})
		})
		if index < 0 {
			break
		}
		data.Artifacts = slices.Delete(data.Artifacts, index, index+1)
		evicted++
	}
	return evicted
}

func (s WriteStore) checkProject(data *Data, project *string) error {
	if project != nil && !slices.ContainsFunc(data.Projects, func(item Project) bool { return item.ID == *project }) {
		return fail("not_found", "项目不存在")
	}
	return nil
}

func (s WriteStore) taskAt(data *Data, taskID string) (*Task, int, error) {
	index := slices.IndexFunc(data.Tasks, func(task Task) bool { return task.ID == taskID })
	if index < 0 {
		return nil, -1, fail("not_found", "任务不存在")
	}
	return &data.Tasks[index], index, nil
}

// Create mirrors tasks::Store::create.
func (s WriteStore) Create(title string, projectID *string, revision uint64, now int64) (Data, error) {
	var project *string
	if projectID != nil {
		cleaned := strings.TrimSpace(*projectID)
		if cleaned == "" {
			project = nil
		} else {
			project = &cleaned
		}
	}
	clean, err := Text(title)
	if err != nil {
		return Data{}, fail("invalid_input", err.Error())
	}
	return s.edit(revision, func(data *Data) error {
		if err := s.checkProject(data, project); err != nil {
			return err
		}
		id, err := newID()
		if err != nil {
			return err
		}
		data.Tasks = append(data.Tasks, Task{
			ID: id, Title: clean, ProjectID: project,
			CreatedMS: now, UpdatedMS: now, Revision: 1,
		})
		return nil
	})
}

// Update mirrors tasks::Store::update.
func (s WriteStore) Update(taskID string, title string, projectID *string, revision uint64, now int64) (Data, error) {
	var project *string
	if projectID != nil {
		cleaned := strings.TrimSpace(*projectID)
		if cleaned == "" {
			project = nil
		} else {
			project = &cleaned
		}
	}
	clean, err := Text(title)
	if err != nil {
		return Data{}, fail("invalid_input", err.Error())
	}
	return s.edit(revision, func(data *Data) error {
		if err := s.checkProject(data, project); err != nil {
			return err
		}
		task, _, err := s.taskAt(data, taskID)
		if err != nil {
			return err
		}
		task.Title = clean
		task.ProjectID = project
		task.UpdatedMS = now
		task.Revision++
		return nil
	})
}

// Archive mirrors tasks::Store::archive.
func (s WriteStore) Archive(taskID string, archived bool, revision uint64, now int64) (Data, error) {
	return s.edit(revision, func(data *Data) error {
		task, _, err := s.taskAt(data, taskID)
		if err != nil {
			return err
		}
		if archived {
			task.ArchivedMS = &now
		} else {
			task.ArchivedMS = nil
		}
		task.UpdatedMS = now
		task.Revision++
		return nil
	})
}

// Link mirrors tasks::Store::link.
func (s WriteStore) Link(taskID string, source Source, revision uint64, now int64) (Data, error) {
	if err := source.Validate(); err != nil {
		return Data{}, fail("invalid_input", "来源标识无效")
	}
	return s.edit(revision, func(data *Data) error {
		conflict := slices.ContainsFunc(data.Tasks, func(task Task) bool {
			return task.ID != taskID && task.Source != nil && sameSource(*task.Source, source)
		})
		if conflict {
			return fail("source_in_use", "此会话已关联其他任务")
		}
		task, _, err := s.taskAt(data, taskID)
		if err != nil {
			return err
		}
		if task.CurrentRunID != nil && task.Source != nil && !sameSource(*task.Source, source) {
			return fail("invalid_input", "已有来源运行记录的任务不能更换会话；请新建任务")
		}
		if task.Source == nil && task.CurrentRunID != nil {
			old := *task.CurrentRunID
			task.CurrentRunID = nil
			for index := range data.Attentions {
				attention := &data.Attentions[index]
				if attention.RunID == old && attention.State == "open" {
					attention.State = "expired"
				}
			}
		}
		task, _, _ = s.taskAt(data, taskID)
		task.Source = &source
		task.UpdatedMS = now
		task.Revision++
		return nil
	})
}

// Handled mirrors tasks::Store::handled.
func (s WriteStore) Handled(taskID, runID, attentionID string, revision uint64, now int64) (Data, error) {
	return s.edit(revision, func(data *Data) error {
		task, _, err := s.taskAt(data, taskID)
		if err != nil {
			return err
		}
		if task.CurrentRunID == nil || *task.CurrentRunID != runID {
			return fail("source_expired", "这次运行已过期")
		}
		index := slices.IndexFunc(data.Attentions, func(attention Attention) bool {
			return attention.ID == attentionID && attention.RunID == runID
		})
		if index < 0 {
			return fail("not_found", "需处理事项不存在")
		}
		attention := &data.Attentions[index]
		if attention.State != "open" {
			return fail("source_expired", "这条事项已处理或过期")
		}
		attention.State = "resolved"
		attention.ManualResolution = true
		runIndex := slices.IndexFunc(data.Runs, func(run Run) bool { return run.ID == runID })
		run := &data.Runs[runIndex]
		if run.Status == "waiting" {
			run.Status = "queued"
		}
		run.Revision++
		task, _, _ = s.taskAt(data, taskID)
		task.UpdatedMS = now
		task.Revision++
		return nil
	})
}

// RecordProgress mirrors tasks::Store::record_with_content.
func (s WriteStore) RecordProgress(taskID, status string, kind *string, title, content *string, revision uint64, now int64) (Data, error) {
	if status == "accepted" {
		return Data{}, fail("invalid_input", "来源验收需可信事件；本地处理不会批准工具操作")
	}
	var cleanTitle *string
	if title != nil {
		clean, err := Text(*title)
		if err != nil {
			return Data{}, fail("invalid_input", err.Error())
		}
		cleanTitle = &clean
	}
	body := ""
	if content != nil && strings.TrimSpace(*content) != "" {
		body = *content
	}
	if body != "" && cleanTitle == nil {
		return Data{}, fail("invalid_input", "保存产出正文前请先填写产出名称")
	}
	if len(body) > maxAuthoredArtifactBodyBytes {
		return Data{}, fail("capacity", "产出正文超过 64 KiB，未保存")
	}
	if body != "" && prompts.KnownPrivate(body) {
		return Data{}, fail("invalid_input", "产出正文包含已识别的凭据形态，未保存")
	}
	if cleanTitle != nil && kind == nil && status != "ready" {
		return Data{}, fail("invalid_input", "产出引用需关联结果就绪或人工关口")
	}
	var blob []byte
	if body != "" {
		blob = []byte(body)
	}
	return s.edit(revision, func(data *Data) error {
		artifactID, err := recordProgress(data, taskID, status, kind, cleanTitle, now, false)
		if err != nil {
			return err
		}
		if blob == nil {
			return nil
		}
		if artifactID == nil {
			return fail("capacity", "产出留存已满，正文未保存")
		}
		root, err := s.blobRoot()
		if err != nil {
			return err
		}
		stored, err := putBlob(root, blob, localContentBytes(data))
		if err != nil {
			return err
		}
		index := slices.IndexFunc(data.Artifacts, func(artifact Artifact) bool { return artifact.ID == *artifactID })
		if index < 0 {
			return fail("capacity", "产出留存已满，正文未保存")
		}
		data.Artifacts[index].LocalContent = &stored
		return nil
	})
}

// RecordArtifactVersion mirrors tasks::Store::record_local_artifact_version.
func (s WriteStore) RecordArtifactVersion(taskID, artifactID, title, content string, revision uint64, now int64) (Data, error) {
	clean, err := Text(title)
	if err != nil {
		return Data{}, fail("invalid_input", err.Error())
	}
	if strings.TrimSpace(content) == "" {
		return Data{}, fail("invalid_input", "新版本正文不能为空")
	}
	if len(content) > maxAuthoredArtifactBodyBytes {
		return Data{}, fail("capacity", "产出正文超过 64 KiB，未保存")
	}
	if prompts.KnownPrivate(content) {
		return Data{}, fail("invalid_input", "产出正文包含已识别的凭据形态，未保存")
	}
	return s.edit(revision, func(data *Data) error {
		task, _, err := s.taskAt(data, taskID)
		if err != nil {
			return err
		}
		if task.ArchivedMS != nil {
			return fail("invalid_input", "请先恢复任务")
		}
		selected, _, err := data.localArtifactVersionRef(taskID, artifactID)
		if err != nil {
			return err
		}
		logicalID := selected.LogicalID
		for index := range data.Artifacts {
			artifact := &data.Artifacts[index]
			owner := artifact.ID
			if artifact.LogicalID != nil {
				owner = *artifact.LogicalID
			}
			if owner == logicalID && artifact.LogicalID == nil {
				mark := logicalID
				artifact.LogicalID = &mark
			}
		}
		runID := ""
		if task.CurrentRunID != nil {
			runID = *task.CurrentRunID
		} else {
			runID = selected.RunID
		}
		if !slices.ContainsFunc(data.Runs, func(run Run) bool { return run.ID == runID && run.TaskID == taskID }) {
			return fail("source_mismatch", "当前运行不属于所选任务")
		}
		newIDValue, err := newID()
		if err != nil {
			return err
		}
		nextRevision := chainCurrentRevision(data, logicalID) + 1
		kind := "result_review"
		if index := slices.IndexFunc(data.Artifacts, func(item Artifact) bool { return item.ID == selected.EntryID }); index >= 0 {
			kind = data.Artifacts[index].Kind
		} else {
			return fail("not_found", "产出版本不存在")
		}
		data.Artifacts = append(data.Artifacts, Artifact{
			ID: newIDValue, LogicalID: &logicalID, RunID: runID,
			Title: clean, Revision: nextRevision, Kind: kind,
		})
		data.EvictedArtifacts = enforceArtifactCap(data)
		if len(data.Artifacts) > maxArtifacts {
			return fail("capacity", "产出版本留存达到上限；历史未改动")
		}
		root, err := s.blobRoot()
		if err != nil {
			return err
		}
		stored, err := putBlob(root, []byte(content), localContentBytes(data))
		if err != nil {
			return err
		}
		index := slices.IndexFunc(data.Artifacts, func(item Artifact) bool { return item.ID == newIDValue })
		if index < 0 {
			return fail("capacity", "产出版本留存达到上限；正文未保存")
		}
		data.Artifacts[index].LocalContent = &stored
		runIndex := slices.IndexFunc(data.Runs, func(run Run) bool { return run.ID == runID && run.TaskID == taskID })
		run := &data.Runs[runIndex]
		run.Revision++
		task, _, _ = s.taskAt(data, taskID)
		task.UpdatedMS = now
		task.Revision++
		return nil
	})
}

// RestoreArtifactVersion mirrors tasks::Store::restore_local_artifact_version.
func (s WriteStore) RestoreArtifactVersion(taskID, artifactID string, revision uint64, now int64) (Data, error) {
	snapshot, err := (Store{Path: s.Path}).Load()
	if err != nil {
		return Data{}, err
	}
	if snapshot.Revision != revision {
		return Data{}, fail("stale_revision", "任务已更新，请刷新后重试")
	}
	version, contentRef, err := snapshot.localArtifactVersionRef(taskID, artifactID)
	if err != nil {
		return Data{}, err
	}
	root, err := s.blobRoot()
	if err != nil {
		return Data{}, err
	}
	bytes, err := (BlobStore{Root: root}).Read(contentRef.SHA256, contentRef.Bytes)
	if err != nil {
		return Data{}, fail("io_error", "本地产出正文不可读")
	}
	body := string(bytes)
	readable := LocalContent(body, now)
	if !readable.Available {
		return Data{}, fail("invalid_input", readable.Notice)
	}
	return s.RecordArtifactVersion(taskID, artifactID, version.Title, body, revision, now)
}

func localContentBytes(data *Data) int {
	total := 0
	for _, artifact := range data.Artifacts {
		if artifact.LocalContent != nil {
			total += int(artifact.LocalContent.Bytes)
		}
	}
	return total
}

func chainCurrentRevision(data *Data, logicalID string) uint64 {
	latest := uint64(0)
	for _, artifact := range data.Artifacts {
		owner := artifact.ID
		if artifact.LogicalID != nil {
			owner = *artifact.LogicalID
		}
		if owner == logicalID && artifact.Revision > latest {
			latest = artifact.Revision
		}
	}
	return latest
}

func putBlob(root string, payload []byte, referenced int) (LocalArtifactContentRef, error) {
	if len(payload) > maxContentBytes {
		return LocalArtifactContentRef{}, fail("capacity", "产出正文超过存储上限")
	}
	if referenced+len(payload) > maxTotalArtifactBytes {
		return LocalArtifactContentRef{}, fail("capacity", "产出存储已满；未保存")
	}
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return LocalArtifactContentRef{}, fail("io_error", "产出存储不可用")
		}
	} else if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return LocalArtifactContentRef{}, fail("io_error", "产出存储不可用")
	}
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	target := filepath.Join(root, digest+".blob")
	if _, err := os.Lstat(target); err == nil {
		existing, err := os.ReadFile(target)
		if err != nil || len(existing) != len(payload) || sha256.Sum256(existing) != sum {
			return LocalArtifactContentRef{}, fail("io_error", "本地产出正文完整性校验失败")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			existing, err := os.ReadFile(target)
			if err != nil || len(existing) != len(payload) || sha256.Sum256(existing) != sum {
				return LocalArtifactContentRef{}, fail("io_error", "本地产出正文完整性校验失败")
			}
		} else if err != nil {
			return LocalArtifactContentRef{}, fail("io_error", "产出存储不可用")
		} else {
			if _, err := file.Write(payload); err != nil || file.Sync() != nil || file.Close() != nil {
				return LocalArtifactContentRef{}, fail("io_error", "产出存储不可用")
			}
		}
	} else {
		return LocalArtifactContentRef{}, fail("io_error", "产出存储不可用")
	}
	return LocalArtifactContentRef{SHA256: digest, Bytes: int64(len(payload))}, nil
}

func recordProgress(data *Data, taskID, status string, kind *string, title *string, now int64, observed bool) (*string, error) {
	taskIndex := slices.IndexFunc(data.Tasks, func(task Task) bool { return task.ID == taskID })
	if taskIndex < 0 {
		return nil, fail("not_found", "任务不存在")
	}
	task := &data.Tasks[taskIndex]
	if task.ArchivedMS != nil && !observed {
		return nil, fail("invalid_input", "请先恢复任务")
	}
	runSource := task.Source
	oldRunID := task.CurrentRunID
	var old *Run
	if oldRunID != nil {
		if index := slices.IndexFunc(data.Runs, func(run Run) bool { return run.ID == *oldRunID }); index >= 0 {
			old = &data.Runs[index]
		}
	}
	finished := old != nil && slices.Contains([]string{"ready", "accepted", "failed", "cancelled"}, old.Status)
	startNew := old == nil || (finished && (observed || status == "running" || status == "waiting"))
	runID := ""
	if startNew {
		if oldRunID != nil {
			for index := range data.Attentions {
				attention := &data.Attentions[index]
				if attention.RunID == *oldRunID && attention.State == "open" {
					attention.State = "expired"
				}
			}
		}
		newRun, err := newID()
		if err != nil {
			return nil, err
		}
		runID = newRun
		data.Runs = append(data.Runs, Run{
			Source: runSource, ID: runID, TaskID: taskID, Status: status,
			StartedMS: now, Revision: 1,
		})
	} else {
		if old != nil && old.Status == "accepted" && status != "accepted" {
			return nil, fail("run_already_accepted", "这次运行已被受理，不能被后来的结果改回未完成状态")
		}
		if oldRunID == nil {
			return nil, fail("not_found", "任务不存在")
		}
		runID = *oldRunID
	}
	for index := range data.Attentions {
		attention := &data.Attentions[index]
		if attention.RunID == runID && attention.State == "open" {
			attention.State = "expired"
		}
	}
	runIndex := slices.IndexFunc(data.Runs, func(run Run) bool { return run.ID == runID })
	run := &data.Runs[runIndex]
	run.Status = status
	run.Revision++
	if slices.Contains([]string{"ready", "failed", "cancelled", "accepted"}, status) {
		run.FinishedMS = &now
	} else {
		run.FinishedMS = nil
	}
	if kind != nil && status != "waiting" && status != "ready" {
		return nil, fail("invalid_input", "人工关口需关联等待或结果就绪状态")
	}
	var artifactID *string
	if title != nil {
		newArtifact, err := newID()
		if err != nil {
			return nil, err
		}
		artifactID = &newArtifact
		artifactKind := "result_review"
		if kind != nil {
			artifactKind = *kind
		}
		data.Artifacts = append(data.Artifacts, Artifact{
			ID: newArtifact, RunID: runID, Title: *title, Revision: 1,
			Kind: artifactKind,
		})
		enforceArtifactCap(data)
	}
	if kind != nil {
		attentionID, err := newID()
		if err != nil {
			return nil, err
		}
		data.Attentions = append(data.Attentions, Attention{
			Observed: observed, ID: attentionID, RunID: runID,
			Kind: *kind, State: "open", ArtifactID: artifactID,
		})
	}
	task.CurrentRunID = &runID
	task.UpdatedMS = now
	task.Revision++
	return artifactID, nil
}
