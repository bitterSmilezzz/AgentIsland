package tasks

import (
	"strings"
	"testing"
)

// observationFixture binds one task to the codex session the sampler reports,
// which is the only state ProjectObservations will write into.
func observationFixture(t *testing.T) (WriteStore, Data, Source, ObservedChoice) {
	t.Helper()
	store := WriteStore{Path: t.TempDir() + "/tasks.v1.json"}
	datas, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	choice, ok := ObserveSession(codexProfile(t), "/fixture/rollout-019c6e27-e55b-73d1-87d8-4e01f1f75043.jsonl", "", nil,
		SessionSignal{Kind: "completed", Fingerprint: "one"})
	if !ok {
		t.Fatal("observation refused")
	}
	choice.Observation.Artifact = readableArtifact(t)
	linked, err := store.Link(datas.Tasks[0].ID, choice.Source, datas.Revision, 2)
	if err != nil {
		t.Fatalf("link the source: %v", err)
	}
	return store, linked, choice.Source, choice
}

// readableArtifact is the evidence a "ready" event has to carry: its kind
// must match the artifact kind and its reference must be a 64-char digest.
func readableArtifact(t *testing.T) *ArtifactEvidence {
	t.Helper()
	return &ArtifactEvidence{EventRef: observationHash("artifact-one"), Kind: "result_review"}
}

// One sampler snapshot becomes one run on the bound task, and the receipt it
// leaves behind is what keeps the next tick from writing the same event again.
func TestProjectObservationsWritesOneReceiptPerEvent(t *testing.T) {
	store, data, source, choice := observationFixture(t)
	original := choice.Observation
	original.Status, original.Kind = "ready", nil
	ref := observationHash("artifact-one")
	original.Artifact = &ArtifactEvidence{EventRef: ref, Kind: "result_review"}
	updated, err := store.ProjectObservations([]SourceObservation{original}, 3)
	if err != nil {
		t.Fatalf("project an observation: %v", err)
	}
	if updated == nil {
		t.Fatal("a matching event must produce a write")
	}
	if len(updated.Runs) != 1 || updated.Runs[0].TaskID != data.Tasks[0].ID {
		t.Fatalf("the observation starts one run on the bound task: %+v", updated.Runs)
	}
	if len(updated.Artifacts) != 1 || updated.Artifacts[0].EventRef == nil || *updated.Artifacts[0].EventRef != ref {
		t.Fatalf("the result carries the source event reference: %+v", updated.Artifacts)
	}
	if len(updated.EventReceipts) != 1 || updated.EventReceipts[0].Fingerprint != original.Fingerprint {
		t.Fatalf("the receipt must record the event that caused it: %+v", updated.EventReceipts)
	}
	if !sameSource(updated.EventReceipts[0].Source, source) {
		t.Fatalf("the receipt names the bound source: %+v", updated.EventReceipts[0].Source)
	}
	stored, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.EventReceipts) != 1 || len(stored.Runs) != 1 {
		t.Fatalf("the projection must reach the file: %+v %+v", stored.EventReceipts, stored.Runs)
	}
}

// The same event arriving twice is the normal case, because the sampler ticks
// whether or not anything changed. It must be silent: no second run, no second
// revision.
func TestProjectObservationsIsSilentOnARepeatedEvent(t *testing.T) {
	store, data, _, choice := observationFixture(t)
	write := func(now int64) (*Data, error) {
		return store.ProjectObservations([]SourceObservation{choice.Observation}, now)
	}
	first, err := write(3)
	if err != nil || first == nil {
		t.Fatalf("first event: %+v %v", first, err)
	}
	before := readDocument(t, store.Path)
	again, err := write(4)
	if err != nil {
		t.Fatalf("repeated event: %v", err)
	}
	if again != nil {
		t.Fatalf("a repeated event must not write, got revision %d", again.Revision)
	}
	if after := readDocument(t, store.Path); after != before {
		t.Fatalf("a repeated event changed the document:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
	if data.Revision+1 != first.Revision {
		t.Fatalf("the first event publishes exactly one revision: %d -> %d", data.Revision, first.Revision)
	}
}

// Nothing about an event is inferred from the task alone: a session that is not
// bound writes nothing, even when the event itself is well formed.
func TestProjectObservationsIgnoresUnboundAndMalformedEvents(t *testing.T) {
	store := WriteStore{Path: t.TempDir() + "/tasks.v1.json"}
	data, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	choice, ok := ObserveSession(codexProfile(t), "/fixture/rollout-019c6e27-e55b-73d1-87d8-4e01f1f75043.jsonl", "", nil,
		SessionSignal{Kind: "completed", Fingerprint: "one"})
	if !ok {
		t.Fatal("observation refused")
	}
	if got, err := store.ProjectObservations(nil, 2); err != nil || got != nil {
		t.Fatalf("an empty snapshot must not write: %+v %v", got, err)
	}
	choice.Observation.Artifact = readableArtifact(t)
	if got, err := store.ProjectObservations([]SourceObservation{choice.Observation}, 2); err != nil || got != nil {
		t.Fatalf("an unbound source must not write: %+v %v", got, err)
	}
	if len(data.Tasks) != 1 {
		t.Fatalf("the fixture wrote unexpectedly: %+v", data.Tasks)
	}
	for _, broken := range []struct {
		name  string
		event SourceObservation
	}{
		{"short fingerprint", SourceObservation{Source: choice.Source, Fingerprint: "not-a-digest", Status: "ready", Artifact: readableArtifact(t)}},
		{"non-hex fingerprint", SourceObservation{Source: choice.Source, Fingerprint: strings.Repeat("z", 64), Status: "ready", Artifact: readableArtifact(t)}},
		{"unknown agent", SourceObservation{Source: Source{AgentID: "qoder", SessionID: choice.Source.SessionID}, Fingerprint: choice.Observation.Fingerprint, Status: "ready", Artifact: readableArtifact(t)}},
		{"unobserved status", SourceObservation{Source: choice.Source, Fingerprint: choice.Observation.Fingerprint, Status: "running", Artifact: readableArtifact(t)}},
		{"artifact kind mismatch", SourceObservation{Source: choice.Source, Fingerprint: choice.Observation.Fingerprint, Status: "ready", Artifact: &ArtifactEvidence{EventRef: observationHash("x"), Kind: "answer"}}},
		{"artifact ref not a digest", SourceObservation{Source: choice.Source, Fingerprint: choice.Observation.Fingerprint, Status: "ready", Artifact: &ArtifactEvidence{EventRef: "short", Kind: "result_review"}}},
	} {
		if _, err := store.ProjectObservations([]SourceObservation{broken.event}, 2); checklistCode(err) != "invalid_input" {
			t.Fatalf("%s: got %v, want invalid_input", broken.name, err)
		}
	}
}
