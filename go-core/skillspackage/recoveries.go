package skillspackage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strconv"
	"unicode/utf8"
)

type Receipt struct {
	Schema    uint8   `json:"schema"`
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	CreatedMS int64   `json:"created_ms"`
	Before    *string `json:"before"`
	After     string  `json:"after"`
	Target    Tool    `json:"target"`
}

type Recovery struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedMS int64  `json:"created_ms"`
	State     string `json:"state"`
	Revision  string `json:"revision"`
	Notice    string `json:"notice"`
	Target    *Tool  `json:"target"`
}

func (s *Store) Recoveries() ([]Recovery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := openDirectory(s.home)
	if err != nil {
		return nil, refusal(err, "目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	records, err := recordsRoot(home)
	if errors.Is(err, os.ErrNotExist) {
		return []Recovery{}, nil
	}
	if err != nil {
		return nil, errors.New("安装记录目录不可读")
	}
	defer records.Close()
	names, err := listNames(records, MaxNodes)
	if err != nil {
		return nil, err
	}
	rows := make([]Recovery, 0, len(names))
	for _, id := range names {
		inspected, err := inspectRecovery(home, records, id)
		row := inspected.row
		if err != nil {
			row = Recovery{Name: "未核实的安装记录", State: "unreadable", Notice: "记录或保留目录不可读；原件保留，恢复不可用。"}
			if validID(id) {
				row.ID = id
			}
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].CreatedMS != rows[j].CreatedMS {
			return rows[i].CreatedMS > rows[j].CreatedMS
		}
		return rows[i].ID < rows[j].ID
	})
	return rows, nil
}

func recordsRoot(home *os.File) (*os.File, error) {
	agents, err := openChild(home, ".agents", true)
	if err != nil {
		return nil, err
	}
	defer agents.Close()
	return openChild(agents, ".agentisland-skill-installs", true)
}

func skillsRoot(home *os.File, tool Tool) (*os.File, error) {
	base, err := openChild(home, tool.directory(), true)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	return openChild(base, "skills", true)
}

func readReceipt(root *os.File, id string) (Receipt, error) {
	file, err := openChild(root, "receipt.json", false)
	if err != nil {
		return Receipt{}, errors.New("安装记录不可读")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return Receipt{}, errors.New("安装记录类型或大小不受支持")
	}
	data, err := readRegular(file, info, 4096)
	if err != nil || !stillChild(root, "receipt.json", info) || !utf8.Valid(data) {
		return Receipt{}, errors.New("安装记录不可读")
	}
	var wire struct {
		Receipt
		CreatedMS *int64          `json:"created_ms"`
		Target    json.RawMessage `json:"target"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil || decoder.Decode(&struct{}{}) != io.EOF || wire.CreatedMS == nil {
		return Receipt{}, errors.New("安装记录损坏，原件保留")
	}
	receipt := wire.Receipt
	receipt.CreatedMS = *wire.CreatedMS
	receipt.Target = ToolCodex
	if wire.Target != nil {
		if err := json.Unmarshal(wire.Target, &receipt.Target); err != nil || string(wire.Target) == "null" {
			return Receipt{}, errors.New("安装记录损坏，原件保留")
		}
	}
	if receipt.Schema != 1 || receipt.ID != id || (receipt.Target != ToolCodex && receipt.Target != ToolClaude) ||
		!receipt.Target.permits(receipt.Name) || !digestValid(receipt.After) || (receipt.Before != nil && !digestValid(*receipt.Before)) {
		return Receipt{}, errors.New("安装记录结构不受支持，原件保留")
	}
	return receipt, nil
}

type recoveryInspection struct {
	row        Recovery
	receipt    Receipt
	live, kept *Tree
}

func inspectRecovery(home, records *os.File, id string) (recoveryInspection, error) {
	if !validID(id) {
		return recoveryInspection{}, errors.New("安装记录标识不受支持")
	}
	root, err := openChild(records, id, true)
	if err != nil {
		return recoveryInspection{}, errors.New("安装记录目录不可读")
	}
	defer root.Close()
	identity, err := root.Stat()
	if err != nil {
		return recoveryInspection{}, errors.New("安装记录目录不可读")
	}
	receipt, err := readReceipt(root, id)
	if err != nil {
		return recoveryInspection{}, err
	}
	live, err := scanInstalled(home, receipt.Target, receipt.Name)
	if err != nil {
		return recoveryInspection{}, err
	}
	inspected, err := inspectKeptPackage(root, receipt, live)
	if err != nil {
		return recoveryInspection{}, err
	}
	if !stillChild(records, id, identity) {
		return recoveryInspection{}, errors.New("安装记录目录已变化")
	}
	return inspected, nil
}

func inspectKeptPackage(record *os.File, receipt Receipt, live *Tree) (recoveryInspection, error) {
	kept, err := scanChild(record, "package")
	if err != nil {
		return recoveryInspection{}, err
	}
	confirmed, err := readReceipt(record, receipt.ID)
	if err != nil || !sameReceipt(receipt, confirmed) {
		return recoveryInspection{}, errors.New("安装记录已变化")
	}
	current, backup := treeRevision(live), treeRevision(kept)
	state, notice := "conflict", "目标或保留包已变化；不自动覆盖，请在本机核对"
	if current != nil && *current == receipt.After && equalOptional(backup, receipt.Before) {
		state, notice = "applied", "可将本次安装移回保留目录"
		if receipt.Before != nil {
			notice = "可恢复更新前的完整技能包"
		}
	} else if equalOptional(current, receipt.Before) && backup != nil && *backup == receipt.After {
		state, notice = "inactive", "目标未应用此包或已移回；保留目录不自动删除"
	}
	row := Recovery{ID: receipt.ID, Name: receipt.Name, CreatedMS: receipt.CreatedMS, State: state,
		Revision: recoveryRevision(receipt, current, backup), Notice: notice, Target: &receipt.Target}
	return recoveryInspection{row: row, receipt: receipt, live: live, kept: kept}, nil
}

func sameReceipt(a, b Receipt) bool {
	return a.Schema == b.Schema && a.ID == b.ID && a.Name == b.Name && a.CreatedMS == b.CreatedMS &&
		a.Target == b.Target && a.After == b.After && equalOptional(a.Before, b.Before)
}

func recoveryRevision(receipt Receipt, live, kept *string) string {
	return sha256Hex(receipt.ID + "\n" + debugTarget(receipt.Target) + "\n" + debugOption(live) + "\n" + debugOption(kept))
}

func scanInstalled(home *os.File, tool Tool, name string) (*Tree, error) {
	skills, err := skillsRoot(home, tool)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("技能根目录不可读")
	}
	defer skills.Close()
	tree, err := scanChild(skills, name)
	if err != nil {
		return nil, err
	}
	current, err := skillsRoot(home, tool)
	if err != nil {
		return nil, errors.New("技能根目录已变化")
	}
	defer current.Close()
	before, firstErr := skills.Stat()
	after, secondErr := current.Stat()
	if firstErr != nil || secondErr != nil || !os.SameFile(before, after) {
		return nil, errors.New("技能根目录已变化")
	}
	return tree, nil
}

func scanChild(parent *os.File, name string) (*Tree, error) {
	file, err := openChild(parent, name, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("技能文件不可读、已变化或为链接")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, errors.New("技能文件信息不可读")
	}
	tree, err := scanDirectory(file)
	if err != nil {
		return nil, err
	}
	if !stillChild(parent, name, info) {
		return nil, errors.New("技能目录在扫描中变化，请重新选择")
	}
	tree.rootInfo = info
	return &tree, nil
}

func treeRevision(tree *Tree) *string {
	if tree == nil {
		return nil
	}
	return &tree.Revision
}

func equalOptional(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func debugTarget(tool Tool) string {
	if tool == ToolClaude {
		return "Claude"
	}
	return "Codex"
}

func debugOption(value *string) string {
	if value == nil {
		return "None"
	}
	return "Some(" + strconv.Quote(*value) + ")"
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func digestValid(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !(c >= 48 && c <= 57 || c >= 97 && c <= 102 || c >= 65 && c <= 70) {
			return false
		}
	}
	return true
}

func validID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if id[i] != 45 {
				return false
			}
			continue
		}
		c := id[i]
		if !(c >= 48 && c <= 57 || c >= 97 && c <= 102) {
			return false
		}
	}
	return true
}
