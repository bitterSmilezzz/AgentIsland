package gateway

import "testing"

type slideCase struct {
	at     int64
	status string
	dur    int64
	class  string
}

// With size=1000, now=5000 and limit=3 the retained windows start at
// 3000, 4000 and 5000. A request at 2100 fell out of the history.
func TestSlidingBucketsByRequestTime(t *testing.T) {
	s, ok := NewSliding(1000, 5000, 3)
	if !ok || s.Limit() != 3 {
		t.Fatalf("construction: ok=%v limit=%d", ok, s.Limit())
	}
	// Deliberately not in timestamp order: the ledger is read in file order.
	for _, c := range []slideCase{
		{4000, "ok", 20, ""},
		{3000, "ok", 10, ""},
		{5000, "failed", 30, "http_500"},
	} {
		if !s.Add(c.at, c.status, c.dur, c.class) {
			t.Fatalf("request at %d was dropped", c.at)
		}
	}
	w := s.Windows()
	if len(w) != 3 {
		t.Fatalf("windows: %d", len(w))
	}
	if w[0].StartMS != 3000 || w[1].StartMS != 4000 || w[2].StartMS != 5000 {
		t.Fatalf("windows not ordered or not bucketed by request time: %+v", w)
	}
	if w[0].Observation.DurationsMS[0] != 10 || w[1].Observation.DurationsMS[0] != 20 {
		t.Fatalf("durations did not follow their timestamp: %+v", w)
	}
	if w[2].Observation.Failed != 1 || w[2].Observation.ErrorClasses["http_500"] != 1 {
		t.Fatalf("failure landed in the wrong bucket: %+v", w[2])
	}
}

func TestSlidingDoesNotAveragePercentilesAcrossWindows(t *testing.T) {
	s, _ := NewSliding(1000, 5000, 2)
	for _, c := range []slideCase{
		{4000, "ok", 10, ""},
		{4001, "ok", 20, ""},
		{5000, "ok", 100, ""},
		{5001, "ok", 200, ""},
	} {
		s.Add(c.at, c.status, c.dur, c.class)
	}
	w := s.Windows()
	if len(w) != 2 {
		t.Fatalf("windows: %d", len(w))
	}
	p50first, ok1 := w[0].Observation.Percentile(50)
	p50second, ok2 := w[1].Observation.Percentile(50)
	if !ok1 || !ok2 || p50first != 10 || p50second != 100 {
		t.Fatalf("per-window percentiles: (%d,%v) (%d,%v)", p50first, ok1, p50second, ok2)
	}
	// Total keeps every duration, so nearest-rank p50 of four values is
	// the second one, 20. Averaging the two window p50s would say 55,
	// a number neither window measured. This is the reason buckets exist.
	p50total, ok := s.Total().Percentile(50)
	if !ok || p50total != 20 || p50total == (p50first+p50second)/2 {
		t.Fatalf("aggregate p50 must not be an average of window p50s: got %d", p50total)
	}
}

func TestSlidingDropsOutsideAndFutureRequests(t *testing.T) {
	s, _ := NewSliding(1000, 5000, 2)
	// Oldest retained window starts at 4000; 3000 is outside.
	if s.Add(3500, "ok", 10, "") {
		t.Fatal("a request older than the retained history was accepted")
	}
	if s.Add(6000, "ok", 10, "") {
		t.Fatal("a request from the future was accepted")
	}
	if !s.Add(4000, "ok", 10, "") {
		t.Fatal("the oldest retained boundary must be accepted")
	}
	if got := s.Total().Requests; got != 1 {
		t.Fatalf("accepted requests: %d", got)
	}
}

func TestSlidingEvictsOldestWindow(t *testing.T) {
	s, _ := NewSliding(1000, 6000, 2)
	s.Add(4000, "ok", 10, "")
	s.Add(5000, "ok", 20, "")
	s.Add(6000, "ok", 40, "")
	w := s.Windows()
	if len(w) != 2 || w[0].StartMS != 5000 || w[1].StartMS != 6000 {
		t.Fatalf("oldest window was not evicted: %+v", w)
	}
}

func TestSlidingRejectsBadConstruction(t *testing.T) {
	for _, c := range []struct {
		size, now int64
		limit     int
	}{{0, 0, 1}, {1000, 0, 0}, {-1, 0, 1}} {
		if s, ok := NewSliding(c.size, c.now, c.limit); ok || s != nil {
			t.Fatalf("bad construction was accepted: %+v", c)
		}
	}
}

func TestSlidingRatesAddButInterruptedStaysSeparate(t *testing.T) {
	s, _ := NewSliding(1000, 5000, 2)
	s.Add(4100, "ok", 10, "")
	s.Add(4200, "interrupted", 0, "")
	s.Add(4900, "failed", 30, "http_500")
	total := s.Total()
	if total.Requests != 3 || total.OK != 1 || total.Failed != 1 || total.Interrupted != 1 {
		t.Fatalf("total: %+v", total)
	}
	if rate, ok := total.ErrorRate(); !ok || rate != 1.0/3.0 {
		t.Fatalf("error rate: %f %v", rate, ok)
	}
	if len(total.DurationsMS) != 2 {
		t.Fatalf("an interrupted request must not enter the duration sample: %v", total.DurationsMS)
	}
}
