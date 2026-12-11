package managedrun

import (
	"encoding/json"
	"os"
	"testing"
)

// TASK-05: the deletion preview and the backup manifest, per ADR 0045 rules 9-10.
// Both are read-only: nothing here deletes a byte, and the plan says so.

func deleteTestStore(t *testing.T) (*segmentStore, []byte) {
	t.Helper()
	store, _ := newSegmentTestStore(t)
	return store, segmentTestKey(t)
}

func commitTestSegment(t *testing.T, store *segmentStore, key []byte, idempotency, artifact string, payloads ...string) {
	t.Helper()
	index, loaded, err := store.LoadIndex("proj", "run")
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	next := uint64(1)
	if loaded {
		next = index.NextEventSeq
	}
	events := make([]HistoryEvent, 0, len(payloads))
	for offset, payload := range payloads {
		events = append(events, HistoryEvent{
			Seq: next + uint64(offset), EventID: "evt-" + payload,
			ArtifactID: artifact, ContentVersion: 1, ShardCount: 1,
			Payload: []byte(payload),
		})
	}
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: idempotency, Events: events,
	}, ""); err != nil {
		t.Fatalf("commit %s: %v", idempotency, err)
	}
}

func TestDeletePlanMarksFullyCoveredSegmentsRemovable(t *testing.T) {
	store, key := deleteTestStore(t)
	commitTestSegment(t, store, key, "idem-1", "A", "one", "two")
	commitTestSegment(t, store, key, "idem-2", "A", "three")
	plan, err := store.PlanDelete(key, "proj", "run", []DeleteTarget{{ArtifactID: "A"}})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if plan.Executed {
		t.Fatalf("a preview must never claim it executed")
	}
	if len(plan.RemovableSegments) != 2 || len(plan.RetainedSegments) != 0 {
		t.Fatalf("fully covered: %+v", plan)
	}
	if plan.RemovableEvents != 3 || plan.RemovableCipherBytes == 0 {
		t.Fatalf("counts: %+v", plan)
	}
	// A preview must not delete anything: the history still reads back.
	events, _, err := store.ReadRun(key, "proj", "run")
	if err != nil || len(events) != 3 {
		t.Fatalf("a preview must not delete content: %d events, %v", len(events), err)
	}
}

func TestDeletePlanRetainsSegmentsItDoesNotFullyCover(t *testing.T) {
	store, key := deleteTestStore(t)
	commitTestSegment(t, store, key, "idem-1", "A", "one")
	commitTestSegment(t, store, key, "idem-2", "B", "two")
	plan, err := store.PlanDelete(key, "proj", "run", []DeleteTarget{{ArtifactID: "A"}})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plan.RemovableSegments) != 1 || len(plan.RetainedSegments) != 0 {
		t.Fatalf("one covered segment: %+v", plan)
	}
	// Targeting an event that shares a segment with an untargeted one keeps the
	// whole segment: a physical segment cannot be rewritten.
	events := []HistoryEvent{
		{EventID: "e1", ArtifactID: "A", ContentVersion: 1, ShardCount: 1, Payload: []byte("one")},
		{EventID: "e2", ArtifactID: "B", ContentVersion: 1, ShardCount: 1, Payload: []byte("two")},
	}
	// AllocateAppend assigns the sequences: this segment starts at 3 and shares
	// event e1 with an untargeted e2, which is exactly the case that must stay
	// retained.
	if _, err := store.AllocateAppend(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-3", Events: events,
	}, ""); err != nil {
		t.Fatalf("mixed segment: %v", err)
	}
	plan, err = store.PlanDelete(key, "proj", "run", []DeleteTarget{{EventID: "e1"}})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plan.RemovableSegments) != 0 || len(plan.RetainedSegments) != 1 {
		t.Fatalf("a partly covered segment must be retained: %+v", plan)
	}
}

func TestDeletePlanRefusesWithoutCommittedHistory(t *testing.T) {
	store, _ := deleteTestStore(t)
	if _, err := store.PlanDelete(segmentTestKey(t), "proj", "run", []DeleteTarget{{EventID: "evt-1"}}); err != ErrNotFound {
		t.Fatalf("no history is not an empty plan, got %v", err)
	}
}

func TestDeletePlanRefusesAnEmptyTargetSet(t *testing.T) {
	store, key := deleteTestStore(t)
	commitTestSegment(t, store, key, "idem-1", "A", "one")
	// An empty target set makes every segment "not matched", which reads as
	// "nothing to delete" -- indistinguishable from a real answer. Refuse it.
	if _, err := store.PlanDelete(key, "proj", "run", nil); err != SegmentInvalidIdentity {
		t.Fatalf("an empty target set: %v", err)
	}
}

func TestDeletePlanStopsOnTamperedBytes(t *testing.T) {
	store, key := deleteTestStore(t)
	commitTestSegment(t, store, key, "idem-1", "A", "one")
	index, _, err := store.LoadIndex("proj", "run")
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	dir, err := store.runDir("proj", "run")
	if err != nil {
		t.Fatalf("run dir: %v", err)
	}
	path := segmentFilePath(dir, index.Segments[0].SegmentID)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	body[len(body)-1] ^= 0xFF
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	// A plan built from changed bytes could name a range nobody asked for.
	if _, err := store.PlanDelete(key, "proj", "run", []DeleteTarget{{ArtifactID: "A"}}); err != SegmentEnvelopeCorrupt {
		t.Fatalf("a tampered segment must stop the preview, got %v", err)
	}
}

func TestBackupManifestListsOnlyCommittedSegments(t *testing.T) {
	store, key := deleteTestStore(t)
	commitTestSegment(t, store, key, "idem-1", "A", "one")
	commitTestSegment(t, store, key, "idem-2", "A", "two")
	manifest, err := store.BackupManifest("proj", "run")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if len(manifest.Entries) != 2 || manifest.IndexDigest == "" || manifest.IndexRevision != 2 {
		t.Fatalf("manifest: %+v", manifest)
	}
	for _, entry := range manifest.Entries {
		if len(entry.CipherDigest) != digestLen || len(entry.ContentDigest) != digestLen ||
			entry.CipherBytes == 0 || entry.AuthorizationVersion == 0 || entry.HistoryPolicyVersion == 0 {
			t.Fatalf("an entry must carry the identity a restore needs: %+v", entry)
		}
	}
	var total uint64
	for _, entry := range manifest.Entries {
		total += entry.CipherBytes
	}
	if total != manifest.TotalCipherBytes {
		t.Fatalf("entries and the total disagree: %d vs %d", total, manifest.TotalCipherBytes)
	}
}

func TestBackupManifestRefusesWithoutCommittedHistory(t *testing.T) {
	store, _ := deleteTestStore(t)
	if _, err := store.BackupManifest("proj", "run"); err != ErrNotFound {
		t.Fatalf("no history must not produce an empty manifest, got %v", err)
	}
}

func TestBackupManifestDriftIsDetected(t *testing.T) {
	store, key := deleteTestStore(t)
	commitTestSegment(t, store, key, "idem-1", "A", "one")
	manifest, err := store.BackupManifest("proj", "run")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if err := store.VerifyManifest(manifest); err != nil {
		t.Fatalf("a fresh manifest must verify: %v", err)
	}
	commitTestSegment(t, store, key, "idem-2", "A", "two")
	// The backup no longer describes this run: a restore from it would drop the
	// newer segment, so verification must say so rather than pass silently.
	if err := store.VerifyManifest(manifest); err != ErrManifestDrift {
		t.Fatalf("a stale manifest: %v", err)
	}
}

// A tombstoned segment must not enter a backup: its bytes are gone by design, so
// listing it would produce a manifest a restore cannot satisfy.
func TestBackupManifestSkipsTombstonedSegments(t *testing.T) {
	store, key := deleteTestStore(t)
	commitTestSegment(t, store, key, "idem-1", "A", "one")
	commitTestSegment(t, store, key, "idem-2", "A", "two")
	index, _, err := store.LoadIndex("proj", "run")
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	// Move the second segment to the tombstone list exactly as an executed delete
	// would, without touching any byte: this test is about the manifest's
	// classification, not about deletion.
	if len(index.Segments) != 2 {
		t.Fatalf("two committed segments expected: %+v", index)
	}
	// Mark it as a tombstone in place: ValidateIndex keeps one list and carries the
	// deleted flag on the record, so the coverage stays contiguous.
	index.Segments[1].Deleted = true
	index.EventCount = 1
	index.DeletedEventCount = 1
	index.TotalLogicalBytes = index.Segments[0].LogicalBytes
	index.TotalCipherBytes = index.Segments[0].CipherBytes
	index.DeletedCipherBytes = index.Segments[1].CipherBytes
	if err := ValidateIndex(index); err != nil {
		t.Fatalf("a tombstoned index must still validate: %v", err)
	}
	jsonBytes, err := jsonMarshalForTest(index)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	dir, err := store.runDir("proj", "run")
	if err != nil {
		t.Fatalf("run dir: %v", err)
	}
	if err := os.WriteFile(indexFilePath(dir), jsonBytes, 0o600); err != nil {
		t.Fatalf("write index: %v", err)
	}
	manifest, err := store.BackupManifest("proj", "run")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if len(manifest.Entries) != 1 {
		t.Fatalf("a tombstoned segment must not be in the manifest: %+v", manifest.Entries)
	}
}

// The digest check in PlanDelete and the AEAD check in OpenSegment are two
// defences over the same fact. Skipping the digest alone is therefore an
// EQUIVALENT mutant (AEAD still refuses), which the mutation table records
// rather than counting as rejected. This test pins the outcome a caller sees:
// a plan is never produced from bytes nobody verified.
func TestDeletePlanNeverPlansFromUnverifiedBytes(t *testing.T) {
	store, key := deleteTestStore(t)
	commitTestSegment(t, store, key, "idem-1", "A", "one")
	index, _, err := store.LoadIndex("proj", "run")
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	dir, err := store.runDir("proj", "run")
	if err != nil {
		t.Fatalf("run dir: %v", err)
	}
	path := segmentFilePath(dir, index.Segments[0].SegmentID)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	// Rewrite the first ciphertext byte AND fix up nothing: both defences see
	// a changed envelope.
	body[segmentHeaderLen] ^= 0xFF
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	plan, err := store.PlanDelete(key, "proj", "run", []DeleteTarget{{ArtifactID: "A"}})
	if err == nil {
		t.Fatalf("a plan must not be produced from unverified bytes: %+v", plan)
	}
}

func jsonMarshalForTest(index RunIndex) ([]byte, error) { return json.Marshal(index) }
