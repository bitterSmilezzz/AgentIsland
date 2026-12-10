package gateway

import "testing"

// 缓存命中的请求在滑动窗口里走 AddServed（生产调用点：
// go-core/cmd/agentisland-core/stats.go:69，同一处也在 alert.go:138 与 export.go:58）。
// 它此前零覆盖：既有用例只走 Add。
//
// 这一格的意义在于它和 Add 必须有区别。缓存命中的账本里时长记 0，那个 0 是
// 「没有测量」而不是「瞬时」；一旦它混进时长样本，两个慢请求加两个缓存命中
// 会把中位数拉到 0，正好在缓存把负载掩盖住的时候让 p95 规则看不见。
func TestSlidingCountsCacheHitsWithoutEnteringTheDurationSample(t *testing.T) {
	s, _ := NewSliding(1000, 5000, 2)
	s.Add(4100, "ok", 800, "")
	s.Add(4200, "ok", 900, "")
	if !s.AddServed(4300, "ok") || !s.AddServed(4400, "interrupted") {
		t.Fatal("a cache hit inside the retained window was dropped")
	}

	w := s.Windows()
	if len(w) != 1 || w[0].StartMS != 4000 {
		t.Fatalf("windows: %+v", w)
	}
	served := w[0].Observation
	if served.Requests != 4 || served.OK != 3 || served.Interrupted != 1 {
		t.Fatalf("cache hits must stay in the request count: %+v", served)
	}
	if len(served.DurationsMS) != 2 || served.DurationsMS[0] != 800 || served.DurationsMS[1] != 900 {
		t.Fatalf("a cache hit entered the duration sample: %v", served.DurationsMS)
	}
	median, ok := served.Percentile(50)
	if !ok || median != 800 {
		t.Fatalf("median collapsed toward the cache hit's recorded 0: %d %v", median, ok)
	}

	// The flat view and the sliding view must agree, or a per-window figure
	// would disagree with the aggregate printed next to it.
	flat := Observation{}
	flat.Add("ok", 800, "")
	flat.Add("ok", 900, "")
	flat.AddServed("ok")
	flat.AddServed("interrupted")
	if flat.Requests != served.Requests || flat.OK != served.OK || flat.Interrupted != served.Interrupted {
		t.Fatalf("sliding view diverged from the flat view: %+v vs %+v", served, flat)
	}
}

// 时间窗外与未来的命中与普通请求同规：进了已经滑出去的历史就不能再改它。
func TestSlidingDropsCacheHitsOutsideTheRetainedHistory(t *testing.T) {
	s, _ := NewSliding(1000, 5000, 2)
	if s.AddServed(3500, "ok") {
		t.Fatal("a cache hit older than the retained history was accepted")
	}
	if s.AddServed(6000, "ok") {
		t.Fatal("a cache hit from the future was accepted")
	}
	if !s.AddServed(4000, "ok") {
		t.Fatal("the oldest retained boundary must be accepted")
	}
	if total := s.Total(); total.Requests != 1 || len(total.DurationsMS) != 0 {
		t.Fatalf("total: %+v", total)
	}
}
