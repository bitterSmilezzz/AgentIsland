// Package todos is the Go port of the Rust minimal todo list.
package todos

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxTextChars = 500

type Todo struct {
	ID        string "json:\"id\""
	Text      string "json:\"text\""
	Done      bool   "json:\"done\""
	CreatedMS int64  "json:\"created_ms\""
}

type List struct {
	Items        []Todo  "json:\"items\""
	Pending      int     "json:\"pending\""
	BrokenBackup *string "json:\"broken_backup\""
}

type Store struct{ dir string }

func New(dir string) Store { return Store{dir: dir} }

func (s Store) path() string { return filepath.Join(s.dir, "todos.json") }

func (s Store) load() ([]Todo, bool) {
	data, err := os.ReadFile(s.path())
	if err != nil {
		return nil, false
	}
	var items []Todo
	if err := decode(data, &items); err != nil {
		return nil, true
	}
	if items == nil {
		items = []Todo{}
	}
	return items, false
}

func decode(data []byte, items *[]Todo) error {
	var raw []struct {
		ID        *string "json:\"id\""
		Text      *string "json:\"text\""
		Done      *bool   "json:\"done\""
		CreatedMS *int64  "json:\"created_ms\""
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	out := make([]Todo, 0, len(raw))
	for _, item := range raw {
		if item.ID == nil || item.Text == nil || item.Done == nil || item.CreatedMS == nil {
			return errors.New("todo fields missing")
		}
		out = append(out, Todo{ID: *item.ID, Text: *item.Text, Done: *item.Done, CreatedMS: *item.CreatedMS})
	}
	*items = out
	return nil
}

func encode(items []Todo) ([]byte, error) {
	if len(items) == 0 {
		return []byte("[]"), nil
	}
	blocks := make([]string, 0, len(items))
	for _, item := range items {
		id, err := json.Marshal(item.ID)
		if err != nil {
			return nil, err
		}
		text, err := json.Marshal(item.Text)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, fmt.Sprintf("  {\n    \"id\": %s,\n    \"text\": %s,\n    \"done\": %t,\n    \"created_ms\": %d\n  }", id, text, item.Done, item.CreatedMS))
	}
	return []byte("[\n" + strings.Join(blocks, ",\n") + "\n]"), nil
}

func (s Store) stash(nowMS int64) *string {
	name := fmt.Sprintf("todos.json.broken-%d", nowMS)
	if err := os.Rename(s.path(), filepath.Join(s.dir, name)); err != nil {
		return nil
	}
	return &name
}

func (s Store) save(items []Todo) error {
	data, err := encode(items)
	if err != nil {
		return err
	}
	var check []Todo
	if err := decode(data, &check); err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	if info, err := os.Lstat(s.path()); err == nil && !info.Mode().IsRegular() {
		return errors.New("todo target must be a regular file")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := os.CreateTemp(s.dir, ".todos.json.*.tmp")
	if err != nil {
		return err
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	readBack, err := os.ReadFile(staged)
	if err != nil || string(readBack) != string(data) {
		return errors.New("staged todo bytes did not survive a read-back")
	}
	return os.Rename(staged, s.path())
}

func view(items []Todo, backup *string) List {
	// A nil slice would serialize as JSON null; Rust always emits [].
	if items == nil {
		items = []Todo{}
	}
	pending := 0
	for _, item := range items {
		if !item.Done {
			pending++
		}
	}
	return List{Items: items, Pending: pending, BrokenBackup: backup}
}

func (s Store) prepare(nowMS int64) ([]Todo, *string) {
	items, broken := s.load()
	if !broken {
		return items, nil
	}
	return items, s.stash(nowMS)
}

func (s Store) Snapshot(nowMS int64) List {
	items, backup := s.prepare(nowMS)
	return view(items, backup)
}

func (s Store) Add(text string, nowMS int64) (List, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return List{}, errors.New("待办内容不能是空的")
	}
	if utf8.RuneCountInString(text) > maxTextChars {
		return List{}, fmt.Errorf("待办内容超过 %d 字", maxTextChars)
	}
	items, backup := s.prepare(nowMS)
	var maximum uint64
	for _, item := range items {
		if parsed, err := strconv.ParseUint(item.ID, 10, 64); err == nil && parsed > maximum {
			maximum = parsed
		}
	}
	items = append(items, Todo{ID: strconv.FormatUint(maximum+1, 10), Text: text, CreatedMS: nowMS})
	if err := s.save(items); err != nil {
		return List{}, fmt.Errorf("保存失败：%w", err)
	}
	return view(items, backup), nil
}

func (s Store) Toggle(id string) (List, error) {
	items, backup := s.prepare(0)
	index := -1
	for i, item := range items {
		if item.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return List{}, fmt.Errorf("没有这条待办：%s", id)
	}
	items[index].Done = !items[index].Done
	if err := s.save(items); err != nil {
		return List{}, fmt.Errorf("保存失败：%w", err)
	}
	return view(items, backup), nil
}

func (s Store) Remove(id string) (List, error) {
	items, backup := s.prepare(0)
	kept := make([]Todo, 0, len(items))
	found := false
	for _, item := range items {
		if item.ID == id {
			found = true
			continue
		}
		kept = append(kept, item)
	}
	if !found {
		return List{}, fmt.Errorf("没有这条待办：%s", id)
	}
	if err := s.save(kept); err != nil {
		return List{}, fmt.Errorf("保存失败：%w", err)
	}
	return view(kept, backup), nil
}

func (s Store) ClearDone() (List, error) {
	items, backup := s.prepare(0)
	kept := make([]Todo, 0, len(items))
	for _, item := range items {
		if !item.Done {
			kept = append(kept, item)
		}
	}
	if err := s.save(kept); err != nil {
		return List{}, fmt.Errorf("保存失败：%w", err)
	}
	return view(kept, backup), nil
}

func Archived(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "todos.json.broken") && !entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}
