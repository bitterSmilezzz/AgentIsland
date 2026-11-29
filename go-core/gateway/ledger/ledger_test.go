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
