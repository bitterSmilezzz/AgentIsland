package cleaner

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestObserveSessionActivity(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	window := time.Duration(OrphanEvidenceWindowMS) * time.Millisecond
	for _, tc := range []struct {
		name string
		file string
		age  time.Duration
		want SessionActivity
	}{
		{"empty directory", "", 0, ActivityInactive},
		{"inside", "a.sqlite", time.Minute, ActivityRecent},
		{"at boundary on fourth level", "2026/12/11/rollout.JSONL", window, ActivityRecent},
		{"past boundary", "rollout.jsonl", window + time.Second, ActivityInactive},
		{"future timestamp", "rollout.jsonl", -time.Second, ActivityUnknown},
		{"unrelated file", "notes.txt", time.Minute, ActivityInactive},
		{"cache directory", "node_modules/rollout.jsonl", time.Minute, ActivityInactive},
		{"known hidden session directory", ".sessions/rollout.jsonl", time.Minute, ActivityRecent},
		{"below depth limit", "a/b/c/d/rollout.jsonl", time.Minute, ActivityInactive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.file != "" {
				writeSessionStamp(t, filepath.Join(root, tc.file), now.Add(-tc.age))
			}
			if got := ObserveSessionActivity([]string{root + string(filepath.Separator)}, now); got != tc.want {
				t.Fatalf("activity = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestObserveSessionActivityDistinguishesMissingSources(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	root := t.TempDir()
	missing := filepath.Join(root, "absent")
	if got := ObserveSessionActivity([]string{"", missing}, now); got != ActivityUnknown {
		t.Fatalf("missing roots: got %v, want unknown", got)
	}
	ordinary := filepath.Join(root, "regular-file")
	writeSessionStamp(t, ordinary, now)
	if got := ObserveSessionActivity([]string{root, ordinary}, now); got != ActivityUnknown {
		t.Fatalf("invalid root: got %v, want unknown", got)
	}
	if got := ObserveSessionActivity([]string{root, missing}, now); got != ActivityInactive {
		t.Fatalf("optional missing root: got %v, want inactive", got)
	}
}

func TestObserveSessionActivityAcceptsEvidenceFromASecondRoot(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	first, second := t.TempDir(), t.TempDir()
	writeSessionStamp(t, filepath.Join(first, "future.jsonl"), now.Add(time.Second))
	writeSessionStamp(t, filepath.Join(second, "recent.jsonl"), now)
	if got := ObserveSessionActivity([]string{first, second}, now); got != ActivityRecent {
		t.Fatalf("recent evidence after unknown: got %v, want recent", got)
	}
}

func writeSessionStamp(t *testing.T, path string, stamp time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
}
