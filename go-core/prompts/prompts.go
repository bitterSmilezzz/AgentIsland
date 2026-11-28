// Package prompts is the Go port of the shared prompt library.
// The library is a versioned JSON file; writes are compare-and-set on the
// revision so two windows cannot silently overwrite each other.
package prompts

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	bodyCap    = 32 * 1024
	fileCap    = 64 * 1024
	libCap     = 512 * 1024
	maxItems   = 100
	maxSafeInt = 9_007_199_254_740_991
)

type Draft struct {
	Name string "json:\"name\""
	Body string "json:\"body\""
}

type Prompt struct {
	ID    string "json:\"id\""
	Draft Draft  "json:\"draft\""
}

type List struct {
	SchemaVersion uint32   "json:\"schema_version\""
	Revision      uint64   "json:\"revision\""
	Items         []Prompt "json:\"items\""
}

func Default() List { return List{SchemaVersion: 1, Revision: 0, Items: []Prompt{}} }

type Store struct{ library string }

func NewStore(library string) Store { return Store{library: library} }

func (s Store) List() (List, error) {
	data, err := os.ReadFile(s.library)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return List{}, errors.New("提示词库无法读取，原件已保留")
	}
	if len(data) > libCap {
		return List{}, errors.New("提示词库损坏或格式不支持，原件已保留")
	}
	list, err := decode(data)
	if err != nil {
		return List{}, err
	}
	if err := validate(list); err != nil {
		return List{}, err
	}
	return list, nil
}

func decode(data []byte) (List, error) {
	var raw struct {
		SchemaVersion *uint32   "json:\"schema_version\""
		Revision      *uint64   "json:\"revision\""
		Items         *[]Prompt "json:\"items\""
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return List{}, errors.New("提示词库损坏或格式不支持，原件已保留")
	}
	if raw.SchemaVersion == nil || raw.Revision == nil || raw.Items == nil {
		return List{}, errors.New("提示词库损坏或格式不支持，原件已保留")
	}
	list := List{SchemaVersion: *raw.SchemaVersion, Revision: *raw.Revision, Items: *raw.Items}
	if list.Items == nil {
		list.Items = []Prompt{}
	}
	return list, nil
}

func validate(list List) error {
	if list.SchemaVersion != 1 || list.Revision > maxSafeInt || len(list.Items) > maxItems {
		return errors.New("提示词格式或容量不受支持，原件已保留")
	}
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, item := range list.Items {
		if !validUUID(item.ID) || ids[item.ID] || names[item.Draft.Name] {
			return errors.New("提示词身份或名称重复")
		}
		ids[item.ID] = true
		names[item.Draft.Name] = true
		if err := validateDraft(item.Draft); err != nil {
			return err
		}
	}
	return nil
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

func validateDraft(draft Draft) error {
	if err := safe(draft.Name, 160); err != nil {
		return err
	}
	if err := safe(draft.Body, bodyCap); err != nil {
		return err
	}
	if strings.TrimSpace(draft.Name) == "" || strings.TrimSpace(draft.Name) != draft.Name ||
		hasControl(draft.Name) || strings.TrimSpace(draft.Body) == "" {
		return errors.New("填写名称与提示词正文")
	}
	return nil
}

func hasControl(text string) bool {
	for _, r := range text {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func safe(text string, cap int) error {
	if len(text) > cap {
		return errors.New("内容超限或涉及已识别凭据，未保存或写入")
	}
	for _, r := range text {
		if r == 0 || (r < 0x20 && r != '\n' && r != '\r' && r != '\t') || r == 0x7f {
			return errors.New("内容超限或涉及已识别凭据，未保存或写入")
		}
	}
	if KnownPrivate(text) {
		return errors.New("内容超限或涉及已识别凭据，未保存或写入")
	}
	return nil
}

func (s Store) write(list List) error {
	if err := validate(list); err != nil {
		return err
	}
	data, err := encode(list)
	if err != nil {
		return errors.New("提示词无法编码")
	}
	if len(data) > libCap {
		return errors.New("提示词库达到容量上限，旧记录保留")
	}
	if err := os.MkdirAll(filepath.Dir(s.library), 0o700); err != nil {
		return errors.New("提示词目录无法创建")
	}
	if info, err := os.Lstat(s.library); err == nil && !info.Mode().IsRegular() {
		return errors.New("提示词保存失败，原件已保留")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.New("提示词保存失败，原件已保留")
	}
	file, err := os.CreateTemp(filepath.Dir(s.library), ".prompts.*.tmp")
	if err != nil {
		return errors.New("提示词保存失败，原件已保留")
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return errors.New("提示词保存失败，原件已保留")
	}
	if err := file.Sync(); err != nil {
		return errors.New("提示词保存失败，原件已保留")
	}
	if err := file.Close(); err != nil {
		return errors.New("提示词保存失败，原件已保留")
	}
	readBack, err := os.ReadFile(staged)
	if err != nil {
		return errors.New("提示词保存失败，原件已保留")
	}
	check, err := decode(readBack)
	if err != nil {
		return errors.New("提示词保存失败，原件已保留")
	}
	if err := validate(check); err != nil {
		return errors.New("提示词保存失败，原件已保留")
	}
	if err := os.Rename(staged, s.library); err != nil {
		return errors.New("提示词保存失败，原件已保留")
	}
	return nil
}

// encode mirrors serde_json::to_vec_pretty: two-space indent, struct field
// order, and a compact empty array.
func encode(list List) ([]byte, error) {
	if list.Items == nil {
		list.Items = []Prompt{}
	}
	return json.MarshalIndent(list, "", "  ")
}

// Save is compare-and-set on revision: a stale editor gets a clear refusal
// instead of overwriting someone else's edit.
func (s Store) Save(id *string, draft Draft, revision uint64) (List, error) {
	list, err := s.List()
	if err != nil {
		return List{}, err
	}
	if list.Revision != revision {
		return List{}, errors.New("提示词库已变化，请刷新后重试")
	}
	draft.Name = strings.TrimSpace(draft.Name)
	if err := validateDraft(draft); err != nil {
		return List{}, err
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
			return List{}, errors.New("提示词已不存在")
		}
	} else {
		list.Items = append(list.Items, Prompt{ID: newUUID(), Draft: draft})
	}
	if list.Revision >= maxSafeInt {
		return List{}, errors.New("提示词版本已耗尽")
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
		return List{}, errors.New("提示词库已变化，请刷新后重试")
	}
	index := -1
	for i, item := range list.Items {
		if item.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return List{}, errors.New("提示词已不存在")
	}
	list.Items = append(list.Items[:index], list.Items[index+1:]...)
	list.Revision++
	if err := s.write(list); err != nil {
		return List{}, err
	}
	return list, nil
}

func newUUID() string {
	var raw [16]byte
	rand.Read(raw[:])
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	encoded := hex.EncodeToString(raw[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

// Hash is the SHA-256 used by the Rust side for plan identities.
func Hash(parts ...string) string {
	digest := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(digest, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(digest.Sum(nil))
}
