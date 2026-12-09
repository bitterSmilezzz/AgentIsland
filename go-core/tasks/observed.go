package tasks

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"agentisland.local/core/agents"
	"agentisland.local/core/internal/wirejson"
)

// ErrSourceExpired means the click refers to a session the engine no longer
// observes. Opening a different session instead would be a silent substitution.
var ErrSourceExpired = errors.New("会话来源已变化，请刷新后重试")

// ErrObservationsUnavailable separates "no observer in this build" from
// "the observer ran and found nothing".
var ErrObservationsUnavailable = errors.New("当前构建未接入实时会话观测")

// SessionSignal is semantic evidence from a session parser. A file's
// modification time alone never creates a signal: active work additionally
// needs a live process and a fresh selected-event clock.
type SessionSignal struct {
	Kind          string
	Fingerprint   string
	ProcessAlive  bool
	Age           *time.Duration
	WorkingWindow time.Duration
}

// DatabaseSession identifies a row chosen by the configured database reader.
type DatabaseSession struct {
	Path     string
	Keys     []string
	Revision *string
}

// ArtifactEvidence names the source event a result came from.
type ArtifactEvidence struct {
	EventRef string `json:"event_ref"`
	Kind     string `json:"kind"`
}

// SourceObservation is the public, credential-free view of one session.
type SourceObservation struct {
	Source      Source            `json:"source"`
	Fingerprint string            `json:"fingerprint"`
	Status      string            `json:"status"`
	Kind        *string           `json:"kind"`
	Artifact    *ArtifactEvidence `json:"artifact"`
}

// ObservedChoice is one server-owned session source and its jump target.
type ObservedChoice struct {
	Source      Source            `json:"source"`
	Name        string            `json:"name"`
	Target      *agents.Target    `json:"target"`
	Observation SourceObservation `json:"observation"`
}

func observationHash(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

// ObserveSession derives a stable session identity plus a separate event
// fingerprint. Database identities must come from the semantic row keys and
// the path the agent declares for its database, never from a file name.
func ObserveSession(profile agents.Profile, path, databasePath string, database *DatabaseSession, signal SessionSignal) (ObservedChoice, bool) {
	if path == "" || signal.Fingerprint == "" {
		return ObservedChoice{}, false
	}
	var status string
	var kind *string
	switch signal.Kind {
	case "active":
		if !signal.ProcessAlive || signal.Age == nil || *signal.Age < 0 || *signal.Age > signal.WorkingWindow {
			return ObservedChoice{}, false
		}
		status = "running"
	case "attention":
		status = "waiting"
		value := "confirmation"
		if profile.ID == "codex" {
			value = "answer"
		}
		kind = &value
	case "completed":
		status = "ready"
	default:
		return ObservedChoice{}, false
	}
	identity := path
	targetPath := &path
	fingerprint := observationHash(signal.Kind + ":" + signal.Fingerprint)
	if database != nil {
		if database.Path != path || path != databasePath || len(database.Keys) < 1 || len(database.Keys) > 2 {
			return ObservedChoice{}, false
		}
		for _, key := range database.Keys {
			if strings.TrimSpace(key) == "" || len(key) > 512 || strings.ContainsFunc(key, unicode.IsControl) {
				return ObservedChoice{}, false
			}
		}
		encoded, err := wirejson.Encode([]any{"database", path, database.Keys}, "")
		if err != nil {
			return ObservedChoice{}, false
		}
		identity = strings.TrimSuffix(string(encoded), "\n")
		targetPath = nil
		if database.Revision != nil {
			fingerprint = observationHash(fingerprint + ":" + *database.Revision)
		}
	} else if databasePath == path {
		return ObservedChoice{}, false
	}
	target := agents.Resolve(profile, targetPath)
	source := Source{AgentID: profile.ID, SessionID: observationHash(identity)}
	if target != nil && target.URL != nil {
		if thread, ok := strings.CutPrefix(*target.URL, "codex://threads/"); ok {
			source.ThreadID = &thread
		}
	}
	if source.Validate() != nil {
		return ObservedChoice{}, false
	}
	return ObservedChoice{
		Source: source, Name: profile.Name, Target: target,
		Observation: SourceObservation{Source: source, Fingerprint: fingerprint, Status: status, Kind: kind},
	}, true
}

// ObservedSources holds the latest complete engine sample. A nil snapshot
// means the observer never ran; an empty published sample means it ran and
// found nothing. Only the engine publishes here.
type ObservedSources struct {
	mu      sync.RWMutex
	choices map[string]ObservedChoice
}

// Publish replaces the whole sample, so a disappeared session cannot linger.
func (s *ObservedSources) Publish(choices []ObservedChoice) {
	next := make(map[string]ObservedChoice, len(choices))
	for _, choice := range choices {
		next[choice.Source.AgentID] = cloneObserved(choice)
	}
	s.mu.Lock()
	s.choices = next
	s.mu.Unlock()
}

// List returns the current sample ordered by agent id.
func (s *ObservedSources) List() ([]ObservedChoice, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.choices == nil {
		return nil, ErrObservationsUnavailable
	}
	result := make([]ObservedChoice, 0, len(s.choices))
	for _, choice := range s.choices {
		result = append(result, cloneObserved(choice))
	}
	slices.SortFunc(result, func(a, b ObservedChoice) int { return strings.Compare(a.Source.AgentID, b.Source.AgentID) })
	return result, nil
}

// Target matches the full source, even when every session opens the same app.
func (s *ObservedSources) Target(expected Source) (agents.Target, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.choices == nil {
		return agents.Target{}, ErrObservationsUnavailable
	}
	choice, ok := s.choices[expected.AgentID]
	if !ok || !sameSource(choice.Source, expected) {
		return agents.Target{}, ErrSourceExpired
	}
	if choice.Target == nil {
		return agents.Target{}, errors.New("来源工具没有桌面跳转入口")
	}
	return *cloneObserved(choice).Target, nil
}

// LinkSource resolves a UI selection to the current server-owned source.
func (s *ObservedSources) LinkSource(agentID, sessionID string) (Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	choice, ok := s.choices[agentID]
	if !ok || choice.Source.SessionID != sessionID {
		// Same meaning as Target's refusal below, so it carries the same sentinel:
		// one predicate answers "the source is gone" whichever call was used.
		return Source{}, failWithCode("source_expired", "来源会话已更新，请刷新来源列表", ErrSourceExpired)
	}
	return cloneObserved(choice).Source, nil
}

func cloneObserved(choice ObservedChoice) ObservedChoice {
	choice.Source.ThreadID = clonePointer(choice.Source.ThreadID)
	choice.Observation.Source.ThreadID = clonePointer(choice.Observation.Source.ThreadID)
	choice.Observation.Kind = clonePointer(choice.Observation.Kind)
	choice.Observation.Artifact = clonePointer(choice.Observation.Artifact)
	choice.Target = clonePointer(choice.Target)
	if choice.Target != nil {
		choice.Target.URL = clonePointer(choice.Target.URL)
		choice.Target.BundleID = clonePointer(choice.Target.BundleID)
	}
	return choice
}

func clonePointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
