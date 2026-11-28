package main

import (
	"path/filepath"
	"testing"
)

func TestResolveHomes(t *testing.T) {
	home := "/Users/example"
	if codex, agent := resolveHomes("", "", home); codex != filepath.Join(home, ".codex") || agent != home {
		t.Fatalf("defaults: %s %s", codex, agent)
	}
	if codex, agent := resolveHomes("/custom/codex", "/custom/agent", home); codex != "/custom/codex" || agent != "/custom/agent" {
		t.Fatalf("explicit: %s %s", codex, agent)
	}
	if codex, agent := resolveHomes("", "", ""); codex != "" || agent != "" {
		t.Fatalf("no home: %s %s", codex, agent)
	}
}
