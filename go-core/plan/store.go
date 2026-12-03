package plan

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// entry is one retained capture. A nil body marks a refused capture: the
// identity stays so a later conflicting payload can revoke it.
type entry struct {
	source    sourceIdentity
	session   string
	call      string
	inputHash string
	body      *string
	bodyHash  string
	created   time.Time
	binding   *string
}

// Store keeps the captured plans in memory only. It is disabled by default and
// only the installer or receiver lifecycle may enable it.
type Store struct {
	mu      sync.Mutex
	roots   []string
	enabled bool
	entries []entry
}

// NewStore returns a closed store.
func NewStore() *Store {
	return &Store{}
}

// Enable turns the store on for the given transcript roots.
func (s *Store) Enable(roots []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disableLocked()
	if len(roots) == 0 || len(roots) > 2 {
		return ErrorSource
	}
	for _, root := range roots {
		if !absolutePlain(root) {
			return ErrorSource
		}
	}
	s.roots = append([]string{}, roots...)
	s.enabled = true
	return nil
}

// Disable drops every retained body and closes the store.
func (s *Store) Disable() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disableLocked()
}

func (s *Store) disableLocked() {
	s.entries = nil
	s.roots = nil
	s.enabled = false
}

// Enabled reports whether the store accepts payloads.
func (s *Store) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

// PurgeExpired drops the entries whose body outlived the retention window.
func (s *Store) PurgeExpired(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeExpiredLocked(now)
}

func (s *Store) purgeExpiredLocked(now time.Time) {
	kept := s.entries[:0]
	for _, item := range s.entries {
		if now.Sub(item.created) < TTL {
			kept = append(kept, item)
		}
	}
	s.entries = kept
}

// Ingest reads one hook payload and keeps its body when the payload is public.
func (s *Store) Ingest(body []byte, now time.Time) (Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ingestLocked(body, now)
}

func (s *Store) ingestLocked(body []byte, now time.Time) (Receipt, error) {
	if !s.enabled {
		return "", ErrorDisabled
	}
	s.purgeExpiredLocked(now)
	parsed, err := parsePayload(body)
	if err != nil {
		return "", err
	}
	identity, err := resolveSource(parsed.path, s.roots, parsed.session)
	if err != nil {
		if parsed.rejected && err == ErrorSourceMissing {
			return "", ErrorSource
		}
		return "", err
	}
	bodyHash := ""
	if !parsed.rejected {
		bodyHash = digest([]byte(parsed.body))
	}
	for index := range s.entries {
		item := &s.entries[index]
		if !item.source.equal(identity) || item.session != parsed.session || item.call != parsed.call {
			continue
		}
		if !parsed.rejected && item.body != nil && item.bodyHash == bodyHash && item.inputHash == parsed.inputHash {
			return ReceiptDuplicate, nil
		}
		// Ambiguity poisons this call for the remainder of its original TTL.
		item.body = nil
		item.binding = nil
		if parsed.rejected {
			return "", ErrorPrivate
		}
		return "", ErrorConflict
	}
	for len(s.entries) >= MaxItems || s.retainedBytes()+len(parsed.body) > MaxBytes {
		s.entries = s.entries[1:]
	}
	stored := parsed.body
	if parsed.rejected {
		stored = ""
	}
	held := stored
	record := entry{
		source:    identity,
		session:   parsed.session,
		call:      parsed.call,
		inputHash: parsed.inputHash,
		bodyHash:  bodyHash,
		created:   now,
	}
	if !parsed.rejected {
		record.body = &held
	}
	s.entries = append(s.entries, record)
	if parsed.rejected {
		return "", ErrorPrivate
	}
	return ReceiptCaptured, nil
}

func (s *Store) retainedBytes() int {
	total := 0
	for _, item := range s.entries {
		if item.body != nil {
			total += len(*item.body)
		}
	}
	return total
}

// Len reports how many captures are retained.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// BindSelected binds a captured body to the transcript event that owns it. The
// binding only happens for the exact main assistant message, never for a
// reused tool id.
func (s *Store) BindSelected(path string, document map[string]any, tool map[string]any, now time.Time) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeExpiredLocked(now)
	source, session, call, inputHash, version, ok := verifiedEvent(path, document, tool, s.roots)
	if !ok {
		return "", false
	}
	for index := range s.entries {
		item := &s.entries[index]
		if !item.source.equal(source) || item.session != session || item.call != call || item.inputHash != inputHash || item.body == nil {
			continue
		}
		if item.binding != nil && *item.binding != version {
			return "", false
		}
		bound := version
		item.binding = &bound
		reference := digest([]byte("claude-hook-plan-v1|" + sourceRef(source) + "|" + version + "|" + item.bodyHash))
		return reference, true
	}
	return "", false
}

// ReadBound returns the body of an already bound event. An unobserved or
// changed transcript never adopts a capture.
func (s *Store) ReadBound(path string, document map[string]any, tool map[string]any, reference string, now time.Time) (string, uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeExpiredLocked(now)
	source, session, call, inputHash, version, ok := verifiedEvent(path, document, tool, s.roots)
	if !ok {
		return "", 0, false
	}
	for _, item := range s.entries {
		if !item.source.equal(source) || item.session != session || item.call != call || item.inputHash != inputHash {
			continue
		}
		if item.binding == nil || *item.binding != version || item.body == nil {
			continue
		}
		expected := digest([]byte("claude-hook-plan-v1|" + sourceRef(source) + "|" + version + "|" + item.bodyHash))
		if expected != reference {
			continue
		}
		remaining := TTL - now.Sub(item.created)
		// The deadline itself is closed: a body at exactly zero remaining
		// milliseconds is expired, not an instant of free access.
		if remaining <= 0 {
			return "", 0, false
		}
		return *item.body, uint64(remaining.Milliseconds()), true
	}
	return "", 0, false
}

// verifiedEvent returns the identity of one transcript event. The tool must
// belong to this exact main assistant message.
func verifiedEvent(path string, document map[string]any, tool map[string]any, roots []string) (sourceIdentity, string, string, string, string, bool) {
	if private(document) {
		return sourceIdentity{}, "", "", "", "", false
	}
	if kind, _ := document["type"].(string); kind != "assistant" {
		return sourceIdentity{}, "", "", "", "", false
	}
	if side, present := document["isSidechain"]; present {
		if flag, ok := side.(bool); !ok || flag {
			return sourceIdentity{}, "", "", "", "", false
		}
	}
	if kind, _ := tool["type"].(string); kind != "tool_use" {
		return sourceIdentity{}, "", "", "", "", false
	}
	if name, _ := tool["name"].(string); name != "ExitPlanMode" {
		return sourceIdentity{}, "", "", "", "", false
	}
	message, ok := document["message"].(map[string]any)
	if !ok {
		return sourceIdentity{}, "", "", "", "", false
	}
	content, ok := message["content"].([]any)
	if !ok {
		return sourceIdentity{}, "", "", "", "", false
	}
	belongs := false
	for _, item := range content {
		if sameTool(item, tool) {
			belongs = true
			break
		}
	}
	if !belongs {
		return sourceIdentity{}, "", "", "", "", false
	}
	session, ok := sessionID(textOf(document["sessionId"]))
	if !ok {
		return sourceIdentity{}, "", "", "", "", false
	}
	call := textOf(tool["id"])
	if !validID(call) {
		return sourceIdentity{}, "", "", "", "", false
	}
	input, ok := tool["input"].(map[string]any)
	if !ok {
		return sourceIdentity{}, "", "", "", "", false
	}
	if private(input) {
		return sourceIdentity{}, "", "", "", "", false
	}
	if value, present := input["plan"]; present {
		if text, ok := value.(string); !ok || strings.TrimSpace(text) != "" {
			return sourceIdentity{}, "", "", "", "", false
		}
	}
	identity, err := resolveSource(path, roots, session)
	if err != nil {
		return sourceIdentity{}, "", "", "", "", false
	}
	encoded, err := json.Marshal(plainInput(input))
	if err != nil {
		return sourceIdentity{}, "", "", "", "", false
	}
	inputHash := digest(encoded)
	uuid := textOf(document["uuid"])
	if _, ok := sessionID(uuid); !ok {
		return sourceIdentity{}, "", "", "", "", false
	}
	version := digest([]byte(uuid + "|" + toolDigest(tool)))
	return identity, session, digest([]byte(call)), inputHash, version, true
}

func sameTool(item any, tool map[string]any) bool {
	object, ok := item.(map[string]any)
	if !ok {
		return false
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		return false
	}
	other, err := json.Marshal(tool)
	if err != nil {
		return false
	}
	return string(encoded) == string(other)
}

func toolDigest(tool map[string]any) string {
	encoded, err := json.Marshal(tool)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// ingest applies one payload under the store lock and reports the receipt.
func (s *Store) ingest(body []byte, now time.Time) (bool, error) {
	_, err := s.Ingest(body, now)
	if err == ErrorSourceMissing {
		return false, ErrorSourceMissing
	}
	return err == nil, nil
}
