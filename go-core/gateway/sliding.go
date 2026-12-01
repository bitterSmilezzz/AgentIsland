package gateway

// Window is one fixed-size bucket of a sliding aggregate. Windows are keyed by
// their start time, computed from a request's own recorded timestamp rather
// than from the clock at read time: a reader calling twice must see the same
// buckets, and a late reader must not silently shift the meaning of a slide.
type Window struct {
	StartMS     int64       `json:"start_ms"`
	Observation Observation `json:"observation"`
}

// Sliding holds one aggregate per bucket, oldest first. It exists because a
// percentile is not additive: averaging the p95 of two windows gives a number
// neither window measured, and keeping only the latest window throws away the
// history an operator asked for. Each bucket therefore keeps its own durations
// and answers its own percentiles.
type Sliding struct {
	SizeMS int64
	NowMS  int64
	window []Window
}

// NewSliding builds an aggregate whose windows are sizeMS wide, holding at
// most limit windows ending at nowMS. A non-positive size or limit is a
// caller error: "all requests in one bucket" and "unlimited history" are
// different claims that would make a sliding window something else.
func NewSliding(sizeMS, nowMS int64, limit int) (*Sliding, bool) {
	if sizeMS <= 0 || limit <= 0 {
		return nil, false
	}
	return &Sliding{SizeMS: sizeMS, NowMS: nowMS, window: make([]Window, 0, limit)}, true
}

// Limit returns the number of windows this aggregate retains.
func (s *Sliding) Limit() int { return cap(s.window) }

// Add folds one request into the window its timestamp names. A timestamp before
// the aggregate's NowMS-SizeMS*limit is outside the retained history: it is
// silently dropped rather than widening the window, because a late arrival
// cannot change a window that has already slid out.
func (s *Sliding) Add(atMS int64, status string, durationMS int64, errorClass string) bool {
	o := s.bucket(atMS)
	if o == nil {
		return false
	}
	o.Add(status, durationMS, errorClass)
	return true
}

// AddServed folds in a request that was answered without an upstream call, the
// same way the flat aggregate does: counted as served, contributing no duration.
// The windows have to agree with the flat view, or a per-window median would
// collapse to zero while the aggregate's did not.
func (s *Sliding) AddServed(atMS int64, status string) bool {
	o := s.bucket(atMS)
	if o == nil {
		return false
	}
	o.AddServed(status)
	return true
}

// bucket returns the observation of the window atMS falls in, creating that
// window in time order. A nil return means the timestamp is outside the retained
// history.
func (s *Sliding) bucket(atMS int64) *Observation {
	if s == nil || s.SizeMS <= 0 || atMS > s.NowMS {
		return nil
	}
	limit := s.Limit()
	// A window starting exactly at oldest is still retained; only requests
	// before that boundary fall outside the history.
	oldest := s.NowMS - (int64(limit)-1)*s.SizeMS
	if atMS < oldest {
		return nil
	}
	start := (atMS / s.SizeMS) * s.SizeMS
	for i := range s.window {
		if s.window[i].StartMS == start {
			return &s.window[i].Observation
		}
	}
	// Insert in time order. A ledger is read in file order rather than strict
	// timestamp order, so a request can arrive a little after a later one.
	index := len(s.window)
	for i, w := range s.window {
		if start < w.StartMS {
			index = i
			break
		}
	}
	s.window = append(s.window, Window{})
	copy(s.window[index+1:], s.window[index:])
	s.window[index] = Window{StartMS: start}
	if len(s.window) > limit {
		s.window = s.window[1:]
	}
	// Eviction renumbers the slice, so the new window is found again rather than
	// taken by the index computed before it.
	for i := range s.window {
		if s.window[i].StartMS == start {
			return &s.window[i].Observation
		}
	}
	return nil
}

// Windows returns a copy of the retained buckets, oldest first.
func (s *Sliding) Windows() []Window {
	out := make([]Window, len(s.window))
	copy(out, s.window)
	return out
}

// Total folds the retained windows into one observation. Rates are additive
// because they are counts over counts; percentiles are deliberately not
// recomputed here — callers read them per window, where they still mean
// something.
func (s *Sliding) Total() Observation {
	var out Observation
	for _, w := range s.window {
		out.Requests += w.Observation.Requests
		out.OK += w.Observation.OK
		out.Failed += w.Observation.Failed
		out.Interrupted += w.Observation.Interrupted
		out.DurationsMS = append(out.DurationsMS, w.Observation.DurationsMS...)
		for class, n := range w.Observation.ErrorClasses {
			if out.ErrorClasses == nil {
				out.ErrorClasses = map[string]int{}
			}
			out.ErrorClasses[class] += n
		}
	}
	return out
}
