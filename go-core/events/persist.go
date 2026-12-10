package events

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"agentisland.local/core/agents"
)

const (
	ledgerSchema      = 1
	ledgerMaxBytes    = 8 * 1024 * 1024
	ledgerIdentityCap = 1024
)

var errUnsafeLedgerFile = errors.New("通知账本不是安全的普通文件")

type storedEvent struct {
	ID                  string  `json:"id"`
	AgentID             string  `json:"agent_id"`
	EventType           string  `json:"event_type"`
	Timestamp           int64   `json:"timestamp"`
	Duration            float64 `json:"duration"`
	ExternallyDelivered bool    `json:"externally_delivered"`
}

type ledgerPayload struct {
	SchemaVersion int           `json:"schema_version"`
	Identities    []string      `json:"identities"`
	Pending       []storedEvent `json:"pending"`
}

// PersistenceStatus is a safe projection for the workbench state.
type PersistenceStatus struct {
	Enabled             bool   `json:"enabled"`
	Healthy             bool   `json:"healthy"`
	Pending             bool   `json:"pending"`
	Saved               bool   `json:"saved"`
	Blocked             bool   `json:"blocked"`
	Error               string `json:"error,omitempty"`
	Generation          uint64 `json:"generation"`
	AttemptedGeneration uint64 `json:"attempted_generation"`
	SavedGeneration     uint64 `json:"saved_generation"`
	Failures            uint64 `json:"failures"`
}

type persistence struct {
	mu         sync.Mutex
	cond       *sync.Cond
	path       string
	enabled    bool
	healthy    bool
	pending    bool
	saved      bool
	blocked    bool
	restored   int
	stopping   bool
	latest     *ledgerPayload
	generation uint64
	// publishedSeq is the sequence of the newest snapshot already handed to the
	// writer. A publish carrying an older sequence is dropped.
	publishedSeq        uint64
	attemptedGeneration uint64
	savedGeneration     uint64
	failures            uint64
	err                 string
	done                chan struct{}
}

func validLedgerID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, b := range []byte(id) {
		if b < 0x20 || b > 0x7e || b == '"' || b == '\'' || b == '/' || b == '\\' {
			return false
		}
	}
	return true
}

func safeAgent(id string) (string, string, bool) {
	if id == "system" || id == "external" {
		return id, id, true
	}
	profile, ok := agents.Find(id)
	if !ok {
		return "", "", false
	}
	return profile.ID, profile.Name, true
}

func normalizedKind(kind string) (string, bool) {
	switch kind {
	case "attention", "costSpike", "question", "failure", "review", "schedule", "chief", "completed":
		return kind, true
	case "cost_spike", "alert":
		return "costSpike", true
	default:
		return "", false
	}
}

func restoreEvent(stored storedEvent) (Event, bool) {
	if !validLedgerID(stored.ID) {
		return Event{}, false
	}
	agentID, name, ok := safeAgent(stored.AgentID)
	if !ok {
		return Event{}, false
	}
	// The stored event_type is a whitelist (see docs/spec/通知入站账本设计.md, the
	// StoredEvent section): anything outside it marks the file as invalid rather
	// than being quietly accepted. An empty value is not on the whitelist either —
	// it is simply never written, because the write boundary refuses to project an
	// event that carries no kind.
	kind, ok := normalizedKind(stored.EventType)
	if !ok {
		return Event{}, false
	}
	duration := stored.Duration
	if duration < 0 || duration != duration {
		duration = 0
	}
	message := "重启恢复的提醒，原始正文未保存，请查看来源"
	return Event{
		ID: stored.ID, AgentID: agentID, AgentName: name, EventType: kind,
		Timestamp: stored.Timestamp, Duration: duration,
		ExternallyDelivered: stored.ExternallyDelivered, Message: &message,
	}, true
}

// EnablePersistence loads a bounded recovery ledger. A malformed or unsafe
// file is never repaired or overwritten; persistence stays disabled.
func (q *Queue) EnablePersistence(path string) error {
	state := &persistence{path: path, enabled: true, healthy: true, done: make(chan struct{})}
	state.cond = sync.NewCond(&state.mu)
	go state.worker()
	q.mu.Lock()
	q.persist = state
	q.mu.Unlock()
	payload, err := readLedger(path)
	if err != nil {
		state.blocked = true
		state.healthy = false
		state.err = err.Error()
		return err
	}
	if payload == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, id := range payload.Identities {
		if !validLedgerID(id) || q.identities[id] {
			return q.disableLocked(state, errors.New("通知账本身份无效"))
		}
		q.identities[id] = true
		q.order = append(q.order, id)
	}
	events := make([]Event, 0, len(payload.Pending))
	for _, stored := range payload.Pending {
		event, ok := restoreEvent(stored)
		if !ok {
			return q.disableLocked(state, errors.New("通知账本事件无效"))
		}
		events = append(events, event)
		if !q.identities[event.ID] {
			q.identities[event.ID] = true
			q.order = append(q.order, event.ID)
		}
	}
	if len(q.order) > ledgerIdentityCap {
		return q.disableLocked(state, errors.New("通知账本身份超过上限"))
	}
	if len(events) > pendingCap {
		return q.disableLocked(state, errors.New("通知账本待处理数超过上限"))
	}
	if len(events) > 0 {
		head := events[0]
		q.latest = &head
		q.pending = append(q.pending, events[1:]...)
	}
	state.restored = len(events)
	return nil
}

func (q *Queue) disableLocked(state *persistence, err error) error {
	state.blocked, state.healthy, state.err = true, false, err.Error()
	q.latest, q.pending = nil, nil
	q.identities, q.order = map[string]bool{}, nil
	q.unprojectable = map[string]bool{}
	return err
}

func readLedger(path string) (*ledgerPayload, error) {
	file, err := openLedgerFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("通知账本无法读取：%w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errUnsafeLedgerFile
	}
	if info.Size() > ledgerMaxBytes {
		return nil, errors.New("通知账本超过大小上限")
	}
	var payload ledgerPayload
	decoder := json.NewDecoder(io.LimitReader(file, ledgerMaxBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return nil, errors.New("通知账本损坏")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("通知账本损坏")
	}
	if payload.SchemaVersion != ledgerSchema || len(payload.Identities) > ledgerIdentityCap || len(payload.Pending) > pendingCap {
		return nil, errors.New("通知账本版本或容量无效")
	}
	seen := map[string]bool{}
	for _, id := range payload.Identities {
		if !validLedgerID(id) || seen[id] {
			return nil, errors.New("通知账本身份无效")
		}
		seen[id] = true
	}
	pendingSeen := map[string]bool{}
	for _, event := range payload.Pending {
		if !validLedgerID(event.ID) || pendingSeen[event.ID] {
			return nil, errors.New("通知账本事件身份重复或无效")
		}
		pendingSeen[event.ID] = true
		// Restore adds pending IDs to the deduplication window. Check the
		// union before a later acknowledgment can write an oversized ledger.
		seen[event.ID] = true
		if _, ok := restoreEvent(event); !ok {
			return nil, errors.New("通知账本事件字段无效")
		}
	}
	if len(seen) > ledgerIdentityCap {
		return nil, errors.New("通知账本身份超过上限")
	}
	return &payload, nil
}

func (q *Queue) RestoredCount() int {
	q.mu.Lock()
	state := q.persist
	q.mu.Unlock()
	if state == nil {
		return 0
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.restored
}

func (q *Queue) PersistenceStatus() PersistenceStatus {
	q.mu.Lock()
	state := q.persist
	q.mu.Unlock()
	if state == nil {
		return PersistenceStatus{}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return PersistenceStatus{
		Enabled: state.enabled, Healthy: state.healthy, Pending: state.pending, Saved: state.saved,
		Blocked: state.blocked, Error: state.err, Generation: state.generation,
		AttemptedGeneration: state.attemptedGeneration, SavedGeneration: state.savedGeneration,
		Failures: state.failures,
	}
}

// FlushPersistence waits until the worker publishes every enqueue observed at
// call time. It is used by tests and by graceful shutdown; timeout is bounded.
func (q *Queue) FlushPersistence(timeout time.Duration) bool {
	q.mu.Lock()
	state := q.persist
	q.mu.Unlock()
	if state == nil {
		return true
	}
	state.mu.Lock()
	target := state.generation
	state.mu.Unlock()
	deadline := time.Now().Add(timeout)
	for {
		state.mu.Lock()
		done := state.savedGeneration >= target || state.blocked || state.stopping
		healthy := state.healthy && state.err == ""
		state.mu.Unlock()
		if done {
			return healthy || state.blocked && target == 0
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}

func (q *Queue) ClosePersistence(timeout time.Duration) bool {
	q.mu.Lock()
	state := q.persist
	q.mu.Unlock()
	if state == nil {
		return true
	}
	state.mu.Lock()
	state.stopping = true
	state.cond.Broadcast()
	state.mu.Unlock()
	select {
	case <-state.done:
		return q.FlushPersistence(time.Second)
	case <-time.After(timeout):
		return false
	}
}

// saveSnapshotHook runs after a ledger payload is snapshotted and before it is
// published. It exists so a test can force the interleaving that used to drop
// an event; production leaves it nil.
var saveSnapshotHook func()

// saveLedger publishes the current queue state to the ledger file.
//
// The snapshot and the publish are two separate critical sections, so two
// concurrent saves can reach the publish step in the opposite order of their
// snapshots — the older queue state then lands last, dropping an event from
// the file while the flush still reports success. Each snapshot therefore
// carries a sequence number taken under the queue lock, and a publish whose
// sequence is not newer than the one already published is dropped: a newer
// snapshot of the same queue is already on its way to disk.
func (q *Queue) saveLedger() {
	q.mu.Lock()
	state := q.persist
	if state == nil {
		q.mu.Unlock()
		return
	}
	payload := q.ledgerPayloadLocked()
	q.saveSeq++
	sequence := q.saveSeq
	q.mu.Unlock()
	if saveSnapshotHook != nil {
		saveSnapshotHook()
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.enabled || state.blocked || state.stopping {
		return
	}
	if sequence <= state.publishedSeq {
		return
	}
	state.publishedSeq = sequence
	state.generation++
	state.latest = &payload
	state.pending = true
	state.cond.Signal()
}

func (state *persistence) worker() {
	defer close(state.done)
	for {
		state.mu.Lock()
		for state.latest == nil && !state.stopping {
			state.cond.Wait()
		}
		if state.stopping && state.latest == nil {
			state.mu.Unlock()
			return
		}
		payload := *state.latest
		state.latest = nil
		generation := state.generation
		state.attemptedGeneration = generation
		state.mu.Unlock()
		err := writeLedger(state.path, payload)
		state.mu.Lock()
		if err != nil {
			state.healthy, state.err = false, err.Error()
			state.failures++
		} else {
			state.healthy, state.err = true, ""
			state.saved = true
			state.savedGeneration = generation
		}
		state.pending = state.latest != nil
		state.cond.Broadcast()
		state.mu.Unlock()
	}
}

func writeLedger(path string, payload ledgerPayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("通知账本无法编码")
	}
	dir := filepath.Dir(path)
	staged, err := createLedgerTemp(dir)
	if err != nil {
		return errors.New("通知账本无法暂存")
	}
	name := staged.Name()
	ok := false
	defer func() {
		staged.Close()
		if !ok {
			os.Remove(name)
		}
	}()
	if _, err := staged.Write(body); err != nil {
		return errors.New("通知账本无法写入")
	}
	if err := staged.Sync(); err != nil {
		return errors.New("通知账本无法同步")
	}
	if err := staged.Close(); err != nil {
		return errors.New("通知账本无法关闭")
	}
	if err := os.Rename(name, path); err != nil {
		return errors.New("通知账本无法发布")
	}
	ok = true
	return nil
}

// ledgerPayloadLocked snapshots the queue state. The caller holds q.mu.
func (q *Queue) ledgerPayloadLocked() ledgerPayload {
	payload := ledgerPayload{SchemaVersion: ledgerSchema}
	// An identity is persisted only when its event is. Keeping the id of an event
	// that could not be projected would restart with a known-but-invisible event:
	// replays of it would be counted as duplicates while nothing is ever shown,
	// which is a silent drop dressed up as de-duplication. Body and identity move
	// together.
	// Only the ids of events that cannot be projected are dropped. Everything else
	// in q.order stays: the identity window (1024) is deliberately wider than the
	// body window (64), and evicting a body must not forget its identity
	// (docs/spec/通知入站账本设计.md, 正文淘汰 ≠ 身份遗忘).
	project := func(event Event) (storedEvent, bool) {
		return storedEventFrom(event)
	}
	if q.latest != nil {
		if stored, ok := project(*q.latest); ok {
			payload.Pending = append(payload.Pending, stored)
		}
	}
	for _, event := range q.pending {
		if stored, ok := project(event); ok {
			payload.Pending = append(payload.Pending, stored)
		}
	}
	for _, id := range q.order {
		if !q.unprojectable[id] {
			payload.Identities = append(payload.Identities, id)
		}
	}
	return payload
}

func storedEventFrom(event Event) (storedEvent, bool) {
	// The write boundary refuses to project anything the reader would reject.
	// Keeping an unregistered value would write a record that reads back as corrupt
	// and blocks persistence forever; rewriting it to a registered kind would
	// silently change the event's meaning. The same holds for an empty kind: the
	// on-disk event_type is a whitelist, so a kind-less event stays visible in
	// memory but is not persisted. Dropping it is the only option that neither
	// lies nor bricks the ledger.
	kind, ok := normalizedKind(event.EventType)
	if !ok {
		return storedEvent{}, false
	}
	agentID, _, ok := safeAgent(event.AgentID)
	if !ok {
		agentID = "external"
	}
	duration := event.Duration
	if duration < 0 || duration != duration {
		duration = 0
	}
	return storedEvent{ID: event.ID, AgentID: agentID, EventType: kind, Timestamp: event.Timestamp, Duration: duration, ExternallyDelivered: event.ExternallyDelivered}, true
}
