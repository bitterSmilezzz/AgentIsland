package ledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTwoPhaseRoundTrip(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewID("req", "1")
	if err := l.WriteIntent(Intent{ID: id, AtMS: 1, Token: "local", Model: "m", Upstream: "up", Redacted: map[string]int{"phone": 1}}); err != nil {
		t.Fatal(err)
	}
	if err := l.WriteResult(Result{ID: id, Status: StatusOK, DurationMS: 12, Usage: map[string]int64{"input": 10}}); err != nil {
		t.Fatal(err)
	}
	entries, err := l.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != StatusOK || entries[0].Usage["input"] != 10 {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}

func TestIntentOnlyIsIncompleteNotSuccess(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewID("req", "2")
	if err := l.WriteIntent(Intent{ID: id, AtMS: 1}); err != nil {
		t.Fatal(err)
	}
	entries, err := l.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != StatusInterrupted {
		t.Fatalf("intent-only must be incomplete: %+v", entries)
	}
}

func TestRotationPairsAcrossSegments(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewID("req", "3")
	if err := l.WriteIntent(Intent{ID: id, AtMS: 1}); err != nil {
		t.Fatal(err)
	}
	if err := l.Rotate(); err != nil {
		t.Fatal(err)
	}
	if err := l.WriteResult(Result{ID: id, Status: StatusOK}); err != nil {
		t.Fatal(err)
	}
	entries, err := l.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Status != StatusOK {
		t.Fatalf("result in next segment must pair: %+v", entries)
	}
}

func TestUnknownVersionQuarantined(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := l.pathFor(1)
	line := []byte(`{"v":99,"id":"x"}` + "\n")
	if err := os.WriteFile(path, line, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = l.Reconcile()
	if !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("must reject unknown version: %v", err)
	}
	qdir := filepath.Join(l.dir, "quarantine")
	files, err := filepath.Glob(filepath.Join(qdir, "*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("must quarantine original bytes: %v %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil || string(data) != string(line) {
		t.Fatalf("quarantine changed bytes: %q %v", data, err)
	}
}

func TestCorruptRecordRejected(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.pathFor(1), []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Reconcile(); err == nil {
		t.Fatal("corrupt record must fail closed")
	}
}

func TestExportIsJSONL(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewID("req", "4")
	if err := l.WriteIntent(Intent{ID: id, AtMS: 1, Token: "t", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if err := l.WriteResult(Result{ID: id, Status: StatusRejected}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := l.Export(&buf); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected one entry line: %q", buf.String())
	}
	var e Entry
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil {
		t.Fatal(err)
	}
	if e.Status != StatusRejected {
		t.Fatalf("bad export: %+v", e)
	}
}

func TestRecordSizeBound(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	big := Result{ID: NewID("big"), Status: StatusOK, ErrorClass: strings.Repeat("x", MaxRecordBytes)}
	if err := l.WriteResult(big); err == nil {
		t.Fatal("oversized record must be rejected")
	}
}

func TestEnforceRemovesOldSegments(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := l.pathFor(1)
	if err := os.WriteFile(old, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(-MaxAge - time.Hour)
	if err := os.Chtimes(old, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := l.Enforce(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old segment must be removed")
	}
}

// TestEnforceRemovesSegmentsUntilUnderTheByteBudget pins the half of the bound
// the age case cannot reach: a journal that is young but too large must be
// trimmed from the oldest segment. Deleting the total>=MaxBytes accumulator
// (total += 0) left the whole package green, because the only existing case
// removes by age — a ledger that never trims by size grows until the disk says
// no, and every request after that fails.
func TestEnforceRemovesSegmentsUntilUnderTheByteBudget(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Two fresh segments whose combined size exceeds the byte budget. Their
	// mtimes are now, so the age rule cannot be what removes them.
	first, second := l.pathFor(1), l.pathFor(2)
	half := MaxBytes/2 + 1
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), int(half)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Enforce(time.Now()); err != nil {
		t.Fatal(err)
	}
	// The byte rule removes oldest-first until the total fits, so exactly one
	// segment goes: the budget is MaxBytes and each segment is half of it plus a byte.
	if _, err := os.Stat(first); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the oldest segment must be removed to fit the byte budget")
	}
	if _, err := os.Stat(second); err != nil {
		t.Fatalf("the newest segment must survive: %v", err)
	}
	// And the rule stops as soon as it fits: a single segment under the budget
	// is not removed just because the loop reached it.
	l2, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	small := l2.pathFor(1)
	if err := os.WriteFile(small, bytes.Repeat([]byte("x"), 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l2.Enforce(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(small); err != nil {
		t.Fatalf("a segment inside the budget must survive: %v", err)
	}
}

// A clock that moved backwards makes now.Sub(mtime) negative. Two failures are
// possible and they pull in opposite directions: an age test written as a raw
// comparison would delete nothing (negative is not greater than MaxAge), while a
// test written against a wall-clock deadline could delete a segment that is not
// old at all. Whichever the code does, it has to be a deliberate answer -- so
// this pins the actual behaviour of a segment dated ahead of the clock.
func TestEnforceKeepsASegmentDatedAheadOfTheClock(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := l.WriteIntent(Intent{Version: SchemaVersion, ID: "a", AtMS: 1, Token: "t", Model: "m", Upstream: "u"}); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(l.dir, "ledger-*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no ledger file: %v %v", files, err)
	}
	// Dated one hour into the future: the clock moved backwards, or the file
	// came from a machine whose clock was ahead.
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(files[0], future, future); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	if err := l.Enforce(time.Now()); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	// The budget half is what protects the disk, so the age half must not delete
	// content on the strength of a negative age. Keeping it is the honest answer:
	// "not old" is not the same as "old enough to drop" only when the clock is
	// trustworthy, and here it is not.
	if _, err := os.Stat(files[0]); err != nil {
		t.Fatalf("a segment dated ahead of the clock must not be deleted: %v", err)
	}
}

// A crash between append and fsync leaves the last line unfinished. Dropping
// only that tail is the honest reading: the record never reached the journal,
// and refusing it would let one killed process hide every record written before
// it. A torn line in the middle is a different thing -- those records did land
// -- so the corpus below pins both sides: the tail is dropped, the middle still
// fails closed (that is TestCorruptRecordRejected, kept separate on purpose).
func TestTornFinalLineIsDroppedAndEarlierRecordsSurvive(t *testing.T) {
	l, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewID("req", "9")
	if err := l.WriteIntent(Intent{ID: id, AtMS: 1, Token: "t", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	// Simulate the crash: append a fragment with no trailing newline.
	file, err := os.OpenFile(l.pathFor(1), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"v":1,"id":"torn",`); err != nil {
		t.Fatal(err)
	}
	file.Close()
	entries, err := l.Reconcile()
	if err != nil {
		t.Fatalf("a torn tail must not make the journal unreadable: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != id {
		t.Fatalf("the records written before the crash must survive: %+v", entries)
	}
	if entries[0].Status != StatusInterrupted {
		t.Fatalf("an intent with no result is incomplete, not ok: %+v", entries[0])
	}
}
