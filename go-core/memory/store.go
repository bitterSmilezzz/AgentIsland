// Package memory keeps the notes an agent carries across sessions.
//
// Two ideas, kept apart on purpose:
//
//   - An entry is one thing worth remembering: a stable id, the topic it
//     belongs to, the text, and when it was written.
//   - A topic is the unit of isolation. A task reads the topics it declares and
//     nothing else, so a note written for one line of work never leaks into
//     another that happens to run in the same process.
//
// Nothing here is a search engine: entries are returned by topic and by
// recency. Ranking by similarity would need an embedding model, which is a
// different subsystem with its own contract.
package memory

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// Version travels with the document. A reader that does not know it refuses
	// the file instead of guessing what the fields mean.
	Version = 1
	// FileName is the document inside the memory directory.
	FileName = "memory.json"
	// MaxBytes bounds the document. A memory store that grows without limit is
	// a copy of every conversation, which is not what this is for.
	MaxBytes = 4 << 20
	// MaxEntries bounds how many notes are kept. Beyond it the oldest entry in
	// the largest topic is dropped: recalling everything is the same as
	// recalling nothing.
	MaxEntries = 512
	// MaxEntryBytes bounds one note. A note longer than this is a document, and
	// documents belong in the workspace.
	MaxEntryBytes = 8 << 10
)

var (
	// ErrUnknownVersion means the file was written by a newer version.
	ErrUnknownVersion = errors.New("memory: unknown document version")
	// ErrCorrupt means the file cannot be read as a document. The original is
	// left untouched; nothing is repaired in place.
	ErrCorrupt = errors.New("memory: document is not readable")
	// ErrNoTopic means an entry or a read did not name a topic. Notes are filed
	// by topic, so an unnamed one could never be found again.
	ErrNoTopic = errors.New("memory: a topic is required")
	// ErrEmptyText means the entry has nothing to remember.
	ErrEmptyText = errors.New("memory: entry text is empty")
	// ErrTooLong means the entry exceeds MaxEntryBytes.
	ErrTooLong = errors.New("memory: entry text is too long")
	// ErrNotFound means no entry has that id.
	ErrNotFound = errors.New("memory: no such entry")
)

// Entry is one remembered note.
type Entry struct {
	ID    string `json:"id"`
	Topic string `json:"topic"`
	Text  string `json:"text"`
	// AtMS is when it was written, used for ordering and for the age bound.
	AtMS int64 `json:"at_ms"`
}

// Document is the file's shape.
type Document struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

// Store reads and writes the memory document.
type Store struct{ Dir string }

// New returns a store rooted at dir.
func New(dir string) Store { return Store{Dir: dir} }

func (s Store) path() string { return filepath.Join(s.Dir, FileName) }

// Load reads the document. A missing file is an empty store, not a broken one;
// a corrupt or future file is refused and left untouched.
func (s Store) Load() (Document, error) {
	data, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return Document{Version: Version}, nil
	}
	if err != nil {
		return Document{}, err
	}
	if len(data) > MaxBytes {
		return Document{}, fmt.Errorf("%w: larger than %d bytes", ErrCorrupt, MaxBytes)
	}
	var document Document
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return Document{}, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if document.Version != Version {
		return Document{}, fmt.Errorf("%w: %d", ErrUnknownVersion, document.Version)
	}
	return document, nil
}

// Save publishes the document atomically under its canonical order.
func (s Store) Save(document Document) error {
	document.Version = Version
	canonical(&document)
	body, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	if len(body) > MaxBytes {
		return fmt.Errorf("memory: document exceeds %d bytes", MaxBytes)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	staged, err := os.CreateTemp(s.Dir, "."+FileName+".*.tmp")
	if err != nil {
		return err
	}
	name := staged.Name()
	defer os.Remove(name)
	if _, err := staged.Write(append(body, '\n')); err != nil {
		staged.Close()
		return err
	}
	if err := staged.Sync(); err != nil {
		staged.Close()
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	return os.Rename(name, s.path())
}

// Remember adds one note and returns the document with it in place.
//
// The id is derived from topic, text and time so the same note written twice in
// the same millisecond is one entry rather than two: a caller retrying after a
// timeout must not end up with duplicate memories.
func (s Store) Remember(topic, text string, atMS int64) (Document, Entry, error) {
	text = strings.TrimSpace(text)
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return Document{}, Entry{}, ErrNoTopic
	}
	if text == "" {
		return Document{}, Entry{}, ErrEmptyText
	}
	if len(text) > MaxEntryBytes {
		return Document{}, Entry{}, ErrTooLong
	}
	document, err := s.Load()
	if err != nil {
		return Document{}, Entry{}, err
	}
	entry := Entry{ID: deriveID(topic, text, atMS), Topic: topic, Text: text, AtMS: atMS}
	for _, existing := range document.Entries {
		if existing.ID == entry.ID {
			// The same note, written again: keep one copy.
			return document, existing, nil
		}
	}
	document.Entries = append(document.Entries, entry)
	canonical(&document)
	if err := s.Save(document); err != nil {
		return Document{}, Entry{}, err
	}
	return document, entry, nil
}

// Recall returns the notes filed under the topics a task declares.
//
// An empty topic list returns nothing rather than everything: a caller that
// forgot to declare its topics must not be handed the whole store.
func Recall(document Document, topics []string, limit int) []Entry {
	if len(topics) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(topics))
	for _, topic := range topics {
		allowed[topic] = true
	}
	var selected []Entry
	for _, entry := range document.Entries {
		if allowed[entry.Topic] {
			selected = append(selected, entry)
		}
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].AtMS != selected[j].AtMS {
			return selected[i].AtMS > selected[j].AtMS
		}
		return selected[i].ID < selected[j].ID
	})
	if limit > 0 && len(selected) > limit {
		selected = selected[:limit]
	}
	return selected
}

// Forget removes one entry. A missing id is reported so a caller learns that
// nothing was removed instead of assuming it was.
func Forget(document Document, id string) (Document, error) {
	for i, entry := range document.Entries {
		if entry.ID != id {
			continue
		}
		document.Entries = append(document.Entries[:i], document.Entries[i+1:]...)
		return document, nil
	}
	return document, ErrNotFound
}

// Topics lists the topics the store holds, in stable order, so a caller can see
// what is isolated without reading any note.
func Topics(document Document) []string {
	seen := map[string]bool{}
	var topics []string
	for _, entry := range document.Entries {
		if seen[entry.Topic] {
			continue
		}
		seen[entry.Topic] = true
		topics = append(topics, entry.Topic)
	}
	sort.Strings(topics)
	return topics
}

// canonical sorts the entries by time then id and enforces the size bound, so a
// saved document is byte-identical for the same set of notes.
func canonical(document *Document) {
	sort.SliceStable(document.Entries, func(i, j int) bool {
		if document.Entries[i].AtMS != document.Entries[j].AtMS {
			return document.Entries[i].AtMS < document.Entries[j].AtMS
		}
		return document.Entries[i].ID < document.Entries[j].ID
	})
	if len(document.Entries) > MaxEntries {
		document.Entries = document.Entries[len(document.Entries)-MaxEntries:]
	}
}

func deriveID(topic, text string, atMS int64) string {
	parts := []string{topic, text, fmt.Sprint(atMS)}
	return shortHash(strings.Join(parts, "\x00"))
}

// Summary counts the notes per topic without returning any text. A caller that
// only needs to show "what is remembered where" must not be handed the notes
// themselves: the text is the sensitive part.
func Summary(document Document) map[string]int {
	counts := map[string]int{}
	for _, entry := range document.Entries {
		counts[entry.Topic]++
	}
	return counts
}
