package managedrun

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
)

// TASK-05: the sealed history of a managed run. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_history_segments.rs
// (plan_shards / split_event / validate_shards / RunIndex::validate), and — as
// the archive says of its own storage layer — judgement only: no product write
// path, no process, no key material. The archive's own header forbids treating
// this as a writable path until the runner exists, and so does this file:
// nothing here opens a file.

const (
	// MaxShardBytes bounds one shard. Past it an event is split, so one huge
	// event cannot drag the index and the reader down with it.
	MaxShardBytes = 1 << 20
	// MaxShardsPerEvent bounds `shards * shard size`, which would otherwise be a
	// product big enough to exhaust memory.
	MaxShardsPerEvent = 64
)

// SegmentRefusal is the fixed refusal code. Each value names a state that must
// fail closed: the caller's next step differs per value.
type SegmentRefusal string

const (
	SegmentInvalidIdentity SegmentRefusal = "invalid_identity"
	SegmentShardLimit      SegmentRefusal = "shard_limit_exceeded"
	SegmentSequence        SegmentRefusal = "sequence_conflict"
	SegmentIndexCorrupt    SegmentRefusal = "index_corrupt"
	SegmentEnvelopeCorrupt SegmentRefusal = "envelope_corrupt"
)

func (r SegmentRefusal) Error() string { return string(r) }

// ShardPlan is how one logical event is cut. A plan with ShardCount 1 means the
// payload was within one shard and was not split.
type ShardPlan struct {
	ShardCount uint32
	ShardBytes int
}

// PlanShards is deliberately simple and deterministic: fixed-size pieces, the
// last one possibly shorter. Content-aware splitting (by line or JSON boundary)
// was rejected because it makes "the same payload cuts into the same shards"
// depend on the payload's structure, which is harder to replay against.
func PlanShards(payloadLen int) (ShardPlan, error) {
	if payloadLen <= 0 {
		return ShardPlan{}, SegmentInvalidIdentity
	}
	if payloadLen > MaxShardBytes*MaxShardsPerEvent {
		return ShardPlan{}, SegmentShardLimit
	}
	count := 1 + (payloadLen-1)/MaxShardBytes
	return ShardPlan{ShardCount: uint32(count), ShardBytes: min(payloadLen, MaxShardBytes)}, nil
}

// HistoryEvent is one logical execution event. Seq is monotonic inside a run;
// EventID is stable so a replay can recognise the same event.
type HistoryEvent struct {
	Seq            uint64
	EventID        string
	ArtifactID     string
	ContentVersion uint64
	ShardIndex     uint32
	ShardCount     uint32
	Payload        []byte
}

// SplitEvent cuts a possibly oversized event. The shards are independent events:
// they share EventID and ArtifactID and are placed by ShardIndex/ShardCount, and
// each takes its own sequence slot (ADR 0042: sequence is contiguous inside a run).
func SplitEvent(event HistoryEvent, firstSeq uint64) ([]HistoryEvent, error) {
	plan, err := PlanShards(len(event.Payload))
	if err != nil {
		return nil, err
	}
	if plan.ShardCount == 1 {
		// Within the limit: keep it as one event but normalise the shard marks.
		one := event
		one.ShardIndex, one.ShardCount, one.Seq = 0, 1, firstSeq
		return []HistoryEvent{one}, nil
	}
	shards := make([]HistoryEvent, 0, plan.ShardCount)
	for index := uint32(0); index < plan.ShardCount; index++ {
		start := int(index) * plan.ShardBytes
		end := start + plan.ShardBytes
		if end > len(event.Payload) {
			end = len(event.Payload)
		}
		seq := firstSeq + uint64(index)
		if seq < firstSeq {
			return nil, SegmentSequence
		}
		shards = append(shards, HistoryEvent{
			Seq: seq, EventID: event.EventID, ArtifactID: event.ArtifactID,
			ContentVersion: event.ContentVersion, ShardIndex: index,
			ShardCount: plan.ShardCount, Payload: event.Payload[start:end],
		})
	}
	return shards, nil
}

// ValidateShards requires every shard set inside a segment to be complete.
// A missing shard is the most dangerous state: the body is truncated and nothing
// looks wrong. So each (EventID, ShardCount) group must cover 0..count exactly,
// the group's shards must be adjacent, and their ArtifactID and ContentVersion
// must agree. Any failure is EnvelopeCorrupt: better an unreadable segment than
// one that looks whole and is half missing.
func ValidateShards(events []HistoryEvent) error {
	index := 0
	for index < len(events) {
		head := events[index]
		count := head.ShardCount
		if count == 0 || count > MaxShardsPerEvent {
			return SegmentEnvelopeCorrupt
		}
		expected := uint32(0)
		groupEnd := index
		for groupEnd < len(events) {
			event := events[groupEnd]
			if event.EventID != head.EventID {
				break
			}
			if expected >= count || event.ShardCount != count || event.ShardIndex != expected {
				return SegmentEnvelopeCorrupt
			}
			if event.ArtifactID != head.ArtifactID || event.ContentVersion != head.ContentVersion {
				return SegmentEnvelopeCorrupt
			}
			expected++
			groupEnd++
		}
		if expected != count {
			return SegmentEnvelopeCorrupt
		}
		index = groupEnd
	}
	return nil
}

// SegmentRecord is one published segment as the index remembers it.
type SegmentRecord struct {
	SegmentID string
	// IdempotencyID is the caller's stable write identity. ADR 0045 settles a
	// replay "same id, same content, same range" against this field, so it has
	// to live in the record; the archive keeps it in the journal only, which is
	// why its replay check compares content digests instead.
	IdempotencyID        string
	FirstEventSeq        uint64
	LastEventSeq         uint64
	EventCount           uint32
	LogicalBytes         uint64
	CipherBytes          uint64
	ContentDigest        string
	CipherDigest         string
	AuthorizationVersion uint64
	HistoryPolicyVersion uint64
	Deleted              bool
}

// RunIndex is the commit authority for one run's sealed history.
type RunIndex struct {
	FormatVersion uint32
	// Revision advances on every committed append. It is the value a caller
	// compares against to tell "someone else appended" from "nothing changed".
	Revision             uint64
	ProjectID            string
	RunID                string
	NextEventSeq         uint64
	AuthorizationVersion uint64
	HistoryPolicyVersion uint64
	EventCount           uint64
	DeletedEventCount    uint64
	TotalLogicalBytes    uint64
	TotalCipherBytes     uint64
	DeletedCipherBytes   uint64
	Segments             []SegmentRecord
	// Deleted holds tombstones. ADR 0045 keeps them so "this range was deleted"
	// stays provable after the segment file is gone.
	Deleted []SegmentRecord
}

const (
	IndexFormatVersion = 1
	maxSegmentIDLen    = 32
	digestLen          = 64
)

// ValidateIndex requires that live and tombstoned segments together cover
// 1..NextEventSeq contiguously. A gap is therefore only ever explained by a
// tombstone (this really was deleted) or by corruption — deleting a segment in
// the middle never turns the index into a sparse table that looks like loss.
func ValidateIndex(index RunIndex) error {
	if index.FormatVersion != IndexFormatVersion ||
		index.ProjectID == "" || index.RunID == "" ||
		index.AuthorizationVersion == 0 || index.HistoryPolicyVersion == 0 ||
		index.NextEventSeq == 0 {
		return SegmentIndexCorrupt
	}
	for _, record := range index.Segments {
		if err := validateRecord(record); err != nil {
			return err
		}
	}
	spans := make([]SegmentRecord, 0, len(index.Segments))
	spans = append(spans, index.Segments...)
	sort.Slice(spans, func(a, b int) bool { return spans[a].FirstEventSeq < spans[b].FirstEventSeq })
	expected := uint64(1)
	var events, deletedEvents uint64
	var cipher, deletedCipher, logical uint64
	for _, record := range spans {
		if record.FirstEventSeq != expected {
			return SegmentIndexCorrupt
		}
		expected = record.LastEventSeq + 1
		if expected == 0 {
			return SegmentIndexCorrupt
		}
		if record.Deleted {
			deletedEvents += uint64(record.EventCount)
			if deletedCipher > ^uint64(0)-record.CipherBytes {
				return SegmentIndexCorrupt
			}
			deletedCipher += record.CipherBytes
			continue
		}
		events += uint64(record.EventCount)
		if cipher > ^uint64(0)-record.CipherBytes || logical > ^uint64(0)-record.LogicalBytes {
			return SegmentIndexCorrupt
		}
		cipher += record.CipherBytes
		logical += record.LogicalBytes
	}
	if index.NextEventSeq != expected || index.EventCount != events ||
		index.DeletedEventCount != deletedEvents ||
		index.TotalCipherBytes != cipher || index.DeletedCipherBytes != deletedCipher ||
		index.TotalLogicalBytes != logical {
		return SegmentIndexCorrupt
	}
	return nil
}

func validateRecord(record SegmentRecord) error {
	if len(record.SegmentID) != maxSegmentIDLen || !isLowerHex(record.SegmentID) {
		return SegmentIndexCorrupt
	}
	if record.LastEventSeq < record.FirstEventSeq || record.CipherBytes == 0 ||
		record.EventCount == 0 || record.AuthorizationVersion == 0 ||
		record.HistoryPolicyVersion == 0 {
		return SegmentIndexCorrupt
	}
	if len(record.ContentDigest) != digestLen || !isLowerHex(record.ContentDigest) ||
		len(record.CipherDigest) != digestLen || !isLowerHex(record.CipherDigest) {
		return SegmentIndexCorrupt
	}
	if record.LastEventSeq-record.FirstEventSeq+1 != uint64(record.EventCount) {
		return SegmentIndexCorrupt
	}
	return nil
}

func isLowerHex(text string) bool {
	for _, c := range text {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// SegmentDigest is the sealed-content digest the index stores. It is here so a
// caller cannot invent a different digest shape for the same field.
func SegmentDigest(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}
