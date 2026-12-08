package connections

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type Store struct{ path string }

func NewStore(path string) Store { return Store{path: path} }

func (s Store) load() (Snapshot, error) {
	info, err := os.Lstat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Snapshot{}, errors.New("连接配置无法读取")
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return Snapshot{}, errors.New("连接配置文件类型或大小无效，原文件已保留")
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return Snapshot{}, errors.New("连接配置无法读取")
	}
	if len(data) > maxBytes {
		return Snapshot{}, errors.New("连接配置过大，原文件已保留")
	}
	var raw struct {
		SchemaVersion *uint32       `json:"schema_version"`
		Revision      *uint64       `json:"revision"`
		Items         *[]Connection `json:"items"`
	}
	if err := strict(data, &raw); err != nil {
		return Snapshot{}, errors.New("连接配置损坏或格式不支持，原文件已保留")
	}
	if raw.SchemaVersion == nil || raw.Revision == nil || raw.Items == nil {
		return Snapshot{}, errors.New("连接配置损坏或格式不支持，原文件已保留")
	}
	list := Snapshot{SchemaVersion: *raw.SchemaVersion, Revision: *raw.Revision, Items: *raw.Items}
	if list.Items == nil {
		list.Items = []Connection{}
	}
	if err := validate(list); err != nil {
		return Snapshot{}, err
	}
	return list, nil
}

func (s Store) List() (Snapshot, error) { return s.load() }

func (s Store) checked(revision uint64) (Snapshot, error) {
	data, err := s.load()
	if err != nil {
		return Snapshot{}, err
	}
	if data.Revision != revision {
		return Snapshot{}, errors.New("连接配置已变化，请刷新后重试")
	}
	return data, nil
}

func (s Store) Get(id string, revision uint64) (Connection, error) {
	data, err := s.checked(revision)
	if err != nil {
		return Connection{}, err
	}
	for _, item := range data.Items {
		if item.ID == id {
			return item, nil
		}
	}
	return Connection{}, errors.New("连接已不存在")
}

// Item finds a connection by id in an already-loaded snapshot. It exists
// because a probe reads: requiring the caller to pass a document revision
// would make "test this connection" fail whenever any other row changed,
// and the probe has no write to guard.
func Item(snapshot Snapshot, id string) (Connection, bool) {
	for _, item := range snapshot.Items {
		if item.ID == id {
			return item, true
		}
	}
	return Connection{}, false
}

func (s Store) write(data Snapshot) error {
	if err := validate(data); err != nil {
		return err
	}
	if data.Items == nil {
		data.Items = []Connection{}
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return errors.New("连接配置无法编码")
	}
	if len(encoded) > maxBytes {
		return errors.New("连接配置过大，未保存")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("连接配置目录无法创建")
	}
	file, err := os.CreateTemp(dir, ".connections.*.tmp")
	if err != nil {
		return errors.New("连接配置保存失败，原文件已保留")
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.Write(encoded); err != nil {
		return errors.New("连接配置保存失败，原文件已保留")
	}
	if err := file.Sync(); err != nil {
		return errors.New("连接配置保存失败，原文件已保留")
	}
	if err := file.Close(); err != nil {
		return errors.New("连接配置保存失败，原文件已保留")
	}
	readBack, err := os.ReadFile(staged)
	if err != nil {
		return errors.New("连接配置保存失败，原文件已保留")
	}
	var check Snapshot
	if err := strict(readBack, &check); err != nil || validate(check) != nil {
		return errors.New("连接配置保存失败，原文件已保留")
	}
	if err := os.Rename(staged, s.path); err != nil {
		return errors.New("连接配置保存失败，原文件已保留")
	}
	return nil
}

// Save creates or replaces one entry. created_ms survives an edit and
// updated_ms never moves backwards, so a clock that jumps back cannot make
// a fresh edit look older than the previous one.
func (s Store) Save(draft Draft, revision uint64, nowMS uint64) (Snapshot, error) {
	data, err := s.checked(revision)
	if err != nil {
		return Snapshot{}, err
	}
	previous := -1
	if draft.ID != nil {
		for i := range data.Items {
			if data.Items[i].ID == *draft.ID {
				previous = i
				break
			}
		}
		if previous < 0 {
			return Snapshot{}, errors.New("连接已不存在，请刷新")
		}
	}
	baseURL, err := normalizeURL(draft.BaseURL)
	if err != nil {
		return Snapshot{}, err
	}
	item := Connection{
		Kind:          draft.Kind,
		Name:          strings.TrimSpace(draft.Name),
		BaseURL:       baseURL,
		CredentialRef: draft.CredentialRef,
		Auth:          draft.Auth,
		Refresh:       draft.Refresh,
		Quota:         draft.Quota,
		Enabled:       draft.Enabled,
	}
	if previous >= 0 {
		item.ID = data.Items[previous].ID
		item.CreatedMS = data.Items[previous].CreatedMS
		updated := data.Items[previous].UpdatedMS
		if nowMS > updated {
			updated = nowMS
		}
		item.UpdatedMS = updated
	} else {
		item.ID = newUUID()
		item.CreatedMS = nowMS
		item.UpdatedMS = nowMS
	}
	if previous >= 0 {
		data.Items[previous] = item
	} else {
		data.Items = append(data.Items, item)
	}
	for _, entry := range data.Items {
		if !PlaintextCredentialAllowed(entry) {
			return Snapshot{}, errors.New("会发送凭据的地址必须使用 HTTPS（本机回环地址除外），未保存")
		}
	}
	if data.Revision == ^uint64(0) {
		return Snapshot{}, errors.New("连接配置版本已耗尽")
	}
	data.Revision++
	if err := s.write(data); err != nil {
		return Snapshot{}, err
	}
	return data, nil
}

func (s Store) Remove(id string, revision uint64) (Snapshot, error) {
	data, err := s.checked(revision)
	if err != nil {
		return Snapshot{}, err
	}
	index := -1
	for i := range data.Items {
		if data.Items[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return Snapshot{}, errors.New("连接已不存在，请刷新")
	}
	data.Items = append(data.Items[:index], data.Items[index+1:]...)
	if data.Revision == ^uint64(0) {
		return Snapshot{}, errors.New("连接配置版本已耗尽")
	}
	data.Revision++
	if err := s.write(data); err != nil {
		return Snapshot{}, err
	}
	return data, nil
}

func newUUID() string {
	var raw [16]byte
	rand.Read(raw[:])
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	encoded := hex.EncodeToString(raw[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}
