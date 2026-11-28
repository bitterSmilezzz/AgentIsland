package schedule

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"agentisland.local/core/internal/wirejson"
)

var errLockBusy = errors.New("schedule lock is held")

// Store holds the explicit path shared by editors and the scheduler.
type Store struct{ path string }

func OpenStore(path string) (Store, error) {
	if path == "" {
		return Store{}, errors.New("schedule store path is required")
	}
	absolute, err := filepath.Abs(path)
	return Store{path: absolute}, err
}

func (s Store) lock(suffix string, wait bool) (*os.File, error) {
	if s.path == "" {
		return nil, errors.New("schedule store path is required")
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return nil, err
	}
	file, err := openLock(s.path + suffix)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("schedule lock must be a regular file")
	}
	if err := acquireLock(file, wait); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (s Store) modify(nowMS int64, update func(*storedSchedule, bool) (bool, error)) error {
	lock, err := s.lock(".lock", true)
	if err != nil {
		return fmt.Errorf("task store io error: schedule write lock: %w", err)
	}
	defer lock.Close()
	if err := checkStoreTarget(s.path); err != nil {
		return err
	}
	store, err := load(s.path)
	if err != nil {
		return err
	}
	missingBaseline := store.lastTick == nil
	if missingBaseline {
		store.lastTick = &nowMS
	}
	changed, err := update(&store, missingBaseline)
	if err != nil || !changed {
		return err
	}
	return store.save(s.path)
}

func checkStoreTarget(path string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("task store io error: %w", err)
	case !info.Mode().IsRegular():
		return errors.New("task store io error: target must be a regular file")
	default:
		return nil
	}
}

func (s storedSchedule) save(path string) error {
	data, err := s.encode()
	if err != nil {
		return err
	}
	if _, err := decodeStore(data); err != nil {
		return err
	}
	if err := publishStore(path, data); err != nil {
		return fmt.Errorf("task store io error: %w", err)
	}
	return nil
}

func publishStore(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".agentisland-*.tmp")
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
	if err != nil {
		return err
	}
	if !bytes.Equal(data, readBack) {
		return errors.New("staged schedule bytes differ from the validated store")
	}
	if err := checkStoreTarget(path); err != nil {
		return err
	}
	return os.Rename(staged, path)
}

func (s storedSchedule) encode() ([]byte, error) {
	tasks := make([]map[string]any, 0, len(s.tasks))
	for _, task := range s.tasks {
		entry := map[string]any{
			"id": task.id, "state": stateWireNames[task.state], "spec": task.spec.fields(),
			"overlap": task.overlap, "is_running": task.isRunning, "retries_left": task.retries,
			"queued_overlaps": task.queued, "missed_count": task.missedCount,
			"fire_count": task.fireCount, "budget_spent": task.spent, "budget_limit": task.limit,
		}
		if task.runID != nil {
			entry["run_id"] = task.runID.String()
		}
		tasks = append(tasks, entry)
	}
	return wirejson.Encode(map[string]any{"schema": schemaVersion, "last_tick_ms": s.lastTick, "tasks": tasks}, "  ")
}

func (s spec) fields() map[string]any {
	fields := map[string]any{"kind": s.kind}
	if s.kind == "once" {
		fields["target_ms"] = s.targetMS
		return fields
	}
	fields["minute"] = s.minute
	if s.kind == "daily" || s.kind == "weekly" {
		fields["hour"] = s.hour
	}
	if s.kind == "weekly" {
		fields["weekday"] = s.weekday
	}
	return fields
}
