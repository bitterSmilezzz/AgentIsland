package messageorder

import "testing"

func message(seq uint64, text string) Message {
	return Message{Seq: seq, Role: "assistant", Content: text}
}

func TestInOrderMessagesDeliverImmediately(t *testing.T) {
	s := New()
	// Ordered explicitly: the first push establishes the origin, so map
	// iteration order would silently make this test start anywhere.
	for _, step := range []struct {
		seq  uint64
		want string
	}{{1, "一"}, {2, "二"}, {3, "三"}} {
		intake := s.Push(message(step.seq, step.want))
		if len(intake.Deliver) != 1 || intake.Deliver[0].Content != step.want || intake.Deliver[0].Seq != step.seq {
			t.Fatalf("seq %d: %+v", step.seq, intake)
		}
	}
	if s.LastDelivered() != 3 || s.Buffered() != 0 {
		t.Fatalf("last=%d buffered=%d", s.LastDelivered(), s.Buffered())
	}
}

func TestOutOfOrderWaitsForTheHoleThenDeliversTheRun(t *testing.T) {
	s := New()
	s.Push(message(1, "一"))
	if intake := s.Push(message(3, "三")); len(intake.Deliver) != 0 {
		t.Fatalf("delivered across a hole: %+v", intake)
	}
	if intake := s.Push(message(4, "四")); len(intake.Deliver) != 0 {
		t.Fatalf("delivered across a hole: %+v", intake)
	}
	if s.LastDelivered() != 1 || s.Buffered() != 2 {
		t.Fatalf("hole did not hold the extent: last=%d buffered=%d", s.LastDelivered(), s.Buffered())
	}
	intake := s.Push(message(2, "二"))
	if len(intake.Deliver) != 3 || intake.Deliver[0].Content != "二" || intake.Deliver[2].Content != "四" {
		t.Fatalf("run not delivered in order: %+v", intake)
	}
	if s.LastDelivered() != 4 || s.Buffered() != 0 {
		t.Fatalf("last=%d buffered=%d", s.LastDelivered(), s.Buffered())
	}
}

func TestOverlapIsDroppedWithoutEnteringTheBuffer(t *testing.T) {
	s := New()
	s.Push(message(1, "一"))
	s.Push(message(2, "二"))
	for _, replay := range []Message{message(1, "一-重放"), message(2, "二-重放")} {
		if intake := s.Push(replay); len(intake.Deliver) != 0 {
			t.Fatalf("replay delivered twice: %+v", intake)
		}
	}
	if s.LastDelivered() != 2 || s.Buffered() != 0 {
		t.Fatalf("replay changed the extent: last=%d buffered=%d", s.LastDelivered(), s.Buffered())
	}
	if intake := s.Push(message(3, "三")); len(intake.Deliver) != 1 || intake.Deliver[0].Content != "三" {
		t.Fatalf("delivery did not resume: %+v", intake)
	}
}

// A duplicate that is still buffered must not be rewritten: the first copy is
// what the caller will eventually deliver.
func TestBufferedDuplicateKeepsTheFirstCopy(t *testing.T) {
	s := New()
	s.Push(message(1, "一"))
	s.Push(message(3, "三"))
	s.Push(message(3, "三-改写"))
	intake := s.Push(message(2, "二"))
	if len(intake.Deliver) != 2 || intake.Deliver[1].Content != "三" {
		t.Fatalf("buffered copy was rewritten: %+v", intake)
	}
}

func TestGapSkipAdvancesOverALostMessage(t *testing.T) {
	s := New()
	s.Push(message(1, "一"))
	s.Push(message(3, "三"))
	s.Push(message(4, "四"))
	intake := s.SkipGap()
	if intake.MissingFrom != 2 || intake.MissingTo != 2 {
		t.Fatalf("gap described wrongly: %+v", intake)
	}
	if len(intake.Deliver) != 2 || intake.Deliver[0].Content != "三" || intake.Deliver[1].Content != "四" {
		t.Fatalf("skip did not deliver the buffered run: %+v", intake)
	}
	if s.LastDelivered() != 4 || s.Buffered() != 0 {
		t.Fatalf("last=%d buffered=%d", s.LastDelivered(), s.Buffered())
	}
	if intake := s.Push(message(5, "五")); len(intake.Deliver) != 1 {
		t.Fatalf("delivery did not resume after the skip: %+v", intake)
	}
}

// A skip with nothing buffered must not invent a deliverable or move the extent.
func TestGapSkipWithAnEmptyBufferIsANoOp(t *testing.T) {
	s := New()
	s.Push(message(1, "一"))
	if intake := s.SkipGap(); len(intake.Deliver) != 0 || intake.MissingFrom != 0 || intake.MissingTo != 0 {
		t.Fatalf("empty skip reported work: %+v", intake)
	}
	if s.LastDelivered() != 1 {
		t.Fatalf("empty skip moved the extent: %d", s.LastDelivered())
	}
}

func TestBufferCapacityIsBoundedAndKeepsTheNearestHole(t *testing.T) {
	s := New()
	s.Push(message(1, "首条"))
	// Feed far-future sequences: the nearest ones are the reachable hole.
	for seq := uint64(3); seq <= MaxBuffer+20; seq++ {
		s.Push(message(seq, "乱序"))
	}
	if s.Buffered() != MaxBuffer {
		t.Fatalf("buffer=%d want %d", s.Buffered(), MaxBuffer)
	}
	// The nearest hole (2) and its neighbours must survive; the far tail must not.
	if _, kept := s.buffer[3]; !kept {
		t.Fatal("eviction dropped the nearest buffered sequence")
	}
	if _, kept := s.buffer[MaxBuffer+20]; kept {
		t.Fatal("eviction kept the farthest sequence")
	}
	intake := s.Push(message(2, "二"))
	if len(intake.Deliver) == 0 || intake.Deliver[0].Content != "二" {
		t.Fatalf("the surviving run was not delivered: %+v", intake)
	}
}

// The rewind guard is unreachable through Push, so this test seeds the state
// directly. It exists to keep the invariant honest if the buffer is ever fed
// from another path.
func TestSkipNeverRewindsTheDeliveredExtent(t *testing.T) {
	s := New()
	s.last, s.initialized = 5, true
	s.buffer[4] = message(4, "过期")
	if intake := s.SkipGap(); len(intake.Deliver) != 0 || intake.MissingFrom != 0 {
		t.Fatalf("rewind guard delivered: %+v", intake)
	}
	if s.LastDelivered() != 5 || s.Buffered() != 0 {
		t.Fatalf("guard left state behind: last=%d buffered=%d", s.LastDelivered(), s.Buffered())
	}
}

func TestEmptySequencerReportsNoWork(t *testing.T) {
	s := New()
	if s.LastDelivered() != 0 || s.Buffered() != 0 {
		t.Fatalf("last=%d buffered=%d", s.LastDelivered(), s.Buffered())
	}
	if intake := s.SkipGap(); len(intake.Deliver) != 0 {
		t.Fatalf("empty sequencer delivered: %+v", intake)
	}
}
