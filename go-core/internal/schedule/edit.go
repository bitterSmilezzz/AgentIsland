package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
)

var newTaskID = regexp.MustCompile("^[A-Za-z0-9_-][A-Za-z0-9._-]{0,127}$")

func (s *storedSchedule) task(id string) *storedTask {
	for i := range s.tasks {
		if s.tasks[i].id == id {
			return &s.tasks[i]
		}
	}
	return nil
}

// Add validates the public task key and a v1 description before acquiring the write lock.
func (s Store) Add(id string, description json.RawMessage, overlap string, nowMS int64) error {
	if !newTaskID.MatchString(id) {
		return errors.New("任务 id 只能包含字母、数字、- _ .，且不能以 . 开头")
	}
	parsed, err := decodeSpec(description)
	if err != nil {
		return err
	}
	switch overlap {
	case "":
		overlap = "skip"
	case "skip", "queue", "replace":
	default:
		return fmt.Errorf("不认识的重叠策略：%s", overlap)
	}
	if parsed.kind == "once" && parsed.targetMS <= nowMS {
		return errors.New("一次性任务的时间必须晚于现在")
	}
	return s.modify(nowMS, func(store *storedSchedule, _ bool) (bool, error) {
		if store.task(id) != nil {
			return false, corrupt("duplicate task id")
		}
		store.tasks = append(store.tasks, storedTask{id: id, spec: parsed, overlap: overlap, state: stateActive, retries: 1})
		return true, nil
	})
}

func (s Store) Remove(id string, nowMS int64) error {
	if !newTaskID.MatchString(id) {
		return errors.New("任务 id 形状不合法")
	}
	return s.modify(nowMS, func(store *storedSchedule, missingBaseline bool) (bool, error) {
		before := len(store.tasks)
		store.tasks = slices.DeleteFunc(store.tasks, func(task storedTask) bool { return task.id == id })
		return missingBaseline || before != len(store.tasks), nil
	})
}

func (s Store) SetPaused(id string, paused bool, nowMS int64) error {
	if !newTaskID.MatchString(id) {
		return errors.New("任务 id 形状不合法")
	}
	return s.modify(nowMS, func(store *storedSchedule, _ bool) (bool, error) {
		task := store.task(id)
		if task == nil {
			return false, corrupt("unknown task id")
		}
		if paused && task.canWake() {
			task.state = statePaused
		} else if !paused && task.state == statePaused {
			task.state = stateActive
			if task.budgetExhausted() {
				task.state = stateBudgetExhausted
			}
		}
		return true, nil
	})
}
