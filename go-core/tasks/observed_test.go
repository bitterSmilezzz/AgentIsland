package tasks

import (
	"encoding/json"
	"testing"
	"time"

	"agentisland.local/core/agents"
)

func codexProfile(t *testing.T) agents.Profile {
	t.Helper()
	profile, ok := agents.Find("codex")
	if !ok {
		t.Fatal("codex profile missing")
	}
	return profile
}
func TestObserveSessionDerivesStablePrivateIdentity(t *testing.T) {
	profile := codexProfile(t)
	path := "/fixture/rollout-019c6e27-e55b-73d1-87d8-4e01f1f75043.jsonl"
	active := SessionSignal{Kind: "active", Fingerprint: "same", ProcessAlive: true}
	age := 2 * time.Second
	active.Age, active.WorkingWindow = &age, time.Minute
	first, ok := ObserveSession(profile, path, "", nil, active)
	if !ok {
		t.Fatal("active signal refused")
	}
	completed, ok := ObserveSession(profile, path, "", nil, SessionSignal{Kind: "completed", Fingerprint: "same"})
	if !ok {
		t.Fatal("completed signal refused")
	}
	if !sameObservationSource(first.Source, completed.Source) {
		t.Fatal("same session produced two identities")
	}
	if first.Observation.Fingerprint == completed.Observation.Fingerprint {
		t.Fatal("event kinds share a fingerprint")
	}
	if first.Observation.Status != "running" || completed.Observation.Status != "ready" {
		t.Fatalf("status: %q %q", first.Observation.Status, completed.Observation.Status)
	}
	if first.Source.ThreadID == nil || *first.Source.ThreadID != "019c6e27-e55b-73d1-87d8-4e01f1f75043" {
		t.Fatalf("thread id: %v", first.Source.ThreadID)
	}
	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if bytes := string(encoded); containsAny(bytes, path, "same") {
		t.Fatalf("private evidence leaked: %s", bytes)
	}
}
func TestObserveSessionRejectsStaleExitedAndAmbiguousEvidence(t *testing.T) {
	profile := codexProfile(t)
	path := "/fixture/session-file"
	age := 5 * time.Minute
	cases := []struct {
		name   string
		signal SessionSignal
	}{
		{"exited", SessionSignal{Kind: "active", Fingerprint: "x", Age: &age, WorkingWindow: time.Minute}},
		{"stale", SessionSignal{Kind: "active", Fingerprint: "x", ProcessAlive: true, Age: &age, WorkingWindow: time.Minute}},
		{"missing-age", SessionSignal{Kind: "active", Fingerprint: "x", ProcessAlive: true, WorkingWindow: time.Minute}},
		{"no-fingerprint", SessionSignal{Kind: "completed"}},
		{"unknown-kind", SessionSignal{Kind: "custom", Fingerprint: "x"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if _, ok := ObserveSession(profile, path, "", nil, test.signal); ok {
				t.Fatal("unsupported evidence produced a binding")
			}
		})
	}
	if _, ok := ObserveSession(profile, "", "", nil, SessionSignal{Kind: "completed", Fingerprint: "x"}); ok {
		t.Fatal("missing path produced a binding")
	}
}
func TestObserveSessionDatabaseIdentityUsesSemanticKeys(t *testing.T) {
	profile := codexProfile(t)
	path := "/fixture/library.sqlite"
	signal := SessionSignal{Kind: "completed", Fingerprint: "event"}
	if _, ok := ObserveSession(profile, path, path, &DatabaseSession{Path: path}, signal); ok {
		t.Fatal("database identity accepted without row keys")
	}
	longKey := make([]byte, 513)
	for i := range longKey {
		longKey[i] = 'x'
	}
	for _, keys := range [][]string{{""}, {"line\nbreak"}, {string(longKey)}, {"a", "b", "c"}} {
		if _, ok := ObserveSession(profile, path, path, &DatabaseSession{Path: path, Keys: keys}, signal); ok {
			t.Fatalf("keys %v produced a binding", keys)
		}
	}
	keys := []string{"session"}
	first, ok := ObserveSession(profile, path, path, &DatabaseSession{Path: path, Keys: keys}, signal)
	if !ok {
		t.Fatal("semantic database row refused")
	}
	if first.Target == nil || first.Target.ExactSession {
		t.Fatalf("database source must open the tool, not a guessed session: %+v", first.Target)
	}
	revision := "next"
	next, ok := ObserveSession(profile, path, path, &DatabaseSession{Path: path, Keys: keys, Revision: &revision}, signal)
	if !ok || !sameObservationSource(next.Source, first.Source) {
		t.Fatal("revision changed identity")
	}
	if next.Observation.Fingerprint == first.Observation.Fingerprint {
		t.Fatal("revision did not change the event fingerprint")
	}
	if _, ok := ObserveSession(profile, "/fixture/other.sqlite", path, &DatabaseSession{Path: path, Keys: keys}, signal); ok {
		t.Fatal("foreign database path produced a binding")
	}
}
func TestObservedSourcesRefusesSubstitutionAndSeparatesEmptyFromUnavailable(t *testing.T) {
	var sources ObservedSources
	if _, err := sources.List(); err == nil {
		t.Fatal("unpublished store claimed an empty sample")
	}
	profile := codexProfile(t)
	path := "/fixture/rollout-019c6e27-e55b-73d1-87d8-4e01f1f75043.jsonl"
	first, ok := ObserveSession(profile, path, "", nil, SessionSignal{Kind: "completed", Fingerprint: "one"})
	if !ok {
		t.Fatal("observation refused")
	}
	other, ok := ObserveSession(profile, "/fixture/rollout-11111111-2222-4333-8444-555555555555.jsonl", "", nil, SessionSignal{Kind: "completed", Fingerprint: "two"})
	if !ok {
		t.Fatal("second observation refused")
	}
	sources.Publish([]ObservedChoice{first})
	if _, err := sources.Target(other.Source); err == nil {
		t.Fatal("a different session reused the same tool target")
	}
	mutated := first.Source
	mutated.SessionID = other.Source.SessionID
	if _, err := sources.Target(mutated); err == nil {
		t.Fatal("mismatched session identity accepted")
	}
	if target, err := sources.Target(first.Source); err != nil || !target.ExactSession {
		t.Fatalf("exact target: %+v %v", target, err)
	}
	if _, err := sources.LinkSource(first.Source.AgentID, other.Source.SessionID); err == nil || err.Error() != "来源会话已更新，请刷新来源列表" {
		t.Fatalf("link: %v", err)
	}
	listed, err := sources.List()
	if err != nil || len(listed) != 1 || !sameObservationSource(listed[0].Source, first.Source) {
		t.Fatalf("list: %+v %v", listed, err)
	}
	sources.Publish(nil)
	listed, err = sources.List()
	if err != nil || len(listed) != 0 {
		t.Fatalf("empty published sample: %+v %v", listed, err)
	}
}
func sameObservationSource(a, b Source) bool {
	if a.AgentID != b.AgentID || a.SessionID != b.SessionID {
		return false
	}
	if a.ThreadID == nil || b.ThreadID == nil {
		return a.ThreadID == nil && b.ThreadID == nil
	}
	return *a.ThreadID == *b.ThreadID
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if needle != "" && stringsContains(text, needle) {
			return true
		}
	}
	return false
}
func stringsContains(text, needle string) bool {
	return len(needle) <= len(text) && (func() bool {
		for i := 0; i+len(needle) <= len(text); i++ {
			if text[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
