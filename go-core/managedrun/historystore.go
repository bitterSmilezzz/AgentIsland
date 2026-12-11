package managedrun

// TASK-05: the write path for a managed run's own history.
//
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_history_segments.rs
// (SegmentStore: append_locked / load_index / publish_index / write_intent /
// project_used_bytes / recover) under ADR 0045, which decides the transaction:
//
//	1. the aggregate index is the ONLY commit authority;
//	2. the write order is intent -> segment -> index -> clear intent;
//	3. the segment envelope (AIHS) and the content envelope (AIHM) are separate;
//	4. idempotency is settled against the committed ledger;
//	5. versions are fixed at the first write, a different value fails closed;
//	6. recovery trusts the index and is repeatable;
//	7. a corrupt index fails closed: original bytes kept, nothing guessed;
//	8. capacity counts committed cipher bytes per project and never evicts;
//	9. segment files are immutable once published.
//
// ADR 0045 also says the storage layer is verifiable WITHOUT a production
// executor. That is why this file exists while schedule.NoExecutor is still
// injected: the executor decision blocks "who runs managed work", not "can the
// history layer be proven". Nothing here starts a process, reads a keychain or
// opens a product write path -- the caller supplies the data key and the root.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	indexFileName   = "index.json"
	journalDirName  = "journal"
	segmentsDirName = "segments"
	quarantineDir   = "quarantine"
	runsDirName     = "runs"
	intentFormatVer = 1
	maxIndexBytes   = 8 << 20
)

// SegmentStoreError names each refusing state separately: the caller's next
// step differs per value, and "interrupted" must not be reported as "capacity".
type SegmentStoreError string

const (
	ErrInterrupted      SegmentStoreError = "interrupted"
	ErrCapacityExceeded SegmentStoreError = "capacity_exceeded"
	ErrIdempotency      SegmentStoreError = "idempotency_conflict"
	ErrAuthRevoked      SegmentStoreError = "authorization_revoked"
	ErrPolicyChanged    SegmentStoreError = "policy_changed"
	ErrSegmentCollision SegmentStoreError = "segment_collision"
	ErrIOFailed         SegmentStoreError = "managed_history_io_failed"
	// ErrNotFound means "no committed history yet". It is separate from a corrupt
	// index: no history is a normal early state, corruption is a finding.
	ErrNotFound SegmentStoreError = "managed_history_not_found"
	// ErrManifestDrift means the backup description no longer describes these bytes.
	ErrManifestDrift SegmentStoreError = "managed_history_manifest_drift"
	// ErrLockTimeout means another process held the run lock past the wait bound.
	// It is separate from an IO failure: the caller should retry later, not
	// conclude that the store is broken.
	ErrLockTimeout SegmentStoreError = "managed_history_lock_timeout"
)

func (e SegmentStoreError) Error() string {
	switch e {
	case ErrInterrupted:
		return "自有执行历史写入被中断，索引未提交这一次"
	case ErrCapacityExceeded:
		return "自有执行历史已超出项目容量，拒绝新写"
	case ErrIdempotency:
		return "自有执行历史幂等标识冲突，内容与已提交段不一致"
	case ErrAuthRevoked:
		return "自有执行历史授权版本已变化，拒绝写入"
	case ErrPolicyChanged:
		return "自有执行历史策略版本已变化，拒绝写入"
	case ErrSegmentCollision:
		return "自有执行历史段标识冲突，已有字节与预期不一致"
	case ErrNotFound:
		return "自有执行历史尚未提交任何内容"
	case ErrManifestDrift:
		return "自有执行历史备份清单与当前字节不一致"
	case ErrLockTimeout:
		return "自有执行历史被另一个进程占用，等待超时"
	}
	return "自有执行历史写入失败"
}

// Failpoint is a crash injected right after one side effect. Tests use it to
// prove that no interruption at any point can turn an uncommitted segment into
// readable history, or lose a confirmed write.
type Failpoint string

const (
	FailAfterIntent  Failpoint = "after_intent"
	FailAfterSegment Failpoint = "after_segment"
	FailAfterIndex   Failpoint = "after_index"
)

// Intent is the journal record written before the segment. It carries the whole
// identity plus the digests, so recovery can settle it from the index alone.
type Intent struct {
	FormatVersion        uint32 `json:"format_version"`
	ProjectID            string `json:"project_id"`
	RunID                string `json:"run_id"`
	SegmentID            string `json:"segment_id"`
	IdempotencyID        string `json:"idempotency_id"`
	FirstEventSeq        uint64 `json:"first_event_seq"`
	LastEventSeq         uint64 `json:"last_event_seq"`
	EventCount           uint32 `json:"event_count"`
	LogicalBytes         uint64 `json:"logical_bytes"`
	CipherBytes          uint64 `json:"cipher_bytes"`
	ContentDigest        string `json:"content_digest"`
	CipherDigest         string `json:"cipher_digest"`
	AuthorizationVersion uint64 `json:"authorization_version"`
	HistoryPolicyVersion uint64 `json:"history_policy_version"`
}

func (i Intent) identity() SegmentIdentity {
	return SegmentIdentity{
		ProjectID: i.ProjectID, RunID: i.RunID, SegmentID: i.SegmentID,
		FirstEventSeq: i.FirstEventSeq, LastEventSeq: i.LastEventSeq,
		AuthorizationVersion: i.AuthorizationVersion,
		HistoryPolicyVersion: i.HistoryPolicyVersion, IdempotencyID: i.IdempotencyID,
	}
}

func (i Intent) record() SegmentRecord {
	return SegmentRecord{
		SegmentID: i.SegmentID, IdempotencyID: i.IdempotencyID,
		FirstEventSeq: i.FirstEventSeq, LastEventSeq: i.LastEventSeq,
		EventCount: i.EventCount, LogicalBytes: i.LogicalBytes, CipherBytes: i.CipherBytes,
		ContentDigest: i.ContentDigest, CipherDigest: i.CipherDigest,
		AuthorizationVersion: i.AuthorizationVersion,
		HistoryPolicyVersion: i.HistoryPolicyVersion,
	}
}

// segmentStore holds one root directory of sealed history. It holds no key:
// every write takes one, so the key's lifetime belongs to the caller.
type segmentStore struct {
	root          string
	capacityBytes uint64
}

// NewSegmentStore makes the root and its runs directory. A root that cannot be
// created is a finding, not something to silently continue without.
func NewSegmentStore(root string, capacityBytes uint64) (*segmentStore, error) {
	if root == "" {
		return nil, SegmentInvalidIdentity
	}
	if err := os.MkdirAll(filepath.Join(root, runsDirName), 0o700); err != nil {
		return nil, ErrIOFailed
	}
	return &segmentStore{root: root, capacityBytes: capacityBytes}, nil
}

// Root reports where this store keeps its bytes.
func (s *segmentStore) Root() string { return s.root }

func (s *segmentStore) runDir(projectID, runID string) (string, error) {
	// Project and run ids reach the filesystem, so they must not carry a
	// separator or a dot-dot. That is a refusal, not a sanitising rewrite: a
	// rewritten id would let two different runs share one directory.
	for _, field := range []string{projectID, runID} {
		if field == "" || len(field) > segmentMaxIDBytes ||
			strings.ContainsAny(field, "./\\\\") || strings.Contains(field, "..") {
			return "", SegmentInvalidIdentity
		}
	}
	return filepath.Join(s.root, runsDirName, projectID, runID), nil
}

func (s *segmentStore) ensureRunDirs(dir string) error {
	for _, sub := range []string{"", journalDirName, segmentsDirName, quarantineDir} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return ErrIOFailed
		}
	}
	return nil
}

func indexFilePath(dir string) string { return filepath.Join(dir, indexFileName) }

func segmentFilePath(dir, id string) string {
	return filepath.Join(dir, segmentsDirName, id+".seg")
}

func journalFilePath(dir, id string) string {
	return filepath.Join(dir, journalDirName, id+".json")
}

// LoadIndex reads and self-checks the index. A missing index is "no run history
// yet" (false, nil). A corrupt one is a refusal, with the original bytes kept:
// recovery must not rebuild an index it cannot read.
func (s *segmentStore) LoadIndex(projectID, runID string) (RunIndex, bool, error) {
	dir, err := s.runDir(projectID, runID)
	if err != nil {
		return RunIndex{}, false, err
	}
	bytes, err := os.ReadFile(indexFilePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return RunIndex{}, false, nil
	}
	if err != nil {
		return RunIndex{}, false, ErrIOFailed
	}
	if len(bytes) > maxIndexBytes {
		return RunIndex{}, false, SegmentIndexCorrupt
	}
	var index RunIndex
	if err := json.Unmarshal(bytes, &index); err != nil {
		return RunIndex{}, false, SegmentIndexCorrupt
	}
	if index.ProjectID != projectID || index.RunID != runID {
		return RunIndex{}, false, SegmentIndexCorrupt
	}
	if err := ValidateIndex(index); err != nil {
		return RunIndex{}, false, err
	}
	return index, true, nil
}

// AppendRequest is one segment worth of events. The caller supplies the
// sequences, because ADR 0042 leaves sequence allocation to the layer that owns
// the run; AllocateAppend below is the allocator for callers that do not want to
// compute them.
type AppendRequest struct {
	ProjectID            string
	RunID                string
	AuthorizationVersion uint64
	HistoryPolicyVersion uint64
	IdempotencyID        string
	Events               []HistoryEvent
}

// AppendReceipt reports what was committed. IdempotentReplay means this call
// added nothing: the same idempotency id with the same content and range was
// already committed.
type AppendReceipt struct {
	SegmentID        string
	FirstEventSeq    uint64
	LastEventSeq     uint64
	EventCount       uint32
	CipherBytes      uint64
	TotalCipherBytes uint64
	IndexRevision    uint64
	IdempotentReplay bool
}

// Append commits one segment following ADR 0045's order. failpoint is empty in
// production; tests pass one value to prove each interruption is recoverable.
func (s *segmentStore) Append(key []byte, request AppendRequest, failpoint Failpoint) (AppendReceipt, error) {
	if len(request.Events) == 0 || len(request.Events) > maxEventsPerSegment {
		return AppendReceipt{}, SegmentInvalidIdentity
	}
	if request.IdempotencyID == "" || len(request.IdempotencyID) > segmentMaxIDBytes {
		return AppendReceipt{}, SegmentInvalidIdentity
	}
	if request.AuthorizationVersion == 0 || request.HistoryPolicyVersion == 0 {
		return AppendReceipt{}, SegmentInvalidIdentity
	}
	for index, event := range request.Events {
		if event.EventID == "" || len(event.EventID) > segmentMaxIDBytes ||
			event.ArtifactID == "" || len(event.ArtifactID) > segmentMaxIDBytes ||
			event.ContentVersion == 0 {
			return AppendReceipt{}, SegmentInvalidIdentity
		}
		if index > 0 && event.Seq != request.Events[index-1].Seq+1 {
			return AppendReceipt{}, SegmentSequence
		}
	}
	if request.Events[0].Seq == 0 {
		return AppendReceipt{}, SegmentSequence
	}

	dir, err := s.runDir(request.ProjectID, request.RunID)
	if err != nil {
		return AppendReceipt{}, err
	}
	if err := s.ensureRunDirs(dir); err != nil {
		return AppendReceipt{}, err
	}

	index, loaded, err := s.LoadIndex(request.ProjectID, request.RunID)
	if err != nil {
		return AppendReceipt{}, err
	}
	if loaded {
		if index.AuthorizationVersion != request.AuthorizationVersion {
			return AppendReceipt{}, ErrAuthRevoked
		}
		if index.HistoryPolicyVersion != request.HistoryPolicyVersion {
			return AppendReceipt{}, ErrPolicyChanged
		}
	} else {
		index = RunIndex{
			FormatVersion: IndexFormatVersion,
			ProjectID:     request.ProjectID, RunID: request.RunID,
			AuthorizationVersion: request.AuthorizationVersion,
			HistoryPolicyVersion: request.HistoryPolicyVersion, NextEventSeq: 1,
		}
	}

	frame, err := EncodeEvents(request.Events)
	if err != nil {
		return AppendReceipt{}, err
	}
	contentDigest := SegmentDigest(frame)

	// Idempotency settles against the committed ledger only. A journal intent is
	// not a commitment, so a replay after a crash rolls that write forward rather
	// than answering "done" for something the index never accepted.
	for _, record := range index.Segments {
		if record.IdempotencyID != request.IdempotencyID {
			continue
		}
		if record.ContentDigest != contentDigest ||
			record.FirstEventSeq != request.Events[0].Seq ||
			record.LastEventSeq != request.Events[len(request.Events)-1].Seq {
			return AppendReceipt{}, ErrIdempotency
		}
		return AppendReceipt{
			SegmentID: record.SegmentID, FirstEventSeq: record.FirstEventSeq,
			LastEventSeq: record.LastEventSeq, EventCount: record.EventCount,
			CipherBytes: record.CipherBytes, TotalCipherBytes: index.TotalCipherBytes,
			IndexRevision: index.Revision, IdempotentReplay: true,
		}, nil
	}

	firstSeq := request.Events[0].Seq
	lastSeq := request.Events[len(request.Events)-1].Seq
	if firstSeq != index.NextEventSeq {
		return AppendReceipt{}, SegmentSequence
	}

	segmentID, err := randomSegmentID()
	if err != nil {
		return AppendReceipt{}, err
	}
	identity := SegmentIdentity{
		ProjectID: request.ProjectID, RunID: request.RunID, SegmentID: segmentID,
		FirstEventSeq: firstSeq, LastEventSeq: lastSeq,
		AuthorizationVersion: index.AuthorizationVersion,
		HistoryPolicyVersion: index.HistoryPolicyVersion,
		IdempotencyID:        request.IdempotencyID,
	}
	envelope, err := SealSegment(key, identity, frame)
	if err != nil {
		return AppendReceipt{}, err
	}
	cipherDigest := SegmentDigest(envelope)
	cipherBytes := uint64(len(envelope))

	used, err := s.projectUsedBytes(request.ProjectID)
	if err != nil {
		return AppendReceipt{}, err
	}
	if s.capacityBytes != 0 && used+cipherBytes > s.capacityBytes {
		return AppendReceipt{}, ErrCapacityExceeded
	}

	intent := Intent{
		FormatVersion: intentFormatVer, ProjectID: request.ProjectID, RunID: request.RunID,
		SegmentID: segmentID, IdempotencyID: request.IdempotencyID,
		FirstEventSeq: firstSeq, LastEventSeq: lastSeq,
		EventCount: uint32(len(request.Events)), LogicalBytes: uint64(len(frame)),
		CipherBytes: cipherBytes, ContentDigest: contentDigest, CipherDigest: cipherDigest,
		AuthorizationVersion: index.AuthorizationVersion,
		HistoryPolicyVersion: index.HistoryPolicyVersion,
	}
	if err := s.writeIntent(dir, intent); err != nil {
		return AppendReceipt{}, err
	}
	if failpoint == FailAfterIntent {
		return AppendReceipt{}, ErrInterrupted
	}

	if err := s.publishSegment(dir, key, identity, envelope, cipherDigest, contentDigest); err != nil {
		return AppendReceipt{}, err
	}
	if failpoint == FailAfterSegment {
		return AppendReceipt{}, ErrInterrupted
	}

	next, err := s.commit(dir, index, intent)
	if err != nil {
		return AppendReceipt{}, err
	}
	if failpoint == FailAfterIndex {
		return AppendReceipt{}, ErrInterrupted
	}

	// Clearing the intent is the last step and its failure is not a write
	// failure: a leftover intent is settled on the next recovery without being
	// counted twice.
	_ = os.Remove(journalFilePath(dir, segmentID))
	return AppendReceipt{
		SegmentID: segmentID, FirstEventSeq: firstSeq, LastEventSeq: lastSeq,
		EventCount: uint32(len(request.Events)), CipherBytes: cipherBytes,
		TotalCipherBytes: next.TotalCipherBytes, IndexRevision: next.Revision,
	}, nil
}

// writeIntent stages the journal record and re-reads it before publishing.
// The re-read matters: the intent is the only evidence recovery has, so an
// intent that did not land as written would make the recovery decision wrong.
func (s *segmentStore) writeIntent(dir string, intent Intent) error {
	payload, err := json.Marshal(intent)
	if err != nil {
		return ErrIOFailed
	}
	if err := atomicReplace(journalFilePath(dir, intent.SegmentID), payload, func(staged []byte) error {
		var reread Intent
		if err := json.Unmarshal(staged, &reread); err != nil {
			return err
		}
		if reread.SegmentID != intent.SegmentID || reread.CipherDigest != intent.CipherDigest ||
			reread.ContentDigest != intent.ContentDigest || reread.FirstEventSeq != intent.FirstEventSeq ||
			reread.LastEventSeq != intent.LastEventSeq {
			return errors.New("intent re-read mismatch")
		}
		return nil
	}); err != nil {
		return ErrIOFailed
	}
	return nil
}

// publishSegment writes the immutable segment file. It verifies the staged
// bytes twice: the cipher digest must match the intent, and the bytes must
// unseal under the very identity they are about to be filed under. An existing
// file is byte-compared rather than overwritten, so a retry after a crash
// either agrees exactly or is a collision.
func (s *segmentStore) publishSegment(dir string, key []byte, identity SegmentIdentity, envelope []byte, cipherDigest, contentDigest string) error {
	target := segmentFilePath(dir, identity.SegmentID)
	err := atomicCreate(target, envelope, func(staged []byte) error {
		if SegmentDigest(staged) != cipherDigest {
			return errors.New("segment digest mismatch")
		}
		frame, err := OpenSegment(key, identity, staged)
		if err != nil {
			return errors.New("segment unsealable")
		}
		if SegmentDigest(frame) != contentDigest {
			return errors.New("segment content digest mismatch")
		}
		return nil
	})
	if err == nil {
		return nil
	}
	if !errors.Is(err, errSegmentExists) {
		return ErrIOFailed
	}
	// Immutable: an existing segment has to be byte-identical or this is an
	// identity collision, not a retry.
	existing, readErr := os.ReadFile(target)
	if readErr != nil {
		return ErrIOFailed
	}
	if SegmentDigest(existing) != cipherDigest {
		return ErrSegmentCollision
	}
	return nil
}

// AllocateAppend assigns the next sequence numbers inside the run, then commits.
// ADR 0042 lists "sequence allocation for concurrent appends to one run" as an
// implementation prerequisite, and the answer recorded there is: the storage
// layer allocates, the caller only supplies content and idempotency identity.
// Without that, two concurrent callers compute the same sequence and the later
// one is simply refused -- which is a failure, not a concurrency protocol.
//
// Allocation here is serialised by the process-level lock in historylock, so the
// index is re-read after the lock is taken; the sequence a caller receives is
// therefore contiguous with everything already committed.
func (s *segmentStore) AllocateAppend(key []byte, request AppendRequest, failpoint Failpoint) (AppendReceipt, error) {
	if len(request.Events) == 0 || len(request.Events) > maxEventsPerSegment {
		return AppendReceipt{}, SegmentInvalidIdentity
	}
	dir, err := s.runDir(request.ProjectID, request.RunID)
	if err != nil {
		return AppendReceipt{}, err
	}
	if err := s.ensureRunDirs(dir); err != nil {
		return AppendReceipt{}, err
	}
	unlock, err := lockRunDir(dir)
	if err != nil {
		return AppendReceipt{}, err
	}
	defer unlock()

	index, loaded, err := s.LoadIndex(request.ProjectID, request.RunID)
	if err != nil {
		return AppendReceipt{}, err
	}
	next := uint64(1)
	if loaded {
		next = index.NextEventSeq
	}
	events := make([]HistoryEvent, 0, len(request.Events))
	for offset, event := range request.Events {
		assigned := next + uint64(offset)
		if assigned < next {
			return AppendReceipt{}, SegmentSequence
		}
		event.Seq = assigned
		events = append(events, event)
	}
	request.Events = events
	return s.Append(key, request, failpoint)
}

// commit publishes the index with this segment appended. It re-reads the staged
// file and self-checks it, so a partially written index can never become the
// commit authority.
func (s *segmentStore) commit(dir string, index RunIndex, intent Intent) (RunIndex, error) {
	index.Revision++
	index.Segments = append(index.Segments, intent.record())
	index.NextEventSeq = intent.LastEventSeq + 1
	if index.NextEventSeq == 0 {
		return RunIndex{}, SegmentIndexCorrupt
	}
	if index.EventCount+uint64(intent.EventCount) > ^uint64(0) ||
		index.TotalLogicalBytes+intent.LogicalBytes > ^uint64(0) ||
		index.TotalCipherBytes+intent.CipherBytes > ^uint64(0) {
		return RunIndex{}, SegmentIndexCorrupt
	}
	index.EventCount += uint64(intent.EventCount)
	index.TotalLogicalBytes += intent.LogicalBytes
	index.TotalCipherBytes += intent.CipherBytes
	if err := ValidateIndex(index); err != nil {
		return RunIndex{}, err
	}
	payload, err := json.Marshal(index)
	if err != nil {
		return RunIndex{}, ErrIOFailed
	}
	if err := atomicReplace(indexFilePath(dir), payload, func(staged []byte) error {
		var reread RunIndex
		if err := json.Unmarshal(staged, &reread); err != nil {
			return err
		}
		if reread.Revision != index.Revision || reread.ProjectID != index.ProjectID ||
			reread.RunID != index.RunID || len(reread.Segments) != len(index.Segments) {
			return errors.New("index re-read mismatch")
		}
		return ValidateIndex(reread)
	}); err != nil {
		return RunIndex{}, ErrIOFailed
	}
	return index, nil
}

// ReadRun returns the content the INDEX says is committed. ADR 0045 rule 1 makes
// the index the only commit authority, so this must not look at the segments
// directory: a segment that exists but is not referenced is uncommitted bytes,
// and returning them would turn a crash into readable history.
func (s *segmentStore) ReadRun(key []byte, projectID, runID string) ([]HistoryEvent, uint64, error) {
	index, loaded, err := s.LoadIndex(projectID, runID)
	if err != nil {
		return nil, 0, err
	}
	if !loaded {
		return nil, 0, nil
	}
	dir, err := s.runDir(projectID, runID)
	if err != nil {
		return nil, 0, err
	}
	all := make([]HistoryEvent, 0, 64)
	for _, record := range index.Segments {
		if record.Deleted {
			continue
		}
		envelope, err := os.ReadFile(segmentFilePath(dir, record.SegmentID))
		if err != nil {
			return nil, index.Revision, ErrIOFailed
		}
		if SegmentDigest(envelope) != record.CipherDigest {
			return nil, index.Revision, SegmentEnvelopeCorrupt
		}
		identity := SegmentIdentity{
			ProjectID: index.ProjectID, RunID: index.RunID, SegmentID: record.SegmentID,
			FirstEventSeq: record.FirstEventSeq, LastEventSeq: record.LastEventSeq,
			AuthorizationVersion: record.AuthorizationVersion,
			HistoryPolicyVersion: record.HistoryPolicyVersion,
			IdempotencyID:        record.IdempotencyID,
		}
		frame, err := OpenSegment(key, identity, envelope)
		if err != nil {
			return nil, index.Revision, err
		}
		events, err := DecodeEvents(frame)
		if err != nil {
			return nil, index.Revision, err
		}
		all = append(all, events...)
	}
	return all, index.Revision, nil
}

// projectUsedBytes sums committed cipher bytes across this project's runs. It
// reads only indexes, so an uncommitted segment never counts against capacity --
// which is also what makes a crash loop unable to fill the disk by itself.
func (s *segmentStore) projectUsedBytes(projectID string) (uint64, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, runsDirName, projectID))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, ErrIOFailed
	}
	dirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, entry.Name())
		}
	}
	sort.Strings(dirs)
	var total uint64
	for _, name := range dirs {
		bytes, err := os.ReadFile(indexFilePath(filepath.Join(s.root, runsDirName, projectID, name)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, ErrIOFailed
		}
		var index RunIndex
		if err := json.Unmarshal(bytes, &index); err != nil {
			return 0, SegmentIndexCorrupt
		}
		if total+index.TotalCipherBytes < total {
			return 0, SegmentIndexCorrupt
		}
		total += index.TotalCipherBytes
	}
	return total, nil
}

// SegmentRecoveryReport says what a recovery pass did. Every list is a separate outcome
// because they call for different follow-ups: a removed stale intent is routine,
// a quarantined segment needs a human, and a problem means the index and the
// bytes disagree.
type SegmentRecoveryReport struct {
	StaleIntentsRemoved []string
	RolledForward       []string
	Quarantined         []QuarantineEntry
	Problems            []string
	CommittedSegments   int
	IndexRevision       uint64
}

// QuarantineEntry is one segment moved aside. The bytes are kept, never deleted:
// ADR 0045 requires a readable failure rather than losing content.
type QuarantineEntry struct {
	SegmentID string
	Bytes     uint64
	Reason    string
}

// Recover settles every journal intent against the index, then quarantines
// segments the index does not reference. It is repeatable: running it twice
// changes nothing the second time.
func (s *segmentStore) Recover(key []byte, projectID, runID string) (SegmentRecoveryReport, error) {
	report := SegmentRecoveryReport{}
	dir, err := s.runDir(projectID, runID)
	if err != nil {
		return report, err
	}
	if _, err := os.Stat(indexFilePath(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return report, ErrIOFailed
	}

	// A missing index is NOT "there is nothing to recover". ADR 0045 rule 6 says
	// an intent whose segment exists and authenticates with a contiguous range
	// must be rolled forward; that includes the very first write of a run, where
	// no index exists yet. Treating "no index" as "delete everything" would throw
	// away a write the crash only interrupted, which is exactly the loss the rule
	// exists to prevent.
	index, loaded, err := s.LoadIndex(projectID, runID)
	if err != nil {
		// Fail closed and do not touch the bytes: a corrupt index is a finding.
		return report, err
	}
	if !loaded {
		// Nothing committed yet: the first intent's range starts the run at 1, so
		// the continuity test below needs a zero index rather than a refusal. Its
		// versions come from the first intent that survives every check: an index
		// built from nothing must not invent an authorization version.
		index = RunIndex{
			FormatVersion: IndexFormatVersion, ProjectID: projectID, RunID: runID,
			NextEventSeq: 1,
		}
	}
	report.CommittedSegments = len(index.Segments) + len(index.Deleted)
	report.IndexRevision = index.Revision

	if entries, err := os.ReadDir(filepath.Join(dir, journalDirName)); err == nil {
		for _, entry := range entries {
			segmentID := strings.TrimSuffix(entry.Name(), ".json")
			if !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			path := filepath.Join(dir, journalDirName, entry.Name())
			bytes, err := os.ReadFile(path)
			if err != nil {
				report.Problems = append(report.Problems, "journal:"+segmentID+":unreadable")
				continue
			}
			var intent Intent
			if err := json.Unmarshal(bytes, &intent); err != nil {
				report.Problems = append(report.Problems, "journal:"+segmentID+":corrupt")
				continue
			}
			if _, committed := findById(index.Segments, intent.SegmentID); committed {
				// Committed: settlement means only clearing the leftover intent.
				_ = os.Remove(path)
				report.StaleIntentsRemoved = append(report.StaleIntentsRemoved, segmentID)
				continue
			}
			envelope, err := os.ReadFile(segmentFilePath(dir, intent.SegmentID))
			if errors.Is(err, os.ErrNotExist) {
				// The segment never landed: drop the intent, nothing to count.
				_ = os.Remove(path)
				report.StaleIntentsRemoved = append(report.StaleIntentsRemoved, segmentID)
				continue
			}
			if err != nil {
				report.Problems = append(report.Problems, "segment:"+intent.SegmentID+":unreadable")
				continue
			}
			if SegmentDigest(envelope) != intent.CipherDigest {
				if s.quarantineOrReport(dir, intent.SegmentID, uint64(len(envelope)), "cipher digest mismatch", &report) {
					_ = os.Remove(path)
				}
				continue
			}
			frame, err := OpenSegment(key, intent.identity(), envelope)
			if err != nil || SegmentDigest(frame) != intent.ContentDigest {
				if s.quarantineOrReport(dir, intent.SegmentID, uint64(len(envelope)), "segment unsealable or content digest mismatch", &report) {
					_ = os.Remove(path)
				}
				continue
			}
			if index.AuthorizationVersion == 0 {
				// First write of a run: the intent carries the versions the caller
				// asked for, and they are now fixed for the run.
				index.AuthorizationVersion = intent.AuthorizationVersion
				index.HistoryPolicyVersion = intent.HistoryPolicyVersion
			}
			if intent.AuthorizationVersion != index.AuthorizationVersion ||
				intent.HistoryPolicyVersion != index.HistoryPolicyVersion {
				if s.quarantineOrReport(dir, intent.SegmentID, uint64(len(envelope)), "authorization or policy version differs from the index", &report) {
					_ = os.Remove(path)
				}
				continue
			}
			if intent.FirstEventSeq != index.NextEventSeq {
				// Not contiguous: this is not the next write, so it cannot be
				// rolled forward without inventing a gap or a reordering.
				if s.quarantineOrReport(dir, intent.SegmentID, uint64(len(envelope)), "sequence does not continue the index", &report) {
					_ = os.Remove(path)
				}
				continue
			}
			if _, err := s.commit(dir, index, intent); err != nil {
				report.Problems = append(report.Problems, "rollforward:"+intent.SegmentID+":commit failed")
				continue
			}
			// commit returned the new index only as a value; reload so the next
			// iteration compares against what actually landed on disk.
			if reloaded, _, err := s.LoadIndex(projectID, runID); err == nil {
				index = reloaded
				report.IndexRevision = reloaded.Revision
			}
			_ = os.Remove(path)
			report.RolledForward = append(report.RolledForward, intent.SegmentID)
		}
	}

	// Segments the index does not reference are orphans: they were published but
	// never committed, or they belong to a deleted run. Quarantine, never delete.
	entries, err := os.ReadDir(filepath.Join(dir, segmentsDirName))
	if err == nil {
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".seg") {
				continue
			}
			segmentID := strings.TrimSuffix(entry.Name(), ".seg")
			if _, found := findById(index.Segments, segmentID); found {
				continue
			}
			if _, found := findById(index.Deleted, segmentID); found {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			s.quarantineOrReport(dir, segmentID, uint64(info.Size()), "segment not referenced by the index", &report)
		}
	}
	return report, nil
}

// quarantine moves the bytes aside and says whether the move happened. It returns
// an error rather than swallowing one: a caller that appends "quarantined" after a
// failed rename tells the operator the content is safe while it still sits in
// place, which is the opposite of what ADR 0045 asks for.
func (s *segmentStore) quarantine(dir, segmentID string, bytes uint64, reason string) (QuarantineEntry, error) {
	source := segmentFilePath(dir, segmentID)
	target := filepath.Join(dir, quarantineDir, segmentID+".seg")
	if err := os.Rename(source, target); err != nil {
		return QuarantineEntry{}, err
	}
	return QuarantineEntry{SegmentID: segmentID, Bytes: bytes, Reason: reason}, nil
}

// quarantineOrReport is the only place a recovery step declares a quarantine.
// It keeps the two outcomes apart on purpose: a real move becomes a Quarantine
// entry, a failed move becomes a Problem naming the segment. Collapsing them
// would make a stuck segment look handled. It reports whether the move happened,
// and the caller only drops the journal intent when it did: keeping the intent
// is what lets a later recovery try again.
func (s *segmentStore) quarantineOrReport(dir, segmentID string, bytes uint64, reason string, report *SegmentRecoveryReport) bool {
	if entry, err := s.quarantine(dir, segmentID, bytes, reason); err == nil {
		report.Quarantined = append(report.Quarantined, entry)
		return true
	}
	report.Problems = append(report.Problems, "quarantine:"+segmentID+":move failed")
	return false
}

func findById(records []SegmentRecord, segmentID string) (SegmentRecord, bool) {
	for _, record := range records {
		if record.SegmentID == segmentID {
			return record, true
		}
	}
	return SegmentRecord{}, false
}
