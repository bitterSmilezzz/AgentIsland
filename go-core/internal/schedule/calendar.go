package schedule

import (
	"math"
	"time"
)

type spec struct {
	kind                  string
	targetMS              int64
	hour, minute, weekday int
}

// nextOccurrence searches in civil time. The UTC calendar here is only used
// for date arithmetic, so crossing midnight, a month or a DST gap advances
// the requested wall time without normalizing it in the schedule's zone.
func (s spec) nextOccurrence(afterMS int64, loc *time.Location) *int64 {
	if s.kind == "once" {
		if s.targetMS > afterMS {
			return &s.targetMS
		}
		return nil
	}
	after := time.UnixMilli(afterMS).In(loc)
	year, month, day := after.Date()
	hour, stride, attempts := s.hour, 24*time.Hour, 8
	switch s.kind {
	case "hourly":
		hour, stride, attempts = after.Hour(), time.Hour, 48
	case "weekly":
		day += (s.weekday - int(after.Weekday()) + 7) % 7
		stride = 7 * 24 * time.Hour
	}
	wall := time.Date(year, month, day, hour, s.minute, 0, 0, time.UTC)
	for range attempts {
		if at, ok := resolveWall(wall, loc); ok {
			seconds := at.Unix()
			if seconds >= math.MinInt64/1000 && seconds <= math.MaxInt64/1000 {
				if ms := seconds * 1000; ms > afterMS {
					return &ms
				}
			}
		}
		wall = wall.Add(stride)
	}
	return nil
}

// Consider each UTC offset near the requested wall time. Unix zone offsets
// fit in one day. A gap yields no valid candidate and a fold takes the first
// instant, even when the clocks move by something other than an hour.
func resolveWall(wall time.Time, loc *time.Location) (time.Time, bool) {
	var earliest time.Time
	found := false
	end := wall.Add(24 * time.Hour)
	for cursor := wall.Add(-24 * time.Hour).In(loc); !cursor.After(end); {
		_, offset := cursor.Zone()
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		_, actual := candidate.In(loc).Zone()
		if actual == offset && (!found || candidate.Before(earliest)) {
			earliest, found = candidate, true
		}
		_, next := cursor.ZoneBounds()
		if next.IsZero() {
			break
		}
		if !next.After(cursor) {
			// The POSIX extension of a zone can end its year range at
			// a nominal year boundary on a leap year's final day.
			next = time.Date(cursor.UTC().Year()+1, 1, 1, 0, 0, 0, 0, time.UTC)
			if !next.After(cursor) {
				break
			}
		}
		cursor = next.In(loc)
	}
	return earliest, found
}
