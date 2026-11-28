package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

const (
	completionHistoryLimit  = 512
	completionHistoryBytes  = 64 * 1024
	completionHistorySchema = 2
)

var (
	errInvalidHistory = errors.New("invalid completion history")
	errChangedHistory = errors.New("completion history changed externally")
)

type completionHistory struct {
	events []string
	disk   *completionHistoryDisk
}

type completionHistoryDisk struct {
	path     string
	revision *completionHistoryRevision
}

type completionHistoryRevision struct {
	info   os.FileInfo
	digest [sha256.Size]byte
}

type completionHistoryPayload struct {
	Schema int      `json:"schema_version"`
	Events []string `json:"events"`
}

// openCompletionHistory reads Rust's version 2 dedup ledger without creating it.
// An unreadable ledger leaves the caller with a memory-only history.
func openCompletionHistory(path string) (completionHistory, error) {
	if path == "" {
		return completionHistory{}, nil
	}
	body, revision, err := readCompletionHistory(path)
	if err != nil {
		return completionHistory{}, err
	}
	var events []string
	if revision != nil {
		events, err = decodeCompletionHistory(body)
		if err != nil {
			return completionHistory{}, err
		}
	}
	return completionHistory{events: events, disk: &completionHistoryDisk{path: path, revision: revision}}, nil
}

func eventIdentity(agentID, kind, fingerprint string) string {
	digest := sha256.New()
	var size [8]byte
	for _, field := range []string{agentID, kind, fingerprint} {
		binary.BigEndian.PutUint64(size[:], uint64(len(field)))
		digest.Write(size[:])
		io.WriteString(digest, field)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// remember reports whether this is a new completion even if disk publication fails.
func (h *completionHistory) remember(agentID, fingerprint string) (bool, error) {
	return h.rememberKind(agentID, "completed", fingerprint)
}

func (h *completionHistory) rememberKind(agentID, kind, fingerprint string) (bool, error) {
	key := eventIdentity(agentID, kind, fingerprint)
	if slices.Contains(h.events, key) {
		return false, nil
	}
	if len(h.events) == completionHistoryLimit {
		copy(h.events, h.events[1:])
		h.events = h.events[:completionHistoryLimit-1]
	}
	h.events = append(h.events, key)
	if h.disk == nil {
		return true, nil
	}
	if err := h.disk.persist(h.events); err != nil {
		if errors.Is(err, errChangedHistory) {
			h.disk = nil
		}
		return true, err
	}
	return true, nil
}

func decodeCompletionHistory(body []byte) ([]string, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errInvalidHistory
	}
	var payload completionHistoryPayload
	fields := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		field, ok := token.(string)
		if err != nil || !ok || fields[field] {
			return nil, errInvalidHistory
		}
		fields[field] = true
		switch field {
		case "schema_version":
			err = decoder.Decode(&payload.Schema)
		case "events":
			err = decoder.Decode(&payload.Events)
		default:
			return nil, errInvalidHistory
		}
		if err != nil {
			return nil, errInvalidHistory
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, errInvalidHistory
	}
	if _, err := decoder.Token(); err != io.EOF || payload.Schema != completionHistorySchema || payload.Events == nil || len(payload.Events) > completionHistoryLimit {
		return nil, errInvalidHistory
	}
	for _, key := range payload.Events {
		if len(key) != sha256.Size*2 || !validCompletionKey(key) {
			return nil, errInvalidHistory
		}
	}
	return payload.Events, nil
}

func validCompletionKey(key string) bool {
	for _, char := range key {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

func openCompletionFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func readCompletionHistory(path string) ([]byte, *completionHistoryRevision, error) {
	file, err := openCompletionFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	return readCompletionRevision(path, file)
}

func readCompletionRevision(path string, file *os.File) ([]byte, *completionHistoryRevision, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > completionHistoryBytes {
		return nil, nil, errInvalidHistory
	}
	body, err := io.ReadAll(io.NewSectionReader(file, 0, completionHistoryBytes+1))
	if err != nil {
		return nil, nil, err
	}
	named, err := os.Lstat(path)
	if err != nil || !sameCompletionFile(info, named) || int64(len(body)) != info.Size() {
		return nil, nil, errChangedHistory
	}
	return body, &completionHistoryRevision{info: info, digest: sha256.Sum256(body)}, nil
}

func sameCompletionFile(before, after os.FileInfo) bool {
	return after.Mode().IsRegular() && os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func (d *completionHistoryDisk) persist(events []string) error {
	var locked *os.File
	if d.revision != nil {
		var err error
		locked, err = openCompletionFile(d.path)
		if err != nil {
			return errChangedHistory
		}
		defer locked.Close()
		if err := unix.Flock(int(locked.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			return err
		}
		if !d.matches(locked) {
			return errChangedHistory
		}
	}

	body, err := json.Marshal(completionHistoryPayload{Schema: completionHistorySchema, Events: events})
	if err != nil {
		return err
	}
	parent := filepath.Dir(d.path)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	staged, err := os.CreateTemp(parent, ".dedup-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	defer staged.Close()
	if _, err := staged.Write(body); err != nil {
		return err
	}
	if err := staged.Sync(); err != nil {
		return err
	}
	if locked == nil {
		err = os.Link(staged.Name(), d.path)
		if errors.Is(err, os.ErrExist) {
			return errChangedHistory
		}
	} else {
		if !d.matches(locked) {
			return errChangedHistory
		}
		err = os.Rename(staged.Name(), d.path)
	}
	if err != nil {
		return err
	}
	published, revision, err := readCompletionRevision(d.path, staged)
	if err != nil || !bytes.Equal(published, body) {
		return errChangedHistory
	}
	d.revision = revision
	return nil
}

func (d *completionHistoryDisk) matches(locked *os.File) bool {
	_, current, err := readCompletionRevision(d.path, locked)
	return err == nil && sameCompletionFile(d.revision.info, current.info) && d.revision.digest == current.digest
}
