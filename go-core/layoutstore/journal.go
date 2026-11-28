package layoutstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"

	"agentisland.local/core/agents"
)

const journalCap = 512 * 1024

type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type Slot struct {
	ID      string  `json:"id"`
	AgentID string  `json:"agent_id"`
	Before  Rect    `json:"before"`
	Target  Rect    `json:"target"`
	Actual  *Rect   `json:"actual,omitempty"`
	Outcome *string `json:"outcome,omitempty"`
}

type WorkspaceContext struct {
	ID                    string `json:"id"`
	ExpectedRevision      uint64 `json:"expected_revision"`
	LayoutID              string `json:"layout_id"`
	ExpectedRulesRevision uint64 `json:"expected_rules_revision"`
}

type Record struct {
	ID          string            `json:"id"`
	CreatedMS   int64             `json:"created_ms"`
	Phase       string            `json:"phase"`
	ExecutionID *string           `json:"execution_id"`
	RecoveryOf  *string           `json:"recovery_of"`
	Workspace   *WorkspaceContext `json:"workspace,omitempty"`
	Slots       []Slot            `json:"slots"`
}

type JournalList struct {
	Revision string   `json:"revision"`
	Items    []Record `json:"items"`
}

type JournalStore struct{ path string }

func NewJournalStore(path string) JournalStore { return JournalStore{path: path} }

func (s JournalStore) read() ([]Record, string, error) {
	info, err := os.Lstat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return []Record{}, "absent", nil
	}
	if err != nil {
		return nil, "", errors.New("窗口历史无法读取")
	}
	if !info.Mode().IsRegular() || info.Size() > journalCap {
		return nil, "", errors.New("窗口历史文件类型或大小不受支持，原文件保留")
	}
	data, err := os.ReadFile(s.path)
	if err != nil || len(data) > journalCap {
		return nil, "", errors.New("窗口历史无法读取")
	}
	var raw struct {
		SchemaVersion *uint32   `json:"schema_version"`
		Items         *[]Record `json:"items"`
	}
	if err := strict(data, &raw); err != nil {
		return nil, "", errors.New("窗口历史损坏或格式不支持，原件保留")
	}
	if raw.SchemaVersion == nil || raw.Items == nil {
		return nil, "", errors.New("窗口历史损坏或格式不支持，原件保留")
	}
	items := *raw.Items
	if items == nil {
		items = []Record{}
	}
	if err := validateJournal(*raw.SchemaVersion, items); err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256(data)
	return items, hex.EncodeToString(digest[:]), nil
}

func emptyHash() string {
	digest := sha256.Sum256([]byte("{}"))
	return hex.EncodeToString(digest[:])
}

func (s JournalStore) List() (JournalList, error) {
	items, revision, err := s.read()
	if err != nil {
		return JournalList{}, err
	}
	return JournalList{Revision: revision, Items: items}, nil
}

func (s JournalStore) Remove(id, expected string) (JournalList, error) {
	items, revision, err := s.read()
	if err != nil {
		return JournalList{}, err
	}
	if revision != expected {
		return JournalList{}, errors.New("历史已变化，请刷新后核对；未删除记录")
	}
	index := -1
	for i := range items {
		if items[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return JournalList{}, errors.New("此记录已不存在，请刷新")
	}
	items = append(items[:index], items[index+1:]...)
	data, err := json.Marshal(map[string]any{"schema_version": 1, "items": items})
	if err != nil || len(data) > journalCap {
		return JournalList{}, errors.New("窗口历史达到容量上限，原件保留")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return JournalList{}, errors.New("窗口历史目录无法创建")
	}
	file, err := os.CreateTemp(dir, ".journal.*.tmp")
	if err != nil {
		return JournalList{}, errors.New("窗口历史保存失败，原件保留")
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return JournalList{}, errors.New("窗口历史保存失败，原件保留")
	}
	if err := file.Close(); err != nil {
		return JournalList{}, errors.New("窗口历史保存失败，原件保留")
	}
	if err := os.Rename(staged, s.path); err != nil {
		return JournalList{}, errors.New("窗口历史保存失败，原件保留")
	}
	_, next, err := s.read()
	if err != nil {
		return JournalList{}, err
	}
	return JournalList{Revision: next, Items: items}, nil
}

func (s JournalStore) write(items []Record, expected string) (string, error) {
	if items == nil {
		items = []Record{}
	}
	if err := validateJournal(1, items); err != nil {
		return "", err
	}
	data, err := json.Marshal(map[string]any{"schema_version": 1, "items": items})
	if err != nil || len(data) > journalCap {
		return "", errors.New("窗口历史达到容量上限，原件保留")
	}
	if _, current, err := s.read(); err != nil {
		return "", err
	} else if current != expected {
		return "", errors.New("窗口历史已被修改，未覆盖原件")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", errors.New("窗口历史目录无法创建")
	}
	file, err := os.CreateTemp(dir, ".journal.*.tmp")
	if err != nil {
		return "", errors.New("窗口历史保存失败，原件保留")
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return "", errors.New("窗口历史保存失败，原件保留")
	}
	if err := file.Close(); err != nil {
		return "", errors.New("窗口历史保存失败，原件保留")
	}
	if err := os.Rename(staged, s.path); err != nil {
		return "", errors.New("窗口历史保存失败，原件保留")
	}
	_, next, err := s.read()
	if err != nil {
		return "", err
	}
	return next, nil
}

type Input struct {
	WindowID string `json:"window_id"`
	AgentID  string `json:"agent_id"`
	Before   Rect   `json:"before"`
	Target   Rect   `json:"target"`
}

type Ticket struct {
	Record    Record
	WindowIDs []string
	Revision  string
}

type FinishRow struct {
	WindowID string
	Actual   *Rect
	Status   string
}

type FinishResult struct {
	OperationID string
	Rows        []FinishRow
}

func (s JournalStore) Begin(inputs []Input, recoveryOf *string, now int64, expected *string, workspace *WorkspaceContext) (Ticket, error) {
	items, revision, err := s.read()
	if err != nil {
		return Ticket{}, err
	}
	if expected != nil && *expected != revision {
		return Ticket{}, errors.New("历史已变化，请重新预览；未移动窗口")
	}
	if len(items) >= 100 {
		return Ticket{}, errors.New("窗口历史达到100项，请先处理历史；未移动窗口")
	}
	if len(inputs) == 0 || len(inputs) > 16 {
		return Ticket{}, errors.New("请选择1至16个窗口")
	}
	if recoveryOf != nil {
		found := false
		for _, record := range items {
			if record.ID == *recoveryOf {
				found = true
				if workspace != nil {
					if record.Workspace == nil || record.Workspace.ID != workspace.ID || record.Workspace.LayoutID != workspace.LayoutID {
						return Ticket{}, errors.New("历史窗口记录不属于此工作空间布局")
					}
				}
				break
			}
		}
		if !found {
			return Ticket{}, errors.New("原窗口记录已变化，请刷新")
		}
	}
	seen := map[string]bool{}
	for _, input := range inputs {
		if input.WindowID == "" || seen[input.WindowID] {
			return Ticket{}, errors.New("所选窗口身份重复或缺失")
		}
		seen[input.WindowID] = true
	}
	identifier, err := newUUID()
	if err != nil {
		return Ticket{}, errors.New("窗口历史身份无法生成")
	}
	record := Record{ID: identifier, CreatedMS: now, Phase: "pending", RecoveryOf: recoveryOf, Workspace: workspace}
	for _, input := range inputs {
		slotID, err := newUUID()
		if err != nil {
			return Ticket{}, errors.New("窗口历史身份无法生成")
		}
		record.Slots = append(record.Slots, Slot{ID: slotID, AgentID: input.AgentID, Before: input.Before, Target: input.Target})
	}
	items = append(items, record)
	next, err := s.write(items, revision)
	if err != nil {
		return Ticket{}, err
	}
	windowIDs := make([]string, 0, len(inputs))
	for _, input := range inputs {
		windowIDs = append(windowIDs, input.WindowID)
	}
	return Ticket{Record: record, WindowIDs: windowIDs, Revision: next}, nil
}

func (s JournalStore) Finish(ticket Ticket, result *FinishResult) (Record, error) {
	items, revision, err := s.read()
	if err != nil {
		return Record{}, err
	}
	if revision != ticket.Revision {
		return Record{}, errors.New("窗口操作后历史发生变化，请核对窗口，不重复排列")
	}
	index := -1
	for i := range items {
		if items[i].ID == ticket.Record.ID {
			index = i
			break
		}
	}
	if index < 0 {
		return Record{}, errors.New("窗口意图记录已不可核实")
	}
	if !reflect.DeepEqual(items[index], ticket.Record) {
		return Record{}, errors.New("窗口意图记录已变化，原件保留")
	}
	record := &items[index]
	if result != nil {
		if !validUUID(result.OperationID) || len(result.Rows) != len(ticket.WindowIDs) {
			return Record{}, errors.New("窗口执行结果身份或范围无法核实")
		}
		seen := map[int]bool{}
		for _, row := range result.Rows {
			position := -1
			for i, id := range ticket.WindowIDs {
				if id == row.WindowID {
					position = i
					break
				}
			}
			if position < 0 {
				return Record{}, errors.New("执行结果不属于此记录")
			}
			if seen[position] || (row.Actual != nil && !validRect(*row.Actual)) {
				return Record{}, errors.New("执行结果重复或位置无法核实")
			}
			seen[position] = true
			record.Slots[position].Actual = row.Actual
			outcome := row.Status
			switch outcome {
			case "applied", "failed", "skipped", "restored", "conflict":
			default:
				return Record{}, errors.New("窗口执行结果身份或范围无法核实")
			}
			record.Slots[position].Outcome = &outcome
		}
		record.Phase = "finished"
		executionID := result.OperationID
		record.ExecutionID = &executionID
	} else {
		record.Phase = "failed"
	}
	resultRecord := *record
	if _, err := s.write(items, revision); err != nil {
		return Record{}, err
	}
	return resultRecord, nil
}

func validateJournal(schema uint32, items []Record) error {
	if schema != 1 {
		return errors.New("窗口历史格式或容量不支持，原件保留")
	}
	if len(items) > 100 {
		return errors.New("窗口历史格式或容量不支持，原件保留")
	}
	ids := map[string]bool{}
	for _, record := range items {
		if !validUUID(record.ID) || ids[record.ID] || record.CreatedMS < 0 || len(record.Slots) == 0 || len(record.Slots) > 16 {
			return errors.New("窗口历史记录身份或范围无法核实")
		}
		ids[record.ID] = true
		if record.ExecutionID != nil && !validUUID(*record.ExecutionID) {
			return errors.New("窗口历史记录身份或范围无法核实")
		}
		if record.RecoveryOf != nil && (!validUUID(*record.RecoveryOf) || *record.RecoveryOf == record.ID) {
			return errors.New("窗口历史记录身份或范围无法核实")
		}
		if record.Workspace != nil {
			if !validUUID(record.Workspace.ID) || !validUUID(record.Workspace.LayoutID) || record.Workspace.ExpectedRevision > 9007199254740991 || record.Workspace.ExpectedRulesRevision > 9007199254740991 {
				return errors.New("窗口记录的工作空间身份或版本无效")
			}
		}
		switch record.Phase {
		case "pending", "finished", "failed":
		default:
			return errors.New("窗口历史阶段不受支持")
		}
		if record.Phase == "finished" && record.ExecutionID == nil {
			return errors.New("窗口结果缺少执行身份")
		}
		if record.Phase != "finished" && record.ExecutionID != nil {
			return errors.New("窗口历史阶段与执行身份不一致")
		}
		slotIDs := map[string]bool{}
		for _, slot := range record.Slots {
			if !validUUID(slot.ID) || slotIDs[slot.ID] || !agents.KnownTool(slot.AgentID) || !validRect(slot.Before) || !validRect(slot.Target) || (slot.Actual != nil && !validRect(*slot.Actual)) {
				return errors.New("窗口历史中的工具或位置无法核实")
			}
			slotIDs[slot.ID] = true
			if record.Phase == "pending" && (slot.Actual != nil || slot.Outcome != nil) {
				return errors.New("待核对窗口记录不能声明执行结果")
			}
			if record.Phase == "finished" && slot.Outcome == nil {
				return errors.New("窗口结果记录不完整")
			}
			if slot.Outcome != nil {
				valid := false
				for _, outcome := range []string{"applied", "failed", "skipped", "restored", "conflict"} {
					if *slot.Outcome == outcome {
						valid = true
						break
					}
				}
				if !valid {
					return errors.New("窗口历史结果不受支持")
				}
			}
		}
	}
	return nil
}

func validRect(rect Rect) bool {
	return !math.IsNaN(rect.X) && !math.IsInf(rect.X, 0) &&
		!math.IsNaN(rect.Y) && !math.IsInf(rect.Y, 0) &&
		!math.IsNaN(rect.Width) && !math.IsInf(rect.Width, 0) &&
		!math.IsNaN(rect.Height) && !math.IsInf(rect.Height, 0) &&
		rect.Width > 0 && rect.Height > 0
}
