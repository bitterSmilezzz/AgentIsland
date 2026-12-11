package managedrun

// TASK-05: the deletion preview and the backup manifest.
//
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_history_segments.rs
// (backup_manifest / scan_delete / plan_delete) under ADR 0045 rules 9 and 10:
//
//   - segment files are immutable, so a target that only partly covers a segment
//     keeps that whole segment; rewriting existing ciphertext is not an option;
//   - the preview never touches a byte: deletion execution is a separate slice
//     that is NOT here, and Executed stays false so a caller cannot mistake the
//     plan for a receipt;
//   - the manifest lists committed segments only. An uncommitted or quarantined
//     segment is not history, so it must not enter a backup meant to restore
//     history;
//   - the index digest travels with the manifest so a restore can tell whether
//     the index it is about to trust is the one the backup described.

import "os"

// DeleteTarget names what the caller wants to remove. Two shapes rather than one
// string with a flag, because "delete this artifact" and "delete this event"
// cover different segment sets and the caller must say which it means.
type DeleteTarget struct {
	ArtifactID string
	EventID    string
}

// SegmentCoverage describes how one segment stands in relation to the targets.
type SegmentCoverage struct {
	SegmentID     string
	EventCount    uint32
	MatchedEvents uint32
	CipherBytes   uint64
}

// DeletePlan is the preview. Executed is always false: this slice does not
// perform deletion, and ADR 0045 rule 9 keeps the executing half out until exact
// deletion and backup restore have their own slices.
type DeletePlan struct {
	ProjectID            string
	RunID                string
	RemovableSegments    []SegmentCoverage
	RetainedSegments     []SegmentCoverage
	RemovableEvents      uint64
	RetainedEvents       uint64
	RemovableCipherBytes uint64
	IndexRevision        uint64
	Executed             bool
}

// BackupEntry is one committed segment as a manifest describes it: identity and
// digests only, never plaintext and never the bytes themselves.
type BackupEntry struct {
	SegmentID            string `json:"segment_id"`
	FirstEventSeq        uint64 `json:"first_event_seq"`
	LastEventSeq         uint64 `json:"last_event_seq"`
	AuthorizationVersion uint64 `json:"authorization_version"`
	HistoryPolicyVersion uint64 `json:"history_policy_version"`
	CipherBytes          uint64 `json:"cipher_bytes"`
	CipherDigest         string `json:"cipher_digest"`
	ContentDigest        string `json:"content_digest"`
}

// BackupManifest describes what a whole-run backup would contain. The package
// itself (password, key derivation, AEAD over the archive) belongs to a later
// slice: ADR 0045 rule 10 stops at the manifest.
type BackupManifest struct {
	ProjectID        string        `json:"project_id"`
	RunID            string        `json:"run_id"`
	IndexRevision    uint64        `json:"index_revision"`
	IndexDigest      string        `json:"index_digest"`
	Entries          []BackupEntry `json:"entries"`
	TotalCipherBytes uint64        `json:"total_cipher_bytes"`
}

// PlanDelete reads every committed segment under the run and classifies it as
// fully coverable by the targets (removable) or only partly covered (retained).
// A segment whose stored digest no longer matches its bytes aborts the whole
// preview: a plan computed from unverified bytes could remove a range the caller
// never named.
func (s *segmentStore) PlanDelete(key []byte, projectID, runID string, targets []DeleteTarget) (DeletePlan, error) {
	if len(targets) == 0 {
		return DeletePlan{}, SegmentInvalidIdentity
	}
	dir, err := s.runDir(projectID, runID)
	if err != nil {
		return DeletePlan{}, err
	}
	index, loaded, err := s.LoadIndex(projectID, runID)
	if err != nil {
		return DeletePlan{}, err
	}
	if !loaded {
		return DeletePlan{}, ErrNotFound
	}
	plan := DeletePlan{
		ProjectID: projectID, RunID: runID, IndexRevision: index.Revision, Executed: false,
	}
	for _, record := range index.Segments {
		if record.Deleted {
			continue
		}
		envelope, err := os.ReadFile(segmentFilePath(dir, record.SegmentID))
		if err != nil {
			return DeletePlan{}, ErrIOFailed
		}
		if SegmentDigest(envelope) != record.CipherDigest {
			// Stop entirely: a plan built from changed bytes may name the wrong range.
			return DeletePlan{}, SegmentEnvelopeCorrupt
		}
		identity := SegmentIdentity{
			ProjectID: projectID, RunID: runID, SegmentID: record.SegmentID,
			FirstEventSeq: record.FirstEventSeq, LastEventSeq: record.LastEventSeq,
			AuthorizationVersion: record.AuthorizationVersion,
			HistoryPolicyVersion: record.HistoryPolicyVersion,
			IdempotencyID:        record.IdempotencyID,
		}
		frame, err := OpenSegment(key, identity, envelope)
		if err != nil {
			return DeletePlan{}, err
		}
		decoded, err := DecodeEvents(frame)
		if err != nil {
			return DeletePlan{}, err
		}
		matched := matchTargets(decoded, targets)
		if matched == 0 {
			continue
		}
		coverage := SegmentCoverage{
			SegmentID: record.SegmentID, EventCount: record.EventCount,
			MatchedEvents: matched, CipherBytes: record.CipherBytes,
		}
		if matched == record.EventCount {
			plan.RemovableSegments = append(plan.RemovableSegments, coverage)
			plan.RemovableEvents += uint64(matched)
			plan.RemovableCipherBytes += record.CipherBytes
			continue
		}
		// A physical segment cannot be rewritten, so a partial match keeps the whole
		// segment. Reporting it as removable would delete content nobody targeted.
		plan.RetainedSegments = append(plan.RetainedSegments, coverage)
		plan.RetainedEvents += uint64(matched)
	}
	return plan, nil
}

func matchTargets(events []HistoryEvent, targets []DeleteTarget) uint32 {
	matched := uint32(0)
	for _, event := range events {
		for _, target := range targets {
			if target.ArtifactID != "" && event.ArtifactID == target.ArtifactID {
				matched++
				break
			}
			if target.EventID != "" && event.EventID == target.EventID {
				matched++
				break
			}
		}
	}
	return matched
}

// BackupManifest lists the committed segments of one run. It reads the index
// bytes to digest them, so a restore can compare against the exact index the
// manifest was made from rather than a re-serialisation of it.
func (s *segmentStore) BackupManifest(projectID, runID string) (BackupManifest, error) {
	dir, err := s.runDir(projectID, runID)
	if err != nil {
		return BackupManifest{}, err
	}
	index, loaded, err := s.LoadIndex(projectID, runID)
	if err != nil {
		return BackupManifest{}, err
	}
	if !loaded {
		return BackupManifest{}, ErrNotFound
	}
	indexBytes, err := os.ReadFile(indexFilePath(dir))
	if err != nil {
		return BackupManifest{}, ErrIOFailed
	}
	manifest := BackupManifest{
		ProjectID: projectID, RunID: runID, IndexRevision: index.Revision,
		IndexDigest: SegmentDigest(indexBytes), TotalCipherBytes: index.TotalCipherBytes,
	}
	for _, record := range index.Segments {
		if record.Deleted {
			continue
		}
		manifest.Entries = append(manifest.Entries, BackupEntry{
			SegmentID: record.SegmentID, FirstEventSeq: record.FirstEventSeq,
			LastEventSeq:         record.LastEventSeq,
			AuthorizationVersion: record.AuthorizationVersion,
			HistoryPolicyVersion: record.HistoryPolicyVersion,
			CipherBytes:          record.CipherBytes, CipherDigest: record.CipherDigest,
			ContentDigest: record.ContentDigest,
		})
	}
	return manifest, nil
}

// VerifyManifest re-reads the run and reports the first disagreement between the
// manifest and the bytes on disk. A restore is pointless if the backup and its
// description have drifted, and checking only at restore time would be too late.
func (s *segmentStore) VerifyManifest(manifest BackupManifest) error {
	current, err := s.BackupManifest(manifest.ProjectID, manifest.RunID)
	if err != nil {
		return err
	}
	if current.IndexDigest != manifest.IndexDigest ||
		current.IndexRevision != manifest.IndexRevision ||
		len(current.Entries) != len(manifest.Entries) {
		return ErrManifestDrift
	}
	for index, entry := range manifest.Entries {
		if current.Entries[index].SegmentID != entry.SegmentID ||
			current.Entries[index].CipherDigest != entry.CipherDigest ||
			current.Entries[index].ContentDigest != entry.ContentDigest {
			return ErrManifestDrift
		}
	}
	return nil
}
