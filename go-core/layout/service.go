package layout

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

const (
	snapshotTTL = 60 * time.Second
	previewTTL  = uint64(15 * 1000)
)

type Snapshot struct {
	Revision uint64            `json:"revision"`
	Displays []DisplayArea     `json:"displays"`
	Windows  []WindowCandidate `json:"windows"`
	Warnings []string          `json:"warnings"`
}

type Preview struct {
	PreviewID string   `json:"preview_id"`
	Revision  uint64   `json:"revision"`
	CreatedMS uint64   `json:"created_ms"`
	ExpiresMS uint64   `json:"expires_ms"`
	Geometry  Geometry `json:"geometry"`
}

type Store struct {
	snapshot  *Snapshot
	readAt    time.Time
	preview   *Preview
	previewAt time.Time
	handles   map[string]Handle
	operation *Operation
	recovery  *recoveryIntent
}

func NewStore() *Store { return &Store{handles: map[string]Handle{}} }

// Replace installs a fresh enumeration. Old selection and preview are dropped
// so a stale revision can never be reused.
func (s *Store) Replace(displays []DisplayArea, windows []WindowCandidate, warnings []string, now time.Time) (Snapshot, error) {
	return s.ReplaceWithHandles(displays, windows, nil, warnings, now)
}

func (s *Store) ReplaceWithHandles(displays []DisplayArea, windows []WindowCandidate, handles map[string]Handle, warnings []string, now time.Time) (Snapshot, error) {
	if handles == nil {
		handles = map[string]Handle{}
	}
	var revision uint64
	if s.snapshot != nil {
		revision = s.snapshot.Revision
	}
	if revision == ^uint64(0) {
		return Snapshot{}, errors.New("窗口读取版本已耗尽，请重启应用")
	}
	revision++
	seen := map[string]bool{}
	candidates := make([]WindowCandidate, 0, len(windows))
	for _, window := range windows {
		if window.WindowID == "" || seen[window.WindowID] {
			return Snapshot{}, errors.New("窗口读取身份重复，请重新读取")
		}
		seen[window.WindowID] = true
		window.ScreenID = dominantScreen(window.Rect, displays)
		candidates = append(candidates, window)
	}
	snapshot := Snapshot{Revision: revision, Displays: displays, Windows: candidates, Warnings: warnings}
	s.snapshot = &snapshot
	s.readAt = now
	s.preview = nil
	s.previewAt = time.Time{}
	s.recovery = nil
	s.handles = handles
	return snapshot, nil
}

func dominantScreen(rect Rect, displays []DisplayArea) *string {
	var best *string
	bestOverlap := 0.0
	for _, display := range displays {
		area := display.Rect
		width := minFloat(rect.X+rect.Width, area.X+area.Width) - maxFloat(rect.X, area.X)
		height := minFloat(rect.Y+rect.Height, area.Y+area.Height) - maxFloat(rect.Y, area.Y)
		overlap := width * height
		if overlap < 0 {
			overlap = 0
		}
		if overlap > bestOverlap {
			id := display.ScreenID
			best = &id
			bestOverlap = overlap
		}
	}
	return best
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func (s *Store) fresh(expected uint64, now time.Time) (*Snapshot, error) {
	if s.snapshot == nil {
		return nil, errors.New("请先读取工具窗口")
	}
	if s.snapshot.Revision != expected || now.Sub(s.readAt) >= snapshotTTL {
		return nil, errors.New("窗口列表已变化或过期，请重新读取")
	}
	return s.snapshot, nil
}

func (s *Store) RuleSelection(selection []string, screenID string, expected uint64, now time.Time) ([]string, string, error) {
	snapshot, err := s.fresh(expected, now)
	if err != nil {
		return nil, "", err
	}
	screen := -1
	for index, display := range snapshot.Displays {
		if display.ScreenID == screenID {
			screen = index
			break
		}
	}
	if screen < 0 {
		return nil, "", errors.New("请选择目标屏幕")
	}
	seen := map[string]bool{}
	tools := make([]string, 0, len(selection))
	for _, id := range selection {
		if seen[id] {
			return nil, "", errors.New("不能重复选择窗口")
		}
		seen[id] = true
		found := false
		for _, window := range snapshot.Windows {
			if window.WindowID == id {
				tools = append(tools, window.AgentID)
				found = true
				break
			}
		}
		if !found {
			return nil, "", errors.New("所选窗口已失效")
		}
	}
	preference := "choose"
	if screen == 0 {
		preference = "primary"
	}
	return tools, preference, nil
}

func (s *Store) Preview(selection []string, screenID string, template Template, gap float64, expected uint64, nowMS uint64, now time.Time) (Preview, error) {
	s.preview = nil
	snapshot, err := s.fresh(expected, now)
	if err != nil {
		return Preview{}, err
	}
	var display *DisplayArea
	for index := range snapshot.Displays {
		if snapshot.Displays[index].ScreenID == screenID {
			display = &snapshot.Displays[index]
			break
		}
	}
	if display == nil {
		return Preview{}, errors.New("目标屏幕已失效，请重新读取")
	}
	windows := make([]WindowCandidate, 0, len(selection))
	for _, id := range selection {
		found := false
		for _, window := range snapshot.Windows {
			if window.WindowID == id {
				windows = append(windows, window)
				found = true
				break
			}
		}
		if !found {
			return Preview{}, errors.New("所选窗口已失效，请重新读取")
		}
	}
	geometry, err := PreviewGeometry(*display, windows, template, gap)
	if err != nil {
		return Preview{}, err
	}
	if nowMS > ^uint64(0)-previewTTL {
		return Preview{}, errors.New("预览时间无效")
	}
	id, err := randomUUID()
	if err != nil {
		return Preview{}, err
	}
	preview := Preview{PreviewID: id, Revision: snapshot.Revision, CreatedMS: nowMS, ExpiresMS: nowMS + previewTTL, Geometry: geometry}
	s.preview = &preview
	s.previewAt = now
	s.recovery = nil
	return preview, nil
}

func (s *Store) ResolveRule(tools []string, names map[string]string, warnings []string, expected uint64, now time.Time) ([]string, *string, error) {
	snapshot, err := s.fresh(expected, now)
	if err != nil {
		return nil, nil, err
	}
	if len(warnings) > 0 || len(snapshot.Warnings) > 0 {
		reason := "窗口读取不完整，请重新选择并核对"
		return []string{}, &reason, nil
	}
	seen := map[string]bool{}
	selection := make([]string, 0, len(tools))
	var reason *string
	for _, tool := range tools {
		name := "工具"
		if names != nil && names[tool] != "" {
			name = names[tool]
		}
		candidates := 0
		var candidate WindowCandidate
		for _, window := range snapshot.Windows {
			if window.AgentID == tool {
				candidates++
				candidate = window
			}
		}
		if seen[tool] || candidates != 1 {
			text := fmt.Sprintf("%s 窗口缺失或有多个候选，请重新选择", name)
			reason = &text
			break
		}
		seen[tool] = true
		if candidate.Restriction != nil {
			text := fmt.Sprintf("%s 窗口暂不可调整，请检查限制", name)
			reason = &text
			break
		}
		selection = append(selection, candidate.WindowID)
	}
	if reason != nil {
		return []string{}, reason, nil
	}
	return selection, nil, nil
}

func randomUUID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	encoded := make([]byte, 36)
	hex.Encode(encoded[0:8], bytes[0:4])
	hex.Encode(encoded[9:13], bytes[4:6])
	hex.Encode(encoded[14:18], bytes[6:8])
	hex.Encode(encoded[19:23], bytes[8:10])
	hex.Encode(encoded[24:36], bytes[10:16])
	encoded[8], encoded[13], encoded[18], encoded[23] = '-', '-', '-', '-'
	return string(encoded), nil
}
