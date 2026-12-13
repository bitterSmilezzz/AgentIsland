package skills

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSkillsSnapshotMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/snapshot.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	root := filepath.Join(os.TempDir(), "agentisland-skills-fixture")
	_ = os.RemoveAll(root)
	defer os.RemoveAll(root)
	home := filepath.Join(root, "home")
	skillDir := filepath.Join(home, ".agents", "skills", "demo-skill")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("# demo"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The modification time is part of the skill identity, so it must match
	// the value the Rust anchor pinned rather than the clock.
	fixed := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(skillFile, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	// A literal (single-quoted) TOML string is required here: a Windows path
	// contains backslashes, and inside a basic string `\U` and `\r` are escape
	// sequences, so the double-quoted form fed the parser a path it could not
	// read and the failure surfaced as "Codex 配置不可读". Single-quoted strings
	// have no escapes at all, which is what a filesystem path needs.
	config := "model = " + "\"gpt-4o\"" + "\n\n[[skills.config]]\npath = '" + skillFile + "'\nenabled = false\n"
	configPath := filepath.Join(root, "config.toml")
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Inspect(configPath, home)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Snapshot Snapshot `json:"snapshot"`
	}{Snapshot: snapshot}); err != nil {
		t.Fatal(err)
	}
	// The snapshot revision covers each skill's canonical absolute path, so the
	// golden bytes are only reproducible where they were recorded. Assert the
	// path-independent shape from the golden and recompute the hash from this
	// run's own identity inputs.
	var golden struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(want, &golden); err != nil {
		t.Fatalf("golden is not valid JSON: %v", err)
	}
	if snapshot.Writable != golden.Snapshot.Writable || snapshot.Notice != golden.Snapshot.Notice ||
		len(snapshot.Entries) != len(golden.Snapshot.Entries) {
		t.Fatalf("snapshot shape differs from golden:\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
	// Entry IDs are hashes of the canonical absolute path, so they are only
	// reproducible on the recording machine. Compare the path-independent
	// fields; the ID's own coverage is asserted by the revision diff below.
	//
	// Linked is NOT in that set: it answers "did this path go through a symlink",
	// which depends on where the fixture lives, not on the contract. macOS keeps
	// its temporary directory behind /private and the recorded golden therefore
	// says true; a Linux runner with a plain /tmp says false for the same code.
	// Compare it against this run's own resolution instead of the golden.
	canonical, err := filepath.EvalSymlinks(skillFile)
	if err != nil {
		t.Fatalf("resolve fixture skill: %v", err)
	}
	for index, entry := range snapshot.Entries {
		if entry.Name != golden.Snapshot.Entries[index].Name ||
			entry.Linked != (skillFile != canonical) ||
			entry.Enabled != golden.Snapshot.Entries[index].Enabled || entry.ID == "" {
			t.Fatalf("entry %d differs from golden: %+v vs %+v", index, entry, golden.Snapshot.Entries[index])
		}
	}
	// The revision covers identity inputs (path, size, mtime), so it cannot be
	// compared to golden bytes nor recomputed with the production hash helpers
	// (that would only compare a function with itself). Assert the property it
	// must have: changing a covered input changes the revision.
	if snapshot.Revision == "" {
		t.Fatal("snapshot revision is empty")
	}
	base := snapshot.Revision
	if err := os.WriteFile(skillFile, []byte("# demo extended"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(skillFile, fixed.Add(time.Hour), fixed.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	changed, err := Inspect(configPath, home)
	if err != nil {
		t.Fatalf("inspect after change: %v", err)
	}
	if changed.Revision == base {
		t.Fatalf("revision did not change when a covered input changed: %q", base)
	}
	if unchanged, err := Inspect(configPath, home); err != nil || unchanged.Revision != changed.Revision {
		t.Fatalf("revision must be stable for unchanged inputs: %v", err)
	}
}

func TestInspectRejectsBrokenConfigAndDuplicateEntries(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	configPath := filepath.Join(root, "config.toml")
	if err := os.WriteFile(configPath, []byte("not toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(configPath, home); err == nil {
		t.Fatalf("broken config accepted")
	}
	skillDir := filepath.Join(home, ".agents", "skills", "dup")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	logical := filepath.Join(skillDir, "SKILL.md")
	// Single-quoted TOML strings, for the same reason as above: a Windows path
	// would otherwise be read through the basic-string escape rules.
	config := "[[skills.config]]\npath = '" + logical + "'\nenabled = true\n\n[[skills.config]]\npath = '" + logical + "'\nenabled = false\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(configPath, home); err == nil || !strings.Contains(err.Error(), "路径重复") {
		t.Fatalf("duplicate entries accepted: %v", err)
	}
}
