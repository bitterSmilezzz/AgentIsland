package layoutstore

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const maxBytes = 256 * 1024

type Template string

const (
	TemplateSideBySide Template = "side_by_side"
	TemplateMainAndTwo Template = "main_and_two"
	TemplateGrid       Template = "grid"
)

type ScreenPreference string

const (
	ScreenPrimary ScreenPreference = "primary"
	ScreenChoose  ScreenPreference = "choose"
)

type Rule struct {
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	Tools            []string         `json:"tools"`
	Template         Template         `json:"template"`
	Gap              float64          `json:"gap"`
	ScreenPreference ScreenPreference `json:"screen_preference"`
}

type RuleList struct {
	SchemaVersion uint32 `json:"schema_version"`
	Revision      uint64 `json:"revision"`
	Items         []Rule `json:"items"`
}

func DefaultRules() RuleList {
	return RuleList{SchemaVersion: 1, Revision: 0, Items: []Rule{}}
}

type RulesStore struct {
	path      string
	validTool func(string) bool
}

func NewRulesStore(path string) RulesStore { return RulesStore{path: path} }

// NewRulesStoreForTools validates rule tools against known agent ids.
func NewRulesStoreForTools(path string, validTool func(string) bool) RulesStore {
	return RulesStore{path: path, validTool: validTool}
}

func (s RulesStore) read() (RuleList, error) {
	info, err := os.Lstat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return DefaultRules(), nil
	}
	if err != nil {
		return RuleList{}, errors.New("布局规则无法读取")
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return RuleList{}, errors.New("布局规则文件类型或大小无效，原文件已保留")
	}
	data, err := os.ReadFile(s.path)
	if err != nil || len(data) > maxBytes {
		return RuleList{}, errors.New("布局规则无法读取")
	}
	var raw struct {
		SchemaVersion *uint32 `json:"schema_version"`
		Revision      *uint64 `json:"revision"`
		Items         *[]Rule `json:"items"`
	}
	if err := strict(data, &raw); err != nil {
		return RuleList{}, errors.New("布局规则损坏或格式不支持，原文件已保留")
	}
	if raw.SchemaVersion == nil || raw.Revision == nil || raw.Items == nil {
		return RuleList{}, errors.New("布局规则损坏或格式不支持，原文件已保留")
	}
	list := RuleList{SchemaVersion: *raw.SchemaVersion, Revision: *raw.Revision, Items: *raw.Items}
	if list.Items == nil {
		list.Items = []Rule{}
	}
	for _, rule := range list.Items {
		switch rule.Template {
		case TemplateSideBySide, TemplateMainAndTwo, TemplateGrid:
		default:
			return RuleList{}, errors.New("布局规则损坏或格式不支持，原文件已保留")
		}
		switch rule.ScreenPreference {
		case ScreenPrimary, ScreenChoose:
		default:
			return RuleList{}, errors.New("布局规则损坏或格式不支持，原文件已保留")
		}
	}
	if err := s.validate(list); err != nil {
		return RuleList{}, err
	}
	return list, nil
}

func (s RulesStore) List() (RuleList, error) { return s.read() }

func (s RulesStore) write(list RuleList) error {
	if err := s.validate(list); err != nil {
		return err
	}
	if list.Items == nil {
		list.Items = []Rule{}
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil || len(data) > maxBytes {
		return errors.New("布局规则过大，未保存")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("布局规则目录无法创建")
	}
	file, err := os.CreateTemp(dir, ".rules.*.tmp")
	if err != nil {
		return errors.New("布局规则保存失败，原文件已保留")
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return errors.New("布局规则保存失败，原文件已保留")
	}
	if err := file.Sync(); err != nil {
		return errors.New("布局规则保存失败，原文件已保留")
	}
	if err := file.Close(); err != nil {
		return errors.New("布局规则保存失败，原文件已保留")
	}
	if err := os.Rename(staged, s.path); err != nil {
		return errors.New("布局规则保存失败，原文件已保留")
	}
	return nil
}

func (s RulesStore) Save(name string, tools []string, template Template, gap float64, preference ScreenPreference, expected uint64) (RuleList, error) {
	list, err := s.read()
	if err != nil {
		return RuleList{}, err
	}
	if list.Revision != expected {
		return RuleList{}, errors.New("布局规则已变化，请重新读取后保存")
	}
	trimmed := strings.TrimSpace(name)
	for _, rule := range list.Items {
		if rule.Name == trimmed {
			return RuleList{}, errors.New("已有同名规则，请换一个名称")
		}
	}
	id, err := newUUID()
	if err != nil {
		return RuleList{}, errors.New("布局规则身份无法生成")
	}
	list.Items = append(list.Items, Rule{ID: id, Name: trimmed, Tools: tools, Template: template, Gap: gap, ScreenPreference: preference})
	if list.Revision == ^uint64(0) {
		return RuleList{}, errors.New("布局规则版本已耗尽")
	}
	list.Revision++
	if err := s.write(list); err != nil {
		return RuleList{}, err
	}
	return list, nil
}

func (s RulesStore) Get(id string, expected uint64) (Rule, error) {
	list, err := s.read()
	if err != nil {
		return Rule{}, err
	}
	if list.Revision != expected {
		return Rule{}, errors.New("布局规则已变化，请重新读取")
	}
	for _, rule := range list.Items {
		if rule.ID == id {
			return rule, nil
		}
	}
	return Rule{}, errors.New("布局规则已不存在")
}

func (s RulesStore) Remove(id string, expected uint64) (RuleList, error) {
	list, err := s.read()
	if err != nil {
		return RuleList{}, err
	}
	if list.Revision != expected {
		return RuleList{}, errors.New("布局规则已变化，请重新读取")
	}
	index := -1
	for i := range list.Items {
		if list.Items[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return RuleList{}, errors.New("布局规则已不存在")
	}
	list.Items = append(list.Items[:index], list.Items[index+1:]...)
	if list.Revision == ^uint64(0) {
		return RuleList{}, errors.New("布局规则版本已耗尽")
	}
	list.Revision++
	if err := s.write(list); err != nil {
		return RuleList{}, err
	}
	return list, nil
}

func validateRules(list RuleList) error {
	if list.SchemaVersion != 1 {
		return errors.New("布局规则版本不受支持，原文件已保留")
	}
	if len(list.Items) > 50 {
		return errors.New("最多保存 50 个布局规则")
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, rule := range list.Items {
		if !validUUID(rule.ID) || ids[rule.ID] {
			return errors.New("布局规则身份无效，原文件已保留")
		}
		ids[rule.ID] = true
		if rule.Name == "" || strings.TrimSpace(rule.Name) != rule.Name || len([]rune(rule.Name)) > 80 || hasControl(rule.Name) || names[rule.Name] {
			return errors.New("规则名称应为 1–80 个字符且不能重复")
		}
		names[rule.Name] = true
		if len(rule.Tools) == 0 || len(rule.Tools) > 16 {
			return errors.New("规则工具不受支持，请重新选择窗口")
		}
		if math.IsInf(rule.Gap, 0) || math.IsNaN(rule.Gap) || rule.Gap < 0 || rule.Gap > 64 {
			return errors.New("窗口间距应在 0–64 点之间")
		}
		switch rule.Template {
		case TemplateSideBySide:
			if len(rule.Tools) != 2 {
				return errors.New("左右并排需要 2 个窗口")
			}
		case TemplateMainAndTwo:
			if len(rule.Tools) != 3 {
				return errors.New("主辅排列需要 3 个窗口")
			}
		case TemplateGrid:
		default:
			return errors.New("布局模板不受支持，原文件已保留")
		}
		switch rule.ScreenPreference {
		case ScreenPrimary, ScreenChoose:
		default:
			return errors.New("屏幕偏好不受支持，原文件已保留")
		}
	}
	return nil
}

func (s RulesStore) validate(list RuleList) error {
	if err := validateRules(list); err != nil {
		return err
	}
	if s.validTool == nil {
		return nil
	}
	for _, rule := range list.Items {
		for _, tool := range rule.Tools {
			if !s.validTool(tool) {
				return errors.New("规则工具不受支持，请重新选择窗口")
			}
		}
	}
	return nil
}

func hasControl(text string) bool {
	for _, char := range text {
		if unicode.IsControl(char) {
			return true
		}
	}
	return false
}

func validUUID(id string) bool {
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

func newUUID() (string, error) {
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

// strict rejects unknown fields the way the Rust derives do.
func strict(data []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}
