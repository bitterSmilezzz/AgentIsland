package workspaces

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
)

func (s Store) Save(id *string, draft Draft, revision uint64, catalog Catalog) (List, error) {
	list, err := s.List()
	if err != nil {
		return List{}, err
	}
	if list.Revision != revision {
		return List{}, errors.New("工作空间已变化，请刷新后重试")
	}
	draft.Name = strings.TrimSpace(draft.Name)
	if err := validateDraft(draft); err != nil {
		return List{}, err
	}
	for _, step := range Steps(draft, catalog) {
		if !step.Available {
			return List{}, errors.New("所选引用已失效或不支持，请重新选择")
		}
	}
	if draft.Tools == nil {
		draft.Tools = []string{}
	}
	if id != nil {
		found := false
		for i := range list.Items {
			if list.Items[i].ID == *id {
				list.Items[i].Draft = draft
				found = true
				break
			}
		}
		if !found {
			return List{}, errors.New("工作空间已不存在")
		}
	} else {
		list.Items = append(list.Items, Workspace{ID: newUUID(), Draft: draft})
	}
	if list.Revision >= maxSafeInt {
		return List{}, errors.New("工作空间版本已耗尽")
	}
	list.Revision++
	if err := s.write(list); err != nil {
		return List{}, err
	}
	return list, nil
}

func (s Store) Remove(id string, revision uint64) (List, error) {
	list, err := s.List()
	if err != nil {
		return List{}, err
	}
	if list.Revision != revision {
		return List{}, errors.New("工作空间已变化，请刷新后重试")
	}
	index := -1
	for i, item := range list.Items {
		if item.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return List{}, errors.New("工作空间已不存在")
	}
	list.Items = append(list.Items[:index], list.Items[index+1:]...)
	list.Revision++
	if err := s.write(list); err != nil {
		return List{}, err
	}
	return list, nil
}

func (s Store) Preview(id string, revision uint64, catalog Catalog) (Preview, error) {
	list, err := s.List()
	if err != nil {
		return Preview{}, err
	}
	if list.Revision != revision {
		return Preview{}, errors.New("工作空间已变化，请刷新后重试")
	}
	var target Workspace
	found := false
	for _, item := range list.Items {
		if item.ID == id {
			target = item
			found = true
			break
		}
	}
	if !found {
		return Preview{}, errors.New("工作空间已不存在")
	}
	return Preview{Workspace: target, Revision: revision, Steps: Steps(target.Draft, catalog)}, nil
}

func validateDraft(d Draft) error {
	if d.Name == "" || len([]rune(d.Name)) > 80 || hasControl(d.Name) ||
		strings.Contains(d.Name, "-----BEGIN") ||
		hasCredential(d.Name) {
		return errors.New("名称需为 1–80 个字符且不能包含凭据")
	}
	for _, id := range []*string{d.ProjectID, d.LayoutID} {
		if id != nil && !ValidUUID(*id) {
			return errors.New("项目或布局引用无效")
		}
	}
	if d.ProfileID != nil {
		text := *d.ProfileID
		if text == "" || len(text) > 80 || !profileIDOK(text) {
			return errors.New("档位引用无效")
		}
	}
	if len(d.Tools) > 16 {
		return errors.New("工具引用无效或重复")
	}
	seen := map[string]bool{}
	for _, tool := range d.Tools {
		if seen[tool] || !BuiltinTool(tool) {
			return errors.New("工具引用无效或重复")
		}
		seen[tool] = true
	}
	if d.ProjectID == nil && d.ProfileID == nil && d.LayoutID == nil && len(d.Tools) == 0 {
		return errors.New("至少选择一个项目、工具、档位或布局")
	}
	return nil
}

func validate(list List) error {
	if list.SchemaVersion != 1 || list.Revision > maxSafeInt || len(list.Items) > maxItems {
		return errors.New("工作空间版本或容量不受支持，原文件已保留")
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, item := range list.Items {
		if !ValidUUID(item.ID) || ids[item.ID] || names[item.Draft.Name] {
			return errors.New("工作空间身份或名称重复，原文件已保留")
		}
		ids[item.ID] = true
		names[item.Draft.Name] = true
		if err := validateDraft(item.Draft); err != nil {
			return err
		}
	}
	return nil
}

func Steps(draft Draft, catalog Catalog) []Step {
	out := []Step{}
	for _, ref := range []struct {
		kind    string
		id      *string
		choices []Choice
	}{
		{"project", draft.ProjectID, catalog.Projects},
		{"profile", draft.ProfileID, catalog.Profiles},
		{"layout", draft.LayoutID, catalog.Layouts},
	} {
		if ref.id != nil {
			out = append(out, step(ref.kind, *ref.id, ref.choices))
		}
	}
	for _, tool := range draft.Tools {
		out = append(out, step("tool", tool, catalog.Tools))
	}
	return out
}

func step(kind, id string, choices []Choice) Step {
	matches := 0
	var choice Choice
	for _, candidate := range choices {
		if candidate.ID == id {
			if matches == 0 {
				choice = candidate
			}
			matches++
		}
	}
	ambiguous := matches > 1
	available := !ambiguous && matches == 1 && choice.Supported
	s := Step{Kind: kind, TargetID: id, Available: available}
	switch {
	case ambiguous:
		s.Name = "引用身份不明确"
	case matches == 1:
		s.Name = choice.Name
	default:
		s.Name = "引用不可用"
	}
	if !available {
		reason := "引用已删除或来源无法读取，请重新选择"
		if ambiguous {
			reason = "来源含重复身份，请在原模块整理"
		} else if matches == 1 {
			reason = "当前能力不支持，请在原模块核对"
		}
		s.Reason = &reason
	}
	return s
}

func hasControl(text string) bool {
	for _, r := range text {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func hasCredential(name string) bool {
	for _, field := range strings.Fields(name) {
		if strings.HasPrefix(field, "sk-") && len(field) > 20 {
			return true
		}
	}
	return false
}

func profileIDOK(text string) bool {
	for _, c := range []byte(text) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func ValidUUID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, c := range id {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func newUUID() string {
	var raw [16]byte
	rand.Read(raw[:])
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	encoded := hex.EncodeToString(raw[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}
