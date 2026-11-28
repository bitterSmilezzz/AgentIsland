package skillspackage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func TestRestoreMatchesRustAndPreservesWholeDirectories(t *testing.T) {
	for _, fixture := range rustRestoreFixtures(t) {
		t.Run(fixture.Preview.Action, func(t *testing.T) {
			home, live, records := fixture.prepare(t)
			kept := filepath.Join(records, fixture.Receipt.ID, "package")
			liveInfo, err := os.Stat(live)
			if err != nil {
				t.Fatal(err)
			}
			keptInfo, err := os.Stat(kept)
			if fixture.Receipt.Before != nil && err != nil {
				t.Fatal(err)
			}
			receipt := filepath.Join(records, fixture.Receipt.ID, "receipt.json")
			before, err := os.ReadFile(receipt)
			if err != nil {
				t.Fatal(err)
			}
			config := filepath.Join(home, ".codex", "config.toml")
			putFile(t, config, "[skills]\n", 0o600)
			store := NewStore(home)
			got, err := store.Restore(fixture.Recovery.ID, fixture.Recovery.Revision)
			if err != nil || got != fixture.Applied {
				t.Fatalf("restore: %+v want %+v (%v)", got, fixture.Applied, err)
			}
			rows, err := NewStore(home).Recoveries()
			if err != nil || !reflect.DeepEqual(rows, []Recovery{fixture.After}) {
				t.Fatalf("readback: %+v want %+v (%v)", rows, fixture.After, err)
			}
			gotKept, err := os.Stat(kept)
			if err != nil || !os.SameFile(liveInfo, gotKept) {
				t.Fatalf("live directory identity was lost: %v", err)
			}
			gotLive, err := os.Stat(live)
			if keptInfo == nil {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("first installation still present: %v", err)
				}
			} else if err != nil || !os.SameFile(keptInfo, gotLive) {
				t.Fatalf("preserved directory identity was lost: %v", err)
			}
			if after, err := os.ReadFile(receipt); err != nil || !bytes.Equal(before, after) {
				t.Fatalf("receipt changed: %v", err)
			}
			if after, err := os.ReadFile(config); err != nil || string(after) != "[skills]\n" {
				t.Fatalf("activation configuration changed: %v", err)
			}
			if _, err := store.Restore(fixture.Recovery.ID, fixture.Recovery.Revision); err == nil || err.Error() != "恢复对象已变化，请刷新；未覆盖文件" {
				t.Fatalf("restore replay: %v", err)
			}
		})
	}
}

func TestAtomicPublishRefusesAnExistingDestinationWithoutTouchingEitherTree(t *testing.T) {
	home := t.TempDir()
	from, err := openDirectory(home)
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	source := filepath.Join(home, "source", "keep.txt")
	putFile(t, source, "source", 0o600)
	to, err := openDirectory(home)
	if err != nil {
		t.Fatal(err)
	}
	defer to.Close()
	putFile(t, filepath.Join(home, "destination", "keep.txt"), "destination", 0o600)
	if err := publishDirectory(from, "source", to, "destination", false); err == nil {
		t.Fatal("publishing over an existing destination must be refused")
	}
	for path, want := range map[string]string{"source": "source", "destination": "destination"} {
		if body, err := os.ReadFile(filepath.Join(home, path, "keep.txt")); err != nil || string(body) != want {
			t.Fatalf("%s changed on refusal: %q (%v)", path, body, err)
		}
	}
}

func TestRestoreRejectsChangedBackupAndSerializesConfirmation(t *testing.T) {
	fixture := rustRestoreFixtures(t)[1]
	home, live, records := fixture.prepare(t)
	document := filepath.Join(records, fixture.Receipt.ID, "package", "SKILL.md")
	putFile(t, document, "edited after preview", 0o600)
	store := NewStore(home)
	if _, err := store.Restore(fixture.Recovery.ID, fixture.Recovery.Revision); err == nil || err.Error() != "恢复对象已变化，请刷新；未覆盖文件" {
		t.Fatalf("changed backup: %v", err)
	}
	if body, err := os.ReadFile(document); err != nil || string(body) != "edited after preview" {
		t.Fatalf("changed backup replaced: %q (%v)", body, err)
	}
	if _, err := os.Stat(filepath.Join(live, "script.sh")); err != nil {
		t.Fatalf("current skill replaced on refusal: %v", err)
	}
	putFile(t, document, rustFixtureSkill, 0o600)
	var group sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		group.Go(func() { _, err := store.Restore(fixture.Recovery.ID, fixture.Recovery.Revision); results <- err })
	}
	group.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if err.Error() != "恢复对象已变化，请刷新；未覆盖文件" {
			t.Fatal(err)
		}
	}
	if successes != 1 {
		t.Fatalf("restore committed %d times", successes)
	}
}
