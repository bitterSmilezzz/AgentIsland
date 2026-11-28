package chiefresource

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestResourceWritesMatchRust(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resources.json")
	profile, original := resourceFixture(t)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	profile.Name = "审查组 <R&D>"
	updated, err := Save(path, profile, 3)
	if err != nil || updated.Revision != 4 || len(updated.Profiles) != 1 || updated.Profiles[0].Name != profile.Name {
		t.Fatalf("updated snapshot: %+v, %v", updated, err)
	}
	assertWrittenGolden(t, path, "save.json")
	_, err = Delete(path, profile.ID, 3)
	assertResourceError(t, err, "stale_revision")
	assertWrittenGolden(t, path, "save.json")
	deleted, err := Delete(path, profile.ID, 4)
	if err != nil || deleted.Revision != 5 || deleted.Profiles == nil || len(deleted.Profiles) != 0 {
		t.Fatalf("deleted snapshot: %+v, %v", deleted, err)
	}
	assertWrittenGolden(t, path, "delete.json")
	_, err = Delete(path, profile.ID, 5)
	assertResourceError(t, err, "not_found")
	assertWrittenGolden(t, path, "delete.json")
}

func TestConcurrentResourceCreatesUseOneRevision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "resources.json")
	profile, _ := resourceFixture(t)
	profile.ID = ""
	results := make(chan error, 2)
	var writers sync.WaitGroup
	for range 2 {
		writers.Go(func() {
			_, err := Save(path, profile, 0)
			results <- err
		})
	}
	writers.Wait()
	close(results)
	var committed int
	for err := range results {
		if err == nil {
			committed++
		} else {
			assertResourceError(t, err, "stale_revision")
		}
	}
	got, err := Load(path)
	if err != nil || committed != 1 || got.Revision != 1 || len(got.Profiles) != 1 || !isUUID(got.Profiles[0].ID) {
		t.Fatalf("concurrent create: committed=%d snapshot=%+v err=%v", committed, got, err)
	}
}

func TestResourceWritesPreserveCorruptAndIncompatibleData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resources.json")
	profile, _ := resourceFixture(t)
	corrupt := []byte("{broken")
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Save(path, profile, 0)
	assertResourceError(t, err, "read_only")
	_, err = Delete(path, profile.ID, 0)
	assertResourceError(t, err, "read_only")
	profile.Model.Capabilities = []string{}
	_, err = Save(path, profile, 0)
	assertResourceError(t, err, "incompatible")
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, corrupt) {
		t.Fatalf("original resource file changed: %v", err)
	}
}

func resourceFixture(t *testing.T) (Profile, []byte) {
	t.Helper()
	data, err := os.ReadFile("testdata/snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct{ Snapshot json.RawMessage }
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	var snapshot Snapshot
	if err := json.Unmarshal(fixture.Snapshot, &snapshot); err != nil || len(snapshot.Profiles) != 1 {
		t.Fatalf("invalid snapshot fixture: %v", err)
	}
	return snapshot.Profiles[0], fixture.Snapshot
}

func assertResourceError(t *testing.T, err error, code string) {
	t.Helper()
	var resourceErr Error
	if !errors.As(err, &resourceErr) || resourceErr.Code != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}

func assertWrittenGolden(t *testing.T, path, name string) {
	t.Helper()
	want, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(want, got) {
		t.Fatalf("write differs from Rust %s: %v\ngot %s\nwant %s", name, err, got, want)
	}
}
