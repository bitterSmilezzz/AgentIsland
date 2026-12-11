package managedrun

// TASK-05: the sealed segment envelope and its event frame.
//
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_history_segments.rs
// (segment_aad / seal_segment / open_segment / encode_events / decode_events) under
// ADR 0045. That ADR decides the transaction the caller must follow (index is the
// commit authority) and this file decides only the bytes: what a segment envelope
// is, and what has to authenticate for it to be readable.
//
// The segment envelope is deliberately NOT the content envelope. Content uses
// AIHM (historycrypto.go) and a segment uses AIHS, and the two open functions
// cannot open each other's bytes: the magic check fails before any AEAD work.
//
// Every field of the segment identity travels in the AAD, length-prefixed for the
// strings and big-endian for the numbers, so swapping a project for another
// project, a run for another run, a segment id, an idempotency id, a sequence
// range, an authorization version or a policy version is an authentication
// failure rather than a silent misread. Event ids, artifact ids, content
// versions and shard marks stay inside the authenticated ciphertext.

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
)

const (
	segmentMagic        = "AIHS"
	segmentFormatVer    = 1
	segmentNonceLen     = 12
	segmentTagLen       = 16
	segmentHeaderLen    = len(segmentMagic) + 1 + segmentNonceLen
	frameMagic          = "AIHF"
	frameFormatVer      = 1
	segmentMaxIDBytes   = 1024
	maxEventsPerSegment = 10_000
	maxFrameBytes       = 64 << 20
	// MaxSegmentBytes bounds one sealed segment; it is the frame cap plus the
	// envelope overhead, so a segment can always hold one maximal frame.
	MaxSegmentBytes = maxFrameBytes + segmentHeaderLen + segmentTagLen
)

// SegmentIdentity is every field bound into a segment's AAD. The caller cannot
// pass a zero sequence, a reversed range or a zero version: those are refusals,
// not things to normalise, because a normalised identity would authenticate.
type SegmentIdentity struct {
	ProjectID            string
	RunID                string
	SegmentID            string
	FirstEventSeq        uint64
	LastEventSeq         uint64
	AuthorizationVersion uint64
	HistoryPolicyVersion uint64
	IdempotencyID        string
}

// Valid reports whether this identity may be sealed. Empty or oversized ids,
// a zero first sequence, a reversed range and zero versions are all refused.
func (i SegmentIdentity) Valid() bool {
	for _, field := range []string{i.ProjectID, i.RunID, i.SegmentID, i.IdempotencyID} {
		if field == "" || len(field) > segmentMaxIDBytes {
			return false
		}
	}
	if i.FirstEventSeq == 0 || i.LastEventSeq < i.FirstEventSeq {
		return false
	}
	return i.AuthorizationVersion != 0 && i.HistoryPolicyVersion != 0
}

func segmentAAD(identity SegmentIdentity) ([]byte, error) {
	if !identity.Valid() {
		return nil, SegmentInvalidIdentity
	}
	fields := []string{identity.ProjectID, identity.RunID, identity.SegmentID, identity.IdempotencyID}
	aad := make([]byte, 0, 64+len(fields[0])+len(fields[1])+len(fields[2])+len(fields[3]))
	aad = append(aad, segmentMagic...)
	aad = append(aad, segmentFormatVer)
	for _, field := range fields {
		aad = binary.BigEndian.AppendUint32(aad, uint32(len(field)))
		aad = append(aad, field...)
	}
	aad = binary.BigEndian.AppendUint64(aad, identity.FirstEventSeq)
	aad = binary.BigEndian.AppendUint64(aad, identity.LastEventSeq)
	aad = binary.BigEndian.AppendUint64(aad, identity.AuthorizationVersion)
	aad = binary.BigEndian.AppendUint64(aad, identity.HistoryPolicyVersion)
	return aad, nil
}

// SealSegment encrypts one frame under the segment identity. A fresh random
// nonce per call means sealing the same bytes twice gives different envelopes.
func SealSegment(key []byte, identity SegmentIdentity, frame []byte) ([]byte, error) {
	aad, err := segmentAAD(identity)
	if err != nil {
		return nil, err
	}
	if len(frame) > maxFrameBytes {
		return nil, SegmentShardLimit
	}
	key, err = newHistoryKey(key)
	if err != nil {
		return nil, err
	}
	aead, err := historyGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, segmentNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, errors.New("自有执行历史加密操作失败")
	}
	envelope := make([]byte, 0, segmentHeaderLen+len(frame)+segmentTagLen)
	envelope = append(envelope, segmentMagic...)
	envelope = append(envelope, segmentFormatVer)
	envelope = append(envelope, nonce...)
	envelope = gcmSeal(aead, envelope, nonce, frame, aad)
	return envelope, nil
}

// OpenSegment returns the frame only after the whole AEAD check passes. Every
// failure is SegmentEnvelopeCorrupt: a segment that cannot be authenticated is
// unreadable, and "unreadable" must never be reported as "empty".
func OpenSegment(key []byte, identity SegmentIdentity, envelope []byte) ([]byte, error) {
	if len(envelope) < len(segmentMagic) || string(envelope[:len(segmentMagic)]) != segmentMagic {
		return nil, SegmentEnvelopeCorrupt
	}
	if len(envelope) < segmentHeaderLen+segmentTagLen {
		return nil, SegmentEnvelopeCorrupt
	}
	if envelope[len(segmentMagic)] != segmentFormatVer {
		return nil, SegmentEnvelopeCorrupt
	}
	aad, err := segmentAAD(identity)
	if err != nil {
		return nil, err
	}
	key, err = newHistoryKey(key)
	if err != nil {
		return nil, err
	}
	aead, err := historyGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := envelope[len(segmentMagic)+1 : segmentHeaderLen]
	frame, err := aead.Open(nil, nonce, envelope[segmentHeaderLen:], aad)
	if err != nil {
		return nil, SegmentEnvelopeCorrupt
	}
	return frame, nil
}

func gcmSeal(aead cipher.AEAD, prefix []byte, nonce []byte, plaintext, aad []byte) []byte {
	return aead.Seal(prefix, nonce, plaintext, aad)
}

// EncodeEvents writes one segment's events into a frame. The field order is the
// archive's, so a frame written here reads there and vice versa: seq, event id,
// artifact id, content version, shard index, shard count, payload.
func EncodeEvents(events []HistoryEvent) ([]byte, error) {
	if len(events) == 0 || len(events) > maxEventsPerSegment {
		return nil, SegmentInvalidIdentity
	}
	frame := make([]byte, 0, 64)
	frame = append(frame, frameMagic...)
	frame = append(frame, frameFormatVer)
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(events)))
	for _, event := range events {
		frame = binary.BigEndian.AppendUint64(frame, event.Seq)
		var err error
		if frame, err = pushFrameField(frame, []byte(event.EventID)); err != nil {
			return nil, err
		}
		if frame, err = pushFrameField(frame, []byte(event.ArtifactID)); err != nil {
			return nil, err
		}
		frame = binary.BigEndian.AppendUint64(frame, event.ContentVersion)
		frame = binary.BigEndian.AppendUint32(frame, event.ShardIndex)
		frame = binary.BigEndian.AppendUint32(frame, event.ShardCount)
		if frame, err = pushFrameField(frame, event.Payload); err != nil {
			return nil, err
		}
		if len(frame) > maxFrameBytes {
			return nil, SegmentShardLimit
		}
	}
	return frame, nil
}

func pushFrameField(frame, bytes []byte) ([]byte, error) {
	if len(bytes) > 0xFFFFFFFF {
		return nil, SegmentInvalidIdentity
	}
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(bytes)))
	return append(frame, bytes...), nil
}

// DecodeEvents reads a frame back. A structurally complete frame is not the same
// as a complete shard set, so ValidateShards runs here too: this path is the read
// side's only defence, because the write side builds its own events and never
// lacks a shard.
func DecodeEvents(frame []byte) ([]HistoryEvent, error) {
	if len(frame) < len(frameMagic)+1+4 || string(frame[:len(frameMagic)]) != frameMagic ||
		frame[len(frameMagic)] != frameFormatVer {
		return nil, SegmentEnvelopeCorrupt
	}
	offset := len(frameMagic) + 1
	count, err := frameUint32(frame, &offset)
	if err != nil {
		return nil, err
	}
	if count == 0 || count > maxEventsPerSegment {
		return nil, SegmentEnvelopeCorrupt
	}
	events := make([]HistoryEvent, 0, count)
	for index := uint32(0); index < count; index++ {
		seq, err := frameUint64(frame, &offset)
		if err != nil {
			return nil, err
		}
		eventID, err := frameField(frame, &offset)
		if err != nil {
			return nil, err
		}
		artifactID, err := frameField(frame, &offset)
		if err != nil {
			return nil, err
		}
		contentVersion, err := frameUint64(frame, &offset)
		if err != nil {
			return nil, err
		}
		shardIndex, err := frameUint32(frame, &offset)
		if err != nil {
			return nil, err
		}
		shardCount, err := frameUint32(frame, &offset)
		if err != nil {
			return nil, err
		}
		payload, err := frameField(frame, &offset)
		if err != nil {
			return nil, err
		}
		events = append(events, HistoryEvent{
			Seq: seq, EventID: string(eventID), ArtifactID: string(artifactID),
			ContentVersion: contentVersion, ShardIndex: shardIndex,
			ShardCount: shardCount, Payload: payload,
		})
	}
	if offset != len(frame) {
		return nil, SegmentEnvelopeCorrupt
	}
	if err := ValidateShards(events); err != nil {
		return nil, err
	}
	// A frame may hold several events, but they must be one contiguous run of
	// sequence numbers: a frame with a hole inside it cannot belong to any
	// committed segment, and accepting it would make the index self-check lie.
	for index := 1; index < len(events); index++ {
		if events[index].Seq != events[index-1].Seq+1 {
			return nil, SegmentEnvelopeCorrupt
		}
	}
	return events, nil
}

func frameUint32(frame []byte, offset *int) (uint32, error) {
	if *offset+4 > len(frame) {
		return 0, SegmentEnvelopeCorrupt
	}
	value := binary.BigEndian.Uint32(frame[*offset : *offset+4])
	*offset += 4
	return value, nil
}

func frameUint64(frame []byte, offset *int) (uint64, error) {
	if *offset+8 > len(frame) {
		return 0, SegmentEnvelopeCorrupt
	}
	value := binary.BigEndian.Uint64(frame[*offset : *offset+8])
	*offset += 8
	return value, nil
}

func frameField(frame []byte, offset *int) ([]byte, error) {
	length, err := frameUint32(frame, offset)
	if err != nil {
		return nil, err
	}
	end := *offset + int(length)
	if end < *offset || end > len(frame) {
		return nil, SegmentEnvelopeCorrupt
	}
	value := make([]byte, length)
	copy(value, frame[*offset:end])
	*offset = end
	return value, nil
}
