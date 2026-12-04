package skillspackage

import (
	"bytes"
	"errors"
	"math"
	"os"
	"slices"
)

type Change struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type Preview struct {
	PlanID      string   `json:"plan_id"`
	Name        string   `json:"name"`
	Action      string   `json:"action"`
	Files       int      `json:"files"`
	Bytes       int      `json:"bytes"`
	Changes     []Change `json:"changes"`
	ChangeCount int      `json:"change_count"`
	ExpiresMS   int64    `json:"expires_ms"`
	Notice      string   `json:"notice"`
	Target      *Tool    `json:"target"`
	Source      *Tool    `json:"source"`
}

func (s *Store) RestorePreview(id, expected string) (Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := openDirectory(s.home)
	if err != nil {
		return Preview{}, refusal(err, "目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	records, err := recordsRoot(home)
	if err != nil {
		return Preview{}, errors.New("安装记录目录不可读")
	}
	defer records.Close()
	inspected, err := inspectRecovery(home, records, id)
	if err != nil {
		return Preview{}, err
	}
	if inspected.row.State != "applied" || inspected.row.Revision != expected {
		return Preview{}, errors.New("恢复对象已变化，请刷新记录")
	}
	current, err := recordsRoot(home)
	if err != nil {
		return Preview{}, errors.New("安装记录目录已变化")
	}
	defer current.Close()
	before, firstErr := records.Stat()
	after, secondErr := current.Stat()
	if firstErr != nil || secondErr != nil || !os.SameFile(before, after) {
		return Preview{}, errors.New("安装记录目录已变化")
	}
	action := "remove"
	kept := inspected.kept
	if kept == nil {
		kept = &Tree{}
	} else {
		action = "restore"
	}
	changes := differences(inspected.live.Nodes, kept.Nodes)
	return Preview{
		PlanID: expected, Name: inspected.row.Name, Action: action, Files: kept.Files, Bytes: kept.Bytes,
		Changes: changes[:min(len(changes), 100)], ChangeCount: len(changes), ExpiresMS: math.MaxInt64,
		Notice: "恢复前再次核实当前与保留目录；检测到后续修改就拒绝。本次包移回保留目录，启停配置不变。",
		Target: inspected.row.Target,
	}, nil
}

func differences(old, next map[string]node) []Change {
	names := make([]string, 0, len(old)+len(next))
	for name := range old {
		names = append(names, name)
	}
	for name := range next {
		names = append(names, name)
	}
	slices.Sort(names)
	changes := make([]Change, 0)
	for _, name := range slices.Compact(names) {
		a, had := old[name]
		b, has := next[name]
		var kind string
		switch {
		case !had:
			kind = "added"
		case !has:
			kind = "removed"
		case a.present != b.present || a.executable != b.executable || !bytes.Equal(a.bytes, b.bytes):
			kind = "changed"
		default:
			continue
		}
		changes = append(changes, Change{Path: name, Kind: kind})
	}
	return changes
}
