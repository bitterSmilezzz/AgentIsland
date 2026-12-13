package provider

import (
	"os"
	"path/filepath"
	"testing"
)

// IsCodexConfigTarget is the only thing standing between an MCP edit and an
// arbitrary file: mcp.Apply refuses to write when it returns false, and nothing
// else in that path restricts the target. It had no test of its own, and deleting
// the guard in Apply kept ./mcp/ green. Both halves are pinned here -- the three
// accepted shapes and the near-misses that must not pass.
func TestIsCodexConfigTargetAcceptsOnlyTheTwoDeclaredLocations(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	accepted := filepath.Join(codexDir, "config.toml")
	if !IsCodexConfigTarget(accepted) {
		t.Fatalf("%s must be accepted: it is config.toml inside .codex", accepted)
	}

	// CODEX_HOME relocates the directory. Point it at somewhere that is NOT named
	// .codex: reusing the .codex directory would let the other branch answer, and
	// the CODEX_HOME branch could then be deleted without any case noticing.
	elsewhere := filepath.Join(home, "relocated-codex")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", elsewhere)
	if !IsCodexConfigTarget(filepath.Join(elsewhere, "config.toml")) {
		t.Fatal("a CODEX_HOME-relative config.toml must be accepted")
	}
	// And with CODEX_HOME unset, that same path must be refused: the acceptance
	// above came from the variable, not from a lucky directory name.
	t.Setenv("CODEX_HOME", "")
	if IsCodexConfigTarget(filepath.Join(elsewhere, "config.toml")) {
		t.Fatal("without CODEX_HOME a non-.codex directory must be refused")
	}

	// Everything else must be refused. Each of these is a plausible mistake:
	// a similar name, a sibling file, a nested copy, a path that merely contains
	// .codex as a substring.
	refused := []string{
		filepath.Join(codexDir, "config.yaml"),
		filepath.Join(codexDir, "config.toml.bak"),
		filepath.Join(codexDir, "other", "config.toml"),
		filepath.Join(home, ".codex-backup", "config.toml"),
		filepath.Join(home, "config.toml"),
		filepath.Join(codexDir, "..", "notcodex", "config.toml"),
		"",
	}
	for _, path := range refused {
		if IsCodexConfigTarget(path) {
			t.Fatalf("%q must be refused: it is not config.toml directly inside .codex", path)
		}
	}
}
