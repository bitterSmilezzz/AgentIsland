package managedrun

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

// TASK-05 的密封历史判据：分片计划、分片完整性、索引连续覆盖。都是纯函数，
// 不碰文件也不碰密钥，与归档模块头部的限制一致（它同样禁止在产品执行体出现
// 之前把这一层当作可写路径）。

func TestPlanShardsCutsByFixedSizeAndRefusesEmptyOrTooMany(t *testing.T) {
	// A payload exactly at the limit is not split.
	plan, err := PlanShards(MaxShardBytes)
	if err != nil || plan.ShardCount != 1 || plan.ShardBytes != MaxShardBytes {
		t.Fatalf("at the limit: %+v %v", plan, err)
	}
	// One byte over is two shards, the second one shorter.
	plan, err = PlanShards(MaxShardBytes + 1)
	if err != nil || plan.ShardCount != 2 {
		t.Fatalf("one over: %+v %v", plan, err)
	}
	// Empty has no plan at all: identity is missing, not "zero shards".
	if _, err := PlanShards(0); err != SegmentInvalidIdentity {
		t.Fatalf("empty payload: %v", err)
	}
	if _, err := PlanShards(-1); err != SegmentInvalidIdentity {
		t.Fatalf("negative payload: %v", err)
	}
	// Too many shards is a capacity refusal, and it must not be reported as an
	// identity problem: the caller has to tell "too big" from "malformed".
	if _, err := PlanShards(MaxShardBytes * (MaxShardsPerEvent + 1)); err != SegmentShardLimit {
		t.Fatalf("beyond the shard limit: %v", err)
	}
}

func TestPlanShardsEnforcesTheByteLimitBeforeConversion(t *testing.T) {
	limit := MaxShardBytes * MaxShardsPerEvent
	plan, err := PlanShards(limit)
	if err != nil || plan.ShardCount != MaxShardsPerEvent || plan.ShardBytes != MaxShardBytes {
		t.Fatalf("at the total size limit: %+v, %v", plan, err)
	}
	tooLarge := []int{limit + 1, math.MaxInt}
	if strconv.IntSize == 64 {
		// The old uint32 conversion reduced this shard count to one.
		largeSize := (int64(1)<<32)*MaxShardBytes + 1
		tooLarge = append(tooLarge, int(largeSize))
	}
	for _, size := range tooLarge {
		if plan, err := PlanShards(size); plan != (ShardPlan{}) || err != SegmentShardLimit {
			t.Errorf("over the size limit (%d bytes): %+v, %v", size, plan, err)
		}
	}
}

func TestValidateShardsEnforcesTheShardLimit(t *testing.T) {
	for _, limit := range []uint32{MaxShardsPerEvent, MaxShardsPerEvent + 1} {
		shards := make([]HistoryEvent, limit)
		for i := range shards {
			shards[i] = HistoryEvent{EventID: "event", ShardIndex: uint32(i), ShardCount: limit}
		}
		var want error
		if limit > MaxShardsPerEvent {
			want = SegmentEnvelopeCorrupt
		}
		if err := ValidateShards(shards); err != want {
			t.Errorf("%d complete shards: got %v, want %v", limit, err, want)
		}
	}
}

func TestSplitEventLabelsEveryShardAndAdvancesSequence(t *testing.T) {
	payload := strings.Repeat("x", MaxShardBytes+8)
	event := HistoryEvent{Seq: 99, EventID: "event-1", ArtifactID: "artifact-1", ContentVersion: 3, Payload: []byte(payload)}
	shards, err := SplitEvent(event, 100)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if len(shards) != 2 {
		t.Fatalf("expected two shards, got %d", len(shards))
	}
	for index, shard := range shards {
		if shard.ShardIndex != uint32(index) || shard.ShardCount != 2 {
			t.Fatalf("shard %d marks: %+v", index, shard)
		}
		if shard.Seq != uint64(100+index) {
			t.Fatalf("shard %d sequence: got %d want %d", index, shard.Seq, 100+index)
		}
		if shard.EventID != event.EventID || shard.ArtifactID != event.ArtifactID || shard.ContentVersion != event.ContentVersion {
			t.Fatalf("shards must share the logical identity: %+v", shard)
		}
	}
	if len(shards[0].Payload) != MaxShardBytes || len(shards[1].Payload) != 8 {
		t.Fatalf("piece sizes: %d + %d", len(shards[0].Payload), len(shards[1].Payload))
	}
	// A payload within one shard keeps one event but gets normalised marks.
	small := HistoryEvent{Seq: 7, EventID: "e", Payload: []byte("body")}
	one, err := SplitEvent(small, 42)
	if err != nil || len(one) != 1 || one[0].Seq != 42 || one[0].ShardCount != 1 || one[0].ShardIndex != 0 {
		t.Fatalf("unsplit event: %+v %v", one, err)
	}
}

func TestValidateShardsRefusesAMissingShard(t *testing.T) {
	complete := []HistoryEvent{
		{Seq: 1, EventID: "e1", ArtifactID: "a", ShardIndex: 0, ShardCount: 2},
		{Seq: 2, EventID: "e1", ArtifactID: "a", ShardIndex: 1, ShardCount: 2},
	}
	if err := ValidateShards(complete); err != nil {
		t.Fatalf("a complete set: %v", err)
	}

	// Dropping the second shard leaves a body that looks whole and is half
	// missing — the worst state, so it must fail closed.
	if err := ValidateShards(complete[:1]); err != SegmentEnvelopeCorrupt {
		t.Fatalf("missing shard: %v", err)
	}
	// Out-of-order shards inside a group are the same failure.
	reordered := []HistoryEvent{complete[1], complete[0]}
	if err := ValidateShards(reordered); err != SegmentEnvelopeCorrupt {
		t.Fatalf("reordered shards: %v", err)
	}
	// A group must be adjacent: another event inserted in the middle breaks it.
	interleaved := []HistoryEvent{
		complete[0],
		{Seq: 3, EventID: "other", ShardIndex: 0, ShardCount: 1},
		complete[1],
	}
	if err := ValidateShards(interleaved); err != SegmentEnvelopeCorrupt {
		t.Fatalf("interleaved groups: %v", err)
	}
	// Shards of one event must agree on artifact and version.
	mixed := []HistoryEvent{
		{EventID: "e1", ArtifactID: "a", ContentVersion: 1, ShardIndex: 0, ShardCount: 2},
		{EventID: "e1", ArtifactID: "b", ContentVersion: 1, ShardIndex: 1, ShardCount: 2},
	}
	if err := ValidateShards(mixed); err != SegmentEnvelopeCorrupt {
		t.Fatalf("mixed artifacts: %v", err)
	}
}

func indexRecord(first, last uint64, count uint32, deleted bool) SegmentRecord {
	return SegmentRecord{
		SegmentID:            strings.Repeat("a", maxSegmentIDLen),
		FirstEventSeq:        first,
		LastEventSeq:         last,
		EventCount:           count,
		LogicalBytes:         10,
		CipherBytes:          20,
		ContentDigest:        strings.Repeat("b", digestLen),
		CipherDigest:         strings.Repeat("c", digestLen),
		AuthorizationVersion: 1,
		HistoryPolicyVersion: 1,
		Deleted:              deleted,
	}
}

func TestValidateIndexRequiresContiguousCoverage(t *testing.T) {
	base := RunIndex{
		FormatVersion: IndexFormatVersion, ProjectID: "p", RunID: "r",
		AuthorizationVersion: 1, HistoryPolicyVersion: 1, NextEventSeq: 3,
		EventCount: 2, TotalLogicalBytes: 10, TotalCipherBytes: 20,
		Segments: []SegmentRecord{indexRecord(1, 2, 2, false)},
	}
	if err := ValidateIndex(base); err != nil {
		t.Fatalf("a clean index: %v", err)
	}

	// A hole with no tombstone explaining it is corruption, not loss.
	hole := base
	hole.Segments = []SegmentRecord{indexRecord(1, 1, 1, false), indexRecord(3, 3, 1, false)}
	hole.EventCount, hole.NextEventSeq, hole.TotalLogicalBytes, hole.TotalCipherBytes = 2, 4, 20, 40
	if err := ValidateIndex(hole); err != SegmentIndexCorrupt {
		t.Fatalf("a gap: %v", err)
	}

	// A tombstone explains the gap: the segment really was deleted, so the
	// coverage stays contiguous and the counts move to the deleted side.
	tombstoned := RunIndex{
		FormatVersion: IndexFormatVersion, ProjectID: "p", RunID: "r",
		AuthorizationVersion: 1, HistoryPolicyVersion: 1, NextEventSeq: 3,
		EventCount: 1, DeletedEventCount: 1,
		TotalLogicalBytes: 10, TotalCipherBytes: 20, DeletedCipherBytes: 20,
		Segments: []SegmentRecord{indexRecord(1, 1, 1, false), indexRecord(2, 2, 1, true)},
	}
	if err := ValidateIndex(tombstoned); err != nil {
		t.Fatalf("a tombstoned gap: %v", err)
	}
	// The declared totals must match what the records add up to: an index whose
	// counts drift from its own records cannot be trusted for billing or quota.
	// Each field is drifted on its own, because NextEventSeq alone would otherwise
	// mask a wrong EventCount or a wrong byte total.
	for _, drift := range []struct {
		name  string
		apply func(*RunIndex)
	}{{
		"event count", func(index *RunIndex) { index.EventCount = 2 },
	}, {
		"deleted event count", func(index *RunIndex) { index.DeletedEventCount = 2 },
	}, {
		"cipher bytes", func(index *RunIndex) { index.TotalCipherBytes = 99 },
	}, {
		"logical bytes", func(index *RunIndex) { index.TotalLogicalBytes = 99 },
	}, {
		"deleted cipher bytes", func(index *RunIndex) { index.DeletedCipherBytes = 99 },
	}, {
		"next sequence", func(index *RunIndex) { index.NextEventSeq = 9 },
	}} {
		broken := tombstoned
		drift.apply(&broken)
		if err := ValidateIndex(broken); err != SegmentIndexCorrupt {
			t.Fatalf("%s drifted: %v", drift.name, err)
		}
	}
}
