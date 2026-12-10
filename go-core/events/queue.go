package events

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"agentisland.local/core/agents"
)

const pendingCap = 64

type Event struct {
	ID                  string         `json:"id"`
	AgentID             string         `json:"agent_id"`
	AgentName           string         `json:"agent_name"`
	EventType           string         `json:"event_type"`
	Timestamp           int64          `json:"timestamp"`
	Message             *string        `json:"message"`
	Detail              *string        `json:"detail"`
	Duration            float64        `json:"duration"`
	ExternallyDelivered bool           `json:"externally_delivered"`
	Target              *agents.Target `json:"-"`
}

// Queue is the visible event head plus a bounded recovery tail. Only server
// code enqueues; the webview can only acknowledge the head.
type Queue struct {
	mu           sync.Mutex
	latest       *Event
	pending      []Event
	identities   map[string]bool
	fingerprints map[string]string
	order        []string
	// unprojectable holds the ids of events whose kind is not on the on-disk
	// whitelist. Their bodies are never written, so their identities must not be
	// either: a persisted id with no body would restart as a known-but-invisible
	// event whose replays count as duplicates while nothing is ever shown. It is
	// kept bounded by the same identity window as order.
	unprojectable map[string]bool
	duplicates    uint64
	conflicts     uint64
	evicted       uint64
	persist       *persistence
	// saveSeq numbers ledger snapshots in the order they were taken.
	saveSeq uint64
}

func NewQueue() *Queue {
	return &Queue{
		identities:    map[string]bool{},
		fingerprints:  map[string]string{},
		unprojectable: map[string]bool{},
	}
}

type QueueStats struct {
	Duplicates uint64
	Conflicts  uint64
	Evicted    uint64
}

func (q *Queue) Stats() QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return QueueStats{Duplicates: q.duplicates, Conflicts: q.conflicts, Evicted: q.evicted}
}

func eventFingerprint(event Event) string {
	message, detail := "", ""
	if event.Message != nil {
		message = *event.Message
	}
	if event.Detail != nil {
		detail = *event.Detail
	}
	fields := []string{event.AgentID, event.AgentName, event.EventType, message, detail, strconv.FormatFloat(event.Duration, 'g', -1, 64), strconv.FormatBool(event.ExternallyDelivered)}
	var framed string
	for _, field := range fields {
		framed += strconv.Itoa(len(field)) + ":" + field
	}
	sum := sha256.Sum256([]byte(framed))
	return fmt.Sprintf("%x", sum)
}

func (q *Queue) Push(event Event) error {
	_, err := q.Enqueue(event)
	return err
}

// Enqueue reports whether the event was admitted. A replay is handled without
// error, but callers should perform delivery side effects only on admission.
func (q *Queue) Enqueue(event Event) (added bool, err error) {
	q.mu.Lock()
	added, err = q.pushLocked(event)
	q.mu.Unlock()
	if err == nil {
		q.saveLedger()
	}
	return added, err
}

func (q *Queue) pushLocked(event Event) (bool, error) {
	if event.ID == "" {
		return false, errors.New("事件身份缺失")
	}
	// Refuse an unregistered kind at the door. It would have to be projected into
	// the ledger, where the stored event_type is a whitelist: the reader rejects
	// anything outside it, so the next start would read the whole file back as
	// corrupt and stay blocked forever — one bad caller permanently disabling
	// notification persistence.
	//
	// An absent kind stays valid for queue-only callers (existing tests push
	// without one). Such an event is visible in memory but is not written to the
	// ledger, because an empty event_type is not on the whitelist either.
	if event.EventType != "" {
		if _, ok := normalizedKind(event.EventType); !ok {
			return false, errors.New("事件类型未登记")
		}
	}
	if q.identities[event.ID] {
		q.duplicates++
		fingerprint := eventFingerprint(event)
		if previous, ok := q.fingerprints[event.ID]; ok && previous != fingerprint {
			q.conflicts++
		}
		return false, nil
	}
	q.identities[event.ID] = true
	q.fingerprints[event.ID] = eventFingerprint(event)
	q.order = append(q.order, event.ID)
	// Remember which identities can never be written, independent of whether the
	// body still sits in latest/pending: an evicted body must not resurrect its id
	// as a persisted identity with nothing behind it.
	if _, ok := normalizedKind(event.EventType); !ok {
		q.unprojectable[event.ID] = true
	}
	if len(q.order) > ledgerIdentityCap {
		delete(q.identities, q.order[0])
		delete(q.fingerprints, q.order[0])
		delete(q.unprojectable, q.order[0])
		q.order = q.order[1:]
	}
	event = cloneEvent(event)
	if q.latest == nil {
		q.latest = &event
		return true, nil
	}
	if len(q.pending)+1 >= pendingCap {
		q.evicted++
		q.latest = nil
		if len(q.pending) > 0 {
			value := q.pending[0]
			q.pending = q.pending[1:]
			q.latest = &value
		}
	}
	q.pending = append(q.pending, event)
	return true, nil
}

func (q *Queue) Ack() {
	q.mu.Lock()
	if len(q.pending) == 0 {
		q.latest = nil
		q.mu.Unlock()
		q.saveLedger()
		return
	}
	next := q.pending[0]
	q.pending = q.pending[1:]
	q.latest = &next
	q.mu.Unlock()
	q.saveLedger()
}

func (q *Queue) Find(id string) (*Event, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.latest != nil && q.latest.ID == id {
		event := cloneEvent(*q.latest)
		return &event, true
	}
	for index := range q.pending {
		if q.pending[index].ID == id {
			event := cloneEvent(q.pending[index])
			return &event, true
		}
	}
	return nil, false
}

func (q *Queue) PendingCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.pending)
}

// Snapshot captures the head, pending count and their navigation targets together.
func (q *Queue) Snapshot() (*Event, int, map[string]map[string]agents.Target) {
	q.mu.Lock()
	defer q.mu.Unlock()
	targets := make(map[string]map[string]agents.Target)
	addTarget := func(event Event) {
		if event.Target == nil {
			return
		}
		if targets[event.AgentID] == nil {
			targets[event.AgentID] = make(map[string]agents.Target)
		}
		targets[event.AgentID][event.ID] = *cloneTarget(event.Target)
	}
	if q.latest == nil {
		return nil, 0, targets
	}
	addTarget(*q.latest)
	for _, event := range q.pending {
		addTarget(event)
	}
	event := cloneEvent(*q.latest)
	return &event, len(q.pending), targets
}

func (q *Queue) Head() *Event {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.latest == nil {
		return nil
	}
	event := cloneEvent(*q.latest)
	return &event
}

// Recent copies the current queue in display order, with the head first.
func (q *Queue) Recent() []Event {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.latest == nil {
		return nil
	}
	events := make([]Event, 0, 1+len(q.pending))
	events = append(events, cloneEvent(*q.latest))
	for _, event := range q.pending {
		events = append(events, cloneEvent(event))
	}
	return events
}

func cloneEvent(event Event) Event {
	if event.Message != nil {
		message := *event.Message
		event.Message = &message
	}
	if event.Detail != nil {
		detail := *event.Detail
		event.Detail = &detail
	}
	event.Target = cloneTarget(event.Target)
	return event
}

func cloneTarget(target *agents.Target) *agents.Target {
	if target == nil {
		return nil
	}
	copy := *target
	if copy.BundleID != nil {
		bundle := *copy.BundleID
		copy.BundleID = &bundle
	}
	if copy.URL != nil {
		url := *copy.URL
		copy.URL = &url
	}
	return &copy
}
