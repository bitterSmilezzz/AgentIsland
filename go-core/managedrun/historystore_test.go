package managedrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TASK-05: the sealed-history write path, per ADR 0045. Every test here uses a
// temp root and a throwaway key; nothing reads the user's own app state.

func segmentTestKey(t *testing.T) []byte {
	t.Helper()
	key, err := GenerateHistoryKey()
	if err != nil {
		t.Fatalf("a fresh data key: %v", err)
	}
	return key
}

func segmentTestEvent(seq uint64, payload string) HistoryEvent {
	return HistoryEvent{
		Seq: seq, EventID: "evt-" + strings.Repeat("0", 1) + "-" + payload,
		ArtifactID: "art-1", ContentVersion: 1, ShardCount: 1, Payload: []byte(payload),
	}
}

func newSegmentTestStore(t *testing.T) (*segmentStore, string) {
	t.Helper()
	root := t.TempDir()
	store, err := NewSegmentStore(root, 0)
	if err != nil {
		t.Fatalf("a fresh store: %v", err)
	}
	return store, root
}

func TestSegmentAppendCommitsThroughTheIndexAndReadsBack(t *testing.T) {
	store, root := newSegmentTestStore(t)
	key := segmentTestKey(t)
	events := []HistoryEvent{segmentTestEvent(1, "first"), segmentTestEvent(2, "second")}
	receipt, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: events,
	}, "")
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	if receipt.FirstEventSeq != 1 || receipt.LastEventSeq != 2 || receipt.EventCount != 2 {
		t.Fatalf("receipt range: %+v", receipt)
	}
	index, loaded, err := store.LoadIndex("proj", "run")
	if err != nil || !loaded {
		t.Fatalf("index after one append: loaded=%v err=%v", loaded, err)
	}
	if index.NextEventSeq != 3 || index.Revision != 1 || index.EventCount != 2 {
		t.Fatalf("index counts: %+v", index)
	}
	// The segment must be readable under its own identity, and the journal intent
	// must be gone: clearing it is the last step of the commit.
	envelope, err := os.ReadFile(segmentFilePath(filepath.Join(root, runsDirName, "proj", "run"), index.Segments[0].SegmentID))
	if err != nil {
		t.Fatalf("segment file: %v", err)
	}
	identity := SegmentIdentity{
		ProjectID: "proj", RunID: "run", SegmentID: index.Segments[0].SegmentID,
		FirstEventSeq: 1, LastEventSeq: 2, AuthorizationVersion: 1,
		HistoryPolicyVersion: 1, IdempotencyID: "idem-1",
	}
	frame, err := OpenSegment(key, identity, envelope)
	if err != nil {
		t.Fatalf("open the committed segment: %v", err)
	}
	readBack, err := DecodeEvents(frame)
	if err != nil || len(readBack) != 2 || string(readBack[1].Payload) != "second" {
		t.Fatalf("decode: %+v %v", readBack, err)
	}
	if _, err := os.Stat(journalFilePath(filepath.Join(root, runsDirName, "proj", "run"), index.Segments[0].SegmentID)); !os.IsNotExist(err) {
		t.Fatalf("the intent must be cleared after commit, got %v", err)
	}
}

// The mutation table records one equivalent mutant on this rule: a replay that
// bumps the in-memory revision but never calls commit cannot be observed, because
// nothing is written. The rule is still pinned on the side that matters -- the
// committed index after a replay -- which the real mutant (a replay that DOES
// commit) turns red.
func TestSegmentReplayOfTheSameIdempotencyIdAddsNothing(t *testing.T) {
	store, _ := newSegmentTestStore(t)
	key := segmentTestKey(t)
	request := AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1",
		Events:        []HistoryEvent{segmentTestEvent(1, "first"), segmentTestEvent(2, "second")},
	}
	first, err := store.Append(key, request, "")
	if err != nil {
		t.Fatalf("first append: %v", err)
	}
	second, err := store.Append(key, request, "")
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !second.IdempotentReplay {
		t.Fatalf("a replay must say so: %+v", second)
	}
	if second.SegmentID != first.SegmentID || second.IndexRevision != first.IndexRevision {
		t.Fatalf("a replay must not add a segment or advance the revision: %+v vs %+v", second, first)
	}
	index, _, err := store.LoadIndex("proj", "run")
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if len(index.Segments) != 1 || index.NextEventSeq != 3 || index.TotalCipherBytes != first.CipherBytes {
		t.Fatalf("a replay must not double count: %+v", index)
	}
}

func TestSegmentReplayWithDifferentContentIsAConflict(t *testing.T) {
	store, _ := newSegmentTestStore(t)
	key := segmentTestKey(t)
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "first")},
	}, ""); err != nil {
		t.Fatalf("first append: %v", err)
	}
	// Same id, different payload: fail closed rather than overwrite.
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "other")},
	}, ""); err != ErrIdempotency {
		t.Fatalf("a different payload under the same id: %v", err)
	}
}

func TestSegmentSequenceMustContinueTheIndex(t *testing.T) {
	store, _ := newSegmentTestStore(t)
	key := segmentTestKey(t)
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "first")},
	}, ""); err != nil {
		t.Fatalf("first append: %v", err)
	}
	// A gap is refused: nothing may silently renumber it into place.
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-2", Events: []HistoryEvent{segmentTestEvent(3, "third")},
	}, ""); err != SegmentSequence {
		t.Fatalf("a gap: %v", err)
	}
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-2", Events: []HistoryEvent{segmentTestEvent(2, "second")},
	}, ""); err != nil {
		t.Fatalf("the contiguous write: %v", err)
	}
}

func TestSegmentVersionsAreFixedAtTheFirstWrite(t *testing.T) {
	store, _ := newSegmentTestStore(t)
	key := segmentTestKey(t)
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 4, HistoryPolicyVersion: 7,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "first")},
	}, ""); err != nil {
		t.Fatalf("first append: %v", err)
	}
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 5, HistoryPolicyVersion: 7,
		IdempotencyID: "idem-2", Events: []HistoryEvent{segmentTestEvent(2, "second")},
	}, ""); err != ErrAuthRevoked {
		t.Fatalf("an authorization change must fail closed: %v", err)
	}
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 4, HistoryPolicyVersion: 8,
		IdempotencyID: "idem-3", Events: []HistoryEvent{segmentTestEvent(2, "second")},
	}, ""); err != ErrPolicyChanged {
		t.Fatalf("a policy change must fail closed separately: %v", err)
	}
}

func TestSegmentCapacityRefusesInsteadOfEvicting(t *testing.T) {
	root := t.TempDir()
	store, err := NewSegmentStore(root, 600)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	key := segmentTestKey(t)
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, strings.Repeat("x", 200))},
	}, ""); err != nil {
		t.Fatalf("the first append: %v", err)
	}
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-2", Events: []HistoryEvent{segmentTestEvent(2, strings.Repeat("y", 400))},
	}, ""); err != ErrCapacityExceeded {
		t.Fatalf("past the capacity: %v", err)
	}
	// Nothing was evicted to make room: the committed segment is still there.
	index, _, err := store.LoadIndex("proj", "run")
	if err != nil || len(index.Segments) != 1 || index.NextEventSeq != 2 {
		t.Fatalf("the committed segment must survive a refusal: %+v %v", index, err)
	}
}

func TestSegmentEachCrashPointIsRecoverable(t *testing.T) {
	for _, failpoint := range []Failpoint{FailAfterIntent, FailAfterSegment, FailAfterIndex} {
		t.Run(string(failpoint), func(t *testing.T) {
			store, _ := newSegmentTestStore(t)
			key := segmentTestKey(t)
			request := AppendRequest{
				ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
				IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "first")},
			}
			if _, err := store.Append(key, request, failpoint); err != ErrInterrupted {
				t.Fatalf("the injected crash must report interruption, got %v", err)
			}
			// Before recovery: an uncommitted segment must never be readable history.
			index, loaded, err := store.LoadIndex("proj", "run")
			if failpoint == FailAfterIndex {
				if err != nil || !loaded || len(index.Segments) != 1 {
					t.Fatalf("after the index step the write IS committed: loaded=%v %+v %v", loaded, index, err)
				}
			} else {
				if failpoint == FailAfterSegment {
					if err != nil {
						t.Fatalf("corrupt index after a segment: %v", err)
					}
					if loaded && len(index.Segments) != 0 {
						t.Fatalf("a segment with no index entry must not be committed history: %+v", index)
					}
				}
			}
			report, err := store.Recover(key, "proj", "run")
			if err != nil {
				t.Fatalf("recovery must not fail on its own crash: %v", err)
			}
			switch failpoint {
			case FailAfterIntent:
				// The segment never landed, so recovery only clears the intent.
				if len(report.StaleIntentsRemoved) != 1 || len(report.RolledForward) != 0 {
					t.Fatalf("after-intent recovery: %+v", report)
				}
			case FailAfterSegment, FailAfterIndex:
				// The segment landed and the index may or may not have: either way the
				// write ends up committed exactly once, never twice.
				index, loaded, err := store.LoadIndex("proj", "run")
				if err != nil || !loaded || len(index.Segments) != 1 || index.NextEventSeq != 2 {
					t.Fatalf("after recovery the write must be committed once: loaded=%v %+v %v", loaded, index, err)
				}
				if index.EventCount != 1 || index.TotalCipherBytes != index.Segments[0].CipherBytes {
					t.Fatalf("no double counting after recovery: %+v", index)
				}
			}
			// Recovery is repeatable: a second pass changes nothing.
			second, err := store.Recover(key, "proj", "run")
			if err != nil {
				t.Fatalf("second recovery: %v", err)
			}
			if len(second.RolledForward) != 0 || len(second.StaleIntentsRemoved) != 0 {
				t.Fatalf("recovery is not repeatable: %+v", second)
			}
		})
	}
}

func TestSegmentTamperedSegmentIsQuarantinedNotDeleted(t *testing.T) {
	store, root := newSegmentTestStore(t)
	key := segmentTestKey(t)
	request := AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "first")},
	}
	if _, err := store.Append(key, request, FailAfterSegment); err != ErrInterrupted {
		t.Fatalf("the injected crash: %v", err)
	}
	dir := filepath.Join(root, runsDirName, "proj", "run")
	// Flip one ciphertext byte: the AEAD must refuse it, and recovery must move
	// the bytes aside rather than delete them.
	entries, err := os.ReadDir(filepath.Join(dir, segmentsDirName))
	if err != nil || len(entries) != 1 {
		t.Fatalf("one uncommitted segment: %v %v", entries, err)
	}
	path := filepath.Join(dir, segmentsDirName, entries[0].Name())
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	body[len(body)-1] ^= 0xFF
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	report, err := store.Recover(key, "proj", "run")
	if err != nil {
		t.Fatalf("recovery: %v", err)
	}
	if len(report.Quarantined) != 1 || len(report.RolledForward) != 0 {
		t.Fatalf("a tampered segment must be quarantined, never rolled forward: %+v", report)
	}
	if _, err := os.Stat(filepath.Join(dir, quarantineDir, entries[0].Name())); err != nil {
		t.Fatalf("the quarantined bytes must be kept: %v", err)
	}
}

func TestSegmentCorruptIndexFailsClosedAndKeepsBytes(t *testing.T) {
	store, root := newSegmentTestStore(t)
	key := segmentTestKey(t)
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "first")},
	}, ""); err != nil {
		t.Fatalf("append: %v", err)
	}
	dir := filepath.Join(root, runsDirName, "proj", "run")
	path := indexFilePath(dir)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	var index RunIndex
	if err := json.Unmarshal(original, &index); err != nil {
		t.Fatalf("parse: %v", err)
	}
	// Drift one field the self-check reads: a torn write looks like this.
	index.NextEventSeq = 99
	drifted, err := json.Marshal(index)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, drifted, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, _, err := store.LoadIndex("proj", "run"); err != SegmentIndexCorrupt {
		t.Fatalf("a drifted index must fail closed, got %v", err)
	}
	if _, err := store.Recover(key, "proj", "run"); err != SegmentIndexCorrupt {
		t.Fatalf("recovery must refuse to rebuild an index it cannot read, got %v", err)
	}
	// The original bytes are still there: nothing was rebuilt or rewritten.
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the index bytes must be kept: %v", err)
	}
	if string(kept) != string(drifted) {
		t.Fatalf("recovery must not rewrite a corrupt index")
	}
}

func TestSegmentAllocateAssignsContiguousSequences(t *testing.T) {
	store, _ := newSegmentTestStore(t)
	key := segmentTestKey(t)
	first, err := store.AllocateAppend(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1",
		Events:        []HistoryEvent{{EventID: "e1", ArtifactID: "a1", ContentVersion: 1, ShardCount: 1, Payload: []byte("one")}},
	}, "")
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	if first.FirstEventSeq != 1 || first.LastEventSeq != 1 {
		t.Fatalf("the first allocation starts at 1: %+v", first)
	}
	second, err := store.AllocateAppend(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-2",
		Events:        []HistoryEvent{{EventID: "e2", ArtifactID: "a1", ContentVersion: 1, ShardCount: 1, Payload: []byte("two")}, {EventID: "e3", ArtifactID: "a1", ContentVersion: 1, ShardCount: 1, Payload: []byte("three")}},
	}, "")
	if err != nil {
		t.Fatalf("second allocate: %v", err)
	}
	if second.FirstEventSeq != 2 || second.LastEventSeq != 3 {
		t.Fatalf("the second allocation must continue the index: %+v", second)
	}
}

func TestSegmentEnvelopeCannotBeOpenedAsContent(t *testing.T) {
	key := segmentTestKey(t)
	identity := SegmentIdentity{
		ProjectID: "proj", RunID: "run", SegmentID: strings.Repeat("a", maxSegmentIDLen),
		FirstEventSeq: 1, LastEventSeq: 1, AuthorizationVersion: 1,
		HistoryPolicyVersion: 1, IdempotencyID: "idem-1",
	}
	frame, err := EncodeEvents([]HistoryEvent{segmentTestEvent(1, "first")})
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	envelope, err := SealSegment(key, identity, frame)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	// A segment is AIHS; the content opener expects AIHM and must refuse before
	// doing any AEAD work. Two envelopes that could open each other would make
	// "which layer is this" answerable only by guessing.
	if _, err := OpenHistory(key, ContentIdentity{ProjectID: "proj", RunID: "run", ArtifactID: "art-1", ContentVersion: 1}, envelope); err != CryptoNotEnvelope {
		t.Fatalf("a segment must not open as content, got %v", err)
	}
	content, err := SealHistory(key, ContentIdentity{ProjectID: "proj", RunID: "run", ArtifactID: "art-1", ContentVersion: 1}, []byte("body"))
	if err != nil {
		t.Fatalf("content seal: %v", err)
	}
	if _, err := OpenSegment(key, identity, content); err != SegmentEnvelopeCorrupt {
		t.Fatalf("content must not open as a segment, got %v", err)
	}
}

func TestSegmentIdentitySwapsFailAuthentication(t *testing.T) {
	key := segmentTestKey(t)
	base := SegmentIdentity{
		ProjectID: "proj", RunID: "run", SegmentID: strings.Repeat("a", maxSegmentIDLen),
		FirstEventSeq: 1, LastEventSeq: 2, AuthorizationVersion: 3,
		HistoryPolicyVersion: 5, IdempotencyID: "idem-1",
	}
	frame, err := EncodeEvents([]HistoryEvent{segmentTestEvent(1, "first"), segmentTestEvent(2, "second")})
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	envelope, err := SealSegment(key, base, frame)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if _, err := OpenSegment(key, base, envelope); err != nil {
		t.Fatalf("the same identity must open: %v", err)
	}
	for name, swap := range map[string]func(i *SegmentIdentity){
		"project":        func(i *SegmentIdentity) { i.ProjectID = "other" },
		"run":            func(i *SegmentIdentity) { i.RunID = "other" },
		"segment":        func(i *SegmentIdentity) { i.SegmentID = strings.Repeat("b", maxSegmentIDLen) },
		"idempotency":    func(i *SegmentIdentity) { i.IdempotencyID = "idem-2" },
		"first sequence": func(i *SegmentIdentity) { i.FirstEventSeq = 2; i.LastEventSeq = 3 },
		"last sequence":  func(i *SegmentIdentity) { i.LastEventSeq = 3 },
		"authorization":  func(i *SegmentIdentity) { i.AuthorizationVersion = 4 },
		"history policy": func(i *SegmentIdentity) { i.HistoryPolicyVersion = 6 },
	} {
		changed := base
		swap(&changed)
		if _, err := OpenSegment(key, changed, envelope); err != SegmentEnvelopeCorrupt {
			t.Fatalf("a swapped %s must fail authentication, got %v", name, err)
		}
	}
}

func TestSegmentIdentityRefusesZeroAndOversizedFields(t *testing.T) {
	good := SegmentIdentity{
		ProjectID: "proj", RunID: "run", SegmentID: strings.Repeat("a", maxSegmentIDLen),
		FirstEventSeq: 1, LastEventSeq: 1, AuthorizationVersion: 1,
		HistoryPolicyVersion: 1, IdempotencyID: "idem-1",
	}
	if !good.Valid() {
		t.Fatalf("a well-formed identity must be valid")
	}
	for name, mutate := range map[string]func(i *SegmentIdentity){
		"empty project":     func(i *SegmentIdentity) { i.ProjectID = "" },
		"empty run":         func(i *SegmentIdentity) { i.RunID = "" },
		"empty segment":     func(i *SegmentIdentity) { i.SegmentID = "" },
		"empty idempotency": func(i *SegmentIdentity) { i.IdempotencyID = "" },
		"zero first":        func(i *SegmentIdentity) { i.FirstEventSeq = 0 },
		"reversed range":    func(i *SegmentIdentity) { i.FirstEventSeq = 5; i.LastEventSeq = 4 },
		"zero auth":         func(i *SegmentIdentity) { i.AuthorizationVersion = 0 },
		"zero policy":       func(i *SegmentIdentity) { i.HistoryPolicyVersion = 0 },
		"oversized id":      func(i *SegmentIdentity) { i.IdempotencyID = strings.Repeat("x", segmentMaxIDBytes+1) },
	} {
		changed := good
		mutate(&changed)
		if changed.Valid() {
			t.Fatalf("%s must be refused", name)
		}
		key := segmentTestKey(t)
		if _, err := SealSegment(key, changed, []byte("frame")); err != SegmentInvalidIdentity {
			t.Fatalf("sealing under %s must be refused, got %v", name, err)
		}
	}
}

func TestSegmentFrameDecodeRefusesAHoleInsideOneFrame(t *testing.T) {
	frame, err := EncodeEvents([]HistoryEvent{segmentTestEvent(1, "a"), segmentTestEvent(2, "b")})
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	// Rewrite the second event's sequence so the frame covers 1 then 5: it is a
	// structurally valid frame with a hole inside it, and accepting it would make
	// the index self-check describe a continuity the segment does not have.
	needle := []byte{0, 0, 0, 0, 0, 0, 0, 2}
	start := strings.Index(string(frame), string(needle))
	if start < 0 {
		t.Fatalf("the second sequence is not where the encoder put it")
	}
	frame[start+7] = 5
	if _, err := DecodeEvents(frame); err != SegmentEnvelopeCorrupt {
		t.Fatalf("a hole inside a frame must be refused, got %v", err)
	}
}

func TestSegmentReadRunReturnsOnlyCommittedContent(t *testing.T) {
	store, root := newSegmentTestStore(t)
	key := segmentTestKey(t)
	request := AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "first")},
	}
	// Crash after the segment: the bytes are on disk, the index does not know them.
	if _, err := store.Append(key, request, FailAfterSegment); err != ErrInterrupted {
		t.Fatalf("the injected crash: %v", err)
	}
	dir := filepath.Join(root, runsDirName, "proj", "run")
	entries, err := os.ReadDir(filepath.Join(dir, segmentsDirName))
	if err != nil || len(entries) != 1 {
		t.Fatalf("an uncommitted segment should exist: %v %v", entries, err)
	}
	// The reader must answer "nothing committed", not return the orphan bytes.
	events, revision, err := store.ReadRun(key, "proj", "run")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("an uncommitted segment must not be readable history, got %d events", len(events))
	}
	if revision != 0 {
		t.Fatalf("an uncommitted write must not advance the revision, got %d", revision)
	}
	// After recovery it is committed, and then it reads back.
	if _, err := store.Recover(key, "proj", "run"); err != nil {
		t.Fatalf("recovery: %v", err)
	}
	events, revision, err = store.ReadRun(key, "proj", "run")
	if err != nil || len(events) != 1 || revision != 1 || string(events[0].Payload) != "first" {
		t.Fatalf("after recovery: %d events, revision %d, %v", len(events), revision, err)
	}
}

// The two-step defence is deliberate: the index's cipher digest catches a changed
// file before AEAD runs, and AEAD catches it again. Skipping the digest step alone
// is therefore NOT observable (AEAD still refuses), which is why the mutation
// table records it as an equivalent mutant rather than as a rejected one. What is
// observable, and what this test pins, is the outcome: a tampered committed
// segment never returns content.
func TestSegmentReadRunRefusesTamperedCommittedBytes(t *testing.T) {
	store, root := newSegmentTestStore(t)
	key := segmentTestKey(t)
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "first")},
	}, ""); err != nil {
		t.Fatalf("append: %v", err)
	}
	index, _, err := store.LoadIndex("proj", "run")
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	path := segmentFilePath(filepath.Join(root, runsDirName, "proj", "run"), index.Segments[0].SegmentID)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	body[len(body)-1] ^= 0xFF
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	// A committed segment whose bytes changed must fail closed: returning the
	// ciphertext as content, or an empty list, would both hide the tampering.
	if _, _, err := store.ReadRun(key, "proj", "run"); err != SegmentEnvelopeCorrupt {
		t.Fatalf("a tampered committed segment must fail closed, got %v", err)
	}
}

func TestSegmentReadRunReportsAdvancingRevision(t *testing.T) {
	store, _ := newSegmentTestStore(t)
	key := segmentTestKey(t)
	first, err := store.AllocateAppend(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1",
		Events:        []HistoryEvent{{EventID: "e1", ArtifactID: "a1", ContentVersion: 1, ShardCount: 1, Payload: []byte("one")}},
	}, "")
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	if first.IndexRevision != 1 {
		t.Fatalf("the first commit is revision 1: %+v", first)
	}
	second, err := store.AllocateAppend(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-2",
		Events:        []HistoryEvent{{EventID: "e2", ArtifactID: "a1", ContentVersion: 1, ShardCount: 1, Payload: []byte("two")}},
	}, "")
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if second.IndexRevision != 2 {
		t.Fatalf("the second commit is revision 2: %+v", second)
	}
	events, revision, err := store.ReadRun(key, "proj", "run")
	if err != nil || len(events) != 2 || revision != 2 {
		t.Fatalf("read: %d events at revision %d, %v", len(events), revision, err)
	}
}

// Recover reports what it actually did. If the quarantine move fails (a read-only
// directory, a missing quarantine dir, a permission change), the entry must not
// be reported as quarantined: ADR 0045 requires "a readable failure rather than
// losing content", and "we moved it" when we did not is the opposite of that.
// This test removes the quarantine directory after the write, which is the
// simplest reproducible way to make the move fail without touching permissions.
func TestRecoverDoesNotClaimAQuarantineItCouldNotPerform(t *testing.T) {
	store, root := newSegmentTestStore(t)
	key := segmentTestKey(t)
	if _, err := store.Append(key, AppendRequest{
		ProjectID: "proj", RunID: "run", AuthorizationVersion: 1, HistoryPolicyVersion: 1,
		IdempotencyID: "idem-1", Events: []HistoryEvent{segmentTestEvent(1, "first")},
	}, FailAfterSegment); err != ErrInterrupted {
		t.Fatalf("the injected crash: %v", err)
	}
	dir := filepath.Join(root, runsDirName, "proj", "run")
	entries, err := os.ReadDir(filepath.Join(dir, segmentsDirName))
	if err != nil || len(entries) != 1 {
		t.Fatalf("one uncommitted segment: %v %v", entries, err)
	}
	// First make the segment genuinely unreadable: flip one ciphertext byte so the
	// digest and AEAD both refuse it. Without this the segment authenticates and
	// recovery would roll it forward, which is a different outcome.
	path := filepath.Join(dir, segmentsDirName, entries[0].Name())
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read segment: %v", err)
	}
	body[len(body)-1] ^= 0xFF
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	// Then make the move impossible: replace the quarantine directory with a
	// regular file, so a rename into it fails while the segment still exists.
	if err := os.RemoveAll(filepath.Join(dir, quarantineDir)); err != nil {
		t.Fatalf("remove quarantine dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, quarantineDir), []byte("not a dir"), 0o600); err != nil {
		t.Fatalf("block the quarantine path: %v", err)
	}
	report, err := store.Recover(key, "proj", "run")
	if err != nil {
		t.Fatalf("recovery: %v", err)
	}
	// The bytes are still where they were, so the report must say "problem",
	// not "quarantined".
	if len(report.Quarantined) != 0 {
		t.Fatalf("recovery claimed a quarantine it did not perform: %+v", report.Quarantined)
	}
	if len(report.Problems) == 0 {
		t.Fatalf("a failed quarantine must be reported as a problem, got %+v", report)
	}
	if _, err := os.Stat(filepath.Join(dir, segmentsDirName, entries[0].Name())); err != nil {
		t.Fatalf("the bytes must still be in place: %v", err)
	}
}
