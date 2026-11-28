package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"unicode/utf8"
)

const schemaVersion = 1
const maxQueuedOverlaps = 5

type storedTask struct {
	id, state, overlap            string
	spec                          spec
	isRunning                     bool
	runID                         *RunID
	retries, queued               uint64
	fireCount, missedCount, spent uint64
	limit                         *uint64
}

type storedSchedule struct {
	tasks    []storedTask
	lastTick *int64
}

type object map[string]json.RawMessage

func corrupt(reason string) error {
	return fmt.Errorf("task store is corrupt: %s", reason)
}

// A pointer distinguishes JSON null and missing fields from a valid zero.
func decode[T any](raw json.RawMessage) (T, bool) {
	var value *T
	if json.Unmarshal(raw, &value) == nil && value != nil {
		return *value, true
	}
	var zero T
	return zero, false
}

// encoding/json accepts lone UTF-16 surrogates and replaces them with U+FFFD.
// The existing store reader rejects them, including in ignored fields.
var jsonEscapes = regexp.MustCompile(`(?i)\\u[dD][89ab][0-9a-f]{2}(?:\\u[dD][c-f][0-9a-f]{2})?|\\u[dD][c-f][0-9a-f]{2}|\\.`)

func validUnicodeEscapes(data []byte) bool {
	for _, match := range jsonEscapes.FindAllIndex(data, -1) {
		if match[1]-match[0] == 6 {
			return false
		}
	}
	return true
}

func load(path string) (storedSchedule, error) {
	data, err := readStoreData(path)
	if errors.Is(err, fs.ErrNotExist) {
		return storedSchedule{}, nil
	}
	if err != nil {
		if pathErr, ok := err.(*os.PathError); ok {
			err = pathErr.Err
		}
		return storedSchedule{}, fmt.Errorf("task store io error: %w", err)
	}
	return decodeStore(data)
}

func decodeStore(data []byte) (storedSchedule, error) {
	if !utf8.Valid(data) || !json.Valid(data) || !validUnicodeEscapes(data) {
		return storedSchedule{}, corrupt("not valid json")
	}
	root, ok := decode[object](data)
	if !ok {
		return storedSchedule{}, corrupt("root must be an object")
	}
	schema, ok := decode[uint64](root["schema"])
	if !ok {
		return storedSchedule{}, corrupt("schema must be an unsigned integer")
	}
	if schema != schemaVersion {
		return storedSchedule{}, fmt.Errorf("task store schema %d is not supported", uint32(schema))
	}
	rawTasks, ok := decode[[]json.RawMessage](root["tasks"])
	if !ok {
		return storedSchedule{}, corrupt("tasks must be an array")
	}
	tasks := make([]storedTask, 0, len(rawTasks))
	seen := make(map[string]struct{}, len(rawTasks))
	for _, raw := range rawTasks {
		task, err := decodeTask(raw)
		if err != nil {
			return storedSchedule{}, err
		}
		if _, exists := seen[task.id]; exists {
			return storedSchedule{}, corrupt("duplicate task id")
		}
		seen[task.id] = struct{}{}
		tasks = append(tasks, task)
	}
	store := storedSchedule{tasks: tasks}
	if raw := root["last_tick_ms"]; raw != nil && string(raw) != "null" {
		lastTick, ok := decode[int64](raw)
		if !ok {
			return storedSchedule{}, corrupt("last_tick_ms must be an integer or null")
		}
		store.lastTick = &lastTick
	}
	return store, nil
}

func decodeTask(raw json.RawMessage) (storedTask, error) {
	var task storedTask
	fields, ok := decode[object](raw)
	if !ok {
		return task, corrupt("task must be an object")
	}
	id, ok := decode[string](fields["id"])
	if !ok {
		return task, corrupt("task.id must be a string")
	}
	if len(id) == 0 || len(id) > 128 {
		return task, corrupt("task.id length is out of range")
	}
	task.id = id
	if fields["spec"] == nil {
		return task, corrupt("task.spec is missing")
	}
	parsed, err := decodeSpec(fields["spec"])
	if err != nil {
		return task, err
	}
	task.spec = parsed
	if fields["overlap"] == nil {
		return task, corrupt("task.overlap is missing")
	}
	overlap, _ := decode[string](fields["overlap"])
	switch overlap {
	case "skip", "queue", "replace":
	default:
		return task, corrupt("unknown overlap policy")
	}
	task.overlap = overlap
	task.state = stateActive
	if rawState := fields["state"]; rawState != nil {
		state, _ := decode[string](rawState)
		switch state {
		case "active":
		case "paused":
			task.state = statePaused
		case "budget_exhausted":
			task.state = stateBudgetExhausted
		case "cancelled":
			task.state = stateCancelled
		case "finished":
			task.state = stateFinished
		default:
			return task, corrupt("unknown task state")
		}
	}
	task.isRunning, _ = decode[bool](fields["is_running"])
	if rawID := fields["run_id"]; rawID != nil {
		runID, _ := decode[string](rawID)
		id, ok := parseRunID(runID)
		if !task.isRunning || !ok {
			return task, corrupt("invalid active run id")
		}
		task.runID = &id
	}
	task.retries = 1
	for _, counter := range []struct {
		name string
		dest *uint64
	}{
		{"retries_left", &task.retries}, {"queued_overlaps", &task.queued},
		{"missed_count", &task.missedCount}, {"fire_count", &task.fireCount}, {"budget_spent", &task.spent},
	} {
		if raw := fields[counter.name]; raw != nil {
			var valid bool
			*counter.dest, valid = decode[uint64](raw)
			if !valid {
				return task, corrupt("task counter must be an unsigned integer")
			}
		}
		switch counter.name {
		case "retries_left":
			if task.retries > 1 {
				return task, corrupt("invalid retry count")
			}
		case "queued_overlaps":
			if task.queued > maxQueuedOverlaps {
				return task, corrupt("queued_overlaps exceeds the queue limit")
			}
		}
	}
	if raw := fields["budget_limit"]; raw != nil && string(raw) != "null" {
		limit, ok := decode[uint64](raw)
		if !ok {
			return task, corrupt("budget_limit must be an integer or null")
		}
		task.limit = &limit
	}
	return task, nil
}

func decodeSpec(raw json.RawMessage) (spec, error) {
	var s spec
	fields, ok := decode[object](raw)
	if !ok {
		return s, corrupt("spec must be an object")
	}
	s.kind, ok = decode[string](fields["kind"])
	if !ok {
		return s, corrupt("spec.kind must be a string")
	}
	if s.kind == "once" {
		s.targetMS, ok = decode[int64](fields["target_ms"])
		if !ok {
			return s, corrupt("once.target_ms must be an integer")
		}
		return s, nil
	}
	var names []string
	switch s.kind {
	case "hourly":
		names = []string{"minute"}
	case "daily":
		names = []string{"hour", "minute"}
	case "weekly":
		names = []string{"weekday", "hour", "minute"}
	default:
		return s, corrupt("unknown spec kind")
	}
	for _, name := range names {
		num, ok := decode[uint64](fields[name])
		if !ok {
			return s, corrupt("spec field must be an unsigned integer")
		}
		if num > 255 {
			return s, corrupt(s.kind + "." + name + " is out of range")
		}
		switch name {
		case "weekday":
			s.weekday = int(num)
		case "hour":
			s.hour = int(num)
		case "minute":
			s.minute = int(num)
		}
	}
	if s.kind == "hourly" && s.minute >= 60 {
		return s, corrupt("hourly.minute is out of range")
	}
	if s.hour >= 24 || s.minute >= 60 || (s.kind == "weekly" && (s.weekday < 1 || s.weekday > 7)) {
		return s, corrupt(s.kind + " clock is out of range")
	}
	return s, nil
}
