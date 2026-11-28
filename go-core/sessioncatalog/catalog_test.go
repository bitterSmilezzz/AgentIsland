package sessioncatalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCatalogMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	sessions := filepath.Join(root, "codex", "sessions", "2026", "01", "01")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	id := "11111111-1111-1111-1111-111111111111"
	file := filepath.Join(sessions, "rollout-"+id+".jsonl")
	header := "{\"type\":\"session_meta\",\"payload\":{\"id\":\"" + id + "\"}}"
	if err := os.WriteFile(file, []byte(header+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixed := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(file, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	claudeHome := filepath.Join(root, "claude-home")
	if err := os.MkdirAll(filepath.Join(claudeHome, ".claude", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	roots := Roots(filepath.Join(root, "codex"), claudeHome)
	catalog := Read(roots)
	if len(catalog.Items) != 1 || catalog.Items[0].Source.SessionID != fmt.Sprintf("%x", sha256.Sum256([]byte(file))) {
		t.Fatalf("session path identity: %+v", catalog)
	}
	catalog.Generation = "GENERATION"
	catalog.Items[0].Source.SessionID = "SESSION_ID"
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(catalog); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("catalog differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestReadCountsGapsInsteadOfGuessing(t *testing.T) {
	root := t.TempDir()
	codex := filepath.Join(root, "codex")
	// A missing sessions root counts as missing, never as empty-but-present.
	catalog := Read(Roots(codex, filepath.Join(root, "home")))
	if catalog.Gaps.MissingRoots == 0 {
		t.Fatalf("missing roots not counted: %+v", catalog.Gaps)
	}
	if len(catalog.Items) != 0 || catalog.Generation == "" {
		t.Fatalf("catalog: %+v", catalog)
	}
	// A file whose header is not a session_meta record is invalid, not silently dropped.
	sessions := filepath.Join(codex, "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	id := "22222222-2222-2222-2222-222222222222"
	bad := filepath.Join(sessions, "rollout-"+id+".jsonl")
	if err := os.WriteFile(bad, []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog = Read(Roots(codex, filepath.Join(root, "home")))
	if catalog.Gaps.Invalid != 1 {
		t.Fatalf("invalid header not counted: %+v", catalog.Gaps)
	}
	// A compressed session is reported, never decompressed or read.
	compressed := filepath.Join(sessions, "rollout-"+id+".jsonl.zst")
	if err := os.WriteFile(compressed, []byte("z"), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog = Read(Roots(codex, filepath.Join(root, "home")))
	if catalog.Gaps.Compressed != 1 {
		t.Fatalf("compressed not counted: %+v", catalog.Gaps)
	}
}
