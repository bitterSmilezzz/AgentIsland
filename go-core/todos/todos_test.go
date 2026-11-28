package todos

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func newStore(t *testing.T) Store {
	t.Helper()
	return New(t.TempDir())
}

func path(s Store) string { return s.path() }

func read(t *testing.T, s Store) string {
	t.Helper()
	data, err := os.ReadFile(path(s))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func mustEqual(t *testing.T, got List, wantIDs string, pending int) {
	t.Helper()
	ids := make([]string, 0, len(got.Items))
	for _, item := range got.Items {
		ids = append(ids, item.ID)
	}
	if strings.Join(ids, ",") != wantIDs || got.Pending != pending {
		t.Fatalf("got %v pending=%d; want %s pending=%d", ids, got.Pending, wantIDs, pending)
	}
}

func TestCanonicalBytes(t *testing.T) {
	s := newStore(t)
	if _, err := s.Add("  写 Phase 3  ", 1_000); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("再写一条", 2_000); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Toggle("1"); err != nil {
		t.Fatal(err)
	}
	want := "[\n  {\n    \"id\": \"1\",\n    \"text\": \"写 Phase 3\",\n    \"done\": true,\n    \"created_ms\": 1000\n  },\n  {\n    \"id\": \"2\",\n    \"text\": \"再写一条\",\n    \"done\": false,\n    \"created_ms\": 2000\n  }\n]"
	if got := read(t, s); got != want {
		t.Fatalf("file bytes differ\n got: %s\nwant: %s", got, want)
	}
}

func TestAddToggleRemoveClearRoundTrip(t *testing.T) {
	s := newStore(t)
	mustEqual(t, s.Snapshot(0), "", 0)
	first, err := s.Add(" 写一条 ", 1_000)
	if err != nil || first.Items[0].Text != "写一条" || first.Items[0].CreatedMS != 1_000 {
		t.Fatalf("add: %+v %v", first, err)
	}
	mustEqual(t, first, "1", 1)
	second, err := s.Add("再来", 2_000)
	if err != nil {
		t.Fatal(err)
	}
	mustEqual(t, second, "1,2", 2)
	mustEqual(t, mustToggle(t, s, "1"), "1,2", 1)
	mustEqual(t, mustToggle(t, s, "1"), "1,2", 2)
	mustEqual(t, mustRemove(t, s, "2"), "1", 1)
	mustEqual(t, mustToggle(t, s, "1"), "1", 0)
	mustEqual(t, mustClear(t, s), "", 0)
	mustEqual(t, New(filepath.Dir(path(s))).Snapshot(0), "", 0)
}

func mustToggle(t *testing.T, s Store, id string) List {
	t.Helper()
	list, err := s.Toggle(id)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func mustRemove(t *testing.T, s Store, id string) List {
	t.Helper()
	list, err := s.Remove(id)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func mustClear(t *testing.T, s Store) List {
	t.Helper()
	list, err := s.ClearDone()
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestIdsFollowTheLargestPersistedID(t *testing.T) {
	s := newStore(t)
	first, err := s.Add("A", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("B", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Remove(first.Items[0].ID); err != nil {
		t.Fatal(err)
	}
	// The Rust rule is max(existing)+1: with B still present the next id is 3.
	next, err := s.Add("C", 3)
	if err != nil || next.Items[2-1].ID != "3" {
		t.Fatalf("id did not follow the largest persisted id: %+v %v", next, err)
	}
}

func TestRefusesEmptyAndOversizedTextWithoutWriting(t *testing.T) {
	s := newStore(t)
	if _, err := s.Add("   ", 1); err == nil {
		t.Fatal("empty text accepted")
	}
	if _, err := s.Add(strings.Repeat("字", 501), 1); err == nil {
		t.Fatal("oversized text accepted")
	}
	if _, err := os.Stat(path(s)); !os.IsNotExist(err) {
		t.Fatal("refused add touched the file")
	}
}

func TestCorruptFileIsArchivedBeforeFallingBack(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	broken := []byte("{ not json")
	if err := os.WriteFile(path(s), broken, 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot := s.Snapshot(12_345)
	if snapshot.BrokenBackup == nil || *snapshot.BrokenBackup != "todos.json.broken-12345" || len(snapshot.Items) != 0 {
		t.Fatalf("bad snapshot: %+v", snapshot)
	}
	archived, err := os.ReadFile(filepath.Join(dir, *snapshot.BrokenBackup))
	if err != nil || string(archived) != string(broken) {
		t.Fatalf("original bytes were lost: %s %v", archived, err)
	}
	if _, err := os.Stat(path(s)); !os.IsNotExist(err) {
		t.Fatal("corrupt source was not archived")
	}
}

func TestBrokenFileDoesNotBlockAValidEdit(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(path(s), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	added, err := s.Add("新的一条", 7)
	if err != nil {
		t.Fatal(err)
	}
	if added.BrokenBackup == nil || len(Archived(filepath.Dir(path(s)))) != 1 {
		t.Fatalf("missing archive evidence: %+v", added)
	}
	mustEqual(t, New(filepath.Dir(path(s))).Snapshot(0), "1", 1)
}

func TestRefusesUnknownIDAndNonRegularTarget(t *testing.T) {
	s := newStore(t)
	if _, err := s.Toggle("404"); err == nil || !strings.Contains(err.Error(), "没有这条待办") {
		t.Fatalf("expected a clear unknown-id error, got %v", err)
	}
	if _, err := s.Remove("404"); err == nil {
		t.Fatal("unknown remove accepted")
	}
	if err := os.Remove(path(s)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	protected := filepath.Join(t.TempDir(), "protected.json")
	if err := os.WriteFile(protected, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(protected, path(s)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("x", 1); err == nil {
		t.Fatal("wrote through a symlink")
	}
	original, err := os.ReadFile(protected)
	if err != nil || string(original) != "[]" {
		t.Fatal("symlink target was modified")
	}
}

func TestWireJSONMatchesRustFieldNames(t *testing.T) {
	data, err := json.Marshal(view(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"items\":[],\"pending\":0,\"broken_backup\":null}"
	if string(data) != want {
		t.Fatalf("wire JSON differs\n got: %s\nwant: %s", data, want)
	}
}
