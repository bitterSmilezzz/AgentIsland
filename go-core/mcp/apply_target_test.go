package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Apply refuses any target that is not config.toml inside .codex or CODEX_HOME. The
// guard was deletable with every test still green, which matters because it is the
// only thing scoping an MCP edit to the Codex config: without it the same call would
// happily rewrite whatever path it was handed.
func TestApplyRefusesATargetOutsideTheCodexConfig(t *testing.T) {
	_, backups := applyFixture(t)
	elsewhere := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(elsewhere, []byte("model = \"unrelated\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(elsewhere)
	if err != nil {
		t.Fatal(err)
	}

	_, err = Apply(elsewhere, backups, Operation{Kind: "save", Replace: true, Name: "alpha", Config: &Draft{
		Name: "alpha", Enabled: true, Transport: Transport{Kind: "http", URL: "https://a"},
	}}, "rev", "plan", 1)
	if err == nil {
		t.Fatal("a path outside the Codex config must be refused")
	}
	if !strings.Contains(err.Error(), "Codex") {
		t.Fatalf("the refusal must name what it refused on: %v", err)
	}
	// The file must be untouched: a refusal that still wrote would be worse than
	// the missing guard it replaces.
	after, err := os.ReadFile(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("a refused apply changed the file:\n got %q\nwant %q", after, before)
	}
}
