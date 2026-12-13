package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The lock is released on every exit from runGatewayServe, including the failure
// paths that return before the server ever listens. Deleting the defer kept the
// other cases green, because they call Release by hand and never enter
// runGatewayServe: a serve that exits early would then leave the state directory
// locked, and the next start would wait for a process that is already gone.
//
// The failure used here is a ledger directory that cannot be created (a file
// occupies its path), which returns before server.New and therefore exercises the
// deferred release rather than the shutdown path.
func TestServeReleasesTheLockWhenItFailsBeforeListening(t *testing.T) {
	dir := t.TempDir()
	// occupy stateDir/ledger so ledger.New fails with a plain file in the way
	if err := os.WriteFile(filepath.Join(dir, "ledger"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "config.yaml")
	body := "schema_version: 1\nlisten:\n  host: 127.0.0.1\n  port: 1\n"
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	code := runGatewayServe([]string{"--config", configPath, "--state-dir", dir})
	if code != 2 {
		t.Fatalf("a broken ledger directory is a load failure, not a busy directory: code %d", code)
	}
	// The lock must be free again: the serve that held it has returned.
	again, err := acquireServeLock(dir)
	if err != nil {
		t.Fatalf("a serve that exited must leave the state directory unlocked: %v", err)
	}
	if err := again.Release(); err != nil {
		t.Fatal(err)
	}
}
